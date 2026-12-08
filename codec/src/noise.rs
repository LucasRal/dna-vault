//! Noise: a simulation of read errors, for tests and for the demo.
//!
//! Reading DNA back is not perfect. Here each letter is replaced, with a given
//! probability, by one of the three other letters. Only substitutions: no
//! letter is ever added or removed (a stated simplification of the prototype).

use crate::Base;
use rand::RngExt;
use rand::rngs::StdRng;

/// Returns a copy of the FASTA text where each letter was replaced, with
/// probability `rate`, by one of the 3 other letters. Titles (lines starting
/// with `>`) and line breaks are copied unchanged.
///
/// `rate` is a share between 0.0 and 1.0: 0.01 means 1% of the letters.
/// `f64` is a 64-bit floating-point number, the type for values like 0.01.
///
/// RUST IDEA (why `rng: &mut StdRng`): a random number generator is a small
/// piece of state. Each number it gives is computed from that state, which
/// then changes so the next number is different. Drawing a number therefore
/// MODIFIES the generator, so we need `&mut`: permission to change something
/// we borrowed. With a plain `&` this would not compile. Taking it from the
/// caller (and not creating one here) lets the caller choose the seed.
///
/// RUST IDEA (seeding): the generator is not truly random. It is a formula
/// that turns its starting state, the seed, into a long sequence of numbers
/// that look random. The same seed always gives the same sequence, so a
/// corrupted file can be reproduced exactly: same seed, same wrong letters.
///
/// # Panics
///
/// If `rate` is not between 0 and 1. That is a mistake in the calling code,
/// not something that depends on the data, so it is a panic and not a `Result`.
pub fn corrupt(fasta: &str, rate: f64, rng: &mut StdRng) -> String {
    assert!(
        (0.0..=1.0).contains(&rate),
        "the rate must be between 0 and 1, got {rate}"
    );

    let mut noisy = String::with_capacity(fasta.len());

    // `split_inclusive` cuts at each line break and keeps the line break at
    // the end of each piece, so the text can be rebuilt exactly.
    for line in fasta.split_inclusive('\n') {
        if line.starts_with('>') {
            // A title: copy it as it is.
            noisy.push_str(line);
        } else {
            // RUST IDEA (a closure that captures): `|letter| ...` is a small
            // unnamed function called once per character. Unlike a normal
            // function, it can use variables from around it: here `rate` and
            // `rng`. That is called capturing. Because it draws numbers from
            // `rng`, it captures it mutably, which Rust allows as long as
            // nothing else uses `rng` while the closure is alive.
            let letters = line.chars().map(|letter| {
                // `Some(base) if ...` is a match arm with a guard: it is
                // taken only if the letter is a base AND the draw says to
                // change it. `random_bool(rate)` is true with probability
                // `rate`. Everything else (`_`) is copied unchanged: a letter
                // we keep, or a line break.
                match Base::from_char(letter) {
                    Some(base) if rng.random_bool(rate) => other_base(base, rng).to_char(),
                    _ => letter,
                }
            });

            // `extend` adds every item of the iterator to the String.
            noisy.extend(letters);
        }
    }

    noisy
}

/// One of the three letters that are not `base`, each equally likely.
fn other_base(base: Base, rng: &mut StdRng) -> Base {
    // Letters are the numbers 0 to 3. Adding 1, 2 or 3 and keeping the two
    // lowest bits (which `from_bits` does) always lands on a different letter.
    let step: u8 = rng.random_range(1..=3);
    Base::from_bits(base.to_bits() + step)
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::{CodecError, decode, encode};
    use rand::SeedableRng;

    /// Random bytes that are the same on every run: a stand-in for an
    /// encrypted file.
    fn sample_data(len: usize) -> Vec<u8> {
        crate::test_support::Rng(99).bytes(len)
    }

    /// How many characters differ between two texts of the same length.
    fn differences(a: &str, b: &str) -> usize {
        assert_eq!(a.len(), b.len());
        a.chars().zip(b.chars()).filter(|(x, y)| x != y).count()
    }

    #[test]
    fn rate_0_changes_nothing() {
        let fasta = encode(&sample_data(1000));
        let mut rng = StdRng::seed_from_u64(42);

        assert_eq!(corrupt(&fasta, 0.0, &mut rng), fasta);
    }

    #[test]
    fn the_same_seed_gives_the_same_output() {
        let fasta = encode(&sample_data(1000));

        let first = corrupt(&fasta, 0.05, &mut StdRng::seed_from_u64(42));
        let second = corrupt(&fasta, 0.05, &mut StdRng::seed_from_u64(42));
        let other_seed = corrupt(&fasta, 0.05, &mut StdRng::seed_from_u64(43));

        assert_eq!(first, second);
        assert_ne!(first, other_seed);
        assert_ne!(first, fasta);
    }

    #[test]
    fn at_rate_1_every_letter_changes() {
        let fasta = encode(&sample_data(1000));
        let mut rng = StdRng::seed_from_u64(42);

        let noisy = corrupt(&fasta, 1.0, &mut rng);

        // Compare line by line: titles identical, every letter different,
        // and each new letter is still one of A, C, G, T.
        assert_eq!(noisy.lines().count(), fasta.lines().count());
        for (before, after) in fasta.lines().zip(noisy.lines()) {
            if before.starts_with('>') {
                assert_eq!(after, before);
            } else {
                assert_eq!(differences(before, after), before.len());
                assert!(after.chars().all(|c| "ACGT".contains(c)));
            }
        }
    }

    #[test]
    fn titles_and_line_breaks_are_never_touched() {
        let fasta = ">strand_000001\r\nACGTACGT\r\n\r\n>strand_000002\nGGCC";
        let mut rng = StdRng::seed_from_u64(42);

        let noisy = corrupt(fasta, 1.0, &mut rng);

        assert_eq!(noisy.len(), fasta.len());
        assert!(noisy.starts_with(">strand_000001\r\n"));
        assert!(noisy.contains("\r\n\r\n>strand_000002\n"));
        assert!(!noisy.ends_with('\n'));
    }

    #[test]
    fn the_share_of_changed_letters_is_close_to_the_rate() {
        let fasta = encode(&sample_data(100_000)); // about 536,000 letters
        let letters = fasta
            .lines()
            .filter(|l| !l.starts_with('>'))
            .map(str::len)
            .sum::<usize>();
        let mut rng = StdRng::seed_from_u64(42);

        let noisy = corrupt(&fasta, 0.01, &mut rng);

        let share = differences(&fasta, &noisy) as f64 / letters as f64;
        assert!((0.009..0.011).contains(&share), "share was {share}");
    }

    #[test]
    fn all_three_other_letters_are_used() {
        let fasta = format!(">strand_000001\n{}\n", "A".repeat(3000));
        let mut rng = StdRng::seed_from_u64(42);

        let noisy = corrupt(&fasta, 1.0, &mut rng);

        for letter in ['C', 'G', 'T'] {
            let count = noisy.chars().filter(|c| *c == letter).count();
            assert!(
                (800..1200).contains(&count),
                "{letter} appears {count} times"
            );
        }
    }

    #[test]
    fn a_100_kb_file_at_1_percent_decodes_with_seed_42() {
        let data = sample_data(100_000);
        let fasta = encode(&data);
        let mut rng = StdRng::seed_from_u64(42);

        let noisy = corrupt(&fasta, 0.01, &mut rng);

        assert_ne!(noisy, fasta);
        assert_eq!(decode(&noisy), Ok(data));
    }

    #[test]
    fn at_10_percent_decode_returns_an_error() {
        let data = sample_data(100_000);
        let fasta = encode(&data);
        let mut rng = StdRng::seed_from_u64(42);

        let noisy = corrupt(&fasta, 0.10, &mut rng);

        assert_eq!(decode(&noisy), Err(CodecError::TooManyErrors));
    }

    #[test]
    #[should_panic(expected = "between 0 and 1")]
    fn a_rate_outside_0_to_1_is_a_programming_error() {
        corrupt(
            ">strand_000001\nACGT\n",
            1.5,
            &mut StdRng::seed_from_u64(42),
        );
    }
}
