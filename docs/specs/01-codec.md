# 01: Codec

Deliverable: D1 in `docs/plan.md`. Branch: `d1-codec`.

## Goal

A Rust command-line program that turns encrypted bytes into DNA strands and back,
repairing read errors with Reed-Solomon, and failing cleanly when it cannot.

## In scope

- `encode`, `decode` and `corrupt` commands.
- Reed-Solomon error correction and a SHA-256 integrity check.
- Measuring the real error threshold and recording it in
  `docs/specs/codec-threshold.md`.

## Out of scope

- Insertions and deletions (substitutions only).
- Sequence constraints such as GC balance or repeated letters.
- Any network, database or async code: the codec is pure computation.
- Stretch goals, in order, only if D1 finishes early: a strand index inside each
  strand; random strand loss with a second layer of error correction.

## Specification

- **Input:** the encrypted bytes. The codec prepends a header: format version
  (1 byte), original length (8 bytes, big-endian), SHA-256 of the original
  (32 bytes).
- **Error correction:** blocks of 191 data bytes plus 64 Reed-Solomon parity
  bytes, 255 bytes in total; the last block is padded with zeros. Each block
  corrects up to 32 wrong bytes at unknown positions.
- **Mapping:** 2 bits per letter, most significant bits first:
  00 = A, 01 = C, 10 = G, 11 = T.
- **Output:** strands of 120 letters (30 bytes) in a FASTA file, titles
  `>strand_000001`, ... in order.
- **Integrity:** decode checks length and SHA-256 and returns an error on
  mismatch, never partial or wrong data. Beyond 32 bad bytes a block can be
  "repaired" into wrong data, so this check is mandatory.
- **CLI:**
  - `codec encode <in> <out>`
  - `codec decode <in> <out>` (exit code 1 and no output file on failure)
  - `codec corrupt <in> <out> --rate <r> --seed <n>` (substitutions only,
    titles untouched)
- **Overhead:** 1.34 times the input; about 5.3 letters per input byte.
- **Expected tolerance:** clean recovery at 1% substituted letters; failure from
  about 2 to 3%, lower for larger files (every block must decode).
- **Known simplifications, stated openly:** substitutions only; strand order
  kept by the file; no sequence constraints.

## Acceptance tests

- [ ] Round trip returns identical bytes for an empty file, a 1-byte file and a
      1 MB file.
- [ ] Decode succeeds at 1% substituted letters.
- [ ] Decode fails with a clear error, never wrong output, at 10% substituted
      letters.

## Rules touched

- Rule 5 (a failed decode is a failure): `decode` returns an error, exits with
  code 1 and writes no output file. The 10% test proves it.

## Open questions

- [x] Does the `reed-solomon` crate correct errors at unknown positions as
      expected? Yes: proven by `codec/tests/reed_solomon_crate.rs` (lesson 1.3).
- [x] What is the measured failure threshold? See `codec-threshold.md`: a
      100 KB file always decoded up to 1.5% and always failed from 2.5%.
