# Application scaling: common problems and practical solutions

This guide explains how ordinary application features behave when the data
and traffic grow: usernames, timelines, comments, product search, counters,
uploads, notifications, background work and realtime systems. It focuses on
the shape of each read/write path, the index or service that makes it
efficient, and the correctness or operational trade-offs that remain.

Start with the [design walkthroughs](DESIGNS.md) for three complete flows:
username reservation, a social feed with comments, and product search. The
companion [location-data guide](GEOLOCATION.md) follows sensor observations
through collection, geospatial storage, nearby queries and analysis. The
repository's [database guide](../database/README.md) covers storage-engine
internals; [system-design building blocks](../sdesign/README.md) covers
caches, queues, rate limits and pools; [distributed systems](../distributed/README.md)
covers replication and coordination. For Redis queue/Stream delivery,
retries and recovery, see [Redis Streams](REDIS_STREAMS.md).
For image storage, video-on-demand and live video delivery, see
[media systems](MEDIA.md).
For application-specific workload and capacity patterns, see
[scaling patterns](SCALE_PATTERNS.md); for service decomposition, transactions,
communication, resilience and operations, see [microservices](MICROSERVICES.md).

## Before scaling: name the work and its guarantees

“Millions of users” is not a capacity plan. A million mostly idle accounts
can be cheaper than a few thousand accounts generating continuous writes.
Estimate the actual work:

| Quantity | Example question |
|---|---|
| Request rate | Peak reads/writes per second, and burst duration? |
| Data size | Rows, bytes, index overhead, and growth per day? |
| Skew | Is one celebrity, product, tenant or key much hotter than the rest? |
| Latency | What are the p95/p99 targets, including queue and downstream time? |
| Correctness | Must a read be current, or is seconds of lag acceptable? |
| Recovery | How much data loss and outage can the business tolerate? |

Begin with a well-indexed relational database, bounded application
connections, measured query plans and a cache only for demonstrated hot reads.
Add a search engine, queue, partitioning or another datastore when a workload
or SLO justifies the extra operational and consistency costs. More machines do
not fix an unbounded query, a hot key, an N+1 loop or a retry storm.

## 1. Checking and reserving a unique username

**Problem.** Tell a user whether a username is available, then create the
account safely even when many requests race and the user table contains tens
or hundreds of millions of rows.

**Fast lookup.** Store a canonical comparison key and enforce uniqueness in
the database:

```sql
CREATE TABLE users (
    id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    username     text NOT NULL,
    username_key text NOT NULL UNIQUE
);

SELECT EXISTS (
    SELECT 1 FROM users WHERE username_key = $1
);
```

The unique B-tree index makes equality lookup logarithmic in the indexed
entries (usually a few page reads, often memory hits); the application does
not scan every username. Define canonicalization once—case folding,
Unicode normalization, allowed characters and reserved words—and use the
same result for availability checks, inserts and lookups. Preserve the
display spelling separately if the product needs it.

**Correctness.** An availability endpoint is advisory: two callers can both
observe “free.” The insert's unique constraint is the authority. Attempt the
insert and map the duplicate-key error to “already taken”; do not rely on
`SELECT` then `INSERT` without a constraint. If usernames can be renamed,
perform the update transactionally and keep any old-name reservation or
redirect policy explicit.

**Scaling choices.** A cache or read replica can return stale availability.
It may improve the hint, but cannot reserve the name. Keep a single
authoritative uniqueness boundary while that database can handle the
workload. If partitioning by user ID, use a separate name-reservation
table/service keyed by `username_key`, or route the key to a deterministic
owner and make reservation atomic there. That design adds availability and
migration trade-offs; do not introduce it solely because the table has many
rows.

## 2. Recording and reading posts, comments and user timelines

**Problem.** Accept posts and comments continuously, then load a user's
recent activity quickly without reading their entire history or computing
large aggregates on every page view.

**Write model.** Keep canonical records append-friendly and index the access
paths the product actually needs:

```sql
CREATE TABLE posts (
    id bigint PRIMARY KEY,
    author_id bigint NOT NULL,
    created_at timestamptz NOT NULL,
    body text NOT NULL
);
CREATE INDEX posts_by_author_recent
    ON posts (author_id, created_at DESC, id DESC);

CREATE TABLE comments (
    id bigint PRIMARY KEY,
    post_id bigint NOT NULL,
    created_at timestamptz NOT NULL,
    author_id bigint NOT NULL,
    body text NOT NULL
);
CREATE INDEX comments_by_post_recent
    ON comments (post_id, created_at DESC, id DESC);
```

The leading equality column narrows to one author or post; the following
ordered columns return the newest page from that range. Fetch a bounded page
with a cursor:

```sql
SELECT id, author_id, created_at, body
FROM comments
WHERE post_id = $1
  AND (created_at, id) < ($2, $3)
ORDER BY created_at DESC, id DESC
LIMIT 50;
```

This keyset pagination continues from the last `(created_at, id)` pair. It
avoids the growing work and shifting-page behavior of `OFFSET 500000`; a
stable tie-breaker (`id`) is important when timestamps match. For a first
page, omit the cursor condition. Apply authorization and moderation filters
in the query and index only when the resulting access path needs it.

Likes/reactions are relations too, not an ever-growing array on the post
row. A uniqueness constraint makes retries safe and prevents duplicate likes:

```sql
CREATE TABLE likes (
    post_id bigint NOT NULL,
    user_id bigint NOT NULL,
    created_at timestamptz NOT NULL,
    PRIMARY KEY (post_id, user_id)
);
CREATE INDEX likes_by_user_recent ON likes (user_id, created_at DESC, post_id);

INSERT INTO likes (post_id, user_id, created_at)
VALUES ($1, $2, now())
ON CONFLICT (post_id, user_id) DO NOTHING;
```

The primary key answers “has this user liked this post?” and pages the
likers of one post; the reverse index serves “which posts has this user
liked?” Both lists should be paginated. A total-like count can be maintained
as a derived counter or computed asynchronously for very popular posts rather
than recounting millions of rows on every page view.

**Timeline choices.** A user's own posts can be read from the author index.
A home feed combining followed accounts has two common approaches:

| Approach | Write/read shape | Good fit | Cost |
|---|---|---|---|
| Fan-out on read | Read followed authors' recent posts, merge and sort | modest follow lists; simple writes | Read cost grows with follow count |
| Fan-out on write | On publish, enqueue delivery to followers' inboxes | many feed reads; ordinary accounts | Write amplification and inbox storage |
| Hybrid | Precompute ordinary accounts; merge very large accounts at read time | skewed follow graph | More complex merge and freshness rules |

Do not synchronously write to every follower inside the post request. Persist
the post and an outbox event in one database transaction; workers deliver
feed entries idempotently. For a celebrity with millions of followers,
fan-out-on-write creates a massive burst, so defer that account's posts to
read-time merge or a separately bounded path.

**Counts.** `COUNT(*)` over a large comment set on every post view is not a
cheap counter. Keep an exact count transactionally for low/moderate write
rates, or update a counter asynchronously when slight lag is acceptable.
Sharded counters spread a hot write across buckets and sum on read, trading
read cost and temporary inaccuracy for write throughput. Treat a cached
counter as derived data that can be rebuilt from canonical comments.

**Where it breaks.** Deep offsets, N+1 queries (one post query plus one
comment query per post), unbounded comment loads, and one hot post's counter
can dominate the service. Indexes speed reads but consume disk and increase
write work. Cursor pagination over mutable sort keys can skip or repeat
records unless the API defines snapshot or “best effort newest” semantics.

## 3. Searching products across a large catalog

**Problem.** Find relevant products by text and filters with low latency as
the catalog and query rate grow.

**Separate retrieval from authority.** A relational database is a good source
of truth for product details, inventory and prices. For text relevance,
typos, stemming, autocomplete and facets, use a search index (for example,
OpenSearch/Elasticsearch, Solr or a database's full-text index) built for
inverted-index retrieval. A B-tree can serve exact fields and ordered
ranges; it is not a general replacement for relevance search. Avoid
leading-wildcard `LIKE '%term%'` over a large catalog as the primary search
plan.

**Indexing flow.** Commit product changes to the authoritative database and
an outbox row in the same transaction. An asynchronous consumer updates the
search index, records progress and retries safely. This avoids losing the
index update between “database committed” and “message published,” while
accepting that search may lag. Use a version or update timestamp so a delayed
older event cannot overwrite newer product state. Provide a reindex/backfill
path and monitor indexing lag.

**Query flow.** Normalize the query, apply tenant/visibility filters, enforce
timeouts and result limits, and request only fields needed to render results.
Use `search_after` or a point-in-time cursor for deep result navigation
rather than large offsets. Fetch the selected IDs and current price/stock from
the source of truth where the user action depends on freshness. A search
result is a candidate, not a guarantee that an item remains purchasable.

**Where it breaks.** A search index is usually eventually consistent. A
deleted or unpublished product must not remain visible indefinitely; use
versioned updates, tombstones and a bounded lag objective. Popular queries
and broad facets can consume large CPU/memory; cap query complexity, apply
timeouts, and rate-limit abusive clients. Reindexing can compete with live
queries, so throttle it and test index rebuild capacity before a schema
change.

## 4. Caching hot reads without making stale data a correctness bug

**Problem.** Repeatedly loading the same popular profile, product or
configuration puts avoidable load on the database.

**Pattern.** Use cache-aside for data where staleness is acceptable: read
cache, load on miss, populate with a bounded TTL. Choose keys that include
tenant/locale/authorization scope where applicable. Cache immutable or
versioned values more easily than mutable policy. Add request coalescing so a
miss for one hot key triggers one load instead of thousands.

Invalidation is the hard part. TTL bounds staleness but does not make it
zero. Write-through can reduce the stale window but still has failure
ordering questions. For correctness-sensitive actions—unique names,
balances, stock reservation, permissions—revalidate or transact against the
authoritative store. Negative caching (“not found”) must have a short TTL if
new records can appear.

**Failure modes.** A cold cache can stampede the database; a cache outage
can turn a read path into a sudden database overload. Use bounded concurrency,
load shedding and fallback limits, not unlimited retries. Watch hit rate by
key class, backend load, evictions, item size and stale/error behavior; one
global hit-rate number can hide a single expensive miss path.

## 5. Hot keys, counters and uneven traffic

**Problem.** Total traffic looks manageable, but one tenant, post, inventory
item or popular query receives a disproportionate fraction of it.

**Diagnose skew.** Track top keys/tenants and per-partition request and
latency distributions. Average load hides hot partitions. A single row being
updated by thousands of requests serializes on its lock even if the database
has spare CPU.

**Solutions depend on semantics.** Cache hot read-only values; batch or
coalesce duplicate updates; queue work for bounded processing; use a
striped/sharded counter if temporary aggregation is acceptable; partition by
a key that spreads the actual workload. For inventory or financial values,
preserve atomic conditional updates or reservation transactions—do not split
the value into eventually summed shards if overselling or lost updates is
not acceptable.

Adding partitions does not split one key automatically. A hot key may need a
special read-time merge, a bounded single-writer queue, or a changed product
model. Measure the new write amplification and convergence behavior.

## 6. Large result sets, pagination and N+1 queries

**Problem.** A route appears simple but returns too much data, performs one
query per row, or gets slower on every page.

**Solutions.** Set explicit page, response-byte and query limits. Use
keyset pagination for ordered large collections; use stable order and
authorization predicates. Batch-load related records with `WHERE id IN (...)`
or a join, and inspect the query plan. Select only needed columns. Stream
exports through a bounded buffer or background job rather than materializing
millions of application objects in memory.

Large exports should have an asynchronous lifecycle: create an export job,
read a stable snapshot or documented time range, write to object storage,
then return a time-limited download link. Bound concurrent exports so one
report cannot consume every connection and I/O slot.

## 7. Reliable background work and notifications

**Problem.** Emails, media processing, indexing, webhooks and feed delivery
take longer than a request budget and must survive process restarts.

**Pattern.** Persist intent in an outbox alongside the business transaction,
then let a worker lease/claim jobs, process them, and acknowledge completion.
Assume at-least-once delivery: workers can crash after performing an action
but before acknowledging it. Use an idempotency key or recipient/delivery
unique constraint so retries do not create duplicate side effects. Store
attempt count, next-attempt time, error category and a dead-letter/review
state.

Bound queue depth, worker concurrency, job size, retry count and total age.
Use exponential backoff with jitter for transient failures; do not retry
permanent validation failures. Apply backpressure to producers or shed
optional work when the queue approaches its capacity. An unbounded queue is
an outage with a delay.

For notifications, separate “event happened” from “delivery attempted.”
Record delivery state per channel/recipient, respect user preferences and
unsubscribe state at send time, and avoid logging sensitive message bodies.

## 8. Uploads and large media

**Problem.** Uploads occupy application connections and memory while large
files move, then require validation, processing and distribution.

**Pattern.** For large objects, issue a short-lived scoped upload URL to
object storage so bytes bypass application servers. Persist an upload
record with owner, expected size/type, state and object key. On completion,
verify the object and actual content, then enqueue processing; do not trust a
client-provided MIME type. Serve through a CDN or object store with suitable
cache headers, authorization and signed URL expiry.

Enforce quotas and size limits, scan/transform asynchronously, and make the
state machine explicit (`pending → uploaded → processing → ready` or
`rejected`). Clean up abandoned uploads. Keep private objects private by
default; a CDN cache key must not cause one user's response to be served to
another.

## 9. Retries, timeouts and cascading failures

**Problem.** A slow dependency causes callers to time out and retry, creating
more work exactly when the dependency is overloaded.

**Pattern.** Set one end-to-end deadline and propagate the remaining budget
downstream. Bound in-flight requests, connection pools, queue depth and
response sizes. Retry only transient failures and replay-safe operations,
with capped exponential backoff plus jitter. For side-effecting requests,
use idempotency keys whose retention covers the client retry window. A
circuit breaker or load shedder can fail fast when a dependency is known to
be saturated; it is not a substitute for recovery or capacity planning.

Avoid retry multiplication: if three layers each make three attempts, one
user action can produce 27 downstream attempts. Choose one retry owner where
possible and instrument attempts separately from logical requests.

## 10. Schema changes and data backfills

**Problem.** A schema change or full-table update can lock hot tables, break
old application instances during rollout, or saturate I/O.

**Pattern.** Use expand-and-contract: add a backward-compatible nullable
column/table first, deploy code that can read both or write the new form,
backfill in bounded idempotent batches, verify, then switch reads and remove
the old representation in a later deploy. Use checkpoints so a backfill can
resume; throttle it by observed database latency and replication lag. Define
how writes racing with the backfill are reconciled.

Avoid long transactions that retain old row versions and block cleanup.
Know whether index creation is concurrent/online for the selected database
and version; “online” still consumes CPU, I/O and disk. Keep rollback
compatibility through the period when old and new application versions
coexist.

## 11. Observe the user-visible path

Scaling decisions need measurements at the boundaries where requests wait:

| Signal | What it reveals |
|---|---|
| Request rate, errors, p50/p95/p99 | User-visible service level and tail behavior |
| In-flight work and queue wait/depth | Saturation before hard failure |
| DB pool wait, query duration, rows scanned | Application queueing and inefficient access paths |
| Cache hit/miss and backend load | Whether cache helps and what misses cost |
| Search/index lag and rejected queries | Freshness and search saturation |
| Queue age, retries, dead letters | Whether background work keeps up |
| Per-tenant/key/partition distribution | Skew hidden by aggregate averages |
| CPU, memory, GC, network and disk | Resource bound and likely next bottleneck |

Attach a request/trace ID across service calls, but keep high-cardinality
identifiers out of metric labels. Log structured errors and operation names;
do not record secrets or raw private payloads. Alert on SLO burn and growing
queue age, not only on a host reaching 100% CPU.

## Further reading

- [Database internals](../database/README.md) — indexes, transactions,
  connection pools, storage and recovery.
- [Database designs](../database/DESIGNS.md) — concrete request and storage
  paths.
- [System-design building blocks](../sdesign/README.md) and
  [compositions](../sdesign/DESIGNS.md) — caches, queues, rate limits and
  failure behavior.
- [Distributed systems](../distributed/README.md) — replication, ordering,
  idempotency and coordination.
- [Web services](../webservices/README.md) — deadlines, retries, APIs and
  service boundaries.
