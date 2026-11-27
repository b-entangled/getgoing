# Advanced Rust: types, memory, concurrency, async and unsafe

This guide assumes [Rust fundamentals](FUNDAMENTALS.md). It covers the
concepts you need to design libraries, write concurrent systems and
review `unsafe` code. See also [pitfalls](PITFALLS.md).

> **Verification note.** The examples target the 2024 edition and were
> checked by review, **not** compiled or run under Miri. Treat the
> `unsafe` and lock-free examples as teaching material, not as audited
> code.

---

## 1. The trait system at full strength

### Associated types or generic parameters?

| Form | Implementations per type | Use when |
|---|---|---|
| `trait Iterator { type Item; }` | one | the implementer determines the type |
| `trait From<T>` | one per `T` | the same type works with many |

### Blanket and conditional implementations

```rust
trait Shout {
    fn shout(&self) -> String;
}

impl<T: std::fmt::Display> Shout for T {
    fn shout(&self) -> String { self.to_string().to_uppercase() }
}
```

A published blanket implementation is a strong commitment: it can prevent
you and downstream crates from writing more specific implementations, and
adding one later can be a breaking change.

### Generic associated types

A generic associated type (GAT) can depend on a lifetime chosen per call.
It expresses a *lending* iterator, whose item borrows the iterator itself:

```rust
trait Lending {
    type Item<'a> where Self: 'a;
    fn next<'a>(&'a mut self) -> Option<Self::Item<'a>>;
}
```

The standard `Iterator` cannot express this, which is why its items may
all be held at once.

### Higher-ranked bounds

`for<'a>` means “for every lifetime”, needed when a callback must accept
references the caller of your function never sees:

```rust
fn apply<F>(f: F) -> usize
where
    F: for<'a> Fn(&'a str) -> &'a str,
{
    let local = String::from("  hi  ");
    f(&local).len()
}
```

### Sealed traits and typestate

A **sealed** trait has a supertrait that outsiders cannot name, so only
your crate implements it and you may add methods later. **Typestate**
encodes a protocol in types so that wrong call orders do not compile:

```rust
use std::marker::PhantomData;

pub struct Closed;
pub struct Open;

pub struct Conn<S> { fd: i32, _state: PhantomData<S> }

impl Conn<Closed> {
    pub fn open(self) -> Conn<Open> {
        Conn { fd: self.fd, _state: PhantomData }
    }
}

impl Conn<Open> {
    pub fn send(&self, _bytes: &[u8]) { /* only reachable when open */ }
}
```

Use it where misuse is costly. It makes storing “a connection in some
state” harder; an enum is better when state is decided at run time.

---

## 2. Memory layout

| Representation | Guarantees |
|---|---|
| default | fields may be reordered; do not rely on offsets |
| `#[repr(C)]` | C-compatible field order and padding rules |
| `#[repr(transparent)]` | same layout and ABI as the single non-zero-sized field |
| `#[repr(u8)]` on an enum | fixes the discriminant type |
| `#[repr(packed)]` | removes padding; referencing a misaligned field is an error |

- **Zero-sized types** such as `()` and `PhantomData<T>` occupy no memory.
- **Dynamically sized types** such as `[T]`, `str` and `dyn Trait` have no
  compile-time size. A pointer to one is *wide*: pointer plus length, or
  pointer plus vtable.
- `std::mem::size_of`, `align_of` and `offset_of!` report the layout of
  one build. That is not a stability promise.
- A large `enum` is as big as its largest variant plus any tag. Box a rare
  large variant if measurements show it matters.

---

## 3. Variance, `PhantomData` and drop check

**Variance** says how subtyping of lifetimes carries through a type
constructor. A longer lifetime is a subtype of a shorter one.

| Type | In `'a` | In `T` |
|---|---|---|
| `&'a T` | covariant | covariant |
| `&'a mut T` | covariant | **invariant** |
| `Cell<T>` | — | **invariant** |
| `fn(T) -> U` | — | contravariant in `T`, covariant in `U` |

Why `&mut T` must be invariant in `T`: if a `&mut Vec<&'static str>` could
be used as a `&mut Vec<&'short str>`, you could push a short-lived
reference into a vector whose owner believes every element is `'static`.

When a type holds raw pointers, the compiler cannot infer what it
logically owns or borrows. `PhantomData` tells it:

| Marker | Says |
|---|---|
| `PhantomData<T>` | acts as if it owns a `T`: covariant; auto traits follow `T` |
| `PhantomData<&'a T>` | borrows a `T` for `'a` |
| `PhantomData<fn(T)>` | contravariant in `T` |
| `PhantomData<*mut T>` | invariant, and not `Send` or `Sync` |

**Drop check** ensures that data a destructor might touch is still alive
when it runs. It is why implementing `Drop` can make previously accepted
code fail to borrow-check.

---

## 4. Concurrency beyond the basics

### `Send` and `Sync`

| Type | `Send` | `Sync` | Reason |
|---|---|---|---|
| `i32`, `String` | yes | yes | no unsynchronized shared mutation |
| `Rc<T>` | no | no | non-atomic reference count |
| `Cell<T>` (with `T: Send`) | yes | no | unsynchronized interior mutation |
| `Arc<T>` | if `T: Send + Sync` | if `T: Send + Sync` | any owner can reach and may drop `T` |
| `Mutex<T>` (with `T: Send`) | yes | yes | the lock serializes access |
| `MutexGuard<'_, T>` | no | if `T: Sync` | must be released on the locking thread |

`T: Sync` is equivalent to `&T: Send`.

### Scoped threads

Scoped threads may borrow local data because the scope waits for them:

```rust
fn sum_halves(data: &[u64]) -> u64 {
    let (left, right) = data.split_at(data.len() / 2);
    std::thread::scope(|s| {
        let a = s.spawn(|| left.iter().sum::<u64>());
        let b = s.spawn(|| right.iter().sum::<u64>());
        a.join().unwrap() + b.join().unwrap()
    })
}
```

### One-time initialization

`std::sync::OnceLock` and `LazyLock` replace most uses of `static mut` and
many uses of external lazy-initialization crates.

### Atomics and memory ordering

Atomicity says one operation cannot be torn. **Ordering** says what other
memory effects become visible around it. Rust uses the C++20 model.

| Ordering | Guarantee | Typical use |
|---|---|---|
| `Relaxed` | atomic; a single modification order per variable; no ordering of other memory | statistics counters |
| `Release` (store) | earlier accesses in this thread cannot move after it | publishing data |
| `Acquire` (load) | later accesses cannot move before it | receiving published data |
| `AcqRel` | both, for read-modify-write | handing off ownership |
| `SeqCst` | acquire/release plus one total order over all `SeqCst` operations | when several atomics must be seen in one order |

A release store *synchronizes with* an acquire load that reads the value
it wrote:

```rust
use std::sync::atomic::{AtomicBool, AtomicU64, Ordering};

static DATA: AtomicU64 = AtomicU64::new(0);
static READY: AtomicBool = AtomicBool::new(false);

fn producer() {
    DATA.store(42, Ordering::Relaxed);
    READY.store(true, Ordering::Release);     // publish
}

fn consumer() -> Option<u64> {
    READY.load(Ordering::Acquire)             // subscribe
        .then(|| DATA.load(Ordering::Relaxed))
}
```

Rules of thumb: use a `Mutex` until measurements say otherwise. Testing on
x86-64 can hide missing ordering, because that hardware is stronger than
the language model; AArch64 may expose it, and the compiler may reorder on
either. Test lock-free code with `loom`, which explores interleavings, and
with Miri. `volatile` is for memory-mapped hardware and does not
synchronize threads.

---

## 5. Async internals

### The poll contract

```rust
use std::{future::Future, pin::Pin, task::{Context, Poll}};

struct YieldOnce { yielded: bool }

impl Future for YieldOnce {
    type Output = ();
    fn poll(mut self: Pin<&mut Self>, cx: &mut Context<'_>) -> Poll<()> {
        if self.yielded {
            Poll::Ready(())
        } else {
            self.yielded = true;
            cx.waker().wake_by_ref();   // without a wake, nobody polls again
            Poll::Pending
        }
    }
}
```

1. Returning `Pending` obliges the future to arrange a wake-up.
2. Keep the **latest** waker; a task can move between polls.
3. Spurious polls are allowed.
4. Do not poll a future again after `Ready` unless its type says so.
5. `poll` should return quickly.

### What the compiler generates

An `async fn` becomes a state machine whose variants hold whatever is live
across each `.await`. Consequences:

- A large local held across `.await` makes the future large.
- A non-`Send` value held across `.await` (an `Rc`, a standard
  `MutexGuard`) makes the whole future non-`Send`, so a multi-threaded
  executor cannot spawn it.
- Recursion needs indirection, such as boxing the recursive call.

### `Pin`

Some futures contain references into themselves. Moving one after it has
been polled would leave those dangling. `Pin<P>` promises that the pointee
will not move again unless its type is `Unpin` (most types are; compiler-
generated async futures are not). Use `Box::pin` or the `pin!` macro. Hand-
written pin projection is subtle; the `pin-project` family of crates
generates it safely.

### Async in traits and closures

`async fn` in traits has been stable since Rust 1.75, with limits: such a
trait is not dyn compatible, and a public trait cannot easily require the
returned future to be `Send`. Writing the method as
`fn run(&self) -> impl Future<Output = ()> + Send;` states that bound.
Async closures (`async || {}`) and the `AsyncFn` traits arrived in 1.85.

### Cancellation is dropping

Dropping a future stops it at the `.await` where it was suspended. Code
after that point never runs.

| Concern | Practice |
|---|---|
| Partially completed multi-step update | make each step recoverable, or move it into a spawned task that owns it to completion |
| `select!` in a loop | check each branch is *cancellation safe*, meaning losing the race loses no data |
| Cleanup that must itself await | `Drop` cannot await; expose an explicit async shutdown |
| Dropping a Tokio `JoinHandle` | **detaches** the task; it keeps running. Use `abort` or a `JoinSet` |

### Structured concurrency and backpressure

Prefer groups whose lifetime you control (`JoinSet`, scoped combinators)
over fire-and-forget spawning. Use **bounded** channels, limit in-flight
work with a semaphore, set timeouts at I/O boundaries, and send CPU-heavy
or blocking work to `spawn_blocking` or a dedicated pool.

---

## 6. Unsafe Rust and undefined behaviour

`unsafe` moves a proof obligation from the compiler to you. **Soundness**
means no use of your *safe* API can cause undefined behaviour (UB). UB is
not “a wrong value”: the compiler may assume it never happens and
optimize accordingly.

Common sources of UB:

- dereferencing a dangling, null or misaligned pointer;
- accessing memory out of bounds of its allocation;
- creating an invalid value: a `bool` that is not 0 or 1, a null
  reference, an undefined enum discriminant;
- reading uninitialized memory as a type that does not permit it;
- violating reference aliasing: creating two live `&mut` to the same data,
  or mutating through a pointer while a `&T` promises immutability
  (outside `UnsafeCell`);
- data races;
- freeing with the wrong allocator or layout, or twice;
- unwinding across an ABI that does not allow it.

**Creating** an invalid reference is already UB, even if it is never used.
Rust's precise aliasing model is still being specified; Miri checks
experimental models of it.

### A safe wrapper and its argument

```rust
/// Splits a slice into two non-overlapping mutable halves.
pub fn split_halves<T>(s: &mut [T]) -> (&mut [T], &mut [T]) {
    let len = s.len();
    let mid = len / 2;
    let ptr = s.as_mut_ptr();
    // SAFETY: `mid <= len`, so both ranges lie inside the original
    // slice. They do not overlap. `s` is borrowed exclusively for the
    // returned lifetime, so no other reference can reach the elements.
    unsafe {
        (
            std::slice::from_raw_parts_mut(ptr, mid),
            std::slice::from_raw_parts_mut(ptr.add(mid), len - mid),
        )
    }
}
```

(The standard library already provides `split_at_mut`; use it.)

Review checklist:

1. Every `unsafe` block has a `// SAFETY:` comment naming why each
   requirement holds.
2. Every `unsafe fn` documents what callers must guarantee.
3. Invariants cannot be broken from safe code, including other safe code
   in the same module.
4. A panic in the middle (in a user's `Clone` or comparison, for example)
   leaves values safe to drop.
5. Generic code is correct for zero-sized and `Drop` types.
6. `Send`/`Sync` implementations have a written argument.

`MaybeUninit<T>` is the tool for memory that is not yet initialized.
`mem::uninitialized` is deprecated and easy to misuse. `ptr::read` makes a
bitwise duplicate, which can lead to a double drop. `transmute` is a last
resort; prefer `from_ne_bytes`, pointer casts or checked conversion crates.

### What the 2024 edition tightened

- `extern` blocks must be written `unsafe extern`.
- Inside an `unsafe fn`, unsafe operations should still be wrapped in
  `unsafe {}` (the `unsafe_op_in_unsafe_fn` lint warns).
- Attributes such as `no_mangle` are written `#[unsafe(no_mangle)]`.
- References to `static mut` are linted against; prefer atomics, `Mutex`,
  `OnceLock` or `LazyLock`.
- `std::env::set_var` and `remove_var` are `unsafe` to call, because
  concurrent access to the process environment is unsound on some
  platforms.

### FFI

```rust
use std::ffi::{c_char, CStr};

/// # Safety
/// `name` must be null, or point to a NUL-terminated string that stays
/// valid and unmodified for the duration of the call.
#[unsafe(no_mangle)]
pub unsafe extern "C" fn name_length(name: *const c_char) -> usize {
    if name.is_null() {
        return 0;
    }
    // SAFETY: non-null, and the caller upholds the contract above.
    unsafe { CStr::from_ptr(name) }.to_bytes().len()
}
```

Decide who allocates and who frees, and free with the same library. A Rust
panic must not escape into code that cannot handle it: with a plain
`extern "C"` function the process aborts. Catch it at the boundary and
return an error code if the host must survive. Use `extern "C-unwind"` only
when both sides are designed for unwinding. Generated bindings (`bindgen`,
`cbindgen`) reduce transcription errors but cannot invent ownership rules.

---

## 7. Performance

1. Measure a **release** build with realistic input.
2. Find the cost with a sampling profiler (such as `perf` with a flame
   graph) and an allocation profiler.
3. Fix algorithm and data layout before micro-tuning.

| Observation | Options to measure |
|---|---|
| Many allocations | `with_capacity`, reuse buffers, borrow instead of owning |
| Cloning in a hot path | borrow, `Arc` shared immutable data, `Cow` |
| Slow hashing of trusted keys | a faster hasher; keep the default for attacker-controlled keys |
| Bounds checks in a tight loop | iterators, slicing once, `chunks_exact` before any `unsafe` |
| Unbuffered file or socket I/O | `BufReader`, `BufWriter`, and flush explicitly |
| Large binary or slow builds | fewer features, less monomorphization, inspect with `cargo bloat` and `cargo build --timings` |

```toml
[profile.release]
lto = "thin"            # cross-crate optimization; costs build time
codegen-units = 1       # more optimization, slower build
debug = "line-tables-only"  # readable profiles
# panic = "abort"       # smaller, but no unwinding and no catch_unwind
```

None of these settings is automatically a win. `-C target-cpu=native`
produces binaries that may not run on other machines. Use
`std::hint::black_box` in benchmarks so the work is not optimized away;
it is best effort.

---

## 8. Library design and compatibility

- Public enums and structs that may grow can use `#[non_exhaustive]`.
- Adding a public field, a required trait method or a trait
  implementation can break users. `cargo-semver-checks` finds many cases.
- Cargo features must be **additive**: they are unified across the
  dependency graph, so one crate enabling a feature affects the others.
- Declare `rust-version` (the minimum supported Rust version) and test it.
- Avoid exposing a dependency's types publicly unless you intend its major
  versions to be part of your API.

---

## Check your understanding

1. Why would making `&mut T` covariant in `T` be unsound?
2. In the publish example, what could go wrong if both operations on
   `READY` were `Relaxed`?
3. Why can holding an `Rc` across `.await` stop a task being spawned?
4. What happens to a task when you drop its Tokio `JoinHandle`?
5. An `unsafe` block is correct for every current caller, but a safe
   method in the same module can break its invariant. Is the API sound?

## Further reading

- [The Rustonomicon](https://doc.rust-lang.org/stable/nomicon/)
- [Reference: behaviour considered undefined](https://doc.rust-lang.org/stable/reference/behavior-considered-undefined.html)
- [`std::sync::atomic`](https://doc.rust-lang.org/stable/std/sync/atomic/)
- [Asynchronous Programming in Rust](https://rust-lang.github.io/async-book/)
- [Rust Atomics and Locks](https://marabos.nl/atomics/)
- [Miri](https://github.com/rust-lang/miri)
- [Unsafe Code Guidelines](https://rust-lang.github.io/unsafe-code-guidelines/)
