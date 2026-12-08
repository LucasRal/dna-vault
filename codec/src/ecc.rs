//! Error correction: Reed-Solomon parity bytes added to every block of data,
//! so that bytes damaged by read errors can be found and repaired.
//!
//! The data is cut into blocks of 191 bytes. Each block gets 64 parity bytes,
//! making 255. With 64 parity bytes, up to 32 wrong bytes per block can be
//! repaired, wherever they are.

use crate::CodecError;
use reed_solomon::{Decoder, DecoderError, Encoder};

// RUST IDEA (constants): `const` is a value fixed at compile time. It needs an
// explicit type, is written in CAPITALS, and is pasted wherever it is used.
// It can be computed from other constants, as `BLOCK_LEN` is below.
//
// RUST IDEA (why usize): `usize` is the type of every length and every index
// in Rust: `data.len()` returns one, and `block[i]` only accepts one. It is as
// wide as a memory address on the machine (64 bits here). Making these
// constants `usize` lets us write `chunks(DATA_LEN)` and `0..BLOCK_LEN`
// without converting. Compare with the header, where the length is a `u64`:
// a file format must have the same size on every machine, and with `u8`: the
// value of one byte.

/// The number of data bytes in a block.
pub const DATA_LEN: usize = 191;

/// The number of parity bytes added to each block. Repairs up to half as
/// many wrong bytes: 32.
pub const PARITY_LEN: usize = 64;

/// The size of a protected block: 255, the most Reed-Solomon allows with
/// one-byte symbols.
pub const BLOCK_LEN: usize = DATA_LEN + PARITY_LEN;

/// Cuts `data` into blocks of 191 bytes and adds 64 parity bytes to each.
/// The last block is filled with zeros up to 191 bytes.
///
/// Borrows the data and returns the protected bytes as a new `Vec<u8>`, whose
/// length is a multiple of 255.
pub fn protect(data: &[u8]) -> Vec<u8> {
    let encoder = Encoder::new(PARITY_LEN);
    let mut coded = Vec::with_capacity(data.len().div_ceil(DATA_LEN) * BLOCK_LEN);

    for chunk in data.chunks(DATA_LEN) {
        // A block of exactly DATA_LEN zeros, then the chunk copied over its
        // start. If the chunk is shorter (the last one), zeros remain after it.
        let mut block = [0u8; DATA_LEN];
        block[..chunk.len()].copy_from_slice(chunk);

        // The result is the 191 data bytes followed by the 64 parity bytes.
        coded.extend_from_slice(&encoder.encode(&block));
    }

    coded
}

/// Repairs each block of 255 bytes and returns the data bytes, without the
/// parity. The zeros added by `protect` to the last block are still there:
/// the caller knows the real length from the header.
///
/// Fails if the length is not whole blocks, or if a block has more wrong bytes
/// than can be repaired. No data is returned in that case.
pub fn repair(coded: &[u8]) -> Result<Vec<u8>, CodecError> {
    if !coded.len().is_multiple_of(BLOCK_LEN) {
        return Err(CodecError::IncompleteBlock {
            length: coded.len(),
        });
    }

    let decoder = Decoder::new(PARITY_LEN);
    let mut data = Vec::with_capacity(coded.len() / BLOCK_LEN * DATA_LEN);

    for block in coded.chunks(BLOCK_LEN) {
        // `None`: we do not know where the errors are; the decoder finds them.
        //
        // `correct` returns `Result<Buffer, DecoderError>`, but this function
        // returns `Result<_, CodecError>`. The `?` still works, because of the
        // `From` implementation below: on an error, `?` calls
        // `CodecError::from(error)` for us before returning it.
        let repaired = decoder.correct(block, None)?;
        data.extend_from_slice(repaired.data());
    }

    Ok(data)
}

// RUST IDEA (trait, with From as the example): a trait is a behaviour that a
// type promises to provide: a named set of functions, like an interface. The
// standard library defines the trait `From` like this:
//
//     trait From<T> {
//         fn from(value: T) -> Self;
//     }
//
// It means "I can be built from a T". Here we implement it for our type
// (`CodecError`) with T being the crate's error (`DecoderError`), and we write
// the one function the trait asks for.
//
// Other code can then rely on that promise without knowing our types. The `?`
// operator does exactly that: when the error types differ, it looks for a
// `From` implementation and uses it to convert. That is the whole mechanism
// behind `?` working in `repair` above.
impl From<DecoderError> for CodecError {
    fn from(error: DecoderError) -> CodecError {
        // A match with one arm today. If the crate ever adds another kind of
        // error, this stops compiling until we decide how to report it.
        match error {
            DecoderError::TooManyErrors => CodecError::TooManyErrors,
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::test_support::{Rng, corrupt_bytes};

    /// `data` followed by zeros up to a whole number of 191-byte blocks.
    fn padded(data: &[u8]) -> Vec<u8> {
        let mut bytes = data.to_vec();
        while !bytes.len().is_multiple_of(DATA_LEN) {
            bytes.push(0);
        }
        bytes
    }

    #[test]
    fn a_block_is_191_data_bytes_plus_64_parity_bytes() {
        assert_eq!(DATA_LEN, 191);
        assert_eq!(PARITY_LEN, 64);
        assert_eq!(BLOCK_LEN, 255);
    }

    #[test]
    fn protect_writes_whole_blocks_of_255() {
        assert_eq!(protect(&[]).len(), 0);
        assert_eq!(protect(&[1, 2, 3]).len(), 255);
        assert_eq!(protect(&[9; 191]).len(), 255);
        assert_eq!(protect(&[9; 192]).len(), 510);
    }

    #[test]
    fn protect_keeps_the_data_first_and_pads_with_zeros() {
        let coded = protect(&[1, 2, 3]);
        assert_eq!(coded[..3], [1, 2, 3]);
        assert_eq!(coded[3..DATA_LEN], [0; DATA_LEN - 3]);
    }

    #[test]
    fn repair_of_undamaged_blocks_returns_the_padded_data() {
        let data = Rng(1).bytes(500); // 3 blocks, the last one padded
        assert_eq!(repair(&protect(&data)), Ok(padded(&data)));
    }

    #[test]
    fn up_to_32_corrupted_bytes_in_every_block_are_repaired() {
        let mut rng = Rng(2);
        let data = rng.bytes(1000); // 6 blocks
        let mut coded = protect(&data);

        // `chunks_mut` lends each block for modification, one at a time.
        for block in coded.chunks_mut(BLOCK_LEN) {
            corrupt_bytes(block, 32, &mut rng);
        }

        assert_eq!(repair(&coded), Ok(padded(&data)));
    }

    #[test]
    fn a_block_with_too_many_errors_is_an_error_never_wrong_output() {
        let mut rng = Rng(3);
        let data = rng.bytes(500);
        let mut coded = protect(&data);

        // Only the middle block is damaged beyond repair; the others are intact.
        corrupt_bytes(&mut coded[BLOCK_LEN..2 * BLOCK_LEN], 33, &mut rng);

        assert_eq!(repair(&coded), Err(CodecError::TooManyErrors));
    }

    #[test]
    fn a_length_that_is_not_whole_blocks_is_an_error() {
        assert_eq!(
            repair(&[0; 254]),
            Err(CodecError::IncompleteBlock { length: 254 })
        );
    }
}
