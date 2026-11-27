# Data representation: bits, numbers, text and time

Every system in these guides moves bytes. This one covers what those
bytes mean, and the places where the obvious interpretation is wrong. It
assumes only the [Go basics](BASICS.md).

---

## 1. Bytes have no meaning of their own

The four bytes `42 28 00 00` are the integer 1109917696, the `float32`
value 42.0, or the start of the text `B(`. The type, protocol or file
format decides. Anything that crosses a process boundary needs that
decision written down: width, signedness, byte order, encoding and
version.

| Unit | Size | Note |
|---|---|---|
| bit | 0 or 1 | link speeds are quoted in bits per second |
| byte | 8 bits | the smallest addressable unit on current mainstream CPUs |
| KiB, MiB, GiB | 2¹⁰, 2²⁰, 2³⁰ bytes | memory is usually measured in these |
| kB, MB, GB | 10³, 10⁶, 10⁹ bytes | disks and networks are usually sold in these |

The gap grows with scale: 1 TB is about 0.91 TiB. A 10 Gbit/s link
carries at most 1.25 GB/s before protocol overhead.

---

## 2. Integers

An unsigned *n*-bit integer holds 0 to 2ⁿ−1. Signed integers use **two's
complement**: the top bit has weight −2ⁿ⁻¹, so the range is −2ⁿ⁻¹ to
2ⁿ⁻¹−1. Addition and subtraction use the same circuit for both, and there
is exactly one zero.

```text
int8:   01111111 =  127     10000000 = -128     11111111 = -1
negate: invert all bits, then add 1
```

The range is lopsided, so negating the minimum value does not fit:

```go
var x int8 = -128
fmt.Println(-x == x) // true: negation wrapped around

var u uint32 = 0
fmt.Println(u - 1) // 4294967295
```

In Go, integer overflow at run time **wraps silently**; it does not
panic. A constant expression that overflows is a compile error. Integer
division by zero panics. In C, signed overflow is undefined behaviour,
and in Rust it panics in debug builds and wraps by default in release
builds.

Where this bites:

- **Narrowing conversions.** `uint16(70000)` as a run-time conversion
  keeps the low 16 bits and yields 4464.
- **Size arithmetic.** `count * itemSize` computed from untrusted input
  can wrap to a small number and pass a limit check. Compare with
  `count > limit/itemSize` instead.
- **Midpoints.** `(lo+hi)/2` can overflow; `lo+(hi-lo)/2` cannot when
  `0 ≤ lo ≤ hi`.
- **Unsigned countdowns.** `for i := uint(n); i >= 0; i--` never ends.
- **JSON.** Many JSON consumers, including JavaScript, read numbers as
  64-bit floats and lose integer precision above 2⁵³. Send large IDs as
  strings.

### Bit operations

| Expression | Effect |
|---|---|
| `x & mask` | keep selected bits |
| `x \| flag` | set a flag |
| `x &^ flag` | clear a flag (Go's AND NOT) |
| `x ^ y` | bits that differ |
| `x & (x-1)` | clear the lowest set bit |
| `x != 0 && x&(x-1) == 0` | is a power of two (for unsigned or positive `x`) |

The `math/bits` package provides population count, leading zeros and
carry-aware arithmetic.

---

## 3. Floating point

IEEE 754 stores a sign, an exponent and a fraction. It is binary
scientific notation with a fixed number of significant bits.

| Type | Sign / exponent / fraction | Significant decimal digits | Exact integers up to |
|---|---|---|---|
| `float32` | 1 / 8 / 23 | about 7 | 2²⁴ |
| `float64` | 1 / 11 / 52 | about 15–16 | 2⁵³ |

Most decimal fractions, 0.1 included, have no finite binary form, so they
are rounded when stored:

```go
a, b := 0.1, 0.2
fmt.Println(a+b == 0.3) // false
fmt.Println(a + b)      // 0.30000000000000004
```

(With untyped *constants*, `0.1+0.2 == 0.3` is true because Go evaluates
constant arithmetic with high precision. Use variables to see the
run-time behaviour.)

Rules that follow:

1. **Do not use binary floats for money.** Use integer minor units with an
   explicit currency and rounding rule, or a decimal type.
2. **Compare with a tolerance chosen for the problem.** A fixed epsilon is
   wrong across very different magnitudes; combine absolute and relative
   tolerances.
3. **Order of operations matters.** Addition is not associative, so a
   parallel sum can differ from a sequential one. Compensated (Kahan)
   summation reduces accumulated error.
4. **Subtracting nearly equal values loses significant digits**
   (cancellation). Rearrange the formula when you can.
5. **Special values propagate.** `NaN != NaN`, so test with
   `math.IsNaN`. `±Inf` comes from overflow or from dividing a non-zero
   float variable by zero. A single NaN poisons a sum, an average or a
   training loss.

A NaN used as a Go map key can be inserted but never looked up again.

**Lower precision** formats trade accuracy for memory and bandwidth.
`float16` keeps more fraction bits; `bfloat16` keeps `float32`'s exponent
range with a much shorter fraction, which is why it is popular for model
training. See the [LLM guide](../llm/README.md) for quantisation.

---

## 4. Byte order and alignment

A multi-byte integer can be laid out least significant byte first
(**little-endian**: x86-64 and typical AArch64) or most significant first
(**big-endian**: the traditional network byte order in IP and TCP
headers).

```text
uint32 0x01020304
little-endian bytes:  04 03 02 01
big-endian bytes:     01 02 03 04
```

Encode explicitly with `encoding/binary` instead of casting memory, so
the format does not depend on the machine:

```go
buf := make([]byte, 4)
binary.BigEndian.PutUint32(buf, 0x01020304) // 01 02 03 04
```

CPUs prefer values at addresses that are multiples of their size, and
compilers add padding to arrange it. In-memory struct layout is therefore
not a serialization format. See [memory layout](../internals/README.md#memory-layout--memlayout).

---

## 5. Serialization

| Format | Schema | Human readable | Evolution relies on |
|---|---|---|---|
| JSON | optional, external | yes | field names and tolerant readers |
| Protocol Buffers | required | no (binary wire form) | stable field numbers |
| Fixed binary header | in your documentation | no | explicit version and length fields |

For any format that outlives one deployment, decide how an old reader
treats new data and how a new reader treats old data. During a rolling
upgrade both happen at once. Bound every length read from the input
before allocating for it, and add a checksum where corruption would
otherwise go unnoticed. A checksum such as CRC-32 detects accidents, not
tampering; that needs a MAC or signature. The
[write-ahead log](../sdesign/wal) is a small example of length, checksum
and payload framing.

**Variable-length integers** store 7 bits per byte and use the top bit to
mean “more follows”, so small values take one byte. Protocol Buffers uses
them, and ZigZag-maps `sint` types so that small negative numbers stay
small too.

---

## 6. Text

**Unicode** assigns numbers (code points) to characters. **UTF-8**
encodes each code point in 1–4 bytes and leaves ASCII unchanged.

| Term | Go | Example: `é` |
|---|---|---|
| Byte | `byte` | 2 bytes in UTF-8 when precomposed |
| Code point | `rune` | one (`U+00E9`), or two (`e` + combining accent) |
| Grapheme cluster | not built in | one visible character either way |

```go
s := "héllo"                           // precomposed é
fmt.Println(len(s))                    // 6 bytes
fmt.Println(utf8.RuneCountInString(s)) // 5 code points
```

- Indexing a string (`s[1]`) gives a byte. `range` decodes runes. A Go
  string may hold invalid UTF-8; validate at the boundary if it matters.
- Slicing at an arbitrary byte offset can split a character.
- Two strings that look identical can differ in bytes. **Normalize**
  (commonly NFC, or NFKC for identifiers) before comparing or enforcing
  uniqueness.
- Case-insensitive comparison needs case folding, and some rules depend
  on language. `strings.EqualFold` applies simple folding and does not
  normalize.
- Different scripts contain look-alike characters. Identifier systems
  such as [usernames](../application/README.md#1-checking-and-reserving-a-unique-username)
  need an explicit policy for them.
- “Maximum length 20” must say whether it counts bytes, code points or
  visible characters.

More examples are in [`stringsx`](stringsx).

---

## 7. Time

There are two different questions, and they need two different clocks.

| Clock | Answers | Can jump? | Use for |
|---|---|---|---|
| Wall clock | “what time is it?” | yes: synchronization or an operator can step it | timestamps shown or stored |
| Monotonic clock | “how long since then?” | does not go backwards | timeouts, latency, rate limits |

Go's `time.Now()` carries both readings, so `time.Since(start)` uses the
monotonic one. Serializing a `time.Time`, or calling `Round(0)`, drops
the monotonic reading. Compare instants with `Equal`, not `==`, which
also compares location and monotonic data. Behaviour across machine
suspend depends on the operating system.

- Store **instants** in UTC or as an offset-qualified timestamp.
- For a **future local event** (“9:00 in Kolkata every Monday”), store the
  local time and the IANA zone name, because zone rules change.
- Daylight saving transitions create local times that occur twice or
  never. A calendar day is not always 24 hours.
- Unix time does not count leap seconds, so it is not a count of elapsed
  SI seconds.
- Clocks on different machines disagree. Do not infer cause and effect
  from timestamps alone; see
  [distributed fundamentals](../distributed/FUNDAMENTALS.md#3-time-and-order).
- Inject a clock in code with time-based behaviour so tests can advance
  it; see [`sdesign/clock`](../sdesign/clock).

---

## Check your understanding

1. A request carries `count` and each item is 64 bytes. How do you reject
   requests over 1 MiB without overflow?
2. Why can two services disagree about the ID `9007199254740993` after
   passing it through JSON?
3. Two users register `José`, and both succeed despite a unique index.
   Name one likely cause.
4. Why should a retry deadline not be computed from stored wall-clock
   times within one process?

## Further reading

- [Go specification: numeric types and overflow](https://go.dev/ref/spec#Integer_overflow)
- [What every computer scientist should know about floating-point arithmetic](https://docs.oracle.com/cd/E19957-01/806-3568/ncg_goldberg.html)
- [Strings, bytes, runes and characters in Go](https://go.dev/blog/strings)
- [`time` package: monotonic clocks](https://pkg.go.dev/time#hdr-Monotonic_Clocks)
