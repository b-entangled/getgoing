# Microservices: concepts, scaling, failure and operational cost

Microservices are independently deployable services aligned to business
capabilities, with explicit APIs and data ownership. The architecture helps
when independent teams or subsystems need to evolve, scale or fail
independently. It does not make a system fast or reliable by itself: it
replaces local calls and transactions with network latency, partial failure,
distributed state and a larger operational surface.

Use this guide with the [workload-specific scaling patterns](SCALE_PATTERNS.md),
[application problems and solutions](README.md), and the existing
[distributed-systems mechanisms](../distributed/README.md).

For authentication, mutual TLS and authorization between services, see
[microservice security](../security/MICROSERVICES.md).

## 1. What counts as a microservice?

A service owns a cohesive business capability, exposes a versioned contract,
and can be deployed without coordinating every consumer's release. It
typically owns the rules and writes for its data. A service might be a
process/container, but a process boundary alone does not create a useful
service boundary.

```text
client → edge/API gateway → order service → payment service
                              ↓                   ↓
                       order database       payment provider
                              ↓
                       outbox → event broker → inventory / email / analytics
```

**A modular monolith** keeps modules in one deployable and often one database
transaction, but enforces domain boundaries in code. It is a strong starting
point when one team can release together. A modular monolith can scale
horizontally as a stateless web tier; only the parts with distinct resource
profiles may need to split.

**Microservices** add independent deployment, ownership and scaling. Their
cost is real:

| Gain | Cost introduced |
|---|---|
| Scale one capability independently | Network calls, serialization, connection pools and retries |
| Deploy one team without a global release | API compatibility and distributed rollout coordination |
| Isolate a failure or resource profile | More failure modes, queues, dashboards, alerts and on-call ownership |
| Separate data ownership | Eventual consistency, duplicate projections and cross-service workflows |
| Choose a fit-for-purpose datastore | More backups, credentials, upgrades, schema tools and operational skills |

Avoid splitting by technical layer (“all controllers here, all models
there”) or by table. Those shapes create chatty services that cannot make a
business decision without many network round trips.

## 2. Find service boundaries around business ownership

Choose a boundary where one team can own a coherent policy and change it
without coordinating every other team. Useful clues include:

- A distinct business capability and vocabulary (catalog, identity, billing).
- A cohesive set of invariants and write operations.
- A resource or availability profile that needs independent scaling.
- A team that can operate the service, data store and contract end to end.

Do not split merely because a table is large or a function is slow. First
measure the bottleneck. A separate worker pool or read model may be enough.

### Data ownership is logical, not necessarily a server per service

“Database per service” means a service is the authority for its data and
other services use its API/events rather than writing its tables directly.
It does not require a separate physical database server for every tiny
service. Multiple services may share a database cluster while using separate
schemas/roles and strict ownership rules. Physical separation is a later
capacity, isolation or operational choice.

Other services may keep read-only projections of owned data. For example,
the order service can copy a product name and agreed price into an order
snapshot so history does not change when the catalog changes. That is
intentional duplication; direct cross-service table joins are hidden coupling.

### Avoid distributed monoliths

A distributed monolith is a set of services that must all deploy together,
share tables, make synchronous calls for every operation, or fail as one
unit. It gets network complexity without independent ownership. Warning
signs include:

- One user request requires a long chain of synchronous calls.
- A schema change requires simultaneous releases of multiple services.
- Services share a database table and depend on each other's private SQL.
- Every service has the same deployment cadence and scaling profile.
- Local development requires the entire production-sized fleet to be running.

Reduce chatty calls, use backward-compatible contracts and assign a clear
owner to every write model before adding more service boundaries.

## 3. Service communication: synchronous calls and events

### Synchronous request/response

HTTP/JSON and gRPC are common choices. A synchronous call is useful when the
caller needs an immediate answer and the dependency is part of the result.
The caller pays serialization, network, load-balancer, queue and service
execution time. Define a deadline and propagate the remaining budget rather
than giving each hop a fresh full timeout.

Use clear API contracts: stable identifiers, explicit error categories,
bounded payloads, pagination, authentication, authorization and compatible
schema evolution. Use gRPC for typed service contracts/streaming where its
tooling and HTTP/2 behavior fit; HTTP/JSON is easier to inspect and broadly
compatible. Neither protocol removes versioning or failure handling.

### Asynchronous messages and events

Use a queue or event log when work can complete later, consumers need
independent scaling, or the producer should not wait for every side effect.
An event says something happened (`OrderPlaced`); a command asks a specific
owner to do something (`ReserveInventory`). Name that distinction in the
schema and ownership model.

| Queue/work item | Event log/fan-out |
|---|---|
| One competing worker should perform the job | Multiple consumer groups may each build a projection |
| Work can be acknowledged and removed/expired | Consumers track offsets/cursors and may replay within retention |
| Examples: resize image, send one email | Examples: order placed, catalog changed |

Messages need stable IDs, schema version, occurred/produced timestamps,
correlation/causation IDs and an explicit partition key. A broker's ordering
usually applies only within a partition/key, not globally. Consumers must
handle duplicates, delayed messages and schema versions.

### Avoid long synchronous chains

Sequential call latency roughly adds across hops. Parallel fan-out waits for
the slowest required response plus coordination. Availability also
compounds: if ten required dependencies are each independently available
99.9% of the time, the idealized probability that all ten are available is
`0.999^10 ≈ 99.0%` before accounting for shared infrastructure. Real failures
are often correlated, making the actual result worse.

Use local read models, batching or asynchronous workflows when a request
does not need every downstream answer immediately. Do not make a user-facing
request synchronously call an analytics pipeline or email provider merely
because both consume the same business event.

## 4. Transactions and consistency across services

### Keep ACID transactions inside an ownership boundary

A local database transaction is usually the simplest way to preserve an
invariant: update account state and ledger rows atomically inside the owning
service. Avoid holding database locks open while making a network request;
remote latency and retries make lock duration unbounded.

There is generally no shared ACID transaction across independent services.
Choose an explicit workflow instead of pretending two commits are one.

### Saga: a business workflow with compensations

A saga is a sequence of local transactions, each with a compensating action
or an explicit manual-resolution state:

```text
create order → reserve stock → authorize payment → schedule shipment
     │              │                 │
     └─ cancel       └─ release        └─ void/refund
```

If payment fails after stock reservation, release the reservation; if
shipment fails after payment capture, compensation may be a refund. A
compensation is a new business action, not a time machine: other observers
may have seen the intermediate state, and compensation can itself fail.

Persist saga/workflow state and step IDs so a restart can resume. Each step
must be idempotent. Define timeout, retry and human-intervention states.
Choose orchestration (a workflow owner issues commands and tracks state) or
choreography (services react to events) based on workflow complexity;
unstructured chains of event reactions become difficult to debug.

### Transactional outbox

The dual-write problem appears when code commits database state and then
publishes an event. If the database commit succeeds but publish fails,
consumers never learn of the change; publish first and a rollback can emit a
false event.

Write business state and an outbox row in the same local transaction. A
relay publishes pending outbox rows and records progress. The relay can
publish twice if it crashes after publish but before marking delivered, so
consumers deduplicate by stable event ID. The outbox makes intent atomic with
the database change, not exactly-once delivery across systems.

### Inbox/idempotent consumer

Record processed message IDs or enforce a business uniqueness constraint in
the same transaction as the consumer's side effect. For example, an
`inbox(message_id PRIMARY KEY)` row and an order update commit together. A
retry that sees the same ID is a no-op. Idempotency-key retention must cover
the realistic retry/replay window; deleting it too early can reapply an old
message.

### Choose consistency per read

An event-driven projection is eventually consistent. Expose that honestly:
show “pending” state, return a version/cursor, or route a correctness-critical
read to its owner. Do not use stale search or cache data to authorize a
payment, inventory reservation or access decision. Reconciliation jobs
compare projections with sources and repair drift.

Distributed transactions/two-phase commit can be appropriate in a tightly
controlled environment that accepts coordinator availability and lock
coupling. They are rarely the first choice across independently deployed
services and external providers.

## 5. Resilience: deadlines, retries, circuit breakers and bulkheads

### Deadlines and timeouts

Every request should have an end-to-end deadline. Pass the remaining budget
to downstream calls, including queue wait and connection acquisition. Set
separate connection, TLS, header/body and RPC timeouts where the client
supports them, but keep them inside the total request budget.

A timeout means “the caller stopped waiting,” not “the operation did not
happen.” The server or payment provider may have committed before the response
was lost. Side-effecting operations need idempotency and a status/reconciliation
path.

### Retries

Retry only classified transient failures, only while enough deadline remains,
and only when the operation is safe to repeat or has an idempotency key. Use
capped exponential backoff with jitter. Respect `Retry-After` when applicable.
Do not retry validation, authorization or other permanent errors.

Retries amplify load. If three layers each make three attempts, one user
action can produce up to 27 calls to the deepest dependency. Assign retry
ownership deliberately and use a retry budget or limit attempts per request.
During overload, fast failure/load shedding can be safer than another retry.

### Circuit breaker

A breaker protects a caller from repeatedly waiting on a dependency that is
likely unhealthy. It has three states:

```text
Closed: requests flow; failures are measured
   │ failure threshold/window reached
   ▼
Open: fail fast or use a valid fallback; wait for reset interval
   │ reset interval expires
   ▼
Half-open: allow a small number of probes
   ├─ probes succeed → Closed
   └─ probes fail    → Open
```

Count timeouts and relevant transport/server failures; generally do not count
business-level 4xx/validation results as dependency-health failures. Use a
minimum sample volume, rolling window and bounded half-open probes to avoid
flapping. A breaker is local to a caller/target (or a carefully scoped
dependency pool), not global truth about the service. Its fallback must
preserve correctness; stale catalog data may be an acceptable fallback,
whereas inventing a successful payment is not.

The breaker does not fix the dependency, queue work for later or guarantee
recovery. Expose state transitions, rejected calls and probe results; give
operators a safe way to inspect configuration without manually forcing every
breaker closed during an outage.

### Bulkheads and load shedding

Bulkheads isolate resource pools so one slow dependency or tenant cannot
consume every worker, connection or memory buffer. Use bounded concurrency
per dependency/priority, queue size limits, per-tenant quotas and separate
worker pools for expensive jobs. When full, reject lower-priority work or
return a clear retryable error rather than accumulating unbounded waiters.

Load shedding drops optional work early (for example, recommendations or
analytics side effects) while preserving critical operations. It must be
designed in the product contract, not improvised by returning success after
silently dropping a payment or order.

### Rate limiting and admission control

Limit by the identity and resource that need protection: user, tenant, API
key, IP, route or expensive query class. Token buckets allow controlled
bursts; concurrency limits protect slow work. Decide whether limits are
per-instance or globally coordinated—per-instance limits multiply with
replica count, while a global limiter adds another dependency. Return a
stable overload response and `Retry-After` where clients can safely retry.

## 6. Scaling services without multiplying failure

### Stateless compute and autoscaling

Stateless HTTP workers can be replicated behind a load balancer. Keep session
and durable workflow state outside process memory, or provide affinity only
when it is a deliberate trade-off. Readiness should remove an instance that
cannot serve its assigned traffic; liveness should restart a genuinely stuck
process, not turn a slow dependency into a restart storm. Avoid making every
instance unready just because one shared downstream is unavailable unless
removing all traffic is the intended policy; otherwise the readiness check
can amplify a dependency incident into a service-wide outage.

Autoscaling needs a meaningful signal and startup behavior. CPU works for
CPU-bound stateless services; queue age/depth or in-flight requests may be
better for asynchronous workers. Add capacity before the queue or CPU is
already at a cliff, cap maximum replicas to protect shared databases, and
avoid oscillation with stabilization and scale-down delays.

### Databases remain bottlenecks

Adding application replicas can increase concurrent database connections
and writes until the database saturates. Bound each connection pool and
calculate the fleet-wide total. Use indexes, query budgets, pooling and
backpressure before adding replicas. Read replicas help eligible reads but
may be stale; sharding introduces routing, resharding and cross-partition
costs. A cache reduces repeated reads, not arbitrary writes or invalidation
complexity.

### Partitioning and hot keys

Pick a shard/partition key that distributes actual traffic and co-locates
operations that must be atomic. Measure distribution before and after.
A user-ID shard may spread ordinary accounts but leave a celebrity feed or
one inventory item hot. Hot-key strategies include caching reads, batching
writes, striped counters, a single-writer queue or a dedicated partition;
each changes latency, ordering or exactness. Cross-shard uniqueness and
transactions require explicit coordination or a different data model.

### Caches and projections

Define cache ownership, key scope, freshness, invalidation and cold-start
behavior. Add request coalescing and bounded fallback to avoid a cache outage
becoming a database outage. Search indexes, feed inboxes and analytics tables
are projections: define their source, lag SLO, replay/rebuild and consistency
behavior.

## 7. Service discovery, gateways and meshes

Service discovery maps a logical service name to healthy endpoints. It may
come from a platform DNS/service registry or a control plane. Clients and
proxies need connection draining, health/readiness, load balancing and
re-resolution behavior; DNS caching means an address change is not
instantaneous everywhere.

An API gateway is useful for edge concerns—routing, TLS termination, coarse
authentication, quotas and request normalization—but business authorization
still belongs at the service/resource boundary. A service mesh can standardize
mTLS, telemetry, retries or policy, but it adds proxies, configuration,
resource use and another control plane. Avoid enabling automatic retries at
the mesh and client layers without understanding multiplication and
idempotency.

Service-to-service calls need identity and authorization, not only a private
network. Apply backpressure and deadlines at each hop. Avoid exposing
administrative/debug endpoints through public routing by accident.

## 8. Observability: logs, metrics and traces

No single instrument explains a distributed request. Correlate all three:

### Structured logs

Emit structured events with timestamp, service/version, environment,
severity, operation, request/trace ID, result/error class and duration.
Record state transitions and dependency outcomes, not every payload. Redact
credentials, tokens, personal data and raw location/media content. Logs are
not an audit database unless they have the required access control, integrity,
retention and delivery guarantees.

### Metrics

Use counters for totals, gauges for current state and histograms for latency
and size. Record request rate, errors, p95/p99, in-flight work, pool wait,
queue age/depth, retries, breaker state, cache hit/miss, DB saturation and
dependency latency. Avoid unbounded labels such as user ID, request ID or
arbitrary URL; high cardinality makes the metrics backend expensive and hard
to query. Put per-request identifiers in traces/logs instead.

### Distributed tracing

Propagate trace context across HTTP/RPC and message headers. A trace shows
the critical path, queue wait and spans that failed or retried. For
asynchronous work, create producer/consumer links or carry trace/correlation
IDs rather than pretending the job is one continuous synchronous span.
Sampling should retain errors and slow traces while controlling cost; never
use trace context as authentication.

Define SLOs at user-visible boundaries: availability, latency distribution,
freshness or job-completion age. Alert on error-budget burn and growing
backlogs, not just individual host CPU. Every alert needs an owner and a
first diagnostic action.

## 9. Security and identity between services

Authenticate workloads with short-lived identities/certificates or the
platform's workload identity system. Use TLS/mTLS where the threat model
requires it, rotate secrets, and authorize each operation/resource. A
service account that can call a dependency should have only the needed
permissions. Validate the caller identity at the service, not merely at the
gateway.

Treat event brokers, logs and traces as data stores: message payloads may
contain personal or financial information. Minimize fields, define retention,
encrypt transport/storage, restrict consumer permissions and document
deletion propagation across projections and backups. Location and media
services need explicit purpose and access boundaries; see
[geolocation](GEOLOCATION.md) and [media storage](MEDIA.md).

## 10. API and event evolution

Deployments overlap: old and new service versions, workers and messages can
coexist. Prefer additive, backward-compatible changes:

1. Add optional fields/new endpoints while old consumers continue to work.
2. Deploy readers that tolerate both old and new forms.
3. Deploy writers of the new form and backfill old records if needed.
4. Observe adoption; only later remove old fields/contracts.

For Protobuf, never reuse removed field numbers; reserve them. For JSON,
define unknown-field behavior and stable error schemas. For events, retain
schema version and consumer compatibility over the broker retention window.
Database changes use expand-and-contract; online schema changes still
consume CPU, I/O and locks. A rolling deploy is safe only if adjacent versions
can communicate and share the schema during the rollout.

## 11. Deployment and operations

Each service needs an owner, build artifact, configuration schema, health
checks, dashboards, alerts, runbook, SLO, rollback path and backup/restore
policy for its state. Keep configuration separate from immutable images;
validate it at startup and use a managed secret store rather than putting
secrets in source or command-line arguments.

Use rolling/canary or blue-green deployment where appropriate. Watch errors,
latency, saturation and downstream compatibility before continuing rollout.
A rollback of code may not reverse a database migration or an emitted event;
design changes to remain backward-compatible and use a forward fix for
irreversible data transitions.

Operational basics include capacity limits, autoscaling bounds, certificate
rotation, dependency upgrades, disaster recovery, restore drills, queue
replay, dead-letter handling and incident ownership. A service without an
operational owner is not an independent service; it is hidden operational
debt.

## 12. Testing microservices

Use several layers rather than only end-to-end tests:

- **Unit tests:** domain invariants, state machines, retry classification,
  idempotency and breaker transitions.
- **Component tests:** service plus its owned database/broker using realistic
  schema and transaction boundaries.
- **Contract tests:** producer/consumer API and event compatibility across
  independently deployed versions.
- **Integration tests:** critical workflows across a small service set,
  including outbox and saga recovery.
- **Resilience tests:** dependency timeout, connection reset, slow responses,
  duplicate/out-of-order messages, queue saturation and partial outage.
- **Load tests:** realistic key skew, payload size, warm/cold cache, restart
  and reconnect patterns; include downstream capacity.

Avoid a single brittle test environment that must boot every service for a
small code change. Local fakes help unit tests but cannot prove network,
transaction or broker semantics; keep a smaller number of real integration
tests for those properties.

## 13. A complete example: place an order

Separate immediate decisions from eventual side effects:

```text
client → API gateway → Order service
                      ├─ validate request + idempotency key
                      ├─ local DB transaction: pending order + outbox event
                      └─ return order ID / pending state
                               ↓ relay
                       OrderPlaced event
                       ├─ Inventory service: idempotent reservation
                       ├─ Payment workflow: authorize/capture idempotently
                       └─ Notification service: email after confirmed state
```

The order transaction is local. The API does not hold its database
transaction open while waiting for inventory, payment and email. A saga or
workflow tracks reservations and payment state; failed steps release or
compensate earlier work. Consumers deduplicate events, and reconciliation
finds stuck pending orders. The client can poll/subscribe for status. Search
and catalog data remain read models; checkout revalidates current price and
stock with their owners.

Questions to decide before implementation:

- Is inventory reserved before payment authorization, or vice versa?
- What happens if a provider times out after accepting a payment request?
- Which step is reversible, and who owns compensation?
- How long is an idempotency key retained?
- What states can the customer see, and when does the order become final?
- How are outbox lag, retries, breaker state and stuck sagas alerted?

## 14. Common failure patterns and remedies

| Failure pattern | Why it fails | Better starting point |
|---|---|---|
| Split a monolith before domain boundaries are known | Chatty services and shared tables recreate coupling over a network | Modular monolith, extract a measured capability |
| One synchronous call per downstream feature | Latency and availability compound | Aggregate locally, parallelize only independent required calls, async optional work |
| Retry every error at every layer | Amplifies overload and duplicates side effects | Classified retries, one owner, deadlines, budgets and idempotency |
| Circuit breaker with arbitrary thresholds | Flaps or rejects healthy work; fallback may lie | Window/sample thresholds based on traffic; observable, correct fallback |
| “Exactly once” broker claim | Crash between side effect and ack repeats work | At-least-once plus idempotent sink and reconciliation |
| One database per tiny service | Operational and connection overhead dominates | Logical data ownership first; share infrastructure intentionally |
| Shared database tables across services | Hidden coupling and coordinated migrations | Owner writes; other services use APIs/events/projections |
| Unlimited queues | Backlog becomes delayed outage and consumes memory/storage | Bound depth/age, backpressure, shed optional work, alert |
| Autoscale app pods without DB budget | Replica growth overwhelms shared storage | Fleet-wide pool cap, queueing, workload-aware autoscaling |
| Logs contain all request bodies | Privacy risk and expensive storage, still hard to query | Structured, redacted events plus metrics/traces |
| Mesh/gateway assumed to provide security | Network location is not resource authorization | Workload identity, service authorization and object-level policy |

## 15. Decide whether a service split is justified

Before extracting a service, answer:

1. What domain rule and data does it own?
2. Which team operates it and responds to its alerts?
3. What independent deployment, scaling or failure boundary is required?
4. Which calls become remote, and what is their deadline/failure behavior?
5. Which transaction becomes a saga, and what compensates each step?
6. How are events deduplicated, versioned, replayed and reconciled?
7. How are auth, logs, metrics, traces, backups and restores handled?
8. What is the measured cost of the current design and expected benefit?

If no independent ownership or bottleneck exists yet, keep the boundary in
code and revisit with production evidence. Microservices are an organizational
and operational architecture as much as a software architecture.

## Further reading

- [System-design compositions](../sdesign/DESIGNS.md)
- [Distributed systems and mechanisms](../distributed/README.md)
- [Application scaling patterns by workload](SCALE_PATTERNS.md)
- [Redis queues and Streams](REDIS_STREAMS.md)
- [Web services: HTTP, gRPC, identity and retries](../webservices/README.md)
