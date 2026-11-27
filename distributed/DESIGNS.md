# Distributed designs (composed from `distributed/`)

Four end-to-end sketches assembling the eight mechanisms into systems
you can argue about in a design review — consistent hashing for
placement, gossip for membership, quorums for consistency, raft for
consensus, sagas for rollback, election for single-writer coordination,
idempotency for retry safety, vector clocks for causality. Each sketch
names which package owns which decision; the glue is wiring (and in two
places, deliberately left as the honest gaps production closes — marked
as such). The primitives are all fully implemented and race-tested next
door ([`README.md`](README.md)).

---

## 1. Sharded key-value store (place, see, agree, retry)

**Problem.** Store keys across N nodes: add a node without migrating
the world; know who is alive; read and write with a *stated*
consistency level; let clients retry writes without double-applying.

**Composition.**

```
placement: hashring.Ring      key → node (150 vnodes each)
membership: gossip.Network    who is alive / suspect / dead
consistency: quorum           R + W > N ⇒ read sees latest write
retries: idempotency          one attempt per key, N callers
```

**Where each decision lives.**

- *Placement*: `hashring` — `TestAddingANodeOnlyMovesKeysOntoTheNewNode`
  is the rebalance budget in executable form: joining moves only the
  new node's keys, leaving moves only its keys. When gossip says a node
  is `Dead`, the ring drops its tokens and the same test covers the
  removal direction.
- *Membership*: `gossip` — suspicion (3 misses) then death (6), with
  incarnation refutation so a node wrongly declared dead can return
  (`TestRevivedNodeRefutesAndReturnsToAlive`). The store's ring
  membership should change through an agreed update. A gossip view is
  one observer's opinion, and nodes holding different rings disagree
  about who owns a key.
- *Consistency*: `quorum` — the client picks R and W; the package's
  enumeration *proves* the intersection claim instead of asserting it.
  Choosing R + W ≤ N is a documented availability trade (stale reads
  possible), not an implementation bug.
- *Retry safety*: `idempotency` — a put retried after a timeout lands
  on the same execution (`TestConcurrentCallersShareOneExecution`):
  at-least-once RPC in, effectively-once apply.

**Sketch.** `Ring` returns one owner per key, so replica placement
(`replicasFor`: walk clockwise to N *distinct* nodes) and the network
reads and writes are glue you would add. `quorum.Store` is an in-process
model that demonstrates the intersection rule, not a client.

```go
ring := hashring.New(150) // virtual nodes per physical node
for _, name := range nodeNames {
    ring.Add(name)
}
dedup := idempotency.New[Version](10*time.Minute, clock.Real{})

func get(ctx context.Context, key string) (Value, error) {
    vals, err := readAtLeast(ctx, replicasFor(ring, key, N), R)
    if err != nil {
        return Value{}, err // fewer than R replicas answered
    }
    return newest(vals), nil // highest version wins
}

func put(ctx context.Context, requestID, key string, v Value) (Version, error) {
    return dedup.Do(ctx, "put:"+requestID, func(ctx context.Context) (Version, error) {
        return writeAtLeast(ctx, replicasFor(ring, key, N), W, key, v)
    })
}
```

The dedup key is the client's **request ID**, not the data key: keying on
the data key would swallow every later write to it for the whole TTL.

**Failure story.** Node dies → gossip marks it Dead → once the
membership change is agreed, `ring.Remove` moves only its keys; write ack
lost → client retries with the same request ID. A cached success is
returned as is. After an error the write runs again, even though some
replicas may already hold the value, so replica writes must be idempotent
(same version, same bytes). R + W ≤ N → a stale read is possible.

**What R + W > N does not give you.** It is an overlap argument for
*completed* writes on a fixed replica set. A failed write is not rolled
back, so later reads may or may not see it. Concurrent writers need a
conflict rule. During an in-progress write one read can see the new value
and a later read the old one, unless reads repair before returning.
Sloppy quorums with hinted handoff, or a changing replica set, can break
the overlap itself. Use consensus when you need linearizability.

**Honest gaps.** Real stores need hinted handoff/read repair (the
disjointness test is the motivation), and gossip's oracle here is the
test's `Kill`/`Revive` rather than real UDP timeouts.

---

## 2. Replicated ledger (consensus + durability + safe retries)

**Problem.** An append-only financial ledger that survives leader
crashes, network partitions and client retries — identical on every
replica, exactly once per transaction.

**Composition.**

```
consensus: raft.Cluster     leader, terms, majority commit
disk:      sdesign/wal      each node persists before ack (see sdesign)
retries:   idempotency      client txn-id → single execution
observe:   sdesign/metrics  commits, term changes, retry rate
```
(The last two live in [`sdesign/`](../sdesign/README.md); the ledger is
the canonical reason both folders exist.)

**Where each decision lives.**

- *Agreement*: `raft` — the whole safety story is in its tests:
  committed entries survive leader failure
  (`TestCommittedEntrySurvivesLeaderFailure`), a partitioned former
  leader cannot overwrite committed state
  (`TestPartitionedFormerLeaderCannotOverwriteCommittedState`),
  terms only move forward (`TestTermsAreMonotonic`).
- *Durability*: `wal` — raft's log on disk: `Append` before ack,
  torn-tail recovery on boot (`TestOpenRecoversTornTailWithoutLosingDurableRecords`).
  In production, each node persists an entry before voting or
  acknowledging it — the WAL frames give you that primitive.
- *Client retries*: the replicated state machine applies each
  transaction ID at most once, whichever leader receives the retry.

**Sketch.** The deduplication that matters lives **inside the replicated
state machine**, because a new leader has none of the old leader's
process memory.

```go
// Every replica applies committed entries in log order.
func (l *Ledger) apply(c Command) Result {
    if prior, seen := l.results[c.TxnID]; seen {
        return prior // a duplicate log entry has no second effect
    }
    res := l.post(c)         // deterministic: no clocks, no randomness
    l.results[c.TxnID] = res // snapshotted along with the balances
    return res
}

func submit(ctx context.Context, c Command) (Result, error) {
    // The returned index only says where this leader *placed* the entry;
    // a new leader may overwrite it. Success means the TxnID was applied.
    if _, err := cluster.SubmitFrom(leaderID, marshal(c)); err != nil {
        return Result{}, err // not leader: re-resolve, same TxnID
    }
    return ledger.awaitApplied(ctx, c.TxnID) // a timeout means "unknown"
}
```

An `idempotency.Deduper` in front of `submit` can collapse concurrent
retries on one server. It is only an optimization: it is lost on restart
and unknown to other nodes. A production Raft node persists its term,
vote and log (with `fsync`) *inside* the protocol, before replying to a
vote or append; writing a WAL after `SubmitFrom` returns is too late.

**Failure story.** Leader dies after replicating but before answering →
the client retries with the same TxnID; the log may hold the command
twice, and `apply` executes it once. Leader dies after answering → the
entry was committed, so later leaders have it. Partition heals → the
stale leader steps down and its uncommitted tail is truncated.

**Honest gaps.** The `raft` package is a teaching model: it replicates a
multi-entry log in memory, with no persistence, snapshots or membership
changes.

---

## 3. Single-scheduler job orchestration (one leader, safe steps)

**Problem.** A cluster must run a scheduled workflow (billing runs,
backfills) with exactly one active scheduler, compensate when a step
fails, survive duplicate triggers, and answer "which of these events
caused which?" during an incident.

**Composition.**

```
coordination: election   exactly one scheduler per cluster
workflow:     saga       forward steps, reverse compensations
dup safety:   idempotency  duplicate triggers share one execution
forensics:    vclock     causal order for the incident timeline
```

**Where each decision lives.**

- *Single writer*: `election` — after any election every live node
  reports the same leader and term (`TestHighestLiveNodeBecomesLeader`),
  a dead leader triggers unanimous re-election with a fresh term
  (`TestLeaderFailureTriggersUnanimousReElection`), and a revived node
  keeps its stale view only until the next election — terms make the
  staleness detectable. Only the elected node runs the workflow.
- *Rollback*: `saga` — a failure at step k compensates exactly the
  executed prefix in reverse (`TestFailureCompensatesExecutedStepsInReverseOrder`),
  on a context detached from the caller's so a hung-up HTTP request
  can't leave half-applied state
  (`TestCompensationsSurviveCallerCancellation`).
- *Duplicate triggers*: `idempotency` — leadership flaps or a retried
  admin "run now" button must not start two billing runs for the same
  period: same key, one execution.
- *Causality*: `vclock` — each step's vector-clock context rides along
  (`TestIndependentWritesAreDetectedAsConcurrent`): when two schedulers
  briefly overlap during a leadership change, the three-valued compare
  says "concurrent" instead of guessing an order.

**Sketch.**

```go
var runs = idempotency.New[struct{}](24*time.Hour, clock.Real{})

func schedulerTick(ctx context.Context, c *election.Cluster) error {
    leader, term, ok := c.Agreement()
    if !ok || leader != myID {
        return nil // the failure detector, not this loop, starts elections
    }
    _, err := runs.Do(ctx, "run:"+periodKey, func(ctx context.Context) (struct{}, error) {
        s := saga.New(reserveStep(term), chargeStep(term), notifyStep(term))
        err := s.Run(ctx) // reverse compensation on failure
        if err != nil {
            alert(err, s.Trace())
        }
        return struct{}{}, err
    })
    return err
}
```

Passing the term into each step makes it a **fencing token**: the system
being written to rejects a term older than the newest it has seen, so a
paused ex-leader cannot act after its successor.

**Failure story.** Step 3 fails → steps 2 and 1 are compensated in
reverse, with every error joined. Events from two schedulers that never
exchanged messages → `vclock.Compare` reports Concurrent, so the incident
timeline does not invent an order.

**Honest gaps.** Saga progress and the dedup table are both in memory. If
the scheduler dies mid-saga, the new leader knows neither which steps ran
nor which compensations are owed. Production needs a durable saga log,
step-level idempotency keys and recovery code (or a workflow engine).

---

## 4. Service discovery & failover (see the failure, pick one owner)

**Problem.** Services register themselves; callers need to know who is
alive *and* route to exactly one writer — and a false death must be
correctable without splitting the cluster in two.

**Composition.**

```
detect & spread: gossip    alive / suspect / dead with incarnations
single owner:    election  one primary per shard, terms for staleness
refute:          gossip    higher incarnation beats any accusation
```

**Where each decision lives.**

- *Detection + dissemination*: `gossip` — misses escalate 3 → 6 along
  one detector path, every live node converges
  (`TestSuspectBecomesDeadAtSixMisses`), a dead process's own view
  freezes (`TestKilledNodeStopsProbingAndSharing`) so nothing pretends
  it still participates.
- *False positives are correctable*: the incarnation/refutation rule —
  the exact reason revival is safe
  (`TestRevivedNodeRefutesAndReturnsToAlive`, `TestMergePrecedenceRules`).
- *Who owns the write path*: `election` — callers take the leader from
  `Agreement()`; a *suspect* owner is still the owner until a new
  election says otherwise (suspicion informs, it doesn't failover —
  failover is a consensus decision, not an observation). Terms mean an
  announcement from before the failover can never be mistaken for one
  after it.

**Sketch.**

```go
detector := gossip.NewNetwork(ids...)
ring := election.New(ids...)

func primary() (leader, term int, err error) {
    leader, term, ok := ring.Agreement()
    if !ok || leader == 0 {
        return 0, 0, errNoAgreement // never guess during a transition
    }
    return leader, term, nil // callers send term as a fencing token
}

// Called when this node's view, detector.View(myID, id), turns Dead
// for the current leader.
func onLeaderDead(oldLeader int) error {
    ring.Kill(oldLeader)
    _, err := ring.Start(myID) // new term, new leader
    return err
}
```

**Failure story.** Owner crashes → gossip: suspect at 3 misses, dead at
6 → re-election under a fresh term → one new primary in the model
(`TestLeaderFailureTriggersUnanimousReElection`). A node that returns
refutes its death with a higher incarnation.

**Honest gaps.** `Agreement()` reads every node's state from one
in-process object, which no real node can do, and ring election has no
majority requirement. In a real network partition each side could elect
its own leader. Safe failover needs majority-based consensus (or a lease
from a service that uses it) **plus** fencing at the resource being
written.

---

## Cross-cutting rules these designs share

1. **Observations are suspicions; safe decisions need quorums.** “I think
   it's dead” is not “the shard moved”. Of these packages only `raft`
   takes majority decisions; `election` does not.
2. **Every identity has an ordering**: raft terms, quorum versions,
   gossip incarnations, election terms — stale claims are always
   detectable, never silently accepted.
3. **Retries are a first-class input**: whatever clients do under
   timeouts (repeat, race, abandon) lands in `idempotency`, not in
   ad-hoc "we only call it once" assumptions.
4. **Failure paths are named tests**: reverse compensation, truncated
   stale tails, refuted deaths, disjoint quorums — each appears as a
   test name you can read before you read the code.
