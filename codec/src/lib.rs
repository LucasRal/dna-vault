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
pub mod ecc;
pub mod header;
pub mod noise;
pub mod strands;

pub use ecc::Report;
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
    /// The protected bytes are not a whole number of 255-byte blocks.
    IncompleteBlock { length: usize },
    /// A block has more wrong bytes than error correction can repair.
    TooManyErrors,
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
            CodecError::IncompleteBlock { length } => write!(
                f,
                "incomplete block: {length} bytes is not a whole number of {}-byte blocks",
                ecc::BLOCK_LEN
            ),
            CodecError::TooManyErrors => write!(
                f,
                "too many errors: a block is damaged beyond what error correction can repair"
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

/// Encodes data as DNA strands.
///
/// header + data -> error correction -> letters -> strands (FASTA text).
///
/// Borrows the data (`&[u8]`): encoding only reads it. Returns a new `String`
/// owned by the caller. It cannot fail, so there is no `Result`.
pub fn encode(data: &[u8]) -> String {
    let header = Header::for_data(data);

    // The header bytes first, then the data.
    let mut payload = header.to_bytes();
    payload.extend_from_slice(data);

    // The header is protected too: it sits inside the first block.
    let coded = ecc::protect(&payload);
    let letters = bytes_to_bases(&coded);
    strands::to_fasta(&letters)
}

/// Decodes FASTA text back into the original data, repairing read errors.
///
/// strands -> letters -> error correction -> header + data.
///
/// Returns `Ok(data)` only if every block could be repaired and the length and
/// the SHA-256 match the header. Otherwise it returns an error and no data at
/// all, never a partial or wrong result (rule 5).
pub fn decode(fasta: &str) -> Result<Vec<u8>, CodecError> {
    decode_with_report(fasta).0
}

/// Like `decode`, and also returns the `Report` of the repair. The report is
/// filled whether decoding succeeded or not. It is all zeros if the text was
/// refused before the repair started (a malformed FASTA, for example).
pub fn decode_with_report(fasta: &str) -> (Result<Vec<u8>, CodecError>, Report) {
    // The steps before the repair. A closure called on the spot, so that `?`
    // can be used inside it: `?` returns from the closure, not from
    // `decode_with_report`, and we get one Result for the two steps.
    let coded = (|| bases_to_bytes(&strands::parse_fasta(fasta)?))();
    let coded = match coded {
        Ok(coded) => coded,
        Err(error) => return (Err(error), Report::default()),
    };

    let (payload, report) = ecc::repair_with_report(&coded);

    // The steps after the repair keep the report whatever happens to them.
    // `and_then` runs the function only if the repair gave bytes.
    (payload.and_then(|payload| unwrap_payload(&payload)), report)
}

/// Takes the repaired bytes (header, data, padding) and returns the data,
/// after checking its length and its SHA-256 against the header.
fn unwrap_payload(payload: &[u8]) -> Result<Vec<u8>, CodecError> {
    let header = Header::from_bytes(payload)?;

    // After the header come the data, then the zeros that filled the last
    // block. The header says how many bytes are really data.
    let available = payload.len() - HEADER_LEN;
    if header.length > available as u64 {
        return Err(CodecError::LengthMismatch {
            expected: header.length,
            actual: available as u64,
        });
    }

    // `&payload[a..b]` is a slice: a borrowed view, not a copy. The check
    // above guarantees the range is inside the payload, and that the length
    // fits in a `usize`.
    let end = HEADER_LEN + header.length as usize;
    let data = &payload[HEADER_LEN..end];

    // The SHA-256 check stays after the repair: a block damaged far beyond the
    // limit could in theory be "repaired" into other valid bytes.
    if sha256_of(data) != header.sha256 {
        return Err(CodecError::ChecksumMismatch);
    }

    // Only now, with every check passed, do we hand out the data.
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

/// Helpers shared by the tests of several modules. Compiled only for tests.
///
/// `pub(crate)` means "visible everywhere in this library, but not outside".
#[cfg(test)]
pub(crate) mod test_support {
    /// A tiny random number generator (xorshift): no extra crate, and the
    /// same numbers on every run for a given seed, so tests are repeatable.
    pub(crate) struct Rng(pub(crate) u64);

    impl Rng {
        pub(crate) fn next(&mut self) -> u64 {
            self.0 ^= self.0 << 13;
            self.0 ^= self.0 >> 7;
            self.0 ^= self.0 << 17;
            self.0
        }

        /// `count` random bytes.
        pub(crate) fn bytes(&mut self, count: usize) -> Vec<u8> {
            (0..count).map(|_| self.next() as u8).collect()
        }
    }

    /// Makes `count` bytes of `block` wrong, at distinct random positions.
    pub(crate) fn corrupt_bytes(block: &mut [u8], count: usize, rng: &mut Rng) {
        let mut positions: Vec<usize> = (0..block.len()).collect();
        for i in 0..count {
            // Pick one of the positions not used yet.
            let j = i + (rng.next() as usize) % (positions.len() - i);
            positions.swap(i, j);
            // XOR with a value from 1 to 255 always changes the byte.
            block[positions[i]] ^= 1 + (rng.next() % 255) as u8;
        }
    }
}

#[cfg(test)]
mod format_tests {
    use super::*;
    use crate::ecc::BLOCK_LEN;
    use crate::test_support::{Rng, corrupt_bytes};

    /// Builds the FASTA text for a payload (header + data) the way `encode`
    /// does. Lets a test write a file whose header does not match its data.
    fn fasta_of(payload: &[u8]) -> String {
        strands::to_fasta(&bytes_to_bases(&ecc::protect(payload)))
    }

    /// Reads a FASTA text back into its protected bytes, without repairing.
    fn coded_bytes_of(fasta: &str) -> Vec<u8> {
        bases_to_bytes(&strands::parse_fasta(fasta).unwrap()).unwrap()
    }

    /// Writes protected bytes as FASTA text.
    fn fasta_of_coded(coded: &[u8]) -> String {
        strands::to_fasta(&bytes_to_bases(coded))
    }

    // ---- Lesson 1.2: these must still pass -------------------------------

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
        // pattern does not line up with the strands or the blocks).
        let data: Vec<u8> = (0..1_000_000u32).map(|i| (i % 251) as u8).collect();

        let fasta = encode(&data);

        assert_eq!(decode(&fasta), Ok(data));
    }

    #[test]
    fn encoded_file_is_fasta_with_strands_of_120_letters() {
        // 41 header bytes + 100 data bytes = 141 bytes, padded to one block of
        // 255 bytes = 1020 letters: eight full strands and one of 60 letters.
        let fasta = encode(&[7; 100]);
        let lines: Vec<&str> = fasta.lines().collect();

        assert_eq!(lines.len(), 18);
        assert_eq!(lines[0], ">strand_000001");
        assert_eq!(lines[1].len(), 120);
        assert_eq!(lines[16], ">strand_000009");
        assert_eq!(lines[17].len(), 60);
    }

    #[test]
    fn data_that_does_not_match_its_header_fails_on_sha256() {
        // A file that is perfectly valid for Reed-Solomon (nothing to repair)
        // but whose header describes other data. Only SHA-256 can catch it.
        let mut payload = Header::for_data(b"the original data").to_bytes();
        payload.extend_from_slice(b"some other data!!");

        assert_eq!(
            decode(&fasta_of(&payload)),
            Err(CodecError::ChecksumMismatch)
        );
    }

    #[test]
    fn a_header_announcing_more_data_than_present_fails_on_length() {
        let mut header = Header::for_data(&[7; 10]);
        header.length = 500;
        let mut payload = header.to_bytes();
        payload.extend_from_slice(&[7; 10]);

        // One block holds 191 bytes, 41 of them the header: 150 are left.
        assert_eq!(
            decode(&fasta_of(&payload)),
            Err(CodecError::LengthMismatch {
                expected: 500,
                actual: 150
            })
        );
    }

    #[test]
    fn a_file_with_its_last_strand_removed_fails_cleanly() {
        let fasta = encode(&[7; 100]);
        // Keep the first 16 lines: strands 1 to 8, without strand 9.
        let shortened: String = fasta
            .lines()
            .take(16)
            .map(|line| format!("{line}\n"))
            .collect();

        // 8 strands of 30 bytes = 240 bytes: not a whole block of 255.
        assert_eq!(
            decode(&shortened),
            Err(CodecError::IncompleteBlock { length: 240 })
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
        // Valid letters, but not a whole block.
        assert_eq!(
            decode(">strand_000001\nACGT\n"),
            Err(CodecError::IncompleteBlock { length: 1 })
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
        assert!(
            CodecError::TooManyErrors
                .to_string()
                .contains("too many errors")
        );
        let message = CodecError::LengthMismatch {
            expected: 100,
            actual: 79,
        }
        .to_string();
        assert!(message.contains("100") && message.contains("79"));
    }

    // ---- Lesson 1.3: error correction ------------------------------------

    #[test]
    fn one_changed_letter_is_repaired() {
        let data = b"a file that must come back intact or not at all";
        let fasta = encode(data);

        // Change the last letter of the file to another valid letter.
        let mut damaged = fasta.trim_end().to_string();
        let last = damaged.pop().unwrap();
        damaged.push(if last == 'A' { 'C' } else { 'A' });

        assert_ne!(damaged, fasta.trim_end());
        assert_eq!(decode(&damaged), Ok(data.to_vec()));
    }

    #[test]
    fn up_to_32_corrupted_bytes_in_every_block_are_repaired() {
        let mut rng = Rng(11);
        let data = rng.bytes(2000); // header + data = 2041 bytes = 11 blocks
        let mut coded = coded_bytes_of(&encode(&data));
        assert_eq!(coded.len(), 11 * BLOCK_LEN);

        for block in coded.chunks_mut(BLOCK_LEN) {
            corrupt_bytes(block, 32, &mut rng);
        }

        assert_eq!(decode(&fasta_of_coded(&coded)), Ok(data));
    }

    #[test]
    fn a_block_with_too_many_errors_is_an_error_never_wrong_output() {
        let mut rng = Rng(12);
        let data = rng.bytes(2000);
        let mut coded = coded_bytes_of(&encode(&data));

        // Ten blocks stay intact; one gets 33 wrong bytes, one more than the
        // 32 a block can repair.
        corrupt_bytes(&mut coded[5 * BLOCK_LEN..6 * BLOCK_LEN], 33, &mut rng);

        assert_eq!(
            decode(&fasta_of_coded(&coded)),
            Err(CodecError::TooManyErrors)
        );
    }

    #[test]
    fn heavy_damage_never_gives_back_data() {
        // Whatever the amount of damage beyond the limit, the answer is an
        // error: never `Ok` with bytes that differ from the original.
        let mut rng = Rng(13);
        let data = rng.bytes(300);
        let coded = coded_bytes_of(&encode(&data));

        for errors in [33, 40, 64, 128, 255] {
            let mut damaged = coded.clone();
            corrupt_bytes(&mut damaged[..BLOCK_LEN], errors, &mut rng);

            let result = decode(&fasta_of_coded(&damaged));

            assert!(result.is_err(), "{errors} errors gave {result:?}");
        }
    }
}
