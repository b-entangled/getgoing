# Location data: collect, store, query and analyse it

Location is not just a latitude/longitude column. It is a time-stamped,
uncertain observation with a coordinate reference, source, permission and
retention policy. This guide follows it from a phone or device to nearby
search, geofences and aggregate analysis, and explains how to keep the hot
“where is this entity now?” query separate from the growing history.

For broader product scaling patterns, see
[application scaling](README.md); database storage and indexing details are
in [database internals](../database/README.md). For ingestion workers and
Redis queue/Stream semantics, see [Redis Streams](REDIS_STREAMS.md).

## 1. Model a location as an observation, not a fact

A sensor reports an estimate, not the user's exact physical position. Keep
the metadata needed to interpret it:

| Field | Why it matters |
|---|---|
| Latitude, longitude | Coordinate in a declared reference system, commonly WGS 84 |
| Observed time | When the device measured the position, not when the server received it |
| Received time | Ingestion and debugging; device uploads may be delayed or reordered |
| Horizontal accuracy | Radius/uncertainty estimate; a point with 100 m error is not a 5 m fact |
| Source | GNSS, Wi-Fi/cell estimate, fused provider, vehicle, or manual input |
| Sequence/version | Deduplication and ordering when devices retry or send late samples |
| Permission/purpose context | Why collection is allowed and which product use is permitted |

Store altitude only with its vertical reference (ellipsoid, geoid or a local
datum), and store heading/speed with their units and conventions. Latitude
and longitude without units, datum and timestamp are easy to misuse.

The device clock may be wrong. Preserve both `observed_at` and server-side
`received_at`, reject implausible timestamps according to product policy,
and do not let an old delayed sample overwrite a newer current position.
Accuracy should influence downstream behavior: for example, a geofence
should not claim a confident entry when the uncertainty circle overlaps
both sides of its boundary.

## 2. Collect location responsibly and robustly

On a mobile device, request the least precise and least frequent updates that
serve the feature. Foreground navigation, a one-time “near me” search and
continuous background tracking have different needs and permission
expectations. Explain the purpose, handle permission denial gracefully,
and provide a clear way to pause or revoke collection.

Collection should include engineering controls:

1. **Use adaptive sampling.** Sample more often during active navigation or
   motion, less often when stationary or when an approximate area is enough.
   Every sample consumes battery, network and storage.
2. **Attach timestamps and quality.** Capture sensor time, reported
   horizontal accuracy, source/provider, and a monotonic sequence where
   available. Do not infer a fresh fix from the time an upload arrived.
3. **Batch and retry safely.** Buffer samples during poor connectivity,
   submit bounded batches, and give each point a stable event ID so retries
   do not duplicate history. The server orders by observation time/sequence,
   not network arrival alone.
4. **Validate without inventing truth.** Check coordinate range, payload size,
   timestamp plausibility and impossible jumps. Mark suspicious or low-quality
   samples; do not silently “correct” a user's route based on one heuristic.
5. **Minimize collection.** If the feature only needs a city or a coarse
   region, do not collect a fine-grained continuous trace. Avoid storing
   location in general-purpose logs, analytics events or URLs.

Client-supplied coordinates can be inaccurate or spoofed. Treat them as
user/device input, not proof of identity, presence or payment eligibility.
High-impact decisions need an independent validation strategy and a defined
false-accept/false-reject policy.

## 3. Separate current state from history

Two access patterns are different:

- **Current position:** “Where is this courier/device now?” A single row per
  entity, replaced only by a newer accepted observation.
- **Location history:** “Show the trip from 09:00 to 09:30.” Many immutable
  observations, ordered by entity and observation time, with retention.

A relational schema can make both paths explicit:

```sql
CREATE TABLE location_samples (
    event_id uuid PRIMARY KEY,
    subject_id bigint NOT NULL,
    observed_at timestamptz NOT NULL,
    received_at timestamptz NOT NULL DEFAULT now(),
    position geography(Point, 4326) NOT NULL,
    accuracy_m real,
    source text NOT NULL,
    device_sequence bigint
);
CREATE INDEX location_samples_subject_time
    ON location_samples (subject_id, observed_at DESC, event_id DESC);
CREATE INDEX location_samples_position_gist
    ON location_samples USING gist (position);

CREATE TABLE current_locations (
    subject_id bigint PRIMARY KEY,
    observed_at timestamptz NOT NULL,
    event_id uuid NOT NULL,
    position geography(Point, 4326) NOT NULL,
    accuracy_m real
);
CREATE INDEX current_locations_position_gist
    ON current_locations USING gist (position);
```

The history table is append-oriented; the current table is a compact
read-model updated only when the incoming observation is newer. A transaction
or ordered consumer should compare observation/version before replacing
current state. The unique event ID makes ingestion retries idempotent.

For long retention, partition history by observed time (often day, week or
month depending on volume and query windows), and expire old partitions
according to policy. Partitioning by time makes retention and time-range
scans manageable, but queries still need a subject/time index and partitions
need capacity planning. In PostgreSQL, a unique constraint on a partitioned
table must include its partition key. If history is partitioned by
`observed_at`, the simple global `PRIMARY KEY (event_id)` shown above cannot
be copied unchanged: use a composite key that includes `observed_at`, or keep
global event-ID deduplication in a separate registry/ingest boundary. A
high-ingest event stream can feed this table, but the stream is not a
substitute for an indexed query model.

PostgreSQL's PostGIS `geography(Point, 4326)` treats distances on the earth
in metres for geography operations. In other databases, select a native
geospatial type and know its coordinate-system behavior. A plain pair of
floating-point columns is fine for storage, but naïve Euclidean distance on
latitude/longitude degrees is not a correct global distance calculation.

### Backend choices and indexes

There is no single “geo database” answer. Match the backend to the query and
retention contract:

| Backend | Strong fit | Geo lookup/index | Main trade-off |
|---|---|---|---|
| PostgreSQL + PostGIS | Current state, relational constraints, history, radius/polygon queries and analysis | GiST index on `geography`/`geometry`; B-tree for entity/time history | One primary can become write/size bound; spatial indexes and history still need maintenance |
| Redis GEO | Very hot current-position lookup and nearby candidates with low latency | Sorted set with geohash-encoded score; `GEOSEARCH` radius/box | Memory-resident current index, limited spatial predicates, no native per-member expiry or durable history model |
| Cassandra + S2/H3/geohash cells | High-volume distributed writes and predictable cell/time-range reads | Application assigns cell; partition key `(cell, time_bucket)` and clustering time | Nearby search fans out to cells/buckets and needs exact-distance filtering; no general native PostGIS-style spatial index |

**PostgreSQL/PostGIS.** Use a GiST index for spatial predicates and a
separate B-tree for a subject's ordered history. Spatial and B-tree indexes
serve different access paths; a query may combine them with bitmap scans or
filter a candidate set. For time-partitioned history, keep indexes on each
partition and ensure the query includes a time bound so partition pruning
can help. Validate with `EXPLAIN (ANALYZE, BUFFERS)` using realistic point
density and radius sizes. A very broad radius can correctly choose a
sequential scan because most rows match.

**Redis GEO.** Redis stores members in a sorted set whose score encodes a
coarse geohash; the public API handles the encoding and candidate search:

```text
GEOADD fleet:current -73.9857 40.7484 courier-42
GEOSEARCH fleet:current FROMLONLAT -73.98 40.75 BYRADIUS 2 km WITHDIST ASC COUNT 100
```

Coordinates are longitude then latitude. `GEOSEARCH` returns nearby
members, optionally ordered by distance; it does not provide arbitrary
polygon joins, trajectory history, or accuracy-aware geofencing. Keep
freshness and observation metadata in a companion hash or record and filter
stale members. A Redis key can expire as a whole, but individual sorted-set
members do not have independent TTLs: explicitly remove stale members or
maintain an expiry schedule. Partition keys by bounded region/tenant if one
global set is too hot, while ensuring queries visit neighboring partitions.
Account for the full memory cost and choose persistence/replication settings
deliberately; keep canonical history elsewhere if losing a recent fix on
failover is unacceptable.

**Cassandra with spatial cells.** Cassandra's primary-key model is excellent
when writes and reads can be routed to known partitions; it does not turn an
arbitrary latitude/longitude predicate into an indexed query by itself.
Assign each point to an H3/S2/geohash cell, and include a bounded time bucket:

```sql
CREATE TABLE locations_by_cell_hour (
    cell text,
    hour_bucket text,
    observed_at timestamp,
    subject_id uuid,
    event_id timeuuid,
    latitude double,
    longitude double,
    accuracy_m float,
    PRIMARY KEY ((cell, hour_bucket), observed_at, subject_id, event_id)
) WITH CLUSTERING ORDER BY (observed_at DESC);
```

For “near me,” cover the search radius with the center cell and all
intersecting neighbor cells, query each relevant cell/time bucket, merge
results, then calculate exact geodesic distance and apply freshness/accuracy
rules. Deduplicate entities that appear more than once. For a subject's
history, maintain a separate table partitioned by `(subject_id, day_bucket)`
and clustered by observation time; one table rarely serves both access
patterns well.

Cell size and bucket width control partition size and query fan-out. Large
cells create hot, oversized partitions; tiny cells increase neighbor reads.
Cap the number of cells and buckets per request. Moving a current entity
between cells is a multi-partition update: stale membership can remain, so
include versions/expiry and recheck against the current record. Avoid
unbounded partitions, broad `ALLOW FILTERING`, and high-cardinality secondary
index assumptions; benchmark with the actual Cassandra version and indexing
feature before relying on one.

**A useful hybrid.** PostgreSQL/PostGIS can remain the canonical store and
analytics engine, while Redis indexes only fresh current positions for a
hot “nearby now” endpoint. Cassandra can hold high-volume history when the
ingest and retention scale warrants it, with a cell-keyed read model for
nearby scans. Each extra index is a projection: define its update path, lag
bound, rebuild source and behavior during partial failure.

## 4. A real-time location tracker end to end

**Problem.** A user shares a live trip and selected viewers see the moving
position, while the system stores a usable trip history, handles offline
devices and reconnecting viewers, and prevents unrelated users from seeing
the location.

**Path.**

```text
device sensor → adaptive sampler → authenticated batch upload
             → validate + deduplicate → durable event/outbox or Stream
             → consumer: append history + conditionally update current state
             → Redis GEO / PostGIS nearby index → authorized live fan-out
viewer reconnect → authorize → current snapshot + resume newer updates
```

**Walkthrough.**

1. The mobile app samples according to the active feature: frequent enough
   for navigation, less frequent for trip sharing, and stopped when sharing
   ends or permission is revoked. Include observed timestamp, accuracy,
   monotonic device sequence, and stable event ID. Batch while offline.
2. The API authenticates the device/user, checks that this subject is
   allowed to share, validates bounds and payload size, and rate-limits
   pathological update rates. Arrival time is recorded separately from
   sensor observation time.
3. Persist the canonical sample (or first place it in a durable outbox) and
   route asynchronous work through a stream/queue when ingestion and
   downstream indexing need to scale independently. Partition by subject if
   per-device ordering is important. See [Redis queues and Streams](REDIS_STREAMS.md)
   for consumer recovery and idempotency.
4. Consumers append history using the event ID as a deduplication key. They
   update the current-location projection only if the event is newer than
   the stored observation/version. An old offline batch therefore fills in
   history without moving the live marker backwards.
5. Write the latest accepted position to a fast geo index such as Redis GEO
   when nearby reads require it; retain the canonical location and history
   in PostGIS or a cell/time-oriented store. If the geo projection is lost,
   rebuild it from current canonical rows or recent history.
6. When a viewer connects, authenticate and authorize the specific
   share/session. Send a current snapshot, then stream later updates over
   WebSocket or server-sent events (SSE). Re-check authorization on
   reconnect and when a share expires; an unguessable room ID is not an
   access-control policy.
7. Coalesce intermediate marker updates for slow viewers: the live display
   usually needs the newest position, not every queued intermediate point.
   Do not coalesce the canonical history stream. Bound per-connection
   buffers and drop/close slow subscribers rather than letting one viewer
   consume unbounded memory.
8. On reconnect, request a fresh snapshot and resume from a cursor only if
   the product needs every event. For a live map, last-known current state
   plus a clear “updated N seconds ago” indicator is often better than
   replaying a long stale backlog.

**Correctness and failure behavior.** Device retries are deduplicated by
event ID; out-of-order samples are retained in history but do not replace a
newer current state. A disconnected viewer is not a producer failure: it
reconnects and receives a new snapshot. A stale or low-accuracy location is
shown as stale/uncertain or hidden according to product rules, never
presented as a precise current fix. If the fast geo index is down, the system
can temporarily serve a slower canonical query or report nearby results as
unavailable; it must not return another user's private location.

**Watch-outs.**

- Define sampling rate, freshness objective, maximum offline batch age and
  history retention separately.
- A WebSocket/SSE connection is transport, not durable storage or replay.
- Check access on every subscription and protect logs, traces and support
  tools from exposing raw tracks.
- Track current-position age, ingestion/index lag, subscriber count,
  reconnect rate, slow-client drops and authorization failures.

## 5. Find nearby entities without scanning everything

With PostGIS, a GiST spatial index narrows a radius query to candidate
regions, then the exact distance predicate filters candidates:

```sql
SELECT subject_id, observed_at,
       ST_Distance(position, ST_SetSRID(ST_MakePoint($1, $2), 4326)::geography)
           AS distance_m
FROM current_locations
WHERE observed_at > now() - interval '2 minutes'
  AND ST_DWithin(
        position,
        ST_SetSRID(ST_MakePoint($1, $2), 4326)::geography,
        $3
      )
ORDER BY distance_m
LIMIT 100;
```

Parameters are longitude, latitude, then a radius in metres. `ST_DWithin`
can use the spatial index to find a bounded candidate set; calculate exact
distance and sort only those candidates. The freshness predicate is part of
the product query: a geographically close device that has not reported
recently may not be “nearby” in the useful sense.

For “nearest K, no fixed radius,” an engine-specific KNN index operator can
avoid sorting the whole table, but verify the actual query plan and coordinate
type. Spatial indexes typically index bounding regions first, so exact
distance predicates still matter.

For very large global fleets or distributed data, cell systems such as
geohash, S2 or H3 can assign points to approximate spatial cells. Query the
center cell and its neighbors, then apply an exact distance check. Cells are
useful for partition routing, aggregation and map tiles; they are not exact
distance and do not remove boundary-neighbor cases. Choose cell resolution
from the query scale and avoid putting every update for a dense downtown cell
on one hot partition.

## 6. Geofences, routes and location analytics

**Geofence enter/exit.** A point-in-polygon test answers whether a sample is
inside a region, but production transitions need more than one boolean:

- Track per-entity fence state and process samples in event-time order.
- Use hysteresis (different enter/exit thresholds) or multiple consistent
  samples to avoid noisy boundary flapping.
- Consider accuracy radius and sample age; an uncertain point near a border
  may be `unknown`, not confidently inside or outside.
- Deduplicate transition events by entity, fence and transition/version.
- Handle late samples explicitly; a delayed “inside” point should not
  automatically overwrite a later “outside” state.

**Routes and map matching.** A route is an ordered trajectory, not a set of
points. Remove duplicates, preserve timestamps, and identify gaps caused by
offline buffering. Map matching estimates which road/path generated noisy
samples by considering both distance to the road network and transition
plausibility; snapping each sample independently can jump between nearby
parallel roads. Keep raw samples separate from derived matched points so the
algorithm or map can be updated later.

**Analytics.** For fleet density, dwell time or popular regions, aggregate to
time buckets and spatial cells instead of repeatedly scanning fine-grained
individual histories. A streaming window can emit approximate counts and
later corrections for late events; batch jobs can recompute authoritative
aggregates. Always define the freshness and error tolerance. Small-group
queries and repeated differencing can reveal individuals from “anonymous”
aggregates, so use minimum cohort sizes, access controls and, where
appropriate, differential privacy. Coarsening a coordinate alone is not a
complete privacy guarantee.

## 7. Reliability and performance traps

| Symptom | Common cause | First response |
|---|---|---|
| Nearby query scans the whole table | Missing/mismatched spatial index or unsupported predicate | Inspect the query plan, type and index operator |
| “Nearest” results are wrong | Degrees treated as metres; longitude/latitude swapped; stale reports | Verify CRS, parameter order, units and freshness filter |
| Current point moves backwards | Delayed/retried upload overwrote a newer fix | Compare event time/sequence and deduplicate |
| Geofence repeatedly enters/exits | GPS noise at the polygon edge | Add uncertainty-aware state, hysteresis and event-time ordering |
| Storage grows unexpectedly | Raw traces have no retention or partitions | Set retention, partition lifecycle and data minimization policy |
| Nearby service overloads in one region | Dense spatial cell or single hot key | Subdivide/reroute hot cells; bound query and update concurrency |
| Analytics exposes sensitive movement | Fine-grained data copied into broad access systems | Limit purpose, retention, access, logging and aggregate granularity |

Measure ingestion lag, rejected/late samples, current-location age, spatial
query latency/candidate count, partition skew, retention backlog and
geofence transition corrections. A single average query time hides a dense
urban hotspot or a pathological broad-radius request.

## Further reading

- [PostGIS manual: spatial indexes](https://postgis.net/workshops/postgis-intro/indexing.html)
- [PostGIS `ST_DWithin`](https://postgis.net/docs/ST_DWithin.html)
- [OGC Simple Feature Access](https://www.ogc.org/standard/sfa/)
- [H3 documentation](https://h3geo.org/docs/)
- [Application scaling guide](README.md)
- [Redis queues and Streams](REDIS_STREAMS.md)
