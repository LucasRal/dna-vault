//! Measures how much noise the codec survives.
//!
//! For each file size and each error rate, it corrupts an encoded file 20
//! times with 20 different seeds and counts how often decoding gives back the
//! original. The result is a Markdown table on stdout; progress goes to stderr.
//!
//! Run it with:
//!
//!     cargo run --release --example measure
//!
//! Files in `examples/` are small programs that use the library like an
//! outside user would. They are not part of the `codec` program itself.
//!
//! RUST IDEA (debug vs release): `cargo build`, `cargo run` and `cargo test`
//! compile in "debug" mode by default: fast to compile, slow to run, with extra
//! checks (such as a panic when a number overflows). `--release` asks the
//! compiler to optimise: slower to compile, often 10 to 50 times faster to run.
//! This measurement decodes about a million blocks, so it needs `--release`.

use codec::noise::corrupt;
use codec::{decode, encode};
use rand::rngs::StdRng;
use rand::{RngExt, SeedableRng};

/// Each (size, rate) cell is tried this many times.
const TRIALS: u64 = 20;

/// The file sizes to test, with the label shown in the table.
const SIZES: [(&str, usize); 3] = [("10 KB", 10_000), ("100 KB", 100_000), ("1 MB", 1_000_000)];

fn main() {
    // Rates from 0.5% to 5.0% in steps of 0.5%. Counting in whole steps and
    // dividing avoids the small rounding errors of adding 0.005 ten times.
    let rates: Vec<f64> = (1..=10).map(|step| step as f64 * 0.005).collect();

    // The header row: one column per rate.
    print!("| File size |");
    for rate in &rates {
        print!(" {:.1}% |", rate * 100.0);
    }
    println!();
    print!("| --- |");
    for _ in &rates {
        print!(" --- |");
    }
    println!();

    for (label, size) in SIZES {
        // Random bytes stand in for an encrypted file. The seed is fixed, so
        // every run of this program measures the same files.
        let mut data_rng = StdRng::seed_from_u64(size as u64);
        let data: Vec<u8> = (0..size).map(|_| data_rng.random()).collect();
        let fasta = encode(&data);

        print!("| {label} |");
        for rate in &rates {
            // A closure used as a test: `filter` keeps the seeds for which it
            // returns true, and `count` counts them. It captures `fasta`,
            // `data` and `rate` from around it, read-only this time.
            let successes = (1..=TRIALS)
                .filter(|seed| {
                    let mut rng = StdRng::seed_from_u64(*seed);
                    let noisy = corrupt(&fasta, *rate, &mut rng);
                    // `as_ref` lets us compare without moving `data`.
                    decode(&noisy).as_ref() == Ok(&data)
                })
                .count();

            print!(" {successes}/{TRIALS} |");
            eprintln!("{label} at {:.1}%: {successes}/{TRIALS}", rate * 100.0);
        }
        println!();
    }
}
