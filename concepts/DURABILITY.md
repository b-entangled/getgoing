# Durability and crash consistency

“The write succeeded” can mean several different things. This guide
builds up what each one promises, how to update data so that a crash
cannot leave it half-changed, and how to test the claim. It underlies the
[write-ahead log](../sdesign/wal), [database internals](../database/README.md#8-fsync-and-the-durability-contract-)
and [Linux filesystems](../linux/README.md#11-filesystems-and-crash-consistency).

---

## 1. Where a write is

```text
program buffer (bufio)         lost if the process exits without flushing
   ↓ write(2)
kernel page cache              survives a process crash; lost on power loss or kernel crash
   ↓ writeback / fsync
device volatile cache          lost on power loss unless protected or flushed
   ↓ cache flush / FUA
persistent media               survives power loss; not device destruction
```

| What returned | Survives process crash | Survives power loss on this machine | Survives losing the machine |
|---|---|---|---|
| `bufio.Writer.Write` | no (until flushed) | no | no |
| `os.File.Write` | yes | not guaranteed | no |
| `File.Sync` (honest stack) | yes | yes, for that file's data and metadata | no |
| Synchronous replication to independent machines | yes | depends on what replicas persisted | yes, if replicas are in separate failure domains |

Durability is always a statement about **which failures** are survived.
Name them.

---

## 2. Atomicity, durability and ordering are different

- **Atomic**: observers see all of a change or none of it.
- **Durable**: once acknowledged, it survives the named failures.
- **Ordered**: change A is persisted before change B.

A single `write` call is **not** atomic across a crash. A multi-block
write can be *torn*: some parts reach media and others do not. Without a
sync between them, the system may also persist later writes before
earlier ones.

---

## 3. Replacing a whole file safely

For a small file that is rewritten in full, such as configuration or a
snapshot:

1. Create a temporary file **in the same directory** (`rename` is only
   atomic within a filesystem).
2. Write all the data.
3. `Sync` the temporary file.
4. `Close` it and check the error.
5. `Rename` it over the target.
6. `Sync` the **directory**, so the new name is durable.

```go
func replaceFile(path string, data []byte, perm os.FileMode) (err error) {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			tmp.Close() // harmless if already closed
			os.Remove(tmp.Name())
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	committed = true

	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync() // an error here: replaced, but maybe not durably
}
```

This is a Linux (POSIX-style) recipe. Directory syncing and rename
semantics differ on other systems, Windows in particular. A production
version also considers ownership, extended attributes, symlinks and
leftover temporary files. A crash may leave the old file or the new one,
which is the point: never a mixture.

---

## 4. Write-ahead logging

Rewriting a large data set for every change is too expensive. A
**write-ahead log** records the intended change first:

```text
1. append a record describing the change
2. sync the log            ← the commit point
3. acknowledge
4. apply to the main data structure, later
5. checkpoint, then discard log that is no longer needed
```

The rule is that the log describing a change must be durable **before**
the changed data page is allowed to overwrite its old version.

### Recovery

After a crash, replay the log from the last checkpoint. Replay must be
safe to repeat, because recovery can itself crash. Common techniques:

- records that set a value rather than increment it;
- a log sequence number (LSN) stored with each page, so already-applied
  records are skipped;
- transaction commit records, so uncommitted work is ignored or undone.

### Framing and torn tails

Each record needs a boundary and an integrity check:

```text
[ length: 4 bytes ][ CRC-32 of payload: 4 bytes ][ payload ]
```

This repository's [`wal`](../sdesign/wal) uses that format. On open it
keeps the longest valid prefix and truncates at the first bad frame. Its
limits are instructive:

| Limit | What production logs commonly do |
|---|---|
| Corruption in the middle looks like a torn tail, so everything after it is discarded | split into segments, track the durable position, and fail loudly on damage before it |
| The checksum covers the payload, not the length | checksum the header too, to reject a bad length before trusting it |
| A zero-filled region parses as a valid empty record (length 0, CRC 0) | require non-zero length, a magic number or a checksum seeded with the position |
| A failed partial `write` leaves a bad frame that later appends follow | poison the log after any write or sync error |
| Creating the file does not sync the directory | sync the directory when creating or rotating segments |
| One mutex, and the caller decides when to sync | group commit |

The first point also means the later records would be silently lost, even
if they had been synced and acknowledged.

### Replay must not disturb appending

A log with one file offset for reading and writing must restore the
append position after replay, **including when replay stops early**.
Otherwise the next append overwrites existing records. This repository's
log had that bug; `TestAppendAfterAbortedReplayKeepsEveryRecord` now
guards against it. The general lesson: test error paths of recovery code,
then keep using the object afterwards.

---

## 5. When `fsync` fails

Treat a failed `fsync` as **unknown, probably lost**. Depending on kernel
version and filesystem, the failed dirty pages may be marked clean, so a
second `fsync` can report success without the data ever reaching storage.
PostgreSQL changed its behaviour in 2018–2019 to crash and recover from
its WAL after such failures.

Safe responses:

1. do not acknowledge;
2. stop using that file or log instance;
3. recover from what can be read back from durable state, or fail over to
   a healthy replica;
4. alert, because the storage is suspect.

Errors can surface late. `write` may succeed while the disk is already
full or failing, with the error appearing at `Sync` or `Close`, especially
on network filesystems. Check both.

---

## 6. Group commit

A sync is slow compared with an append. Committing one record per sync
caps throughput near the number of syncs per second. **Group commit** lets
many waiting writers share one sync:

```text
writers append → one leader calls Sync → all writers covered by it are released
writers arriving during that sync → form the next batch
```

At a 2 ms sync, one writer gets about 500 commits per second. If 100
waiting writers share each sync, the ceiling is about 50,000 per second
before other limits. Acknowledge a writer only after a sync that **started
after** its append completed.

| Policy | Loss window after power failure | Cost |
|---|---|---|
| Sync before each acknowledgement (individually or grouped) | no acknowledged writes, on an honest stack | latency of a sync |
| Sync every interval | up to about that interval, longer if syncs stall | low |
| Leave it to the OS | unbounded by your application | lowest |

---

## 7. Beyond one machine

Replication protects against losing a machine, and its guarantee depends
on **what is acknowledged when**:

- *Asynchronous*: acknowledged before replicas have it; failover can lose
  recent writes.
- *Synchronous / quorum*: acknowledged after the required replicas confirm.
  Ask whether “confirm” means received, written or synced.
- Consensus protocols such as [Raft](../distributed/raft) require
  persistent state before replies. The in-memory model in this repository
  does not persist anything.

Replication is not a backup: it faithfully copies deletions, bugs and
logical corruption. Keep independent, restorable, access-separated backups
and **rehearse restores**. State the recovery point objective (how much
data may be lost) and recovery time objective (how long recovery may
take).

---

## 8. Testing crash safety

Killing a process tests only process-crash safety, because the page cache
survives. To test stronger claims:

| Method | Exercises |
|---|---|
| Truncate or corrupt the file at every byte offset | parser and recovery robustness |
| Inject errors from write, sync, rename and directory sync | error handling |
| Kill at named points, then recover and check invariants | process crash windows |
| Fault-injecting block devices (such as Linux `dm-log-writes` or `dm-flakey`) | lost and reordered writes |
| Real power-cut testing on the target hardware | the device's flush honesty |

State invariants before testing, for example: *every acknowledged record
is replayed exactly once, in order, and no unacknowledged partial record
is ever returned.*

---

## Check your understanding

1. A service appends to a log and replies “saved” without calling `Sync`.
   Which failures does the reply cover?
2. Why is a directory sync needed after `rename`?
3. A `Sync` returns an error, and a retry returns nil. Is the data safe?
4. Your recovery test only uses `kill -9`. What has it not tested?

## Further reading

- [`fsync(2)` manual page](https://man7.org/linux/man-pages/man2/fsync.2.html)
- [PostgreSQL: reliability and the write-ahead log](https://www.postgresql.org/docs/current/wal.html)
- [PostgreSQL wiki: fsync errors](https://wiki.postgresql.org/wiki/Fsync_Errors)
- [Files are hard](https://danluu.com/file-consistency/)
- [Linux disk management](../linux/DISK.md)
