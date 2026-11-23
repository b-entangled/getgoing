# Image storage and video streaming at application scale

Images and video are large immutable byte objects with small, mutable
application metadata around them. A common scalable design stores bytes in
object storage, records ownership and processing state in a database,
processes media asynchronously, and serves cacheable variants through a CDN.
The application API coordinates this lifecycle instead of proxying every byte
through a web-server process.

For upload job delivery and recovery, see [Redis queues and Streams](REDIS_STREAMS.md).
The companion [location guide](GEOLOCATION.md) describes real-time tracker
updates; [web services](../webservices/README.md) covers API boundaries and
streaming transport behavior.

## 1. Separate object bytes from application metadata

Keep the original image/video and derived renditions in object storage (or a
media origin designed for large blobs). Keep searchable and transactional
metadata in a relational database:

```text
media object:  object key, immutable bytes, content hash, variants
database row:  media_id, owner, visibility, state, object key, dimensions,
               duration, media type, created_at, processing version
```

The database can enforce ownership, upload state and relationships to posts
or products without moving megabytes through SQL backups, replication and
buffer pools. Store object keys or opaque media IDs rather than public bucket
paths. Keep original and derived objects versioned or immutable so a CDN URL
cannot serve yesterday's bytes after a content replacement.

An exception is a small blob that must commit atomically with a relational
record and is rarely read independently. Even there, weigh row bloat, backup
size and replication before choosing a database large-object feature.

## 2. Image upload, validation and delivery

### Upload and processing flow

```text
client → create upload intent (auth, quota, expected size/type)
       ← short-lived scoped upload URL + opaque media ID
client → object storage (multipart for large files)
client → complete request
service → verify object + state → queue processing job
worker → decode/scan → normalize orientation → strip/keep metadata by policy
       → create thumbnail/responsive variants → update ready state
reader → authorized metadata → CDN/object URL for selected variant
```

The client should upload bytes directly to object storage for large assets;
the application issues a short-lived URL scoped to one object, method and
size/content constraints where supported. The upload-complete callback is
only a hint. The server verifies that the object exists, has the expected
size, and can be decoded. Treat extensions and client MIME headers as claims:
inspect file signatures, enforce format allowlists and limits, and scan or
re-encode untrusted files in a constrained worker.

Image workers commonly:

- Apply EXIF orientation before generating dimensions.
- Strip sensitive metadata such as GPS coordinates unless the product
  deliberately preserves it with informed consent.
- Generate bounded thumbnail and responsive-width variants; do not resize to
  arbitrary dimensions supplied by a client.
- Normalize output format/color profile where the product requires it, and
  record exact transformation version for reproducibility.
- Make processing idempotent by `(media_id, source_version, transform_version)`.

The media record should have an explicit lifecycle, for example
`initiated → uploaded → processing → ready` or `rejected/expired`. A periodic
cleanup removes abandoned multipart uploads and unreferenced objects after a
grace period. Delete flows should account for caches, backups and legal
retention, not only deleting a database row.

### Object keys, variants and caching

Use opaque, non-PII object keys. Content hashes can support integrity checks
and deduplication, but global deduplication may leak whether another user
uploaded a known file; scope deduplication to a trust boundary or skip it.
Use immutable/versioned URLs such as a media ID plus rendition/version, then
set long-lived cache headers for public content. Mutable aliases need short
TTL or explicit invalidation.

Private image delivery needs authorization at the origin/CDN edge. A signed
URL should be short-lived and scoped; never rely on an unguessable key alone
as the access-control model. Ensure CDN cache keys include every dimension
that changes the response (variant, format, authorization scope when
applicable), or keep private objects out of shared caching. Support HTTP
Range requests where clients need partial retrieval.

## 3. Video-on-demand pipeline

Uploading one MP4 and returning its URL is the simplest system and may be
enough for a small product. As device/network diversity and concurrent
viewers grow, encode a source into an adaptive-bitrate set:

```text
upload source → validate → durable job → probe/transcode
              → aligned segments at several resolutions/bitrates
              → HLS/DASH manifest + thumbnails/captions
              → object storage → CDN → player selects rendition
```

The encoder creates multiple renditions (for example, lower-resolution
mobile and higher-resolution desktop), split into short media segments. HLS
or MPEG-DASH manifests describe available variants and segment URLs. A
player estimates bandwidth and buffer health, then switches rendition so
playback can continue at the best sustainable quality. Align keyframes and
segment boundaries across renditions so switching does not require a full
restart. Transcoding is CPU/GPU intensive and should run on bounded workers,
not inside the upload request.

Persist a job state and transformation version; retries may rerun a segment
or rendition, so output keys should be deterministic/versioned and
publication of the final manifest should happen only after required assets
are ready. A partially encoded video must not appear “ready.” Keep the
original when policy and storage budget allow, since future codecs or
rendition requirements may change.

Use object storage as the origin and a CDN for segments/manifests. Popular
videos then load from edge caches instead of saturating the application or
origin. Capacity planning includes egress bandwidth and cache hit ratio, not
only encoding CPU. Use signed cookies/URLs or token-aware edge authorization
for private/paid content; avoid cache configurations that share protected
segments across users.

## 4. Live video and interactive real-time media

“Live” has multiple latency budgets and architectures:

| Product | Typical delivery design | Trade-off |
|---|---|---|
| Broadcast to many viewers, seconds of delay acceptable | HLS/DASH or low-latency variants through CDN | Efficient fan-out and caching; latency is higher than a call |
| Interactive call, very low latency | WebRTC media with signaling, STUN/TURN and often SFU relays | Low delay and two-way media; stateful session and relay bandwidth complexity |
| Creator ingest | Encoder sends to an ingest endpoint (often RTMP or SRT), then transcode/package for viewers | Ingest protocol and viewer protocol can differ; the encoder is not the viewer delivery system |

For a broadcast, the ingest service authenticates a publisher, validates and
timestamps media, and feeds a real-time transcode/packager. The packager
updates manifests and publishes segments to an origin/CDN. For WebRTC, a
signaling service exchanges session descriptions and ICE candidates; media
then flows peer-to-peer when possible or through TURN/SFU infrastructure
when network topology requires it. The signaling websocket does not carry
the video payload.

Choose the architecture from the latency requirement and fan-out. A
one-to-many lecture with a few seconds of latency usually benefits from
CDN-cached segments. A remote-control session or conversation needs
interactive media and congestion control. Converting a sub-second product
into HLS does not meet the same latency contract just because it is “live.”

Live systems must handle encoder disconnects, timestamp discontinuities,
late segments, stalled packagers and viewer reconnects. Expose stream state
(`starting`, `live`, `degraded`, `ended`), heartbeat/timeouts and a clear
recovery policy. Segment sequence and timestamps must remain coherent across
restarts or players can stall even while new bytes arrive.

## 5. Realtime updates around media and location

Realtime applications often separate durable events from latest-value
delivery. A location tracker may preserve every accepted sample in a
history/stream but send only the newest marker position to a slow viewer.
Media processing preserves the job and output state but can coalesce progress
notifications. Use WebSocket for bidirectional low-latency interaction and
SSE for one-way server updates when those fit; neither is itself durable.

On reconnect, clients should fetch a current snapshot and then subscribe to
updates after a cursor/version if replay is required. Authenticate and
authorize each subscription; expire sessions; cap per-client buffers; and
drop slow consumers rather than buffering without limit. If a message is
business-critical, persist it first (or use an outbox) and let the real-time
channel notify clients that state changed.

## 6. Queues, idempotency and media state

Media jobs can take seconds to hours. The HTTP upload handler should create
an upload record and durable job intent, then return an upload/media ID.
Workers claim bounded work, heartbeat or extend leases, and record progress
so failed workers can be retried. Use idempotency keys for the job and
versioned output objects. A worker crash after writing a rendition but
before marking success should be safe to retry.

For important uploads, commit the media row and an outbox record together;
then relay to a queue or [Redis Stream](REDIS_STREAMS.md). Monitor oldest job
age, retries, dead letters and processing duration by codec/rendition. Bound
queue depth and worker concurrency; when the queue is saturated, reject or
defer new optional transformations instead of accepting work that can never
meet its latency promise.

## 7. Quality, capacity and privacy signals

| Area | Useful signals |
|---|---|
| Upload | accepted/rejected bytes, abandoned multipart count, completion latency |
| Image processing | queue age, decode failures, output dimensions, worker memory/time |
| Video processing | encode time per source minute, rendition failure, ready latency, GPU/CPU saturation |
| Playback | startup time, rebuffer ratio, playback errors, selected bitrate, CDN hit/egress |
| Live media | ingest-to-viewer latency, dropped frames, reconnects, relay bandwidth |
| Storage | bytes by original/variant, orphan count, lifecycle deletion lag, restore test results |
| Access/privacy | authorization denials, signed URL expiry, metadata stripping, deletion completion |

Set limits on source duration, dimensions, frame rate, codecs, decompression
cost and total upload size. Treat image/video decoders as untrusted-input
parsers and isolate resource-intensive workers. Remove EXIF GPS by default
when not needed. Keep secrets and private signed URLs out of logs and traces.

## Further reading

- [HTTP Live Streaming (RFC 8216)](https://www.rfc-editor.org/rfc/rfc8216)
- [WebRTC overview](https://webrtc.org/getting-started/overview)
- [AWS S3 presigned URL documentation](https://docs.aws.amazon.com/AmazonS3/latest/userguide/using-presigned-url.html)
- [Redis queues and Streams](REDIS_STREAMS.md)
- [Location tracking and geospatial storage](GEOLOCATION.md)
