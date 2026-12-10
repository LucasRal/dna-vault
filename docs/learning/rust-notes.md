# Rust notes

One entry per Rust idea, added when it first appears in the code.

## Ownership

Every value has exactly one owner. When the owner goes out of scope, the value is
freed. There is no garbage collector and no manual `free`.

Passing a value to a function, or returning it, **moves** it: the new owner takes
over and the old name can no longer be used.

```rust
let text = bytes_to_bases(&data); // the function built a String and gave it to us
let other = text;                 // moved: `text` is no longer usable
```

Small values such as `u8`, `char` and our `Base` are `Copy`: they are duplicated
instead of moved, so the rule is invisible for them.

First seen: `bytes_to_bases` returns a `String` (lesson 1.1, `codec/src/lib.rs`).

## Borrowing

A reference (`&value`) lends a value without giving it away. The function can
read it, and the caller still owns it afterwards.

- `&[u8]` is a borrowed view of bytes (a slice); `&str` is a borrowed view of text.
- `Vec<u8>` and `String` are the owned versions: they hold the data.
- `&mut value` lends it for modification. Either many `&` or one `&mut` at a
  time, never both. That rule is what prevents data races.

Rule of thumb for a signature: **take `&` when you only read, return an owned
value when you create something new.**

First seen: `bytes_to_bases(data: &[u8])` and `bases_to_bytes(text: &str)`.

## Enum and match

An `enum` is a type whose value is exactly one of its variants. Variants can carry
data, which makes enums good for errors:

```rust
enum CodecError {
    InvalidLetter { letter: char, position: usize },
    LengthNotMultipleOfFour { length: usize },
}
```

`match` picks a branch by variant, and it must be **exhaustive**: every possible
value needs an arm, or the code does not compile. Add a variant later and the
compiler lists every `match` that forgot it.

- Matching on `Base` needs four arms and no catch-all.
- Matching on a `u8` needs a final `_` arm, because 256 values are possible.

`Option<T>` is a built-in enum: `Some(value)` or `None`. It replaces null.

First seen: `Base`, `CodecError`, `Base::from_bits`.

## Result

`Result<T, E>` is a built-in enum: `Ok(value)` or `Err(error)`. A function that
can fail returns one, so failure is part of its type. There are no exceptions,
and the compiler warns when a `Result` is ignored.

The `?` operator is the short way to pass an error up: on `Ok(v)` it gives `v`;
on `Err(e)` it returns `Err(e)` from the current function at once.

```rust
let base = Base::from_char(letter).ok_or(CodecError::InvalidLetter { letter, position })?;
```

This is how rule 5 ("a failed decode is a failure") is enforced: a caller cannot
get the bytes without going through the `Ok` branch.

First seen: `bases_to_bytes` returns `Result<Vec<u8>, CodecError>`.

## Traits

A trait is a behaviour that a type promises to provide: a named set of functions,
like an interface in TypeScript or Go. Unlike Go, the promise is explicit: you
write `impl TheTrait for MyType` and fill in the functions.

```rust
impl std::fmt::Display for CodecError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result { ... }
}
```

The point is that other code can rely on the promise without knowing the type:

- `Display` is what `{}` and `.to_string()` call.
- `Debug` is what `{:?}` and failed `assert_eq!` messages call.
- `PartialEq` is what `==` calls.
- `From` is what `?` calls (next entry).

`#[derive(Debug, PartialEq)]` asks the compiler to write the simple ones for us.
You can implement your own trait for someone else's type, or someone else's trait
for your own type, but not someone else's trait for someone else's type.

First seen: `impl std::fmt::Display for CodecError` (lesson 1.1), then
`impl From<DecoderError> for CodecError` in `codec/src/ecc.rs` (lesson 1.3).

## Struct and impl

A `struct` groups named fields into one type, like a TypeScript object type. An
enum is "one of these"; a struct is "all of these together".

```rust
pub struct Header {
    pub version: u8,
    pub length: u64,
    pub sha256: [u8; 32], // an array of exactly 32 bytes: the size is in the type
}
```

An `impl` block holds the functions that belong to the type:

- no `self`: called on the type, `Header::for_data(data)`. This is how
  constructors are written; there is no `new` keyword.
- `&self`: a method that reads the value, `header.to_bytes()`.
- `&mut self`: a method that changes it. `self`: a method that consumes it.

First seen: `Header` in `codec/src/header.rs` (lesson 1.2).

## Modules: mod and pub

A file is not part of the program until a `mod` line says so. `mod header;` in
`lib.rs` loads `header.rs` as the module `header`.

Everything is **private to its module by default**. `pub` opens it up:

- `pub fn`, `pub struct`, `pub` on a field: visible outside the module.
- `pub mod`: the module itself is reachable from outside the library.
- no `pub` (like `parse_title` in `strands.rs`): a helper only that file can use.

Paths: `crate::CodecError` starts at the root of our library; `super::*` (in test
modules) means "everything from the parent module"; `use` shortens a path.

`src/lib.rs` is the library and `src/main.rs` is a separate program that uses it
as `codec::...`, seeing only what is `pub`.

First seen: `pub mod header; pub mod strands;` in `codec/src/lib.rs`.

## Iterators and closures

An iterator hands out items one at a time. Methods chain, each step transforming
the items of the one before. Nothing runs until something consumes the chain (a
`for` loop, or `collect`), so no intermediate list is built.

```rust
let lines = fasta
    .lines()                               // one line at a time
    .map(str::trim)                        // transform each item
    .enumerate()                           // pair with a position: (0, line)...
    .filter(|(_, line)| !line.is_empty()); // keep items that pass the test
```

`|(_, line)| !line.is_empty()` is a **closure**: a small unnamed function. The
parameters are between the bars, and `_` ignores a part. It is the same idea as
an arrow function in JavaScript.

Order matters: `enumerate` before `filter` numbers every line, blank ones included.

Others used so far: `chars()`, `chunks(4)`, `all(..)`, `take(n)`, and
`collect()`, which gathers the items into a `Vec` or a `String`.

First seen: `parse_fasta` in `codec/src/strands.rs`.

## The ? operator, in full

`?` after an expression means "give me the success value, or return the failure
from this function now". It appears in four forms in lesson 1.2:

| Form | Where | What happens on failure |
| --- | --- | --- |
| `result?` | `decode`: `strands::parse_fasta(fasta)?` | Returns the same `Err`, because both functions use `CodecError` |
| `option?` | `parse_title`: `title.strip_prefix("strand_")?` | Returns `None`; the function itself returns an `Option` |
| `option.ok_or(error)?` | `parse_fasta` | `ok_or` turns `None` into `Err(error)` first |
| `result.map_err(..)?` | `main.rs`: `fs::read(&input).map_err(..)?` | `map_err` converts the error to this function's error type first |

A function can only use `?` on a `Result` if it returns a `Result` itself (and
the same for `Option`).

In `decode`, three `?` in a row are the whole error path: if any step fails,
nothing after it runs, and no data is returned.

## Crates

A crate is a package. Dependencies are listed in `Cargo.toml` and added with
`cargo add sha2`; `Cargo.lock` records the exact versions and is committed.

- `sha2`: the SHA-256 checksum.
- `clap`: reads command-line arguments. With its `derive` feature,
  `#[derive(Parser)]` writes the parsing code from the shape of a struct, and
  `///` comments become the `--help` text.

First seen: `codec/src/header.rs` and `codec/src/main.rs`.

## Integration tests

Tests inside `src/` (in `#[cfg(test)]` modules) are unit tests: they can see
private items. Files in `tests/` are integration tests: each is compiled as its
own program and sees only what is `pub`.

`codec/tests/cli.rs` goes one step further and runs the real compiled program
with `std::process::Command`, checking its exit code, stderr and files.

## From

`From` is a trait from the standard library with a single function:

```rust
trait From<T> {
    fn from(value: T) -> Self;
}
```

Implementing `From<A> for B` says "a B can be built from an A". We use it to turn
the Reed-Solomon crate's error into ours:

```rust
impl From<DecoderError> for CodecError {
    fn from(error: DecoderError) -> CodecError {
        match error {
            DecoderError::TooManyErrors => CodecError::TooManyErrors,
        }
    }
}
```

Why it matters: when the error in a `?` expression is not the error type of the
function, `?` looks for a `From` implementation and converts with it. So in
`repair`, this line compiles although the two error types differ:

```rust
let repaired = decoder.correct(block, None)?; // DecoderError -> CodecError
```

It replaces the `map_err(..)` used in `main.rs`. Rule of thumb: `From` when the
conversion is always the same, `map_err` when the message depends on the place
(such as a file name).

You get `.into()` for free: `let e: CodecError = decoder_error.into();`.

First seen: `codec/src/ecc.rs` (lesson 1.3).

## Constants

```rust
pub const DATA_LEN: usize = 191;
pub const PARITY_LEN: usize = 64;
pub const BLOCK_LEN: usize = DATA_LEN + PARITY_LEN;
```

A `const` is fixed at compile time. It always has an explicit type, is written in
CAPITALS, can be computed from other constants, and can be used where a size must
be known at compile time, as in `[0u8; DATA_LEN]`. A `let` is a value computed
while the program runs.

First seen: `FORMAT_VERSION` and `HEADER_LEN` in `header.rs`; explained with
`DATA_LEN` in `codec/src/ecc.rs`.

## Number types: why usize

| Type | Use it for | Example |
| --- | --- | --- |
| `u8` | The value of one byte | the items of `Vec<u8>` |
| `usize` | Every length and index in memory | `data.len()`, `block[i]`, `DATA_LEN` |
| `u64` | A size written in a file or sent over a network | `Header.length` |

`usize` is as wide as a memory address on the machine (64 bits on your Mac, 32 on
some others). `len()` returns one and indexing accepts only one, so sizes used
for slicing are `usize` to avoid conversions everywhere.

A file format must not depend on the machine, so the header stores a `u64` and we
convert at the boundary with `as u64` and `as usize`. Rust never converts between
number types silently; `as` is always written out.

First seen: `DATA_LEN: usize` in `codec/src/ecc.rs`; `data.len() as u64` in
`header.rs`.

## Random numbers and seeding

A random number generator in a program is a formula with a small internal state.
Each call computes a number from the state and then changes the state. The
starting state is the **seed**: the same seed always gives the same sequence.

```rust
let mut rng = StdRng::seed_from_u64(42);
rng.random_bool(0.01);    // true with probability 1%
rng.random_range(1..=3);  // 1, 2 or 3
```

That is what makes a corrupted file reproducible: `--seed 42` damages the same
letters every time, so a test or a demo behaves the same on every run.

The functions come from the `rand` crate: `StdRng` is the generator,
`SeedableRng` the trait that provides `seed_from_u64`, and `RngExt` the trait
that provides `random_bool` and `random_range`. A trait's methods are only
usable where the trait is imported with `use`.

First seen: `codec/src/noise.rs` (lesson 1.4).

## &mut: borrowing to modify

`&T` lends a value read-only. `&mut T` lends it with permission to change it.

```rust
pub fn corrupt(fasta: &str, rate: f64, rng: &mut StdRng) -> String
```

`rng` is `&mut` because drawing a number changes the generator's state. The text
is `&str` because we only read it. The caller writes `&mut rng` at the call, so
it is visible there too that the value may change:

```rust
let mut rng = StdRng::seed_from_u64(seed);        // `mut`: it will change
let noisy = codec::noise::corrupt(&fasta, rate, &mut rng);
```

Only one `&mut` to a value can exist at a time, and no `&` alongside it. The
compiler enforces it, which is why two parts of a program can never change the
same value behind each other's back.

First seen: `corrupt` in `codec/src/noise.rs`.

## Closures that capture

A closure can use variables from the code around it. That is the difference with
a plain function.

```rust
let letters = line.chars().map(|letter| {
    match Base::from_char(letter) {
        Some(base) if rng.random_bool(rate) => other_base(base, rng).to_char(),
        _ => letter,
    }
});
```

`letter` is the parameter; `rate` and `rng` are **captured** from `corrupt`. The
compiler picks the lightest capture that works: `rate` is only read, `rng` is
used mutably because drawing changes it. While the closure exists, nothing else
may touch `rng`.

`Some(base) if ...` is a match arm with a **guard**: the arm is taken only if
the pattern matches and the condition is true.

First seen: `corrupt` in `codec/src/noise.rs`; a read-only capture is in
`codec/examples/measure.rs`.

## Debug and release builds

| | Debug (default) | Release (`--release`) |
| --- | --- | --- |
| Commands | `cargo build`, `cargo run`, `cargo test` | add `--release` |
| Compiling | fast | slower |
| Running | slow | often 10 to 50 times faster |
| Extra checks | yes, for example a panic on number overflow | no |
| Output folder | `target/debug/` | `target/release/` |

Use debug while writing code and running tests; use release to measure speed, to
run heavy work, and for the binary that ships (the Docker image in a later
block).

First seen: `cargo run --release --example measure` (lesson 1.4).

## Examples

Files in `examples/` are small programs that use the library as an outside user
would, seeing only what is `pub`. Run one with `cargo run --example measure`.
They are compiled by `cargo test` and checked by clippy, but are not part of the
`codec` program.

## Panic or Result

A `Result` is for failures that depend on the data or the outside world: a
damaged file, a missing file. The caller is expected to handle them.

A panic (`assert!`, `unwrap`, `expect`) stops the program and is for mistakes in
the code itself. `corrupt` panics if the rate is not between 0 and 1, because
only a programming error can cause that; the command line checks the user's
value first and reports it properly.

First seen: `assert!` in `corrupt`, `parse_rate` in `codec/src/main.rs`.

## serde: derive a data format

serde turns Rust values into data formats and back (SERialize, DEserialize).
It comes in two parts, and that split is the whole idea:

| Part | Crate | Knows about |
| --- | --- | --- |
| The data model | `serde` | Rust types: structs, enums, lists, numbers |
| One format | `serde_json` (or `toml`, `serde_yaml`...) | Braces, quotes and commas |

A type opts in with a derive:

```rust
#[derive(Serialize, Deserialize)]
pub struct Report {
    pub blocks: usize,
    pub corrected_bytes: usize,
    pub failed_blocks: usize,
}

let text = serde_json::to_string(&report)?;      // {"blocks":524,...}
let back: Report = serde_json::from_str(&text)?; // the same Report
```

What the derive does:

- It runs at compile time and writes the code that walks the struct field by
  field. Nothing is inspected while the program runs, so it is as fast as code
  written by hand.
- The field names become the JSON keys. An attribute changes one:
  `#[serde(rename = "failedBlocks")]`.
- The struct says nothing about JSON. The same derive gives TOML or YAML with
  another format crate.
- A field whose type cannot be serialized is a compile error.

In `Cargo.toml` the derive is a feature to switch on:
`serde = { version = "1", features = ["derive"] }`.

`from_str::<Report>(...)` is the "turbofish": it tells a generic function which
type to produce when the compiler cannot work it out from the context.

First seen: `Report` in `codec/src/ecc.rs`, written by `decode --report` in
`codec/src/main.rs` (lesson 4.2).

## Returning a result and a report together

`repair_with_report` returns a pair: `(Result<Vec<u8>, CodecError>, Report)`.
The report is filled whether the result is `Ok` or `Err`, which a `Result`
alone cannot express (its `Err` side would have to carry the report too).

Two small tools appear with it:

- `match` instead of `?` when an error must be counted and the loop must go
  on. `?` returns at once; here a failed block adds one to `failed_blocks`.
- `result.and_then(f)`: run `f` only if the result is `Ok`, and pass an `Err`
  through unchanged. It chains steps without leaving the function.

First seen: `repair_with_report` in `codec/src/ecc.rs`, `decode_with_report` in
`codec/src/lib.rs`.
