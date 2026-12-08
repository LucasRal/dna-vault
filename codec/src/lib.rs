//! The codec library: bytes in, DNA strands out, and back.
//!
//! Nothing is implemented yet. The specification is in `docs/specs/01-codec.md`.

/// The name of this program, shown by the command line.
///
/// `pub` makes the function visible outside this file (to `main.rs`).
/// `&'static str` is a piece of text that lives inside the compiled program.
pub fn name() -> &'static str {
    // The last expression of a function, without a semicolon, is its return value.
    "codec"
}

// `#[cfg(test)]` means: compile this module only when running `cargo test`.
#[cfg(test)]
mod tests {
    // Bring everything from the parent module (the code above) into scope.
    use super::*;

    #[test]
    fn name_is_codec() {
        assert_eq!(name(), "codec");
    }
}
