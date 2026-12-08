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
