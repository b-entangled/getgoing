# Distributed systems fundamentals

Read this before the [mechanism packages](README.md) and
[composed designs](DESIGNS.md). It explains what makes distributed
systems different, what can and cannot be guaranteed, and the vocabulary
the rest of the material uses.

---

## 1. What changes with a second machine

On one machine, a function call returns or the whole process dies. Across
a network there is a third outcome: **you do not know**.

```text
client ── request ──▶ server
client ◀─── ✗ ─────── server        timeout
```

The same timeout results if the request was lost, the server crashed
before doing the work, it crashed after, the reply was lost, or everything
is merely slow. A timeout is evidence about waiting, not about what
happened.

Two consequences run through every design:

1. **Retries can duplicate effects**, so operations need idempotency.
2. **Failure detection is a guess.** A short timeout reacts quickly and
   accuses healthy nodes; a long one is accurate and slow.

---

## 2. Failure and timing models

A guarantee only holds under stated assumptions.

| Failure model | A faulty node may | Typical protocols |
|---|---|---|
| Crash-stop | stop and never return | textbook algorithms |
| Crash-recovery | stop and return, keeping only persisted state | Raft, Paxos with stable storage |
| Omission | lose messages | handled by retransmission |
| Byzantine | behave arbitrarily, including lying differently to different peers | BFT protocols, typically needing 3f+1 replicas to tolerate f |

| Timing model | Assumption |
|---|---|
| Synchronous | known upper bounds on delay and processing |
| Asynchronous | no bounds at all |
| Partially synchronous | bounds hold eventually, or exist but are unknown |

**Gray failures** are the awkward middle: a node that answers health
checks but not real requests, a link that works in one direction, a disk
that is a thousand times slower. Health checks should exercise the work
that matters.

A long garbage-collection pause or a suspended virtual machine looks like
a crash to others, after which the node resumes believing no time passed.

---

## 3. Time and order

Physical clocks drift and are corrected, so two machines' timestamps
cannot by themselves order events closer together than the clock
uncertainty. “Last write wins” using wall clocks can silently discard the
write that actually happened later.

**Happens-before** (→) captures possible causality:

- events in one process are ordered by that process;
- sending a message happens before receiving it;
- the relation is transitive.

If neither A → B nor B → A, they are **concurrent**: neither could have
affected the other.

| Clock | Property | Cannot |
|---|---|---|
| Lamport counter | A → B implies L(A) < L(B) | tell concurrency from order |
| Vector clock | compares as before, after, equal or concurrent | stay small as writers multiply |
| Hybrid logical clock | stays near physical time and respects causality | detect concurrency |
| Bounded-uncertainty clock (as in Spanner's TrueTime) | an interval guaranteed to contain true time | work without infrastructure that bounds error |

See [`vclock`](vclock).

---

## 4. Consistency models

A consistency model is a contract about which results reads may return.
From stronger to weaker, simplified:

| Model | Promise |
|---|---|
| Linearizable | each operation appears to take effect instantly at some point between its start and finish; the order respects real time |
| Sequential | one order agreed by all, preserving each client's program order, but not necessarily real time |
| Causal | causally related writes are seen in order by everyone; concurrent ones may differ |
| Eventual | if writes stop and communication continues, replicas converge |

Eventual consistency alone says nothing about how long convergence takes
or what you read meanwhile.

**Session guarantees** often matter most to users:

| Guarantee | Bug it prevents |
|---|---|
| Read your writes | “I saved my profile and the old one came back” |
| Monotonic reads | a comment appears, then vanishes on refresh |
| Monotonic writes | my second edit is applied before my first |
| Writes follow reads | a reply is visible without the message it answers |

Ways to provide them include routing a session to one replica, reading
from the leader after a write, or having the client carry a version token
that a replica must have reached.

**Serializability** is about multi-operation transactions appearing in
some serial order. **Linearizability** is about single-object recency.
**Strict serializability** combines serializability with real-time order.
See [isolation anomalies](../concepts/TRANSACTIONS.md).

---

## 5. CAP and PACELC

CAP concerns a network **partition**. A system cannot then provide both:

- **C**: linearizability, and
- **A**: every request to a non-failed node eventually gets a successful
  response.

It does not say “pick two of three” in normal operation: partitions are
not something you choose to exclude. It is also narrow. A system can be
neither CAP-consistent nor CAP-available, and different operations in one
product can choose differently.

**PACELC** adds the everyday trade-off: if partitioned, choose A or C;
**else**, choose latency or consistency. Coordinating replicas costs round
trips even when nothing is broken.

---

## 6. Replication

| Topology | Writes go to | Strength | Main problem |
|---|---|---|---|
| Single leader | one leader | one write order | failover, leader capacity |
| Multi-leader | several leaders | local writes in several regions | conflicting writes |
| Leaderless | several replicas | tolerates individual replica failures | repair and conflict resolution |

**Conflict resolution** options: last-writer-wins (simple, loses data),
keeping concurrent versions for the application to merge, or **CRDTs**,
data types whose merge is commutative, associative and idempotent, so
replicas that have seen the same updates converge. Convergence is not the
same as preserving an invariant: a CRDT counter cannot by itself guarantee
that a balance stays non-negative.

### Quorums

With N replicas, if W + R > N then any completed write's set and any read
set share a replica. That is only an overlap property. Concurrent and
failed writes, sloppy quorums and membership changes all need more. See
[`quorum`](quorum) and [design 1](DESIGNS.md#1-sharded-key-value-store-place-see-agree-retry).

---

## 7. Partitioning

Replication copies data; **partitioning** (sharding) splits it.

| Scheme | Good for | Risk |
|---|---|---|
| Key range | range scans | sequential keys create a hot last shard |
| Hash of key | spreading many keys | range queries touch every shard |
| [Consistent hashing](hashring) | membership changes moving little data | hot keys remain hot |
| Directory / lookup table | arbitrary placement and migration | the directory must be available and consistent |

Choose the partition key from the **access paths and invariants**. Data
that must change atomically is simplest in one partition. Moving a
partition under live traffic needs a copy, a catch-up phase, a fenced
cutover and a way back.

---

## 8. Consensus

Consensus lets a set of nodes agree on a value, or on a log of values,
despite failures.

- **Agreement**: correct nodes do not decide differently.
- **Validity**: the decision was proposed by someone.
- **Termination**: correct nodes eventually decide.

Agreement and validity are **safety** properties (nothing bad happens).
Termination is **liveness** (something good eventually happens).

The **FLP result** shows that in a fully asynchronous system, no
deterministic consensus protocol can guarantee termination if even one
process may crash. Practical protocols keep safety under any message
timing and rely on partial synchrony for progress. Randomized election
timeouts make repeated split votes unlikely.

### Majorities

Any two majorities of the same group intersect. To tolerate f crashed
voters you need 2f+1 voters.

| Voters | Majority | Crash failures tolerated |
|---|---|---|
| 3 | 2 | 1 |
| 4 | 3 | 1 |
| 5 | 3 | 2 |

A fourth voter adds cost but no extra fault tolerance. Placement matters:
five voters in one rack share its failure.

### Raft in brief

1. Time is divided into **terms**; each has at most one leader.
2. A node votes at most once per term, and only for a candidate whose log
   is at least as up to date as its own.
3. The leader replicates log entries; followers reject entries that do not
   follow a matching previous entry.
4. A leader commits an entry from its current term once a majority has
   stored it; earlier entries commit along with it.
5. Term, vote and log must be **persisted before replying**.

An old leader on the minority side of a partition may still believe it
leads, but cannot commit. Serving linearizable **reads** also needs care:
it must confirm that it is still leader (for example by contacting a
majority, or with a lease that depends on timing assumptions). See
[`raft`](raft), which models the core without persistence, snapshots or
membership change.

Use a proven implementation. Consensus orders a log; your state machine
must still apply it **deterministically** and deduplicate client retries.

---

## 9. Leases, locks and fencing

A lease is a lock with an expiry, so a crashed holder cannot keep it
forever. The danger:

```text
A acquires lease (token 33)
A pauses for longer than the lease
B acquires lease (token 34) and writes
A wakes, still believes it holds the lease, and writes   ← corruption
```

Checking the expiry just before writing does not help: the pause can
happen after the check. The protected resource must enforce a **fencing
token**: a number that increases with each grant, where writes carrying a
token older than the newest seen are rejected.

```sql
UPDATE job_state SET result = $1, fence = $2
WHERE job_id = $3 AND fence <= $2;
```

If the resource cannot check a token, the lock only reduces the chance of
conflict. That may be fine for avoiding duplicate work and not fine for
protecting correctness. [Leader election](election) has the same issue: a
leader is useful only if stale leaders are fenced or cannot get a quorum.

---

## 10. Delivery, atomic commit and workflows

| Delivery | Meaning | Failure behaviour |
|---|---|---|
| At most once | no redelivery | messages can be lost |
| At least once | redeliver until acknowledged, within retention | duplicates occur |
| Effectively once | at-least-once delivery plus deduplicated or idempotent effects | holds only within the boundary that enforces it |

Be suspicious of “exactly once” without a stated boundary. Some systems
provide it for their own reads and writes; an external side effect needs
its own protection.

**Two-phase commit** makes participants agree to commit or abort. Each
first durably promises it can commit; the coordinator then records the
decision. A participant that has voted yes cannot decide alone, so it
blocks, holding resources, if it cannot learn the outcome. Running the
coordinator on consensus reduces that exposure. [Sagas](saga) instead
commit step by step and compensate, giving up isolation between steps.

---

## 11. Keeping failure from spreading

| Mechanism | Purpose | Pitfall |
|---|---|---|
| Deadlines propagated downstream | stop work nobody awaits | resetting a full timeout at every hop |
| Exponential backoff with jitter | spread retries | retrying permanent errors |
| Retry budget | cap extra load | independent retries at every layer multiply |
| Circuit breaker | fail fast against a failing dependency | probes that all arrive at once |
| Load shedding and admission control | protect completed work | shedding after doing the expensive part |
| Bounded queues | make overload visible | stale work served after callers gave up |
| Bulkheads | isolate resources by class or tenant | too many tiny idle pools |

A **metastable failure** persists after its trigger is gone, typically
because retries or cache misses now keep the system overloaded. Recovery
may require shedding load until it falls below capacity.

---

## 12. Testing distributed behaviour

- Make time, randomness and the network **injectable** so a failing run
  can be replayed from a seed.
- Inject delay, loss, duplication, reordering, partitions (including
  one-way ones), crashes, restarts and slow disks.
- Check **invariants** over the recorded history, not just final state.
- Model-check subtle protocols (for example with TLA+) before and while
  implementing them.

Passing tests show the schedules exercised, not all schedules.

---

## Check your understanding

1. A payment call times out. List the possible states, and say what the
   client needs to retry safely.
2. Why does a six-node voting group tolerate no more crashes than five?
3. A cron job takes a 30-second lock and sometimes runs for 40. What must
   the database check?
4. Which session guarantee is broken when a user's new post disappears
   after a refresh?

## Further reading

- [In Search of an Understandable Consensus Algorithm (Raft)](https://raft.github.io/raft.pdf)
- [Time, Clocks, and the Ordering of Events](https://lamport.azurewebsites.net/pubs/time-clocks.pdf)
- [Jepsen: consistency models](https://jepsen.io/consistency)
- [CAP Twelve Years Later](https://www.infoq.com/articles/cap-twelve-years-later-how-the-rules-have-changed/)
- [How to do distributed locking](https://martin.kleppmann.com/2016/02/08/how-to-do-distributed-locking.html)
