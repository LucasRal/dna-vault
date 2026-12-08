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

## Trait

A trait is a behaviour a type can implement, like an interface. `Display` is the
trait behind `{}` and `.to_string()`; we implement it for `CodecError` so errors
have a message for people. `#[derive(Debug, PartialEq)]` asks the compiler to
write the implementation of simple traits for us.

First seen: `impl std::fmt::Display for CodecError`.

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
