# Application designs (three common product flows)

Three walkthroughs compose database indexes, transactions, asynchronous
workers and read models into features that must remain useful at scale. They
are starting designs, not one-size-fits-all infrastructure prescriptions;
the workload and freshness contract determine which parts are necessary.

---

## 1. Username availability and safe account creation

**Problem.** Answer availability quickly for a large user table, avoid a full
scan, and ensure two simultaneous signups cannot claim the same canonical
name.

**Path.**

```text
input → validate + canonicalize → indexed lookup → advisory response
signup → INSERT canonical key → unique constraint arbitrates race → account
cache/replica → optional hint only; never the reservation authority
```

**Walkthrough.**

1. Define canonicalization as part of the identity contract. Decide case
   sensitivity, Unicode normalization, allowed characters, reserved names
   and whether visually confusable characters are accepted. Version this
   policy if it may change.
2. Store the canonical key in a non-null column with a unique index. Store
   the user-facing display form separately when needed. The index performs
   a point lookup; row count does not turn the operation into a linear scan.
3. For the “is this free?” UI request, query the authoritative primary or
   accept explicitly stale answers from a cache/read replica. Return an
   availability hint, not a lease.
4. At signup, attempt the insert directly. The unique constraint serializes
   conflicting claims and exactly one succeeds. Map the duplicate-key
   result to a stable API error.
5. If signup also creates profile rows or reservations, place them in one
   transaction. For external side effects (welcome email), insert an outbox
   event in that transaction and deliver it asynchronously.

**Failure story.** Two clients both see available, then race to insert: one
wins and one gets the unique-constraint error. This is the expected path, not
a reason to add an application mutex. A stale cache may show a taken name as
free; the attempted insert still rejects it. If the name is reserved by a
different shard without a global constraint, both shards can accept it—so
the uniqueness owner must be explicit before sharding the user table.

**Watch-outs.**

- Never treat a “free” check as a durable reservation.
- Ensure every write path, admin tool and import uses the same canonical key.
- Do not use a Bloom filter as the final authority: false positives and
  concurrent changes require a database check regardless.
- Measure index size and insert contention; uniqueness is cheap per lookup,
  but the index is updated on every account creation or rename.

---

## 2. Posts, comments and a home timeline

**Problem.** Store a high rate of new posts/comments, fetch bounded recent
pages, and build a useful timeline despite a skewed follower graph.

**Path.**

```text
create post → DB transaction(posts + outbox) → ack
                          ↓
                 feed delivery workers → inbox rows (idempotent)
timeline read → inbox page + large-author recent posts → merge → response
comments read → index(post_id, created_at, id) → keyset page
counts → derived aggregate, repaired/rebuilt from canonical rows
```

**Walkthrough.**

1. Treat posts and comments as canonical records. Give comments a stable ID
   and timestamp; index comments by `(post_id, created_at DESC, id DESC)`.
   Return a bounded page using the last row as the next cursor.
2. Decide whether the product needs a following feed, a profile page, or
   both. A profile page can read the author's post index directly. A feed
   has a graph-dependent cost and usually needs a separate read strategy.
3. For a moderate follow list/read volume, fetch recent posts from followed
   authors and merge-sort a bounded candidate set. If the read cost is too
   high, create inbox/feed entries asynchronously when ordinary accounts
   publish.
4. Keep post creation independent from delivery. Commit the post plus an
   outbox event atomically; workers fan out with a unique `(recipient,
   post_id)` key so retries do not duplicate entries.
5. Use a hybrid for high-follower accounts: do not write millions of inbox
   rows synchronously. Merge recent posts from those accounts at read time
   or use a separately bounded fan-out service.
6. Store a feed cursor and query only a page. Use deterministic tie-breaking
   and document whether new posts can appear ahead of the current cursor.
7. Keep comment rows canonical. A displayed comment count can be a
   transactionally maintained count, an asynchronously updated projection,
   or a cached approximation depending on the required freshness.

**Failure story.** A worker crashes after writing an inbox row but before
acknowledging its event: the event is delivered again, and the unique key
makes the second write harmless. A celebrity post produces an enormous
fan-out: bounded worker queues and the hybrid path keep it from consuming
all write capacity. A stale count differs briefly from the comment table;
reconciliation repairs it because the source rows remain canonical.

**Watch-outs.**

- Keyset pagination beats deep offsets for long histories.
- Avoid one comment/count query per post; batch or join bounded data.
- Inbox fan-out amplifies writes and storage; profile traffic and feed reads
  before choosing it.
- A single counter row can be a hot lock. Shard or asynchronously aggregate
  only if the consistency contract allows it.
- Enforce per-request limits and authorization when loading comments or
  feeds; never expose a raw unbounded history endpoint.

---

## 3. Product search with current price and inventory

**Problem.** Retrieve relevant products quickly from a large catalog while
keeping checkout decisions grounded in authoritative price and stock.

**Path.**

```text
catalog write → DB transaction(product + outbox) → ack
                                             ↓
                                   index consumer → search index
search request → text + filters → bounded ranked IDs → hydrate display data
checkout → authoritative price + conditional inventory reservation
```

**Walkthrough.**

1. Keep product and inventory state in the authoritative store. Define the
   search document separately: searchable text, category/brand, visibility,
   sort fields and facets. Avoid indexing fields the query never uses.
2. Commit a product update and outbox event together. Consumers apply events
   idempotently and only move document versions forward, so a delayed
   delivery cannot roll the index back.
3. Query the search index for a bounded number of ranked product IDs. Apply
   tenant/visibility filters before returning results. Use search cursors
   for deep navigation; cap query complexity and response size.
4. Hydrate current display fields as required. For “add to cart” or
   checkout, read current price and reserve stock using an atomic database
   operation/transaction. A search result can become stale between search
   and click.
5. Expose index lag and failed-event counts. Provide a full rebuild from
   canonical product data, throttled so it does not overwhelm live reads.

**Failure story.** The product update commits but the index worker is down:
the outbox retains intent, and search catches up after recovery. A product
is unpublished while an old result remains briefly: the final product
visibility/checkout path checks authoritative state, and the tombstone event
removes the search document. Two shoppers race on the last unit: search may
show one, but only an atomic reservation lets one purchase succeed.

**Watch-outs.**

- Search is a discovery system, not the source of truth for checkout.
- Indexing must handle deletes, retries, out-of-order events and rebuilds.
- Track lag in seconds/events, search p99, rejected expensive queries and
  rebuild progress.
- Do not use `LIKE '%term%'` over every product as the long-term relevance
  engine; match the index to the needed semantics.

---

## Shared design rules

1. **Keep a clear source of truth.** Caches, feeds, counters and search
   documents are read models unless the design explicitly gives them
   authority.
2. **Make races ordinary.** Constraints, conditional writes and idempotency
   keys handle concurrency; a prior read cannot guarantee a future write.
3. **Bound work at every edge.** Page size, query complexity, queue depth,
   retries, concurrency and export size all need explicit limits.
4. **Design for skew.** Capacity is often set by a hot key or celebrity, not
   the average account. Identify the special path before it becomes an
   outage.
5. **Watch freshness and lag.** Async pipelines need a lag objective,
   retry/dead-letter visibility and a repair/rebuild mechanism.
6. **Start with evidence.** Index, measure and load-test the simplest design
   that meets the SLO before adding a distributed system.
