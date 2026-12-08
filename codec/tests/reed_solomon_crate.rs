//! Proof that the `reed-solomon` crate does what the codec needs, tested on
//! the crate alone, before the codec relies on it.
//!
//! The question: can it repair bytes that are wrong at UNKNOWN positions?
//! Read errors do not announce where they are, so a crate that only fills
//! known gaps ("erasures") would be the wrong tool.

use reed_solomon::{Decoder, Encoder};

const DATA_LEN: usize = 191;
const PARITY_LEN: usize = 64;

/// A tiny random number generator (xorshift), so the tests need no extra
/// crate and give the same numbers on every run for a given seed.
struct Rng(u64);

impl Rng {
    fn next(&mut self) -> u64 {
        self.0 ^= self.0 << 13;
        self.0 ^= self.0 >> 7;
        self.0 ^= self.0 << 17;
        self.0
    }
}

/// 191 random bytes, protected with 64 parity bytes: a block of 255.
fn random_block(rng: &mut Rng) -> (Vec<u8>, Vec<u8>) {
    let data: Vec<u8> = (0..DATA_LEN).map(|_| rng.next() as u8).collect();
    let block = Encoder::new(PARITY_LEN).encode(&data).to_vec();
    (data, block)
}

/// Makes `count` bytes of the block wrong, at distinct random positions.
fn corrupt(block: &mut [u8], count: usize, rng: &mut Rng) {
    let mut positions: Vec<usize> = (0..block.len()).collect();
    for i in 0..count {
        // Pick one of the positions not used yet.
        let j = i + (rng.next() as usize) % (positions.len() - i);
        positions.swap(i, j);
        // XOR with a value from 1 to 255 always changes the byte.
        block[positions[i]] ^= 1 + (rng.next() % 255) as u8;
    }
}

#[test]
fn a_block_is_255_bytes_with_the_data_first() {
    let (data, block) = random_block(&mut Rng(1));
    assert_eq!(block.len(), DATA_LEN + PARITY_LEN);
    assert_eq!(block[..DATA_LEN], data[..]);
}

#[test]
fn corrects_32_errors_at_unknown_positions() {
    for seed in 1..=200 {
        let mut rng = Rng(seed);
        let (data, mut block) = random_block(&mut rng);
        corrupt(&mut block, 32, &mut rng);

        // `None`: we give no hint about where the errors are.
        let repaired = Decoder::new(PARITY_LEN)
            .correct(&block, None)
            .expect("32 errors are within what 64 parity bytes can fix");

        assert_eq!(repaired.data(), &data[..], "seed {seed}");
    }
}

#[test]
fn reports_40_errors_as_an_error_not_as_data() {
    for seed in 1..=200 {
        let mut rng = Rng(seed);
        let (_, mut block) = random_block(&mut rng);
        corrupt(&mut block, 40, &mut rng);

        let result = Decoder::new(PARITY_LEN).correct(&block, None);

        // Measured on thousands of blocks: beyond 32 errors the crate answers
        // "too many errors". In theory a badly damaged block can still be
        // "repaired" into another valid block, which is why the codec keeps
        // its SHA-256 check after repair.
        assert!(result.is_err(), "seed {seed}: 40 errors gave data back");
    }
}

#[test]
fn the_limit_is_exactly_32() {
    let mut rng = Rng(7);
    let (data, block) = random_block(&mut rng);

    let mut at_limit = block.clone();
    corrupt(&mut at_limit, 32, &mut rng);
    let repaired = Decoder::new(PARITY_LEN).correct(&at_limit, None).unwrap();
    assert_eq!(repaired.data(), &data[..]);

    let mut over_limit = block.clone();
    corrupt(&mut over_limit, 33, &mut rng);
    assert!(Decoder::new(PARITY_LEN).correct(&over_limit, None).is_err());
}
