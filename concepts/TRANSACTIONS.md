# Transactions and isolation, anomaly by anomaly

A transaction groups reads and writes into one unit. **Isolation** decides
what concurrent transactions may observe of each other, and getting it
wrong produces bugs that appear only under load. This guide shows each
anomaly as a timeline, then how to prevent it. For the storage mechanics
see [database internals](../database/README.md#11-transactions-wal-for-atomicity-mvcc-for-readers).

SQL below is PostgreSQL unless noted. Behaviour differs between engines
and versions, so confirm it against the documentation for yours.

---

## 1. ACID, precisely

| Property | Promise | Not promised |
|---|---|---|
| Atomicity | all of the transaction's changes take effect, or none | that external effects such as e-mails are undone |
| Consistency | declared constraints hold at commit | business rules you never declared or enforced |
| Isolation | concurrent execution is limited to the anomalies the level permits | serial behaviour, unless the level is serializable |
| Durability | committed changes survive the configured failures | survival of failures outside that [configuration](DURABILITY.md) |

“Consistency” in ACID is unrelated to consistency models such as
linearizability in [distributed systems](../distributed/FUNDAMENTALS.md#4-consistency-models).

---

## 2. The anomalies

### Dirty read

Reading data another transaction has not committed. PostgreSQL never
allows it, even at `READ UNCOMMITTED`.

### Non-repeatable read

```text
T1: SELECT balance FROM accounts WHERE id = 1;   -- 100
T2: UPDATE accounts SET balance = 50 WHERE id = 1; COMMIT;
T1: SELECT balance FROM accounts WHERE id = 1;   -- 50 at read committed
```

### Phantom

The same *predicate* query returns a different set of rows because another
transaction inserted or deleted a matching row.

### Read skew

T1 reads two related rows at different moments and sees a state that never
existed, such as money missing during a transfer. A single transaction
snapshot prevents it.

### Lost update

```text
T1: SELECT stock FROM items WHERE id = 7;        -- 10
T2: SELECT stock FROM items WHERE id = 7;        -- 10
T1: UPDATE items SET stock = 9 WHERE id = 7; COMMIT;
T2: UPDATE items SET stock = 9 WHERE id = 7; COMMIT;   -- two sales, one decrement
```

The application computed a new value from a stale read.

### Write skew

Rule: at least one doctor must stay on call.

```text
T1: SELECT count(*) FROM doctors WHERE on_call;  -- 2
T2: SELECT count(*) FROM doctors WHERE on_call;  -- 2
T1: UPDATE doctors SET on_call = false WHERE name = 'a';
T2: UPDATE doctors SET on_call = false WHERE name = 'b';
both COMMIT                                      -- 0 on call
```

Each transaction wrote a **different** row, so there is no write conflict,
yet the decision each made was invalidated by the other. Snapshot
isolation permits this. The same shape causes double-booked rooms and
overdrawn shared limits.

---

## 3. What PostgreSQL's levels do

| Level | Snapshot taken | Lost update (read then write) | Write skew |
|---|---|---|---|
| Read committed (default) | per statement | possible | possible |
| Repeatable read (snapshot isolation) | at the first query of the transaction | the later writer gets a serialization error | possible |
| Serializable (SSI) | as repeatable read, plus dependency tracking | prevented by an error | prevented by an error |

PostgreSQL's repeatable read also prevents phantoms within its snapshot.
MySQL InnoDB uses the same level names with different behaviour: its
default is repeatable read, plain `SELECT`s read a snapshot, while locking
reads and updates see the latest committed rows. Do not carry assumptions
across engines.

**Serializable** guarantees that committed transactions are equivalent to
some one-at-a-time order. It achieves this partly by **aborting** some of
them, so the application must retry. The guarantee covers transactions
that are themselves serializable; a weaker-level writer can still violate
the invariant.

---

## 4. Preventing lost updates

Choose the simplest tool that states the invariant.

**1. Let one statement do it.**

```sql
UPDATE items SET stock = stock - 1
WHERE id = $1 AND stock >= 1;
-- rows affected = 0 means sold out (or no such item)
```

In PostgreSQL at read committed, a concurrent update waits for the first
and then re-checks the `WHERE` clause against the new row version.

**2. Lock before reading.**

```sql
BEGIN;
SELECT stock FROM items WHERE id = $1 FOR UPDATE;
-- decide in application code
UPDATE items SET stock = $2 WHERE id = $1;
COMMIT;
```

Keep it short and never wait for a user or a remote service while holding
the lock.

**3. Compare a version (optimistic concurrency).**

```sql
UPDATE documents SET body = $1, version = version + 1
WHERE id = $2 AND version = $3;
-- rows affected = 0 means someone else changed it: reload and decide
```

This also works across separate requests, such as an edit form open for
ten minutes, where holding a database lock would be wrong.

---

## 5. Preventing write skew

`FOR UPDATE` locks only rows that the query **returns**. It cannot lock a
row that does not exist yet.

| Technique | Example | Note |
|---|---|---|
| Declarative constraint | `UNIQUE (room_id, slot)`; an exclusion constraint for overlapping ranges | best when the rule can be expressed; holds for every writer |
| Serializable isolation | run all involved transactions serializably | general; requires retries |
| Lock the rows the decision reads | `SELECT ... FROM doctors WHERE on_call FOR UPDATE` | only if the conflict involves existing rows |
| Materialize the conflict | lock one parent row, such as the shift, before deciding | every writer must follow the protocol |

```sql
CREATE EXTENSION IF NOT EXISTS btree_gist;
CREATE TABLE bookings (
    room_id bigint    NOT NULL,
    during  tstzrange NOT NULL,
    EXCLUDE USING gist (room_id WITH =, during WITH &&)
);
```

---

## 6. Locks and deadlocks

```text
T1 locks row A            T2 locks row B
T1 waits for row B        T2 waits for row A      → cycle
```

The database detects the cycle and aborts a transaction. To make
deadlocks rare: lock in a consistent order (for a transfer, by account
ID), keep transactions short, index the predicates of locking statements
so they touch fewer rows, and set `lock_timeout` and `statement_timeout`.
Retry is still required.

---

## 7. Retrying correctly in Go

Retry the **whole transaction**, including every read and decision. Retry
only errors that mean it was rolled back and may succeed again; in
PostgreSQL these are SQLSTATE `40001` (serialization failure) and `40P01`
(deadlock).

```go
// retryable is driver specific: inspect the error's SQLSTATE.
func inTx(ctx context.Context, db *sql.DB, fn func(*sql.Tx) error) error {
	const attempts = 5
	var err error
	for i := range attempts {
		if err = runOnce(ctx, db, fn); err == nil || !retryable(err) {
			return err
		}
		backoff := time.Duration(rand.Int64N(int64(10*time.Millisecond) << i))
		select {
		case <-time.After(backoff):
		case <-ctx.Done():
			return errors.Join(ctx.Err(), err)
		}
	}
	return fmt.Errorf("transaction failed after %d attempts: %w", attempts, err)
}

func runOnce(ctx context.Context, db *sql.DB, fn func(*sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return err
	}
	defer tx.Rollback() // returns sql.ErrTxDone after a commit; safe to ignore
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit() // serialization failures can surface here
}
```

- `fn` must have no external side effects, because it can run many times.
- Use only `tx` inside `fn`. A query on `db` runs outside the transaction,
  and can deadlock the pool when every connection is already held.
- If the context passed to `BeginTx` is cancelled, `database/sql` rolls
  the transaction back.
- If the connection fails **during `Commit`**, the outcome is unknown: the
  server may have committed before the reply was lost. Do not blindly
  retry. Look up a client-supplied unique request ID.

### Idempotency in the same transaction

```sql
BEGIN;
INSERT INTO processed_requests (request_id) VALUES ($1)
ON CONFLICT DO NOTHING;
-- zero rows inserted: already done, read and return the earlier result
UPDATE accounts SET balance = balance - $2 WHERE id = $3;
COMMIT;
```

Because the key and the effect commit together, there is no window where
one exists without the other. Define how long keys are kept.

---

## 8. Across systems

A database transaction does not cover a message broker, cache or remote
API. “Commit, then publish” loses the message if the process dies between
them; “publish, then commit” can announce something that never happened.

| Pattern | Idea | Cost |
|---|---|---|
| Transactional outbox | write the event to a table in the same transaction; a relay publishes it | at-least-once publishing, so consumers deduplicate |
| Inbox / dedup table | consumer records message IDs with its effect | storage and retention |
| [Saga](../distributed/saga) | a chain of local transactions with compensations | intermediate states are visible; compensations can fail |
| Two-phase commit | participants prepare, then a coordinator decides | prepared participants hold locks and can block while the decision is unavailable |

---

## Check your understanding

1. Two requests each check that a username is free, then insert it. Which
   mechanism, other than raising the isolation level, makes this safe?
2. Why does snapshot isolation not prevent the on-call example?
3. `Commit` returned a network error. What do you tell the caller?
4. Why must the retry loop re-run the reads, not just the writes?

## Further reading

- [PostgreSQL: transaction isolation](https://www.postgresql.org/docs/current/transaction-iso.html)
- [PostgreSQL: explicit locking](https://www.postgresql.org/docs/current/explicit-locking.html)
- [MySQL: InnoDB transaction isolation levels](https://dev.mysql.com/doc/refman/8.4/en/innodb-transaction-isolation-levels.html)
- [A Critique of ANSI SQL Isolation Levels](https://www.microsoft.com/en-us/research/publication/a-critique-of-ansi-sql-isolation-levels/)
- [Go: executing transactions](https://go.dev/doc/database/execute-transactions)
