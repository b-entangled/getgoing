# System designs (composed from `sdesign/`)

Four end-to-end sketches that assemble the nine building blocks into
systems you can point at in an interview or a design review. Each one
names which package owns which decision — the point of the split into
small packages is that the *decisions* compose even when the glue code
does not come for free. Code here is wiring, not a product: every
primitive it leans on is fully implemented and race-tested next door
([`README.md`](README.md)).

---

## 1. API gateway (admission → backpressure → upstream → observe)

**Problem.** Accept public traffic, cap per-tenant load, absorb bursts
without unbounded memory, bound the connections you open upstream, and
measure all of it — with tests that run in milliseconds.

**Composition.**

```
request → ratelimit.Bucket   (per-tenant admission)
        → pool.Pool          (bounded upstream connections; the wait is the queue)
        → handler
        → metrics.Registry   (count + latency histogram)
```

**Where each decision lives.**

- *Admission policy*: `ratelimit` — token bucket gives each tenant a
  burst plus a steady rate; the refill uses the injected `clock.Clock`,
  so "refill over 3 seconds" is an `Advance`, not a sleep.
- *Overload behaviour*: `pool` plus a deadline. A synchronous request
  already has a goroutine waiting for its answer, so the wait for a pool
  slot is the queue, and a short deadline on `Get` bounds it. Waiting
  goroutines still cost memory, so a real gateway also caps in-flight
  requests and sheds the excess. A `queue.Queue` belongs where the
  producer does *not* wait for the result (design 3).
- *Upstream protection*: `pool` — `MaxOpen` caps connections per
  upstream; exhaustion blocks the caller instead of opening one more
  connection.
- *Observability*: `metrics` — request counts and a latency histogram.
  The registry has no label support, so a dimension is part of the metric
  name; keep the set bounded. Counter updates are atomic, but looking a
  metric up by name is not free: resolve once and keep the pointer.

**Sketch.**

```go
var (
    conns = pool.New(pool.Config[*Upstream]{MaxOpen: 32, MaxIdle: 8, Factory: dialUpstream})
    reg   = metrics.NewRegistry()
    total = reg.Counter("requests_total")
    lat   = reg.Histogram("latency_seconds", []float64{.005, .01, .025, .05, .1})
)

// limiters (glue, with a lock and a size bound) returns one bucket per
// tenant: ratelimit.NewBucket(clock.Real{}, 100 /* req/s */, 50 /* burst */).
func handle(tenant string, r *http.Request) error {
    if !limiters.For(tenant).Allow() {
        return errRateLimited // 429 — before any work
    }
    wait, cancel := context.WithTimeout(r.Context(), 100*time.Millisecond)
    defer cancel()
    up, err := conns.Get(wait) // blocks at 32 instead of opening #33
    if err != nil {
        return errOverloaded // 503: shed rather than wait without limit
    }
    defer conns.Put(up)

    start := time.Now()
    err = up.Do(r.Context(), r)
    total.Inc()
    lat.Observe(time.Since(start).Seconds())
    return err
}
```

**Failure story.** Traffic spike → the bucket denies first (cheap, 429);
admitted requests that cannot get a connection in time fail fast with
503; a failed dial releases its slot
(`TestFactoryFailureDoesNotWedgeThePool`) rather than shrinking the
pool for good. `Pool` has no “discard this one” method, so a broken
connection that is returned goes back into rotation — a gap a production
pool must close.

**How you'd test it.** Inject `clock.NewManual` for refill and use `-race` concurrency for
the bound (`TestNeverExceedsMaxOpenUnderContention`,
`TestConcurrentProducersConsumersLoseNothing`) — no `time.Sleep`
anywhere.

---

## 2. Read-through cache with invalidation fan-out

**Problem.** A service-side cache: bounded memory, TTL expiry,
recency-aware eviction, and a way to tell *other* processes when a key
goes stale — without the publisher waiting on slow subscribers.

**Composition.**

```
Get:  lru.Cache.Get     → miss → load from origin → Put
TTL:  lru TTL over clock.Manual   (expiry tested by Advance)
Stamp: metrics counters           (hits / misses / evictions)
Invalidate: pubsub.Broker (per-node buffer) → lru.Delete, TTL as backstop
```

**Where each decision lives.**

- *What to forget*: `lru` — capacity is the hard memory bound; TTL uses
  the injected clock so `TestTTLExpiresEntriesWhenTimeAdvances` is the
  expiry spec. `Get` refreshes recency: an item that keeps being read
  never ages out.
- *How invalidation spreads*: `pubsub` — publishers never block. The
  cost is that a full subscriber buffer **loses messages under either
  policy**, and a lost invalidation is not harmless: if the dropped
  message names a different key from the survivors, that key stays stale.
  The TTL is therefore the real staleness bound. `Broker` does not tell a
  subscriber that it missed something; a design that needs that adds
  sequence numbers and flushes on a gap, or uses a replayable log.
  `pubsub` is also in-process: reaching other processes needs a network
  transport with the same questions.
- *What to report*: `metrics` — hit ratio is the cache's health number.

**Sketch.**

```go
clk := clock.NewManual(time.Now())
c := lru.New[string, *Blob](1024, 5*time.Minute, clk)
broker := pubsub.New[*Invalidation]()
invalidations, cancelListener := broker.Subscribe(64, pubsub.DropOldest)
defer cancelListener() // unsubscribe returns the cancel func

go func() { // this node's invalidation listener
    for inv := range invalidations {
        c.Delete(inv.Key) // targeted removal, not a sweep
        reg.Counter("invalidations_applied").Inc()
    }
}()

func get(key string) (*Blob, error) {
    if v, ok := c.Get(key); ok {
        reg.Counter("cache_hits").Inc()
        return v, nil
    }
    reg.Counter("cache_misses").Inc()
    v, err := loadFromOrigin(key)
    if err != nil {
        return nil, err
    }
    c.Put(key, v)
    return v, nil
}
```

**The fill race.** A `get` that misses can load the old value, pause
while a write and its invalidation happen, then `Put` the old value
*after* the `Delete`. It stays until the TTL expires. Fixes include
versioned entries (reject a fill older than the last invalidation) and
per-key leases. The sketch does neither. It also does not collapse
concurrent misses, so an expired hot key can send every caller to the
origin at once (a cache stampede); single-flight loading is the usual
remedy.

**Failure story.** Slow subscriber → publisher unaffected (non-blocking
send) but that node may serve stale data until the TTL; expired keys never served (clock-driven TTL, no background
sweeper needed until `Purge`); a hot key at capacity survives because
reads refresh recency (`TestGetRefreshesRecency`).

---

## 3. Durable job queue (persist before ack)

**Problem.** Accept jobs, survive a crash without losing or duplicating
accepted work, bound in-flight work, and retry safely.

**Composition.**

```
accept:  wal.Append + wal.Sync         → ack to producer ONLY after Sync
ready:   queue.Queue (bounded RAM)     → worker demand backpressure
work:    pool.Pool (bounded workers/conns)
observe: metrics (accepted / failed / latency)
recovery: wal.Open at boot → re-feed every replayed job
```

**Where each decision lives.**

- *Durability*: `wal` — `Append` only hands the record to the OS, which
  survives a process crash but not power loss. `Sync` makes it durable,
  so the ack comes after `Sync`. One `fsync` per job is slow; group
  commit batches many appends under one `Sync`. A newly created log file
  also needs its directory synced, which this package does not do. A torn
  final record is discarded on recovery
  (`TestOpenRecoversTornTailWithoutLosingDurableRecords`,
  `TestAppendAfterRecoveryContinuesAfterThePrefix`).
- *Load shape*: `queue` — jobs that fit in RAM wait; beyond the bound
  `Put` blocks the producer (or fails on its context), which is the
  admission control for the *job* stream.
- *Work bound*: a fixed set of N consumer goroutines calling `Get`
  (see [`concurrency/workerpool`](../concurrency/workerpool)).
  `pool.Pool` bounds the *resources* workers borrow; it does not run them.
- *Replay safety*: this sketch never records completion, so recovery
  re-runs **every** job in the log. A real queue logs completions (or
  checkpoints an offset) and compacts. Even then jobs are at-least-once — the consumer's
  side (in production) would pair this with the `distributed/idempotency`
  package's key-based dedup; see [`distributed/DESIGNS.md`](../distributed/DESIGNS.md).

**Sketch.**

```go
jobLog, err := wal.Open("jobs.wal") // recovers a torn tail on open
if err != nil {
    return err
}

ready := queue.New[Job](256)
for range 16 { // start consumers first, or replay blocks at job 257
    go func() {
        for {
            j, err := ready.Get(ctx)
            if err != nil {
                return // closed and drained, or cancelled
            }
            process(ctx, j) // must be idempotent
        }
    }()
}

// Replay holds the log's lock while the callback runs, so collect
// first and enqueue afterwards.
var pending []Job
if err := jobLog.Replay(func(payload []byte) error {
    pending = append(pending, decode(payload))
    return nil
}); err != nil {
    return err
}
for _, j := range pending {
    if err := ready.Put(ctx, j); err != nil {
        return err
    }
}

accept := func(ctx context.Context, j Job) error {
    if err := jobLog.Append(marshal(j)); err != nil {
        return err
    }
    if err := jobLog.Sync(); err != nil {
        return err // never ack a job that may not be durable
    }
    // The job is durable now. If Put fails, the caller sees an error
    // but replay will still run it: the outcome is unknown, so
    // producers retry with the same job ID and consumers deduplicate.
    return ready.Put(ctx, j)
}
```

**Failure story.** Crash between `Sync` and `Put` → replay closes the
gap; crash mid-`Append` → torn tail discarded, synced records stand;
crash after `process` → the job runs again, which is why `process` must
be idempotent. After a failed `fsync`, do not simply retry it: the OS
may already have dropped the dirty pages. Stop and recover from disk.

---

## 4. Live notification fan-out (fan-out with slow-consumer policy)

**Problem.** Deliver a firehose of events to many concurrent
subscribers; some are fast, some stall; the firehose must not wait for
anyone, and each subscriber must receive a coherent stream (no
unbounded buffering).

**Composition.**

```
ingress → queue.Queue        (single dispatcher: bounded ingress)
        → pubsub.Broker      (per-subscriber policy: DropOldest / DropNewest)
        → metrics            (published and delivered counts)
```

**Where each decision lives.**

- *Ingress*: `queue` — one dispatcher goroutine drains a bounded queue,
  so a burst applies backpressure to producers instead of ballooning.
- *Policy per subscriber*: `pubsub` — the hard part of the design, made
  explicit at `Subscribe` time. Live dashboards pick `DropOldest`
  (always the latest state, `TestDropOldestKeepsTheNewestWindow`);
  consumers that care about the earliest events pick `DropNewest` (the
  backlog is kept and later events are lost, `TestDropNewestKeepsWhatAlreadyArrived`). One size
  does not fit both — that's the package's core claim. Neither policy is
  lossless: a real audit trail needs a durable log with consumer offsets,
  not an in-memory broker.
- *Visibility*: `Publish` returns how many subscribers accepted the
  value. That is only a partial signal: `DropOldest` evictions are
  invisible, so per-subscriber drop counters would need support inside
  `pubsub`.

**Sketch.**

```go
func fanout(ctx context.Context, ingress *queue.Queue[Event], b *pubsub.Broker[Event]) {
    defer b.Close()
    for {
        ev, err := ingress.Get(ctx) // one bounded ingress stream
        if err != nil {
            return
        }
        b.Publish(ev) // never blocks: slow consumers drop by policy
        reg.Counter("events_published").Inc()
    }
}

b := pubsub.New[Event]()
dash, cancelDash := b.Subscribe(32, pubsub.DropOldest) // latest-value UI
audit, cancelAudit := b.Subscribe(1024, pubsub.DropNewest) // keeps the earliest backlog
defer cancelDash()
defer cancelAudit()
```

**Failure story.** One stuck subscriber → everyone else unaffected
(`TestConcurrentPublishSubscribeCancel`); subscriber walks away →
channel closes, no goroutine leak (`TestCancelStopsDeliveryAndClosesTheChannel`);
shutdown → `Close` ends every subscriber once (`TestCloseEndsEverySubscriber`).

---

## Cross-cutting rules these designs share

1. **Time is injected** (`clock.Manual`): every TTL, refill and timeout
   test is an `Advance` away — no sleeps, no flakes.
2. **Bounds are explicit**: queue capacity, pool `maxOpen`, cache
   capacity, pubsub buffer — each is a named knob with a test proving
   the bound holds under `-race`.
3. **Close is owned and terminal**: the channel/queue/pool owner closes;
   close drains, then unblocks, then refuses — in that order.
4. **The policy you hid is the policy you test**: `DropOldest` vs
   `DropNewest`, deny-vs-block at the limiter, commit-before-ack in the
   WAL — each appears as a named test, not as a comment.
