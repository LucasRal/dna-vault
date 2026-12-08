# Codec threshold: how much noise the codec survives

Measured on 13 December 2026 (lesson 1.4), with the codec as specified in
`01-codec.md`: blocks of 191 data bytes plus 64 parity bytes, substitutions only.

## Result

For each file size and error rate, an encoded file was corrupted 20 times with
20 different seeds. Each cell is the number of trials where decoding returned
the original file. Every other trial ended in an error: `decode` checks the
SHA-256 after repair, so it cannot hand out data that differs from the original.

| File size | 0.5% | 1.0% | 1.5% | 2.0% | 2.5% | 3.0% | 3.5% | 4.0% | 4.5% | 5.0% |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| 10 KB | 20/20 | 20/20 | 20/20 | 18/20 | 2/20 | 0/20 | 0/20 | 0/20 | 0/20 | 0/20 |
| 100 KB | 20/20 | 20/20 | 20/20 | 2/20 | 0/20 | 0/20 | 0/20 | 0/20 | 0/20 | 0/20 |
| 1 MB | 20/20 | 20/20 | 17/20 | 0/20 | 0/20 | 0/20 | 0/20 | 0/20 | 0/20 | 0/20 |

The error rate is the share of letters replaced by another letter.

## Reading it for a 100 KB file

- Highest rate that always passed: **1.5%**.
- Lowest rate that always failed: **2.5%**.
- At 2.0% the outcome depends on the seed (2 of 20 passed).

## Demo values

- **Recover at 1%.** Not 1.5%: twenty trials cannot show a failure that happens
  once in a hundred runs, and the model below says that is what 1.5% is.
- **Fail at 4%.** Any rate from 2.5% fails for 100 KB; 4% leaves a wide margin
  and also fails for a 10 KB file.

With a fixed `--seed`, a run is fully repeatable, so the demo outcome does not
depend on chance at all.

## Why the threshold is where it is

A letter carries 2 bits, so a byte is 4 letters and is wrong if any of the 4 is
replaced. A block of 255 bytes is repaired if at most 32 of its bytes are wrong,
and a file decodes only if every one of its blocks is repaired. Larger files
have more blocks, so they fail at lower rates.

Expected values from that model (binomial distribution), for comparison:

| Rate | Wrong bytes per block, on average | Chance one block fails | 10 KB decodes (53 blocks) | 100 KB decodes (524 blocks) | 1 MB decodes (5,236 blocks) |
| --- | --- | --- | --- | --- | --- |
| 1.0% | 10 | 3 in a billion | 99.99999% | 99.9999% | 99.9985% |
| 1.5% | 15 | 2 in 100,000 | 99.9% | 99.0% | 90.4% |
| 2.0% | 20 | 0.28% | 86% | 23% | 0% |
| 2.5% | 25 | 5.0% | 6% | 0% | 0% |
| 4.0% | 38 | 85% | 0% | 0% | 0% |

The measurement agrees with the model: 18/20 against 86%, 2/20 against 23%,
17/20 against 90%.

## How to reproduce

```bash
cd codec
cargo run --release --example measure
```

It takes about half a minute and prints the first table. The files and the
noise are seeded, so the numbers are the same on every run with the same
`Cargo.lock` (a different version of the `rand` crate may draw different
numbers from the same seed).

To try one case by hand:

```bash
cargo run --release -- encode some-file design.fasta
cargo run --release -- corrupt design.fasta noisy.fasta --rate 0.01 --seed 42
cargo run --release -- decode noisy.fasta recovered-file
```

## Limits of this measurement

- Substitutions only. Real reads also have inserted and deleted letters, which
  this codec does not handle.
- Errors are independent and equally likely everywhere. Real errors cluster.
- 20 trials per cell: "20/20" means "no failure seen", not "cannot fail".
