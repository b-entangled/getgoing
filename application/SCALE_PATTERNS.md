# Scaling different applications toward a million users

“A million users” describes a product audience, not the load a system must
serve. The useful questions are how many users are active at once, which
endpoints they call, how large their data is, where traffic is skewed, and
what freshness or correctness each operation requires. This guide compares
common application workloads and shows which bottleneck usually appears
first.

For distributed service boundaries and failure handling, see
[microservices](MICROSERVICES.md). The existing
[application scaling guide](README.md) explains common database, cache and
queue patterns; [Redis Streams](REDIS_STREAMS.md),
[location data](GEOLOCATION.md), and [media systems](MEDIA.md) go deeper on
specific workloads.

## 1. Translate audience size into work

Start with active usage, not registered accounts. For a rough first pass:

```text
average request rate = daily active users × requests per user per day / 86,400
peak request rate    = average request rate × measured peak-to-average factor
```

For example, 1,000,000 daily active users making 30 requests per day produce
about 347 requests/second on average. If the real peak is 5× average, the
system must handle about 1,735 requests/second during that peak—before
accounting for retries, background jobs, fan-out and expensive endpoint
differences. One “search” request may cost far more CPU than one cached
profile read.

Estimate each endpoint separately:

| Budget | Questions |
|---|---|
| Request | Peak RPS, burst length, payload size, concurrent connections? |
| CPU | Which routes parse, rank, encode, compress or transform data? |
| Database | Queries/request, rows read/written, lock conflicts, pool wait? |
| Cache | Hit rate by key class, cold-start behavior, memory footprint? |
| Network | Egress per request, fan-out, cross-zone/region traffic? |
| Storage | Bytes per user/event/day, indexes, replicas, retention and backups? |
| Tail latency | p95/p99 budget, queue time and downstream call budget? |
| Correctness | Which reads may be stale, and which writes need atomicity? |

Load-test realistic skew and read/write mixes. A uniform random-key test
misses the one celebrity, tenant, chat room, product or geographic cell that
can dominate production.

## 2. A practical scaling sequence

Scale the bottleneck the measurements identify; do not introduce every
distributed component at the beginning.

1. **Make the request bounded.** Validate input, cap page size and payload,
   set deadlines, prevent N+1 queries, and use indexes that match the actual
   filters/order.
2. **Bound concurrency.** Limit database connections, worker pools, per-user
   work and queue depth. Visible bounded queues are safer than unbounded work
   that consumes memory until the process fails.
3. **Scale stateless compute horizontally.** Put session state in a shared
   store or signed token when appropriate; replicas behind a load balancer
   should be interchangeable. Keep local caches disposable and bounded.
4. **Cache demonstrated hot reads.** Use TTL/versioning and request
   coalescing; keep cache misses safe and rate-limited. Never make a cache the
   sole correctness boundary for balances, inventory or unique names.
5. **Separate asynchronous work.** Use durable job intent/outbox for email,
   indexing, image/video processing and fan-out. Make handlers idempotent,
   and measure queue age as well as queue size.
6. **Add read replicas or purpose-built indexes.** Replicas and search/geo
   projections offload specific reads, but define lag and keep writes
   authoritative.
7. **Partition/shard when one storage owner is the measured limit.** Pick a
   partition key that distributes the real hot workload, define resharding,
   cross-partition queries, uniqueness and repair first.
8. **Split services only when independent ownership or scaling pays for the
   network and operational cost.** A modular monolith can have strong domain
   boundaries without distributed transactions between every module.

## 3. Workload patterns

### Read-heavy content, profiles and timelines

**Shape.** Many more reads than writes, with a long tail of rarely requested
content and a small hot set of profiles/posts.

**Scale path.** Index author/time and relationship access paths; paginate by
stable cursors; cache public or versioned content; serve images/video from a
CDN. A feed can use fan-out-on-read for small follow lists, fan-out-on-write
for ordinary publishers with many readers, and a hybrid for celebrity
accounts. The [design guide](DESIGNS.md) and
[media guide](MEDIA.md) detail these paths.

**Failure modes.** Cache stampedes after expiry, deep-offset scans, N+1
comment loads, hot counters and enormous celebrity fan-out. Cache stampede
protection and bounded asynchronous fan-out prevent one hot key from
overwhelming the database.

### E-commerce and transactional inventory

**Shape.** Product browsing and search are read-heavy; checkout and inventory
reservation need stronger correctness. A product page may be stale, but
overselling or charging twice may be unacceptable.

**Scale path.** Use search indexes for relevance and facets, a CDN/cache for
stable catalog content, and the transactional database for authoritative
price/order/inventory decisions. Reserve stock with a conditional update or
reservation transaction; do not trust an asynchronously indexed search hit.
Use idempotency keys for order/payment retries. Process receipts, shipment
requests and indexing asynchronously through an outbox.

**Failure modes.** One popular item becomes a hot inventory row; retries
create duplicate orders; a payment succeeds but order state remains pending;
search availability lags. Use a serialized/partitioned reservation path for
hot stock, explicit saga states for multi-party workflows, reconciliation,
and an idempotent payment provider integration.

### Chat and collaboration

**Shape.** Persistent message writes, online presence, room membership and
real-time fan-out to connected clients. A room with a million members has a
different write cost from a million quiet one-to-one conversations.

**Scale path.** Store messages durably by conversation and sequence/time,
with a cursor for history pagination. Keep live connections on gateway
instances and route notifications to the owning connection/session. Persist
before announcing a message when delivery/history must survive reconnect.
Presence is often approximate and TTL-based; message history is durable.
Fan-out can be synchronous for small rooms and asynchronous/batched for very
large rooms.

**Failure modes.** WebSocket disconnects, reconnect storms, hot rooms,
duplicate message delivery and unbounded per-connection buffers. On reconnect,
clients fetch from a last-seen cursor; do not promise that a socket message
was delivered just because the server wrote bytes to a connection.

### Location tracking and “nearby” services

**Shape.** Frequent time-stamped device updates, current-position lookups,
nearby queries and retained trip history. A city center or popular event can
create spatial hotspots.

**Scale path.** Batch/adapt device sampling, deduplicate events, append
history separately from current state, and index current positions for
nearby queries. PostGIS GiST, Redis GEO, or Cassandra cell/time keys fit
different workloads; compare them in [location data](GEOLOCATION.md). Use
Redis Streams or another queue to update projections independently when
ingest volume demands it, and send authorized current snapshots plus live
updates to viewers.

**Failure modes.** Stale fixes replace new ones, GPS noise flaps geofences,
high-rate devices overwhelm ingestion, and location history is retained or
exposed too broadly. Version updates, track sample age/accuracy, enforce
purpose/retention, and bound per-device update rates.

### Video, images and file-sharing

**Shape.** Large object uploads, expensive image/video transforms, and
high-volume read egress. Serving bytes from an API tier wastes compute and
connection capacity.

**Scale path.** Direct-to-object-store uploads using scoped URLs; metadata in
a database; asynchronous image/video workers; immutable renditions; and CDN
delivery. For video, transcode to an adaptive set for VOD or select a
low-latency design for interactive live media. See [media systems](MEDIA.md).

**Failure modes.** Unbounded upload size, decoder resource exhaustion,
orphaned multipart uploads, transcode queue backlogs, private content cached
publicly, and egress bills. Enforce limits, isolate parsers, make jobs
idempotent, measure queue age and CDN hit ratio, and verify authorization at
the delivery edge.

### Search, catalogs and discovery

**Shape.** Text relevance, filters, facets, autocomplete and pagination over
many products or documents.

**Scale path.** Use the search engine's inverted index and bounded query
features, keep a source-of-truth store for current state, and update the
search projection through an outbox/consumer. Use cursors/search-after for
deep result sets, and cap facets and broad queries.

**Failure modes.** Reindex traffic competes with live reads, a lagging index
shows deleted/unavailable objects, and large aggregations consume memory.
Version updates, tombstones, throttled rebuilds and freshness monitoring
make those failures visible.

### Multi-tenant SaaS

**Shape.** Tenants share compute and storage, but usage is often highly
skewed. One customer can consume most database connections, queue capacity or
CPU even when the service-wide averages look healthy.

**Scale path.** Carry tenant identity through auth, authorization, database
queries, cache keys, logs and quotas. Start with shared tables and a tenant
key/index when isolation requirements permit; move large tenants to separate
partitions or dedicated infrastructure only when measured. Apply per-tenant
rate/concurrency/queue budgets and noisy-neighbor observability.

**Failure modes.** Missing tenant filter leaks data; unbounded tenant keys
pollute caches/metrics; one large tenant starves everyone; schema-per-tenant
creates costly migrations. Use row-level authorization checks, isolation
tests, quotas and a deliberate tiering/migration model.

### Analytics, event ingestion and reporting

**Shape.** High-volume append events and broad scans/aggregations, often with
late-arriving data and different freshness from interactive requests.

**Scale path.** Keep the request path fast by persisting or publishing
bounded event batches, then consume into analytical storage and
materializations. Partition on common time filters, use columnar storage for
large scans, and define late-event correction windows. Make event schemas
versioned and ingestion idempotent.

**Failure modes.** Analytics scans compete with transactional queries,
unbounded event payloads increase storage cost, and late events change
reported totals. Separate workloads, cap report concurrency, retain raw
events to a stated policy, and label dashboard freshness.

## 4. Why splitting into microservices changes the scaling problem

Microservices can isolate a high-throughput subsystem, let teams deploy
independently, and align ownership with a domain. They also turn in-process
calls into network calls, a local transaction into distributed coordination,
and one deployable into a fleet of services with independent failure modes.
See [microservices concepts](MICROSERVICES.md) before splitting a workload.

The scale payoff is strongest when the service has a distinct bottleneck or
availability/cadence requirement—for example, image transcoding can use a
separate GPU worker pool while profile reads stay in the API tier. Splitting
one CRUD application into many services without independent scaling needs
adds hops and coordination but does not remove the shared database limit.

## 5. Capacity and readiness checklist

Before promising a million-user launch, answer these with measurements or
explicit assumptions:

- What is peak active concurrency, RPS by endpoint, and peak duration?
- Which ten keys/tenants/rooms/products account for the most load?
- Are database pool waits, query scans, locks and storage growth measured?
- What happens when a cache is cold or unavailable?
- What is the maximum queue age and behavior at queue capacity?
- Which reads are allowed to lag, and what is the freshness objective?
- Can a duplicate request or worker retry duplicate a payment/message/job?
- Can a hot tenant/item partition be isolated or throttled?
- How are schema changes, backfills and search reindexes rate-limited?
- Have restore, failover and reconnect storms been load-tested?
- Are p95/p99, errors, saturation and queue age tied to service-level goals?

Scale is a sequence of observed bottlenecks and explicit trade-offs, not a
single architecture diagram. The simplest system that meets measured load,
correctness and recovery needs is usually the easiest one to keep available.
