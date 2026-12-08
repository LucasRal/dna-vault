//! The codec library: bytes in, DNA strands out, and back.
//!
//! The specification is in `docs/specs/01-codec.md`.

// RUST IDEA (mod and pub): `mod header;` tells the compiler that the file
// `header.rs` is part of this library, as a module named `header`. Files are
// not included automatically, as they are in Go.
//
// Everything is private to its module unless marked `pub`. `pub mod` makes the
// module itself reachable from outside the library (from `main.rs` and from
// the tests in `tests/`), and inside it only the `pub` items are visible.
pub mod header;
pub mod strands;

use header::{HEADER_LEN, Header, sha256_of};

/// One DNA letter. Each letter carries 2 bits: 00 = A, 01 = C, 10 = G, 11 = T.
///
/// RUST IDEA (enum): an `enum` is a type whose value is exactly one of the
/// listed variants. A `Base` can never be anything other than A, C, G or T.
///
/// `#[derive(...)]` asks the compiler to write common behaviour for us:
/// `Debug` (printable in test failures), `Clone` + `Copy` (the value is tiny, so
/// it is copied instead of moved), `PartialEq` + `Eq` (comparable with `==`).
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Base {
    A,
    C,
    G,
    T,
}

impl Base {
    /// Reads the two lowest bits of `bits` as a letter. Higher bits are ignored.
    pub fn from_bits(bits: u8) -> Base {
        // RUST IDEA (match exhaustiveness): a `match` must cover every possible
        // value. A `u8` has 256 values and the compiler does not reason about
        // the `& 0b11` mask, so we need a final `_` ("anything else") arm.
        // After the mask, the only value left for `_` is 0b11.
        match bits & 0b11 {
            0b00 => Base::A,
            0b01 => Base::C,
            0b10 => Base::G,
            _ => Base::T,
        }
    }

    /// The 2 bits of this letter, as a number from 0 to 3.
    ///
    /// `self` (not `&self`): `Base` is `Copy`, so taking it by value costs
    /// nothing and the caller keeps its own copy.
    pub fn to_bits(self) -> u8 {
        // Here no `_` arm is needed: the four variants are all there is. If a
        // fifth variant were ever added, this would stop compiling until it is
        // handled. That is the point of exhaustiveness.
        match self {
            Base::A => 0b00,
            Base::C => 0b01,
            Base::G => 0b10,
            Base::T => 0b11,
        }
    }

    /// The letter as a character.
    pub fn to_char(self) -> char {
        match self {
            Base::A => 'A',
            Base::C => 'C',
            Base::G => 'G',
            Base::T => 'T',
        }
    }

    /// The letter for a character, or `None` if it is not A, C, G or T.
    ///
    /// `Option<Base>` is either `Some(base)` or `None`. Rust has no null: a
    /// value that may be absent says so in its type.
    pub fn from_char(letter: char) -> Option<Base> {
        match letter {
            'A' => Some(Base::A),
            'C' => Some(Base::C),
            'G' => Some(Base::G),
            'T' => Some(Base::T),
            _ => None,
        }
    }
}

/// Everything that can go wrong in the codec.
///
/// Variants can carry data, so an error says precisely what was wrong.
#[derive(Debug, PartialEq, Eq)]
pub enum CodecError {
    /// A character that is not A, C, G or T. `position` counts from 0.
    InvalidLetter { letter: char, position: usize },
    /// Four letters make one byte, so the text length must be a multiple of 4.
    LengthNotMultipleOfFour { length: usize },
    /// The FASTA text does not have the expected shape. `line` counts from 1.
    ///
    /// `&'static str` is text written in the source code itself, so it lives
    /// as long as the program and needs no owner.
    MalformedFasta { line: usize, reason: &'static str },
    /// After sorting by title, a strand is missing or repeated.
    StrandOutOfSequence { expected: usize, found: usize },
    /// A title with no letters under it.
    EmptyStrand { index: usize },
    /// Fewer bytes than the 41 a header needs.
    HeaderTooShort { length: usize },
    /// A format version this codec does not know.
    UnsupportedVersion { version: u8 },
    /// The header announces `expected` bytes of data but `actual` are present.
    LengthMismatch { expected: u64, actual: u64 },
    /// The data does not match the SHA-256 in the header: it is corrupted.
    ChecksumMismatch,
}

// RUST IDEA (trait): a trait is a behaviour a type can implement, like an
// interface. `Display` is the trait behind `{}` in `println!` and behind
// `.to_string()`. Implementing it gives our error a message for people.
impl std::fmt::Display for CodecError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        match self {
            CodecError::MalformedFasta { line, reason } => {
                write!(f, "malformed FASTA at line {line}: {reason}")
            }
            CodecError::StrandOutOfSequence { expected, found } => write!(
                f,
                "strand {expected} is missing or repeated (found strand {found} in its place)"
            ),
            CodecError::EmptyStrand { index } => write!(f, "strand {index} has no letters"),
            CodecError::HeaderTooShort { length } => write!(
                f,
                "the data is too short to hold a header: {length} bytes, need {HEADER_LEN}"
            ),
            CodecError::UnsupportedVersion { version } => {
                write!(f, "unsupported format version {version}")
            }
            CodecError::LengthMismatch { expected, actual } => write!(
                f,
                "length mismatch: the header announces {expected} bytes but {actual} are present"
            ),
            CodecError::ChecksumMismatch => write!(
                f,
                "checksum mismatch: the data is corrupted (its SHA-256 differs from the header)"
            ),
            CodecError::InvalidLetter { letter, position } => write!(
                f,
                "invalid letter '{letter}' at position {position}: expected A, C, G or T"
            ),
            CodecError::LengthNotMultipleOfFour { length } => write!(
                f,
                "invalid length {length}: the number of letters must be a multiple of 4"
            ),
        }
    }
}

/// Turns bytes into DNA letters, 4 letters per byte, most significant bits first.
///
/// RUST IDEA (borrowing): `data: &[u8]` borrows the caller's bytes. We only
/// read them, so the caller keeps ownership and can still use them afterwards.
///
/// RUST IDEA (ownership): the `String` is created here and returned by value.
/// Ownership moves to the caller, who is then responsible for it.
pub fn bytes_to_bases(data: &[u8]) -> String {
    // `mut` because we add to it. We know the final size, so reserve it once.
    let mut text = String::with_capacity(data.len() * 4);

    // Iterating over a `&[u8]` yields `&u8` (borrowed items); the `&` in the
    // pattern `&byte` unwraps that into a plain `u8`.
    for &byte in data {
        // Shift the pair of bits we want down to the two lowest positions.
        for shift in [6, 4, 2, 0] {
            text.push(Base::from_bits(byte >> shift).to_char());
        }
    }

    text
}

/// Turns DNA letters back into bytes. The exact reverse of `bytes_to_bases`.
///
/// `text: &str` borrows the text: reading is enough, no need to own it.
///
/// RUST IDEA (Result): this can fail, and the return type says so. The caller
/// gets either `Ok(bytes)`, a new `Vec<u8>` it owns, or `Err(reason)`, and the
/// compiler makes it deal with both. There are no exceptions in Rust.
pub fn bases_to_bytes(text: &str) -> Result<Vec<u8>, CodecError> {
    let mut bases = Vec::new();

    // `enumerate` pairs each character with its position: (0, 'A'), (1, 'C')...
    for (position, letter) in text.chars().enumerate() {
        // `from_char` gives an Option; `ok_or` turns `None` into our error.
        //
        // RUST IDEA (the ? operator): on `Ok(base)`, `?` unwraps the value and
        // we carry on. On `Err(e)`, it returns `Err(e)` from this function
        // immediately. It is an early return, written in one character.
        let base = Base::from_char(letter).ok_or(CodecError::InvalidLetter { letter, position })?;
        bases.push(base);
    }

    if !bases.len().is_multiple_of(4) {
        return Err(CodecError::LengthNotMultipleOfFour {
            length: bases.len(),
        });
    }

    let mut bytes = Vec::with_capacity(bases.len() / 4);

    // `chunks(4)` lends us the letters four at a time, as slices.
    for group in bases.chunks(4) {
        let mut byte = 0u8;
        for base in group {
            // Make room for 2 bits on the right, then put the letter there.
            byte = (byte << 2) | base.to_bits();
        }
        bytes.push(byte);
    }

    Ok(bytes)
}

/// Encodes data as DNA strands: header + data, as letters, in FASTA text.
///
/// Borrows the data (`&[u8]`): encoding only reads it. Returns a new `String`
/// owned by the caller. It cannot fail, so there is no `Result`.
pub fn encode(data: &[u8]) -> String {
    let header = Header::for_data(data);

    // The header bytes first, then the data.
    let mut payload = header.to_bytes();
    payload.extend_from_slice(data);

    let letters = bytes_to_bases(&payload);
    strands::to_fasta(&letters)
}

/// Decodes FASTA text back into the original data.
///
/// Returns `Ok(data)` only if the length and the SHA-256 match the header.
/// Otherwise it returns an error and no data at all, never a partial or wrong
/// result (rule 5).
pub fn decode(fasta: &str) -> Result<Vec<u8>, CodecError> {
    // Three steps that can each fail, each ending with `?`: on an error,
    // `decode` stops and returns that error to its caller. All three functions
    // use the same error type, `CodecError`, so `?` passes it on unchanged.
    let letters = strands::parse_fasta(fasta)?;
    let payload = bases_to_bytes(&letters)?;
    let header = Header::from_bytes(&payload)?;

    // Everything after the header is the data. `&payload[HEADER_LEN..]` is a
    // slice: a borrowed view, not a copy. `from_bytes` has already checked
    // that there are at least HEADER_LEN bytes, so this cannot go out of range.
    let data = &payload[HEADER_LEN..];

    if data.len() as u64 != header.length {
        return Err(CodecError::LengthMismatch {
            expected: header.length,
            actual: data.len() as u64,
        });
    }

    if sha256_of(data) != header.sha256 {
        return Err(CodecError::ChecksumMismatch);
    }

    // Only now, with both checks passed, do we hand out the data.
    // `to_vec` copies the slice into a new Vec that the caller owns.
    Ok(data.to_vec())
}

// `#[cfg(test)]` means: compile this module only when running `cargo test`.
#[cfg(test)]
mod mapping_tests {
    // Bring everything from the parent module (the code above) into scope.
    use super::*;

    #[test]
    fn zero_byte_is_aaaa() {
        assert_eq!(bytes_to_bases(&[0x00]), "AAAA");
    }

    #[test]
    fn ff_byte_is_tttt() {
        assert_eq!(bytes_to_bases(&[0xFF]), "TTTT");
    }

    #[test]
    fn most_significant_bits_come_first() {
        // 10 11 00 01  ->  G T A C
        assert_eq!(bytes_to_bases(&[0b1011_0001]), "GTAC");
        assert_eq!(bases_to_bytes("GTAC"), Ok(vec![0b1011_0001]));
    }

    #[test]
    fn empty_input_gives_empty_output() {
        assert_eq!(bytes_to_bases(&[]), "");
        assert_eq!(bases_to_bytes(""), Ok(vec![]));
    }

    #[test]
    fn round_trip_on_all_256_byte_values() {
        // `0..=255` is an inclusive range; `collect` gathers it into a Vec<u8>.
        let all_bytes: Vec<u8> = (0..=255).collect();

        let text = bytes_to_bases(&all_bytes);
        assert_eq!(text.len(), 256 * 4);

        assert_eq!(bases_to_bytes(&text), Ok(all_bytes));
    }

    #[test]
    fn base_conversions_agree_with_each_other() {
        for base in [Base::A, Base::C, Base::G, Base::T] {
            assert_eq!(Base::from_bits(base.to_bits()), base);
            assert_eq!(Base::from_char(base.to_char()), Some(base));
        }
    }

    #[test]
    fn a_letter_that_is_not_a_base_is_an_error() {
        let result = bases_to_bytes("ACXT");
        assert_eq!(
            result,
            Err(CodecError::InvalidLetter {
                letter: 'X',
                position: 2
            })
        );
        // The message a person will read must name the letter.
        let message = result.unwrap_err().to_string();
        assert!(message.contains("'X'"), "unclear message: {message}");
    }

    #[test]
    fn lowercase_letters_are_rejected() {
        assert_eq!(
            bases_to_bytes("acgt"),
            Err(CodecError::InvalidLetter {
                letter: 'a',
                position: 0
            })
        );
    }

    #[test]
    fn a_length_that_is_not_a_multiple_of_four_is_an_error() {
        let result = bases_to_bytes("ACGTA");
        assert_eq!(
            result,
            Err(CodecError::LengthNotMultipleOfFour { length: 5 })
        );
        let message = result.unwrap_err().to_string();
        assert!(message.contains('5'), "unclear message: {message}");
    }
}

#[cfg(test)]
mod format_tests {
    use super::*;

    /// Changes the last letter of a FASTA text to a different, valid letter.
    fn change_last_letter(fasta: &str) -> String {
        let mut text = fasta.trim_end().to_string();
        let last = text.pop().expect("the FASTA text is not empty");
        text.push(if last == 'A' { 'C' } else { 'A' });
        text.push('\n');
        text
    }

    #[test]
    fn round_trip_of_an_empty_file() {
        assert_eq!(decode(&encode(&[])), Ok(vec![]));
    }

    #[test]
    fn round_trip_of_a_one_byte_file() {
        assert_eq!(decode(&encode(&[0x42])), Ok(vec![0x42]));
    }

    #[test]
    fn round_trip_of_a_one_megabyte_file() {
        // 1 MB of varied bytes, the same on every run (251 is prime, so the
        // pattern does not line up with the 30-byte strands).
        let data: Vec<u8> = (0..1_000_000u32).map(|i| (i % 251) as u8).collect();

        let fasta = encode(&data);

        assert_eq!(decode(&fasta), Ok(data));
    }

    #[test]
    fn encoded_file_is_fasta_with_strands_of_120_letters() {
        // 41 header bytes + 100 data bytes = 141 bytes = 564 letters:
        // four full strands and one of 84 letters.
        let fasta = encode(&[7; 100]);
        let lines: Vec<&str> = fasta.lines().collect();

        assert_eq!(lines.len(), 10);
        assert_eq!(lines[0], ">strand_000001");
        assert_eq!(lines[1].len(), 120);
        assert_eq!(lines[8], ">strand_000005");
        assert_eq!(lines[9].len(), 84);
    }

    #[test]
    fn one_changed_letter_fails_on_sha256() {
        let fasta = encode(b"a file that must come back intact or not at all");

        let damaged = change_last_letter(&fasta);

        assert_ne!(damaged, fasta);
        assert_eq!(decode(&damaged), Err(CodecError::ChecksumMismatch));
    }

    #[test]
    fn a_file_with_its_last_strand_removed_fails_on_length() {
        let fasta = encode(&[7; 100]);
        // Keep the first 8 lines: strands 1 to 4, without strand 5.
        let shortened: String = fasta
            .lines()
            .take(8)
            .map(|line| format!("{line}\n"))
            .collect();

        assert_eq!(
            decode(&shortened),
            Err(CodecError::LengthMismatch {
                expected: 100,
                actual: 79
            })
        );
    }

    #[test]
    fn malformed_fasta_fails_cleanly() {
        // Not FASTA at all.
        assert!(matches!(
            decode("this is not a FASTA file"),
            Err(CodecError::MalformedFasta { line: 1, .. })
        ));
        // FASTA, but with a letter that is not a base.
        assert!(matches!(
            decode(">strand_000001\nACGU\n"),
            Err(CodecError::InvalidLetter { letter: 'U', .. })
        ));
        // Valid letters, but far too few to hold a header.
        assert_eq!(
            decode(">strand_000001\nACGT\n"),
            Err(CodecError::HeaderTooShort { length: 1 })
        );
        // Nothing at all.
        assert_eq!(decode(""), Err(CodecError::HeaderTooShort { length: 0 }));
    }

    #[test]
    fn every_error_has_a_message_for_people() {
        assert!(
            CodecError::ChecksumMismatch
                .to_string()
                .contains("checksum")
        );
        let message = CodecError::LengthMismatch {
            expected: 100,
            actual: 79,
        }
        .to_string();
        assert!(message.contains("100") && message.contains("79"));
    }
}
