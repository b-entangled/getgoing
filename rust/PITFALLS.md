# Rust pitfalls: what the compiler will not save you from

Safe Rust rules out data races and, given sound libraries, memory
corruption. It does not rule out panics, deadlocks, leaks, wrong
arithmetic or slow code. Each entry gives the trap and the fix. For the
underlying ideas see [fundamentals](FUNDAMENTALS.md) and
[advanced Rust](ADVANCED.md). The Go counterparts are in
[Go mistakes](../mistakes/README.md).

> **Verification note.** Snippets were checked by review, **not**
> compiled. Several are intentionally wrong.

---

## 1. Ownership and API design

### Cloning to silence the borrow checker

A `clone()` added to make an error disappear can copy large data on a hot
path, or create a second copy that silently diverges from the first. Ask
who should own the value. Cloning is fine when two independent owners are
really wanted, and cheap for `Arc`.

### Self-referential structs

A struct cannot easily hold both a `String` and a `&str` into it, because
moving the struct would need the reference to be updated. Store **indices
or ranges** instead, split owner and view into two types, or use shared
ownership.

### Graphs of references

Back-pointers fight the borrow rules, and `Rc` cycles leak. Common
alternatives are an arena (`Vec<Node>` with index handles, plus
generation numbers if slots are reused) or `Weak` for non-owning edges.

### Over-using lifetimes in long-lived types

A lifetime parameter spreads to everything that contains the struct. If
the value outlives the function that creates it, owning the data is often
the better design.

### `Deref` as inheritance

Implementing `Deref` to “inherit” another type's methods creates
surprising method resolution. Reserve it for smart-pointer-like types.

---

## 2. Panics hiding in ordinary code

| Code | Panics when | Safer choice |
|---|---|---|
| `v[i]` | out of range | `v.get(i)` |
| `&text[0..n]` | `n` is past the end or splits a UTF-8 character | `text.get(0..n)`, `char_indices` |
| `.unwrap()` / `.expect()` | `None` or `Err` | `?`, `match`, `let ... else` |
| `a / b`, `a % b` (integers) | `b == 0`, or `MIN / -1` | `checked_div`, `checked_rem` |
| `RefCell::borrow_mut` | already borrowed | `try_borrow_mut`, shorter borrows |
| `Instant - Duration` | result not representable | `checked_sub` |
| `v.remove(i)`, `split_at(i)` | out of range | check first |

`expect` is reasonable for a true invariant when the message says **why**
it holds. A server parsing untrusted input should not be able to panic on
it.

### Integer overflow depends on the build

With default Cargo profiles, overflow in `+ - *` **panics in debug builds
and wraps in release builds**. Tests can pass while production computes a
wrong value. State your intent with `checked_*`, `saturating_*`,
`wrapping_*` or `overflowing_*`, or enable `overflow-checks` in the
release profile.

### `as` converts silently

```rust
let a = 300_i32 as u8;      // 44: truncated
let b = -1_i32 as u32;      // 4294967295
let c = 3.9_f64 as i32;     // 3: truncates toward zero
let d = 1e20_f64 as i32;    // i32::MAX: saturates
let e = f64::NAN as i32;    // 0
```

Use `From` for lossless conversions and `TryFrom` when a value may not
fit.

---

## 3. Locks and shared state

### A guard that lives longer than you think

A temporary in the **scrutinee of a `match`** lives to the end of the
whole `match`:

```rust
// Deadlocks (or panics): the first guard is still alive in the arm.
match cache.lock().unwrap().get(&key).cloned() {
    Some(v) => v,
    None => {
        let v = load(key);
        cache.lock().unwrap().insert(key, v.clone());
        v
    }
}
```

Bind the result first, so the temporary guard ends with the `let`:

```rust
let cached = cache.lock().unwrap().get(&key).cloned();
```

The 2024 edition shortened some temporary scopes, notably an `if let`
scrutinee (dropped before the `else` block) and tail expressions in
blocks. It did **not** change `match`. Do not rely on memory for this:
give guards names and explicit scopes.

### `let _ = lock` releases immediately

```rust
let _ = mutex.lock().unwrap();        // unlocked at the end of this line
let _guard = mutex.lock().unwrap();   // held until the end of the scope
```

### Other locking traps

| Trap | Fix |
|---|---|
| Two locks taken in different orders | one global order, or one lock covering both |
| Re-locking a standard `Mutex` on the same thread | it deadlocks or panics; restructure |
| Recursive read of an `RwLock` while a writer waits | may deadlock; do not nest |
| Calling a callback or doing I/O while locked | copy out, unlock, then call |
| Check, unlock, then act | do both under one lock, or re-check |
| `unwrap` on a poisoned lock spreading panics | decide a policy: propagate, or recover only if invariants still hold |

Poisoning is advisory: it signals that a thread panicked while holding
the lock. It does not repair the data.

---

## 4. Async

### Blocking the executor

`std::thread::sleep`, synchronous file or network calls, heavy CPU work or
a long-held lock inside async code stall the worker thread and every task
queued on it. Use the runtime's timers and I/O, or `spawn_blocking`.
Blocking work already started through `spawn_blocking` cannot be aborted.

### Holding a guard across `.await`

With `std::sync::Mutex` the future usually becomes non-`Send`; where it
compiles, other tasks can block a worker waiting for a lock held by a
suspended task. Drop the guard first:

```rust
let snapshot = {
    let state = shared.lock().unwrap();
    state.snapshot()
};                       // guard dropped here
publish(snapshot).await;
```

An async-aware mutex permits holding across `.await`, but still
serializes everything behind slow I/O. A standard mutex is fine, and often
preferred, for short critical sections without `.await`.

### Futures do nothing until polled

```rust
send_metrics();          // async fn: this runs nothing (compiler warns)
send_metrics().await;    // runs it
```

### Accidentally sequential

```rust
// One after the other
let a = fetch(1).await;
let b = fetch(2).await;
// Concurrently, on the same task
let (a, b) = tokio::join!(fetch(1), fetch(2));
```

### Other async traps

| Trap | Consequence | Fix |
|---|---|---|
| Dropping a `JoinHandle` | task keeps running, its panic goes unobserved | keep it, or use a `JoinSet` |
| Unbounded channels or spawns | memory grows without limit under load | bounded channels, semaphore |
| A cancel-unsafe future in `select!` | bytes or messages silently lost | use a safe operation, or keep the future alive across iterations |
| Timeout dropping a half-done write | partial protocol frame | make a task own the writer, or discard the connection |
| Creating a runtime inside a runtime | panic from nested `block_on` | pass `.await` upward, or use `spawn_blocking` |

---

## 5. Leaks and resources

Leaking is **safe** in Rust. `mem::forget`, `Box::leak` and reference
cycles are all safe code, so never make `unsafe` soundness depend on a
destructor running.

- `Rc`/`Arc` cycles never reach a count of zero: use `Weak` for back
  edges.
- Destructors do not run on `process::exit`, on abort, or when the process
  is killed.
- `Drop` cannot return an error. Dropping a `BufWriter` flushes but
  **ignores failures**; call `flush` and check it. Durability additionally
  needs `File::sync_all`; see [durability](../concepts/DURABILITY.md).
- A panic while already unwinding from another panic aborts the process,
  so avoid panicking in `Drop`.

---

## 6. Collections, strings and ordering

| Trap | Detail |
|---|---|
| `HashMap` iteration order | unspecified and typically differs between runs; sort or use `BTreeMap` |
| Mutating a key through interior mutability | corrupts map or set invariants |
| `Eq` and `Hash` disagree | equal keys must hash equally, or lookups fail |
| `s.len()` as “number of characters” | it is bytes; `chars().count()` counts scalar values, not graphemes |
| Sorting floats | `f64` is not `Ord`; use `sort_by(\|a, b\| a.total_cmp(b))` |
| Inconsistent `Ord` implementation | wrong results, and sorting may panic |
| `Vec::drain` or `truncate` expected to free memory | capacity stays; `shrink_to_fit` if it matters |
| `collect()` just to iterate again | an unnecessary allocation |

---

## 7. Unsafe and FFI

| Trap | Why it is wrong | Fix |
|---|---|---|
| “It works in tests, so it is sound” | UB can appear with new optimizations or callers | argue the invariants; run Miri on tests |
| `transmute` between default-layout types | layout is not guaranteed | convert field by field, or specify `repr` |
| `Vec::set_len` before initializing | exposes uninitialized elements | write through spare capacity first |
| `CString::new(s)?.as_ptr()` stored for later | the temporary `CString` is freed, leaving a dangling pointer | bind the `CString` to a variable that outlives the use |
| Freeing C memory with Rust, or the reverse | allocators differ | provide a matching free function |
| `&mut` to a `static mut` | easily creates aliasing | atomics, locks, `OnceLock` |
| `unsafe impl Send` to quiet an error | may introduce a data race | prove the synchronization, or redesign |

```rust
// WRONG: `ptr` dangles after this statement.
let ptr = CString::new("hello").unwrap().as_ptr();

// Right
let owned = CString::new("hello").unwrap();
let ptr = owned.as_ptr();   // valid while `owned` lives
```

---

## 8. Cargo, dependencies and builds

- **Benchmarking a debug build** can be many times slower and says nothing
  about production.
- **Feature unification** means a feature enabled by any dependency is on
  for all users of that crate in the build.
- **Build scripts and procedural macros run code on your machine** at
  build time. Review dependencies; tools such as `cargo audit` and
  `cargo deny` check advisories and policy.
- `cargo update` changes resolved versions; review the lockfile diff.
- Duplicate major versions of a crate produce confusing “expected type X,
  found type X” errors; inspect with `cargo tree -d`.

---

## 9. Review checklist

- Can untrusted input reach an `unwrap`, an index, a slice or unchecked
  arithmetic?
- Is every queue, channel, cache and task set bounded?
- Is any lock guard alive across I/O, a callback or `.await`?
- What happens if each `.await` is the last line that ever runs?
- Are write and flush errors checked before success is reported?
- Does each `unsafe` block have an argument that survives panics and
  hostile safe callers?
- Do `cargo clippy` and tests pass for every supported feature set?

Useful Clippy lints are off by default; consider
`clippy::unwrap_used`, `clippy::indexing_slicing`,
`clippy::undocumented_unsafe_blocks` and
`clippy::cast_possible_truncation` where they fit your code.

---

## Check your understanding

1. Why can a counter be correct in every test and wrong in production?
2. Why does the `match` cache example deadlock while the `let` version
   does not?
3. A request handler times out a future with a timer. What state might it
   leave behind?
4. Why must `unsafe` code not rely on `Drop` for soundness?

## Further reading

- [Rust Reference: temporary scopes](https://doc.rust-lang.org/stable/reference/destructors.html#temporary-scopes)
- [Edition guide: Rust 2024](https://doc.rust-lang.org/stable/edition-guide/rust-2024/)
- [Tokio: shared state](https://tokio.rs/tokio/tutorial/shared-state)
- [Clippy lint list](https://rust-lang.github.io/rust-clippy/master/)
