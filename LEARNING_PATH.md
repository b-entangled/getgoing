# Learning path: fundamentals to advanced systems

The repository is a set of related guides, not one textbook. This path
orders every guide by the background it assumes. Follow it top to bottom
for a broad systems foundation; if you already know Go, start at the
systems tier. Each row links to one document, including the composed
design walkthroughs.

## 0. Orientation

1. [Repository overview](README.md) — the map and how to run checks.
2. [This learning path](LEARNING_PATH.md) — the complete progression.

Run `make site` to generate the interactive browse-and-search page.

## 1. Programming language and design fundamentals

These explain the language constructs and small design tools used by
later systems examples.

1. [Go basics](concepts/BASICS.md) — syntax, values, functions, data
   structures, packages, errors and concurrency.
2. [Data representation](concepts/DATA_REPRESENTATION.md) — integers,
   floating point, byte order, serialization, text and time.
3. [Algorithms and capacity estimation](concepts/ALGORITHMS.md) —
   complexity, core structures, queueing, tail latency and back-of-envelope
   sizing.
4. [Rust](rust/README.md) — ownership, borrowing, traits, async,
   concurrency, unsafe and compiler/runtime tradeoffs.
5. [Rust fundamentals](rust/FUNDAMENTALS.md) — moves, borrowing,
   lifetimes, traits, iteration and errors.
6. [Advanced Rust](rust/ADVANCED.md) — trait design, variance, atomics,
   async internals, `unsafe`, FFI and performance.
7. [Rust pitfalls](rust/PITFALLS.md) — panics, lock and async traps,
   leaks and build surprises.
8. [Focused Go concepts](concepts/README.md) — interfaces, errors,
   generics, synchronization and tests.
9. [Go construction idioms](idioms/README.md) — functional options and
   configuration design.
10. [Go pitfalls](mistakes/README.md) — common mistakes and their fixes.
11. [Creational patterns](creational/README.md) — object construction.
12. [Structural patterns](structural/README.md) — composition and
   boundaries.
13. [Behavioral patterns](behavioral/README.md) — collaboration and
   control flow.

## 2. Runtime and execution

Understand what a program does while it runs before studying a whole
machine or a cluster.

1. [Concurrency patterns](concurrency/README.md) — goroutines, channels,
   cancellation and worker pools.
2. [Memory from CPU to language](internals/MEMORY.md) — CPU caches,
   virtual memory, allocators, type layouts, GC and Go/Rust ownership.
3. [Go runtime internals](internals/README.md) — measured allocation,
   memory layout, interfaces, maps, GC and goroutines.
4. [Go runtime deep dive](internals/RUNTIME.md) — scheduler, allocator,
   reflection, Green Tea GC and arenas.
5. [Compilers](compilers/README.md) — how source becomes executable code.
6. [Build a DSL, compiler and assembler in Go](compilers/BUILDING_A_LANGUAGE.md)
   — a runnable source-to-bytecode pipeline with a toy language and VM.
7. [Program execution](execution/README.md) — compiler output, ELF loading,
   process startup and execution hardening.
8. [Linux](linux/README.md) — processes, memory, filesystems and the
   kernel boundary.
9. [Linux containers](linux/CONTAINERS.md) — namespaces, cgroups, OCI and
   Docker; then [Kubernetes internals](linux/KUBERNETES.md),
   [container networking](linux/CONTAINER_NETWORKING.md) and
   [container storage](linux/CONTAINER_STORAGE.md).
10. [Linux networking internals](linux/NETWORKING.md), [DMA](linux/DMA.md)
    and [disk management](linux/DISK.md) — trace host packets, device memory
    transfers and storage I/O, including the Go userspace interfaces.

## 3. Hardware and single-machine systems

These guides establish the CPU, storage, network and accelerator costs
that larger architectures have to work within.

1. [Networking](networking/README.md) — packets, transports and network
   performance.
2. [Web services](webservices/README.md) — HTTP, TLS, gRPC, identity and
   service security.
3. [Durability and crash consistency](concepts/DURABILITY.md) — what a
   successful write promises, safe file replacement, logs and `fsync`.
4. [Database internals](database/README.md) — storage engines, buffers,
   indexes and durability.
5. [Transactions and isolation](concepts/TRANSACTIONS.md) — each anomaly
   as a timeline, how to prevent it and how to retry.
6. [GPU internals](gpu/README.md) — execution, memory hierarchy,
   interconnects and kernels.
7. [Single-node system-design building blocks](sdesign/README.md) — queues,
   caches, rate limits, metrics and pools.
8. [Design patterns decision record](adr/0001-golang-design-patterns.md)
   — why this repository adopts or changes the classic patterns.
9. [Location data](application/GEOLOCATION.md) — sensor collection,
   geospatial storage, nearby search, geofences and analytics.

## Security track

Read after web services and database internals; everything here also
applies to the distributed and application tiers.

1. [Security foundations](security/README.md) — vocabulary, principles,
   threat modeling, cryptography, secrets, supply chain and the runnable
   packages.
2. [TLS and PKI](security/TLS.md) — the handshake, certificates, mutual
   TLS, termination and debugging.
3. [Authentication](security/AUTHENTICATION.md) — passwords, passkeys,
   sessions, tokens, JWT and API keys.
4. [OAuth 2.0 and OpenID Connect](security/OAUTH.md) — flows, PKCE, ID
   tokens and sender-constrained tokens.
5. [Authorization](security/AUTHORIZATION.md) — ACL, RBAC, ABAC, ReBAC
   and multi-tenancy.
6. [API security](security/API.md) — the OWASP API risks, injection, SSRF,
   limits, CORS and webhooks.
7. [Microservice security](security/MICROSERVICES.md) — TLS across hops,
   workload identity, meshes and token propagation.
8. [Database security](security/DATABASE.md) — privileges, injection,
   row-level security, encryption and audit.

## 4. Composed and distributed systems

Read the relevant mechanism first, then the end-to-end design that uses
it.

1. [System-design compositions](sdesign/DESIGNS.md) — build complete
   services from single-node components.
2. [Networking designs](networking/DESIGNS.md) — follow data across the
   network stack.
3. [Linux designs](linux/DESIGNS.md) — trace requests through kernel
   subsystems.
4. [Database designs](database/DESIGNS.md) — compose storage and memory
   mechanisms.
5. [Distributed systems fundamentals](distributed/FUNDAMENTALS.md) —
   failure models, time, consistency, CAP, consensus and fencing.
6. [Distributed systems](distributed/README.md) — consistency, clocks,
   elections, replication and coordination.
7. [Distributed-system designs](distributed/DESIGNS.md) — compose those
   mechanisms into services.
8. [Application scaling problems](application/README.md) — usernames,
   feeds, comments, search, caching, queues and failure handling.
9. [Application design walkthroughs](application/DESIGNS.md) — compose the
   database, outbox, search and feed paths into complete product features.
10. [Application location data](application/GEOLOCATION.md) — collect,
   store, query and analyse time-stamped location observations.
11. [Redis queues and Streams](application/REDIS_STREAMS.md) — worker groups,
   pending recovery, idempotency, retention and durability trade-offs.
12. [Image storage and video streaming](application/MEDIA.md) — object
   storage, image processing, adaptive video delivery and realtime media.
13. [Scaling patterns by application workload](application/SCALE_PATTERNS.md)
    — social, commerce, chat, SaaS, location, media and analytics workloads.
14. [Microservices concepts and trade-offs](application/MICROSERVICES.md) —
    boundaries, communication, transactions, resilience and operations.

## 5. Machine learning and model-serving systems

These guides assume comfort with systems costs and then move from model
fundamentals to serving and agent tooling.

1. [Reinforcement learning basics](rl/BASICS.md) — agent/environment
   interaction, reward and return, policies, values and exploration.
2. [Deep reinforcement learning](rl/README.md) — algorithm families,
   optimization, PyTorch implementations and preference learning.
3. [Robotics engineering foundations](rl/ROBOTICS_ENGINEERING.md) — frames,
   forward/inverse kinematics, Jacobians and SLAM.
4. [MuJoCo robot modeling for RL](rl/MUJOCO.md) — model a robot, match its
   controller and sensors, train in simulation, and evaluate sim-to-real.
5. [Deep RL for physical robots](rl/ROBOTICS.md) — task formulation,
   algorithm selection, simulation-to-real transfer and deployment.
6. [Large language models](llm/README.md) — transformers, training,
   fine-tuning, inference, memory and deployment.
7. [vLLM serving guide](llm/vllm.md) — engine internals, KV-cache sizing,
   metrics, optimization and deployment.
8. [Agentic tools](agentictools/README.md) — tools for working with,
   documenting and investigating software and models.

## Companion: Android reader

[Android app build and install guide](android/README.md) — package this
progression as an offline-friendly reader on a device.

## Suggested tracks

- **Go application developer:** tiers 1–2, then the system-design guide
  that matches your work.
- **Rust systems developer:** Rust → fundamentals → pitfalls → advanced →
  program execution → Linux and
  networking → the hardware or service guides relevant to the project.
- **Systems engineer:** tiers 2–4, then the GPU or LLM guides as needed.
- **Backend security:** web services → the security track in order →
  database security → microservice concepts.
- **LLM inference engineer:** GPU internals → networking → database
  internals → LLM guide entries 9–16 and 18–25 → the vLLM guide.
- **LLM fine-tuning / agent engineer:** LLM guide entries 1–8 and 17,
  then its fine-tuning-for-tools and agentic tasks chapter, followed by
  vLLM serving.

The order is a default progression, not a prerequisite gate. Hardware,
machine-learning and Go-specific branches can be read independently
once their terms are familiar.
