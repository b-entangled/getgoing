# Algorithms, data structures and capacity estimation

Indexes, schedulers, caches and load balancers are data structures with
operational consequences. This guide covers the ideas the later systems
guides rely on, then shows how to estimate whether a design can carry its
load.

---

## 1. Complexity: how cost grows

Big-O notation gives an upper bound on how cost grows with input size,
ignoring constant factors. Θ means a tight bound. Always say **which
cost** (time, memory, disk reads, network round trips) and **which case**
(worst, expected, amortized).

| Growth | Steps at n = 1,000,000 (order of magnitude) | Typical source |
|---|---|---|
| O(1) | 1 | array index, average hash lookup |
| O(log n) | 20 | binary search, balanced tree |
| O(n) | 10⁶ | full scan |
| O(n log n) | 2 × 10⁷ | comparison sort |
| O(n²) | 10¹² | all pairs |

- **Amortized** cost averages over a sequence of operations. `append` is
  amortized O(1): most calls write one slot, and an occasional one copies
  everything. That occasional call still matters for tail latency.
- **Expected** cost averages over randomness or an input assumption. A
  hash lookup is expected O(1), with a worse worst case.
- **Constants matter.** At small n a linear scan over a slice often beats
  a map. Measure before replacing it.

**N+1 queries** are an algorithmic mistake with a network constant: 1 query
for a list plus one per row. At 1 ms per round trip, 500 rows cost half a
second before the database does meaningful work.

---

## 2. The memory hierarchy changes the answer

Textbook analysis charges every memory access the same. Hardware does
not: sequential access to contiguous memory benefits from cache lines and
prefetching, while pointer chasing can miss on each step. The same is
true, with larger constants, for storage and networks.

| Operation | Rough order of magnitude |
|---|---|
| L1 cache hit | ~1 ns |
| Main memory access | ~100 ns |
| NVMe SSD small random read | tens to hundreds of µs |
| Round trip inside a data center | hundreds of µs |
| Spinning disk seek | several ms |
| Intercontinental round trip | 100 ms or more |

These are planning figures, not specifications; hardware and load move
them considerably. The ratios are the lesson: batch round trips, favour
sequential access, and keep hot data close. This is why a database uses
wide [B-trees](../database/README.md#9-b-trees-the-structure-that-matches-the-hardware-)
rather than binary trees.

Light in optical fibre travels about 200 km per millisecond, so 10,000 km
of fibre costs at least 100 ms per round trip. No software removes that.

---

## 3. Core structures and what they are for

| Structure | Strength | Weakness | Seen in |
|---|---|---|---|
| Dynamic array | locality, O(1) index | O(n) insert in the middle | slices, columnar data |
| Linked list | O(1) splice given the node | poor locality, O(n) search | LRU recency order |
| Ring buffer | fixed memory, O(1) both ends | fixed capacity | queues, NIC rings |
| Hash table | expected O(1) lookup | no ordering, resize cost | maps, hash joins |
| Balanced search tree | ordered, O(log n) | pointer overhead | in-memory ordered sets |
| B+ tree | high fanout, linked leaves for ranges | update and split cost | database indexes |
| LSM tree | sequential writes | reads and compaction cost | write-heavy stores |
| Binary heap | O(1) peek, O(log n) push and pop | no fast arbitrary search | priority queues |
| Trie / radix tree | lookup by key length and prefix | memory overhead | routing tables, tokenizers |

The [LRU cache](../sdesign/lru) is the classic composition: a hash map
finds an entry in expected O(1), and a doubly linked list moves it to the
front in O(1). The [priority queues](../sdesign/pqueue) compare a heap,
fixed buckets and a sorted slice, where the best choice depends on the
workload.

### Hashing

A hash function maps keys to a fixed range. **Collisions are
unavoidable** when there are more possible keys than outputs. With a
random 64-bit value, the chance of some collision becomes substantial
around 2³² (about four billion) items: this is the birthday bound.

| Need | Use |
|---|---|
| In-memory table | the language's map (Go seeds its hashes per map to resist chosen-key attacks) |
| Shard selection stable across processes | a specified, stable function; never a per-process seeded hash |
| Integrity against an attacker | a cryptographic hash inside a MAC or signature |
| Password storage | a slow, salted password hash such as Argon2id |

`hash(key) % N` moves most keys when N changes.
[Consistent hashing](../distributed/hashring) moves only the keys that the
joining or leaving node takes or gives up, about 1/N of them. It balances
*key ranges*, not load: one very popular key stays on one node.

---

## 4. Searching, sorting and selection

- **Binary search** needs sorted data and a monotonic predicate: false
  for a prefix, then true. It also solves “first version that fails” and
  “smallest capacity that suffices”. `slices.BinarySearch` and
  `sort.Search` implement it.
- **Comparison sorting** needs Ω(n log n) comparisons in the worst case.
  Counting and radix sorts use key structure instead of comparisons.
- **Stable sorts** keep the order of equal keys (`slices.SortStableFunc`).
  Paginated results need a unique final tie-breaker either way.
- **Top k** needs only a heap of size k: O(n log k) time, O(k) memory.
- **External merge sort** handles data larger than memory by sorting runs
  and merging them, the same shape databases and LSM compaction use.

---

## 5. Graphs

Services, dependencies, locks and tasks form graphs of nodes and edges.

| Problem | Tool | Cost with adjacency lists |
|---|---|---|
| Reachability, fewest hops | breadth-first search | O(V+E) |
| Cycle detection, traversal | depth-first search | O(V+E) |
| Dependency order | topological sort (only if acyclic) | O(V+E) |
| Cheapest path, non-negative weights | Dijkstra with a binary heap | O((V+E) log V) |

A cycle in a **wait-for graph** is a deadlock. A topological order is
what a build system executes. Tracing garbage collection is graph
reachability from the roots.

---

## 6. Probabilistic structures

These trade a controlled error for large memory savings.

**Bloom filter**: a bit array and k hash functions. It answers
“definitely absent” or “possibly present”. With a correctly built filter
there are no false negatives. For m bits and n items the false-positive
rate is approximately (1 − e^(−kn/m))^k, minimized near k = (m/n) ln 2.
About 10 bits per item gives roughly 1%. A plain Bloom filter cannot
delete. LSM engines use them to skip files that cannot contain a key.

**HyperLogLog** estimates the number of distinct items in a few
kilobytes, with a typical relative error around 1.04/√m for m registers.
Sketches with the same configuration can be merged.

**Count-Min sketch** estimates item frequencies. With only non-negative
updates it can overestimate but not underestimate, which suits hot-key
detection.

**Reservoir sampling** keeps a uniform random sample of k items from a
stream of unknown length: keep the first k; then for the i-th item, with
probability k/i replace a random member.

None of these belongs where an exact answer is a correctness requirement.

---

## 7. Capacity estimation

An estimate exists to find the constraint that will break first. Round
hard, write assumptions down and replace them with measurements.

### Rates

A day has 86,400 seconds, so 1 million requests per day averages about
12 per second. Capacity is set by the **peak**, not the average.

```text
assume: 10M daily users × 20 reads each = 200M reads/day
average = 200M / 86,400        ≈ 2,300 reads/s
peak    = average × 5 (assumed) ≈ 11,500 reads/s
bandwidth at 20 KB per response ≈ 230 MB/s ≈ 1.8 Gbit/s
```

### Storage

```text
2M posts/day × 1 KB            = 2 GB/day
× 365                          ≈ 730 GB/year
× 3 replicas                   ≈ 2.2 TB/year
+ indexes, free space, backups, logs — often more than the rows themselves
```

### Little's law

In a stable system, **L = λW**: the average number in the system equals
the arrival rate times the average time each spends there.

At 2,000 requests/s and 50 ms each, about 100 requests are in flight. If
a dependency slows to 500 ms and arrivals continue, that becomes 1,000,
which will exhaust a pool of 200 connections. It holds for long-run
averages and says nothing about percentiles.

### Utilization and queueing

For the simplest queue model (random arrivals, random service times, one
server, known as M/M/1), mean time in the system is `S / (1 − ρ)`, where
S is mean service time and ρ is utilization.

| Utilization | Time in system | of which waiting |
|---|---|---|
| 50% | 2 S | 1 S |
| 80% | 5 S | 4 S |
| 90% | 10 S | 9 S |
| 99% | 100 S | 99 S |

Real systems differ, but the shape persists: latency climbs steeply well
before 100% utilization. If arrivals exceed capacity for long enough, no
queue size is sufficient. Bound queues and shed load.

### Tail latency and fan-out

If each of 100 backends independently answers within its p99 time 99% of
the time, a request that needs all of them meets that time with
probability 0.99¹⁰⁰ ≈ 37%. Most such requests are therefore slower than a
single backend's p99. Reduce fan-out, set deadlines, accept partial
results where the product allows it, and hedge only replay-safe requests
within a retry budget.

Percentiles cannot be averaged across servers. Aggregate histograms, then
compute the percentile; see [`metrics`](../sdesign/metrics).

### Availability

| Target | Downtime allowed per 30 days |
|---|---|
| 99% | 7.2 hours |
| 99.9% | 43.2 minutes |
| 99.99% | 4.32 minutes |

Serial dependencies multiply: three independent dependencies at 99.9%
give about 99.7%. Redundancy helps only to the extent that failures are
independent; shared configuration, software and power break that
assumption.

### Amdahl's law

If a fraction p of the work can be spread over N workers, speedup is
`1 / ((1 − p) + p/N)`. At p = 0.95 it can never exceed 20×. Find the
serial part, such as one lock, one partition or one writer, before adding
workers.

---

## Check your understanding

1. A job processes 50 million IDs and must report the 100 most frequent
   with bounded memory. What can be exact, and what must be approximate?
2. At 800 requests/s and 25 ms mean latency, how many requests are in
   flight on average?
3. Why might adding a tenth cache node still not relieve an overloaded
   one?
4. A page makes 40 parallel calls. What happens to its latency
   distribution compared with one call?

## Further reading

- [Go `slices` package](https://pkg.go.dev/slices) and [`container/heap`](https://pkg.go.dev/container/heap)
- [The Tail at Scale](https://research.google/pubs/the-tail-at-scale/)
- [Google SRE book: service level objectives](https://sre.google/sre-book/service-level-objectives/)
- [System-design building blocks](../sdesign/README.md)
- [Application scaling patterns](../application/SCALE_PATTERNS.md)
