# Redis queues and Streams: work delivery, recovery and backpressure

Redis offers lists, Streams and Pub/Sub, each with different delivery
semantics. They can decouple request handling from work such as processing
location updates, indexing products, sending notifications or materializing
feeds. The important design decisions are not just the Redis command: they
are when the producer may acknowledge, how a worker recovers, what makes a
retry safe, how much backlog fits in memory, and when old entries may be
removed.

This guide is about queue/stream mechanics, not a promise that Redis alone is
the durable source of truth. For geospatial read models, see
[location data](GEOLOCATION.md); for application-level background work, see
[application scaling](README.md).

## 1. Choose the delivery primitive

| Primitive | Delivery behavior | Useful for | Limitation |
|---|---|---|---|
| Redis Pub/Sub | Live publish to currently connected subscribers; no retained backlog or ack | Ephemeral invalidation hints, presence updates | Subscriber disconnect means message loss |
| List | Destructive FIFO/LIFO pop; a move-to-processing pattern can recover claimed jobs | Simple work queue with explicit ack/removal | Recovery, retry delay, visibility and dead-letter policy are application-owned |
| Stream + consumer group | Retained ordered entries, consumer assignment, ack and pending-entry tracking | Durable-ish work log, multiple worker instances, replay within retention | At-least-once work handling; pending state and trimming need operations |

Choose Pub/Sub only when a missed event is acceptable or a fresh snapshot
will repair it. A queue should retain work until a worker completes it; a
stream also keeps an ordered history until the retention policy trims it.
Within one stream, IDs are ordered, but multiple streams/partitions do not
create one global total order.

## 2. A reliable Stream consumer group

Suppose an API accepts device location samples and workers update canonical
history plus a fast current-location index. The producer validates and
deduplicates each sample before publishing. Give every event a stable
`event_id`, `subject_id`, device-observed timestamp and coordinates:

```text
XADD location:events * event_id 01J... subject_id courier-42 observed_at 2026-11-23T10:15:00Z longitude -73.9857 latitude 40.7484 accuracy_m 12

XGROUP CREATE location:events location-writers 0 MKSTREAM
```

`XADD` appends an entry and returns its Stream ID. `XGROUP CREATE ... 0`
starts a new group at the retained history; `$` instead starts at the
current end and intentionally skips older entries. Choose the start position
deliberately when deploying a new group.

Workers request new entries as a group. Each entry goes to one consumer in
that group, rather than being broadcast to every worker:

```text
XREADGROUP GROUP location-writers worker-7 COUNT 100 BLOCK 1000 STREAMS location:events >
```

The worker validates the event again, applies it idempotently to the durable
history store, updates derived current state only if the observation is
newer, and acknowledges only after the durable writes succeed:

```text
XACK location:events location-writers 1732356900000-0
```

The exact Stream ID returned by `XREADGROUP` is acknowledged. The sink should
also enforce event idempotency, such as a unique event ID in PostgreSQL or a
conditional/versioned write in another store. Redis consumer acknowledgement
does not make an external database transaction atomic with the Stream.

## 3. Pending entries, retries and dead letters

When a group delivers an entry, it enters the Pending Entries List (PEL).
If the worker crashes before `XACK`, the entry remains pending; it is not
automatically made new work again for every consumer. Inspect pending age
and ownership, then reclaim entries from workers that have been inactive
longer than the expected processing time:

```text
XPENDING location:events location-writers
XAUTOCLAIM location:events location-writers recovery-worker 60000 0-0 COUNT 100
```

`XAUTOCLAIM` (Redis 6.2+) transfers sufficiently idle entries to a recovery consumer.
Choose the idle threshold above normal processing time, or a slow but healthy
worker may have its work claimed concurrently. The original worker can still
finish, so idempotent sinks remain necessary. Track delivery count and last
error; after a bounded number of attempts, put a diagnostic copy in a
dead-letter stream and acknowledge the original only after the dead-letter
write succeeds. Provide an operator replay path after the underlying failure
is fixed.

Streams do not provide a per-message delayed-retry schedule. For exponential
backoff, record the next eligible time in a scheduler/retry structure or
republish into a retry stream with a due time; do not reclaim and immediately
requeue a poison entry in a tight loop.

Failure cases to design for:

1. **Crash before applying:** the entry remains pending and can be reclaimed.
2. **Crash after sink commit, before ack:** it will be retried; sink
   idempotency prevents a duplicate effect.
3. **Slow processing beyond reclaim threshold:** two workers may execute the
   same event; use a longer lease or idempotent/conditional sink operations.
4. **Poison message:** repeated retries waste capacity; classify permanent
   errors and move the event to a reviewable dead-letter stream.
5. **Redis restart/failover:** the exact acknowledged-write durability
   depends on persistence and replication configuration; replay guarantees
   end at the entries Redis actually retained.

This is at-least-once processing, not exactly-once side effects. “Exactly
once” across Redis and an unrelated database would require a shared atomic
transaction that those systems generally do not provide. Use idempotent
business operations and reconciliation instead.

## 4. Lists as a smaller work queue

Lists can model a simple queue if moving a job to a processing list is atomic.
For example, producers `LPUSH jobs <job-id>` and a worker can block while
moving a job to its private processing list:

```text
BLMOVE jobs processing:worker-7 RIGHT LEFT 0
```

`BLMOVE` is available in Redis 6.2 and later; older deployments use the
equivalent blocking pop-and-push command where supported.

After successful work, remove that job ID from the processing list with
`LREM`. The move protects against losing the item between pop and processing,
but it does not finish the queue design: a crashed worker leaves a stranded
item, and a reaper must inspect lease timestamps/owners stored alongside the
processing list before requeueing abandoned work. Use unique job IDs rather
than payload equality to distinguish repeated jobs.

Lists fit small queues where the team is prepared to own visibility timeout,
recovery, retry delay and dead-letter logic. Streams provide a richer native
PEL and replay model for many worker applications. Pub/Sub is not a queue:
it has no pending item to reclaim.

## 5. Retention, memory and backpressure

Streams consume memory as entries and consumer-group metadata accumulate.
Set a retention target based on the slowest supported recovery/replay window,
and monitor both total length and the oldest unprocessed/pending age. Do not
trim based only on a convenient fixed length if a consumer may still need
those entries: a pending reference does not guarantee the original payload
will remain available after trimming.

`MAXLEN ~` is a practical approximate trimming option, but it is not a
consumer-aware retention policy. Before trimming, establish that all
required groups have progressed beyond the removal boundary, or retain a
separate durable source from which the stream can be rebuilt. If strict
retention, very long replay, or large fan-out is central, compare Redis
Streams with a log-oriented broker and its storage/retention model.

Backpressure starts at the producer. Bound accepted batch size, worker
concurrency and pending work; shed optional updates or return a retryable
overload response before Redis runs out of memory. For critical queue keys,
an eviction policy that can evict data is unsafe. `noeviction` avoids silently
evicting keys but makes writes fail once memory is exhausted, so capacity
alerts and producer behavior still matter. Monitor memory headroom, stream
length, consumer-group lag, pending count/age, reclaim rate, processing
latency, retries and dead letters.

## 6. Persistence, replication and delivery boundaries

Redis persistence settings change the failure contract. RDB snapshots can
lose writes since the previous snapshot; AOF with `appendfsync everysec` can
lose a recent interval on a host crash; more frequent fsync reduces that
window at throughput/latency cost. Replication and failover add availability,
but asynchronous replication can promote a replica that has not received
the latest primary writes. Understand and test the configured recovery-point
objective instead of equating “Redis returned success” with a durable
business commit.

For important database changes, a common robust pattern is a transactional
outbox: commit business state and an outbox record in the same database
transaction, then relay the outbox to Redis Streams. The relay may publish
twice if it crashes before recording progress, so consumers still deduplicate
by event ID. Redis can then distribute work, while the outbox/source database
provides repair and rebuild capability.

## 7. Partitioning and ordering

One stream is an ordered append path but can become a hot key or memory
bottleneck. Shard streams by a stable key such as tenant, subject hash or
geographic cell. This raises parallelism, but ordering is only guaranteed
within each stream; a consumer merging shards must tolerate cross-stream
reordering. For location updates, route by subject if per-device order is
essential, then update a geo index as a derived projection. Routing by
spatial cell instead can accelerate nearby processing but a moving subject
crosses cells and may have concurrent updates.

Keep the partition key aligned with the ordering/ownership invariant. If
the system needs both per-subject order and cell-based nearby query, use
separate models: a subject-ordered event stream and a cell/geo read index.
Do not force one Redis key layout to answer incompatible access patterns.

## 8. Choosing a queue for the job

| Need | Starting point |
|---|---|
| Latest-value notification; loss repaired by snapshot | Pub/Sub |
| Small FIFO jobs and hand-built reclaim flow | List + processing list |
| Consumer groups, pending recovery, bounded replay | Redis Streams |
| Long retention, very high sustained throughput or independent replay per consumer | Evaluate a dedicated event-log broker |
| Business event must not be lost between DB commit and publish | Transactional outbox, then relay to a broker/Stream |

Redis queues are useful when their operational simplicity and memory/durability
profile match the contract. They do not remove the need to define message
schema/versioning, idempotency, retry ownership, monitoring, retention and
rebuild behavior.

## Further reading

- [Redis Streams documentation](https://redis.io/docs/latest/develop/data-types/streams/)
- [Redis GEO commands](https://redis.io/docs/latest/develop/data-types/geospatial/)
- [Redis persistence](https://redis.io/docs/latest/operate/oss_and_stack/management/persistence/)
- [Application scaling guide](README.md)
- [Location-data guide](GEOLOCATION.md)
- [System-design queue and pub/sub primitives](../sdesign/README.md)
