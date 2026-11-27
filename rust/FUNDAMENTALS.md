# Rust fundamentals: the mental models

The [Rust guide](README.md) surveys the whole language. This one slows
down on the ideas that everything else depends on: what a value is, what
a move does, what borrow rules protect and how to read a signature. Then
continue to [advanced Rust](ADVANCED.md) and [pitfalls](PITFALLS.md).

> **Verification note.** The examples target the 2024 edition and were
> checked by review, **not** compiled. Examples marked *does not compile*
> are meant to be rejected. Run them yourself; the compiler is the
> authority.

---

## 1. A value, its place and its owner

A **place** is somewhere a value lives: a local variable, a field, an
array element or a heap slot. A **value** is the bits there, interpreted
by a type. The **owner** is responsible for destroying it.

```text
let name = String::from("ferris");

stack: name ┌ ptr ──────────▶ heap: f e r r i s
            │ len = 6
            └ capacity ≥ 6
```

`name` owns the three-word header, and through it the heap buffer.

### Move, copy, clone

| Operation | What happens | Source afterwards |
|---|---|---|
| Move | the value's bytes (for `String`, the header) transfer to a new place | unusable |
| Copy | the same bitwise transfer, for types that are `Copy` | still usable |
| Clone | runs user-defined code that makes another value | still usable |

A move does not copy the heap buffer. The compiler may optimize away the
copy of the header too. `Copy` is only allowed when duplicating the bits
is safe: all fields are `Copy` and the type does not implement `Drop`.

```rust
// does not compile: `a` was moved into `b`
let a = String::from("x");
let b = a;
println!("{a} {b}");
```

Function calls follow the same rules. A parameter of type `String` takes
ownership; a parameter of type `&str` borrows.

### Drop order

A value is dropped when its owner goes out of scope, unless it was moved
away first.

- Local variables drop in **reverse** order of declaration.
- A struct runs its own `Drop`, then its fields drop in **declaration**
  order.
- `let _ = make_guard();` does not bind the value, so a temporary guard
  is dropped at the end of that statement. `let _guard = make_guard();`
  keeps it to the end of the scope. This difference matters for locks.

---

## 2. The borrow rules, and why

At any moment, a value may have **either** any number of shared borrows
(`&T`) **or** exactly one exclusive borrow (`&mut T`), and no borrow may
outlive the value.

A better name than “mutable reference” is **exclusive reference**.
Exclusivity is the point:

```rust
// does not compile: push may reallocate while `first` points into the buffer
let mut v = vec![1, 2, 3];
let first = &v[0];
v.push(4);
println!("{first}");
```

A borrow lasts until its **last use**, not necessarily to the end of the
block, so this is fine:

```rust
let mut v = vec![1, 2, 3];
let first = v[0];          // copies the i32; nothing stays borrowed
v.push(4);
println!("{first}");
```

Shared does not always mean immutable. `Cell`, `RefCell`, `Mutex` and
atomics allow mutation through `&T`, each with its own rule that keeps it
sound. This is **interior mutability**.

### Borrowing disjoint parts

The compiler tracks separate fields independently within a function body:

```rust
struct Stats { hits: u64, names: Vec<String> }

fn count(s: &mut Stats) {
    for _name in &s.names {
        s.hits += 1;       // different field: allowed
    }
}
```

It does **not** look inside method signatures. A method taking `&mut self`
borrows all of `self`. For two elements of one slice, use methods that
prove they are disjoint, such as `split_at_mut`.

---

## 3. Lifetimes

A lifetime is a region of the program during which a reference must remain
valid. Annotations **describe** relationships between references. They
never extend how long anything lives.

```rust
fn first_word<'a>(text: &'a str) -> &'a str {
    text.split_whitespace().next().unwrap_or("")
}
```

Read it as: “the result borrows from `text`, so `text` must stay valid
while the result is used.”

### Elision

You usually write no lifetimes because of three rules for function
signatures:

1. each elided input lifetime gets its own parameter;
2. if there is exactly one input lifetime, outputs get it;
3. otherwise, if there is `&self` or `&mut self`, outputs get its lifetime.

If none of these determines an output lifetime, you must write it.

Rule 3 can say something you did not mean: a method that returns data
borrowed from an **argument** needs an explicit annotation.

### Structs that borrow

```rust
struct Parser<'src> {
    source: &'src str,
    position: usize,
}

impl<'src> Parser<'src> {
    // The result borrows the source text, not the parser.
    fn rest(&self) -> &'src str {
        &self.source[self.position..]
    }
}
```

Had `rest` returned `&str` by elision, the result would borrow `self`, and
you could not mutate the parser while holding it. Borrowing structs suit
short-lived views. For long-lived application state, owning the data is
usually simpler.

### What `'static` means

| Written | Meaning |
|---|---|
| `&'static str` | a reference valid for the rest of the program, such as a string literal |
| `T: 'static` | `T` contains no borrows shorter than `'static`; an owned `String` qualifies |

`T: 'static` does **not** mean the value lives forever. It means it *may*
be kept as long as anyone likes, which is why thread spawning asks for it.

---

## 4. Reading a signature

| Signature | Tells you |
|---|---|
| `fn f(x: T)` | takes ownership (or copies, if `T: Copy`) |
| `fn f(x: &T)` | reads; caller keeps it |
| `fn f(x: &mut T)` | may modify; needs exclusive access |
| `fn f(x: &str) -> &str` | result borrows from `x` |
| `fn f(x: &str) -> String` | result is independent of `x` |
| `fn f(x: impl AsRef<Path>)` | accepts several path-like types |
| `fn f(self) -> Builder` | consumes the receiver, typical of builders |

Guidelines for parameters: prefer `&str` to `&String` and `&[T]` to
`&Vec<T>`, because they accept more callers. Take ownership when you will
store the value, so the caller decides whether to clone.

---

## 5. Types that model the problem

An `enum` lists the states that can exist, so impossible combinations
cannot be written.

```rust
// Weak: nothing stops `connected: false` with a session id.
struct Weak { connected: bool, session: Option<u64>, error: Option<String> }

// Better: each state carries exactly its data.
enum Connection {
    Idle,
    Open { session: u64 },
    Failed { reason: String },
}
```

A **newtype** gives a primitive its own meaning at no runtime cost, and a
private field lets a constructor enforce an invariant:

```rust
pub struct Port(u16);          // field is private outside this module

impl Port {
    pub fn new(n: u16) -> Option<Self> {
        (n != 0).then_some(Port(n))
    }
    pub fn get(&self) -> u16 { self.0 }
}
```

`Option<Box<T>>`, `Option<&T>` and `Option<NonZeroU32>` are the same size
as the inner type, because a value the inner type can never hold encodes
`None`. This is guaranteed for those cases, not for every `Option<T>`.

---

## 6. Traits in practice

A trait names behaviour. There are two ways to use it:

| | Generics (`fn f<T: Draw>(x: &T)`) | Trait object (`fn f(x: &dyn Draw)`) |
|---|---|---|
| Dispatch | static; can inline | through a vtable at run time |
| Code | a copy per concrete type used | one copy |
| Mixed types in one collection | no | yes |
| Constraint | type known at compile time | trait must be *dyn compatible* |

`impl Trait` in **argument** position is shorthand for a generic. In
**return** position it means “one specific type that I will not name”; all
return paths must produce that same type.

A trait is **dyn compatible** (older name: object safe) only if its
methods can be called through a vtable. Generic methods and methods
returning `Self` are the common obstacles; adding `where Self: Sized` to
such a method excludes it from the object.

### Traits worth knowing early

| Trait | Gives you |
|---|---|
| `Debug`, `Display` | `{:?}` and `{}` formatting |
| `Default` | a conventional empty value |
| `PartialEq` / `Eq`, `PartialOrd` / `Ord` | comparison; floats are only partial |
| `Hash` | use as a hash key; must agree with `Eq` |
| `From` / `Into`, `TryFrom` | conversions; implement `From`, get `Into` |
| `Iterator`, `IntoIterator` | iteration and `for` loops |
| `AsRef`, `Borrow` | cheap reference conversion; `Borrow` also promises the same `Eq`, `Ord` and `Hash` |
| `Deref` | smart-pointer behaviour; not a substitute for inheritance |
| `Drop` | cleanup |

**Coherence** allows only one implementation of a trait for a type. The
**orphan rule** means you cannot implement a foreign trait for a foreign
type (roughly: your crate must own the trait or a suitable type). Wrap the
foreign type in a newtype.

---

## 7. Iteration and ownership

| Call | Yields | Collection afterwards |
|---|---|---|
| `v.iter()` or `for x in &v` | `&T` | unchanged, still usable |
| `v.iter_mut()` or `for x in &mut v` | `&mut T` | modified in place |
| `v.into_iter()` or `for x in v` | `T` | consumed |

Adapters (`map`, `filter`, `take`) are lazy: nothing happens until a
consumer asks for items. `collect` builds the type you request, including
`Result<Vec<T>, E>`, which stops at the first error:

```rust
fn parse_all(lines: &[&str]) -> Result<Vec<u32>, std::num::ParseIntError> {
    lines.iter().map(|s| s.trim().parse()).collect()
}
```

The `entry` API looks a key up once for read-or-insert:

```rust
use std::collections::HashMap;

fn word_counts(text: &str) -> HashMap<&str, usize> {
    let mut counts = HashMap::new();
    for word in text.split_whitespace() {
        *counts.entry(word).or_insert(0) += 1;
    }
    counts
}
```

### Closure traits

| Trait | The closure may | Can be called |
|---|---|---|
| `Fn` | only read captures | repeatedly, through `&` |
| `FnMut` | mutate captures | repeatedly, through `&mut` |
| `FnOnce` | consume captures | possibly just once |

Every `Fn` is also `FnMut`, and every `FnMut` is also `FnOnce`. Accept the
**least demanding** one you can: `FnOnce` if you call it once. `move`
changes how values are **captured** (by value), not which of these traits
the closure implements.

---

## 8. Errors

```rust
use std::{fmt, fs, io, num::ParseIntError};

#[derive(Debug)]
pub enum ConfigError {
    Read(io::Error),
    BadPort(ParseIntError),
}

impl fmt::Display for ConfigError {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            Self::Read(_) => f.write_str("cannot read config"),
            Self::BadPort(_) => f.write_str("invalid port"),
        }
    }
}

impl std::error::Error for ConfigError {
    fn source(&self) -> Option<&(dyn std::error::Error + 'static)> {
        match self {
            Self::Read(e) => Some(e),
            Self::BadPort(e) => Some(e),
        }
    }
}

impl From<io::Error> for ConfigError {
    fn from(e: io::Error) -> Self { Self::Read(e) }
}

pub fn load_port(path: &str) -> Result<u16, ConfigError> {
    let text = fs::read_to_string(path)?;                    // uses From
    text.trim().parse().map_err(ConfigError::BadPort)
}
```

Libraries usually expose types callers can match on (the `thiserror` crate
removes the boilerplate above). Applications often use an erased error
type with added context (`anyhow` is the common choice). Return an error
for expected failures; panic for broken invariants.

---

## 9. Reading compiler errors

| Message idea | Usual meaning | First thing to try |
|---|---|---|
| use of moved value | ownership left earlier | borrow instead, or reorder; clone only if two owners are truly needed |
| cannot borrow as mutable, also borrowed as immutable | a shared borrow is still live | shorten it: copy the value out, or split the function |
| borrowed value does not live long enough | a reference outlives its owner | return an owned value, or move the owner outward |
| cannot move out of borrowed content | taking a field through `&` | `clone`, `Option::take`, `mem::take` or `mem::replace` |
| trait bound is not satisfied | a generic requirement is missing | read the whole chain to find which type and which bound |

Read the **first** error first, including its labels and notes.
`rustc --explain E0502` prints a longer explanation. `cargo check` is the
fastest feedback loop.

---

## Check your understanding

1. After `let b = a;` where `a: Vec<u8>`, what was copied, and what was
   not?
2. Why can `String` be `'static` as a type bound although it is freed?
3. When must a method on a borrowing struct name the struct's lifetime in
   its return type?
4. What is the difference between `let _ = mutex.lock();` and
   `let _guard = mutex.lock();`?
5. Why can a `Vec<Box<dyn Draw>>` hold circles and squares while
   `Vec<T> where T: Draw` cannot?

## Further reading

- [The Rust Book](https://doc.rust-lang.org/stable/book/)
- [The Reference: lifetime elision](https://doc.rust-lang.org/stable/reference/lifetime-elision.html)
- [The Reference: destructors](https://doc.rust-lang.org/stable/reference/destructors.html)
- [Rust API Guidelines](https://rust-lang.github.io/api-guidelines/)
