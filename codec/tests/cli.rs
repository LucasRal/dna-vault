//! Tests of the real program, run the way a person or the Go worker runs it.
//!
//! Files in `tests/` are "integration tests": each is compiled as a separate
//! program that can only use the public parts of the codec.

use std::fs;
use std::path::PathBuf;
use std::process::Command;

/// Runs the compiled `codec` program with the given arguments.
fn codec(args: &[&str]) -> std::process::Output {
    // Cargo builds the program before the tests and puts its path in this
    // variable at compile time.
    Command::new(env!("CARGO_BIN_EXE_codec"))
        .args(args)
        .output()
        .expect("the codec program starts")
}

/// A fresh, empty folder for one test, inside cargo's own temporary folder.
fn work_dir(name: &str) -> PathBuf {
    let dir = PathBuf::from(env!("CARGO_TARGET_TMPDIR")).join(name);
    let _ = fs::remove_dir_all(&dir);
    fs::create_dir_all(&dir).expect("the test folder can be created");
    dir
}

#[test]
fn encode_then_decode_gives_back_the_same_file() {
    let dir = work_dir("cli_round_trip");
    let original = dir.join("original.bin");
    let fasta = dir.join("design.fasta");
    let restored = dir.join("restored.bin");
    let data: Vec<u8> = (0..5000u32).map(|i| (i % 251) as u8).collect();
    fs::write(&original, &data).unwrap();

    let encode = codec(&[
        "encode",
        original.to_str().unwrap(),
        fasta.to_str().unwrap(),
    ]);
    assert!(encode.status.success(), "encode failed: {encode:?}");
    assert!(
        fs::read_to_string(&fasta)
            .unwrap()
            .starts_with(">strand_000001\n")
    );

    let decode = codec(&[
        "decode",
        fasta.to_str().unwrap(),
        restored.to_str().unwrap(),
    ]);
    assert!(decode.status.success(), "decode failed: {decode:?}");

    assert_eq!(fs::read(&restored).unwrap(), data);
}

#[test]
fn a_failed_decode_exits_with_1_and_writes_no_file() {
    let dir = work_dir("cli_decode_failure");
    let original = dir.join("original.bin");
    let fasta = dir.join("design.fasta");
    let restored = dir.join("restored.bin");
    fs::write(
        &original,
        b"a file that must come back intact or not at all",
    )
    .unwrap();
    codec(&[
        "encode",
        original.to_str().unwrap(),
        fasta.to_str().unwrap(),
    ]);

    // Damage the design beyond repair: swap every A with C and every C with
    // A. Titles have no capital letters, so only the strands change.
    let text: String = fs::read_to_string(&fasta)
        .unwrap()
        .chars()
        .map(|c| match c {
            'A' => 'C',
            'C' => 'A',
            other => other,
        })
        .collect();
    fs::write(&fasta, text).unwrap();

    let decode = codec(&[
        "decode",
        fasta.to_str().unwrap(),
        restored.to_str().unwrap(),
    ]);

    assert_eq!(decode.status.code(), Some(1));
    let stderr = String::from_utf8_lossy(&decode.stderr);
    assert!(
        stderr.contains("too many errors"),
        "unclear message: {stderr}"
    );
    assert!(decode.stdout.is_empty(), "nothing belongs on stdout");
    assert!(!restored.exists(), "a failed decode must not write a file");
}

#[test]
fn a_design_with_one_wrong_letter_is_still_decoded() {
    let dir = work_dir("cli_repair");
    let original = dir.join("original.bin");
    let fasta = dir.join("design.fasta");
    let restored = dir.join("restored.bin");
    let data = b"a file that must come back intact or not at all";
    fs::write(&original, data).unwrap();
    codec(&[
        "encode",
        original.to_str().unwrap(),
        fasta.to_str().unwrap(),
    ]);

    // Change one letter: the last one of the file.
    let mut text = fs::read_to_string(&fasta).unwrap().trim_end().to_string();
    let last = text.pop().unwrap();
    text.push(if last == 'A' { 'C' } else { 'A' });
    fs::write(&fasta, text).unwrap();

    let decode = codec(&[
        "decode",
        fasta.to_str().unwrap(),
        restored.to_str().unwrap(),
    ]);

    assert!(decode.status.success(), "decode failed: {decode:?}");
    assert_eq!(fs::read(&restored).unwrap(), data);
}

#[test]
fn a_missing_input_file_exits_with_1() {
    let dir = work_dir("cli_missing_input");
    let missing = dir.join("nothing-here.fasta");
    let restored = dir.join("restored.bin");

    let decode = codec(&[
        "decode",
        missing.to_str().unwrap(),
        restored.to_str().unwrap(),
    ]);

    assert_eq!(decode.status.code(), Some(1));
    assert!(!restored.exists());
}

#[test]
fn corrupt_at_1_percent_still_decodes_and_is_repeatable() {
    let dir = work_dir("cli_corrupt");
    let original = dir.join("original.bin");
    let fasta = dir.join("design.fasta");
    let noisy = dir.join("noisy.fasta");
    let noisy_again = dir.join("noisy-again.fasta");
    let restored = dir.join("restored.bin");
    let data: Vec<u8> = (0..20_000u32).map(|i| (i % 251) as u8).collect();
    fs::write(&original, &data).unwrap();
    codec(&[
        "encode",
        original.to_str().unwrap(),
        fasta.to_str().unwrap(),
    ]);

    let corrupt = codec(&[
        "corrupt",
        fasta.to_str().unwrap(),
        noisy.to_str().unwrap(),
        "--rate",
        "0.01",
        "--seed",
        "42",
    ]);
    assert!(corrupt.status.success(), "corrupt failed: {corrupt:?}");
    codec(&[
        "corrupt",
        fasta.to_str().unwrap(),
        noisy_again.to_str().unwrap(),
        "--rate",
        "0.01",
        "--seed",
        "42",
    ]);

    let clean_text = fs::read_to_string(&fasta).unwrap();
    let noisy_text = fs::read_to_string(&noisy).unwrap();
    assert_ne!(noisy_text, clean_text, "nothing was corrupted");
    assert_eq!(noisy_text, fs::read_to_string(&noisy_again).unwrap());

    let decode = codec(&[
        "decode",
        noisy.to_str().unwrap(),
        restored.to_str().unwrap(),
    ]);
    assert!(decode.status.success(), "decode failed: {decode:?}");
    assert_eq!(fs::read(&restored).unwrap(), data);
}

#[test]
fn corrupt_at_10_percent_makes_decode_fail_with_no_file() {
    let dir = work_dir("cli_corrupt_too_much");
    let original = dir.join("original.bin");
    let fasta = dir.join("design.fasta");
    let noisy = dir.join("noisy.fasta");
    let restored = dir.join("restored.bin");
    let data: Vec<u8> = (0..20_000u32).map(|i| (i % 251) as u8).collect();
    fs::write(&original, &data).unwrap();
    codec(&[
        "encode",
        original.to_str().unwrap(),
        fasta.to_str().unwrap(),
    ]);
    codec(&[
        "corrupt",
        fasta.to_str().unwrap(),
        noisy.to_str().unwrap(),
        "--rate",
        "0.10",
        "--seed",
        "42",
    ]);

    let decode = codec(&[
        "decode",
        noisy.to_str().unwrap(),
        restored.to_str().unwrap(),
    ]);

    assert_eq!(decode.status.code(), Some(1));
    assert!(!restored.exists(), "a failed decode must not write a file");
}

#[test]
fn corrupt_rejects_a_rate_outside_0_to_1() {
    let dir = work_dir("cli_corrupt_bad_rate");
    let fasta = dir.join("design.fasta");
    let noisy = dir.join("noisy.fasta");
    fs::write(&fasta, ">strand_000001\nACGT\n").unwrap();

    let corrupt = codec(&[
        "corrupt",
        fasta.to_str().unwrap(),
        noisy.to_str().unwrap(),
        "--rate",
        "1.5",
        "--seed",
        "42",
    ]);

    assert!(!corrupt.status.success());
    assert!(!noisy.exists());
}

/// Encodes 20,000 bytes, damages the design at `rate` with seed 42, and runs
/// `decode --report`. Returns the folder, the original data and the output of
/// the decode command.
fn decode_with_report_at(name: &str, rate: &str) -> (PathBuf, Vec<u8>, std::process::Output) {
    let dir = work_dir(name);
    let original = dir.join("original.bin");
    let fasta = dir.join("design.fasta");
    let noisy = dir.join("noisy.fasta");
    let data: Vec<u8> = (0..20_000u32).map(|i| (i % 251) as u8).collect();
    fs::write(&original, &data).unwrap();
    codec(&[
        "encode",
        original.to_str().unwrap(),
        fasta.to_str().unwrap(),
    ]);
    codec(&[
        "corrupt",
        fasta.to_str().unwrap(),
        noisy.to_str().unwrap(),
        "--rate",
        rate,
        "--seed",
        "42",
    ]);

    let decode = codec(&[
        "decode",
        noisy.to_str().unwrap(),
        dir.join("restored.bin").to_str().unwrap(),
        "--report",
        dir.join("report.json").to_str().unwrap(),
    ]);
    (dir, data, decode)
}

/// Reads the report file back into the codec's own `Report` type.
fn read_report(dir: &std::path::Path) -> codec::Report {
    let text = fs::read_to_string(dir.join("report.json")).expect("the report file exists");
    serde_json::from_str(&text).expect("the report is valid JSON with the three fields")
}

#[test]
fn a_successful_decode_writes_a_report_of_what_it_corrected() {
    let (dir, data, decode) = decode_with_report_at("cli_report_success", "0.01");

    assert!(decode.status.success(), "decode failed: {decode:?}");
    assert_eq!(fs::read(dir.join("restored.bin")).unwrap(), data);

    let report = read_report(&dir);
    // 20,000 bytes + 41 of header = 20,041 bytes = 105 blocks of 191.
    assert_eq!(report.blocks, 105);
    assert_eq!(report.failed_blocks, 0);
    // At 1% of letters, about 4% of the 26,775 coded bytes are wrong.
    assert!(
        (700..1500).contains(&report.corrected_bytes),
        "corrected {} bytes",
        report.corrected_bytes
    );
}

#[test]
fn a_failed_decode_writes_a_report_and_no_file() {
    let (dir, _data, decode) = decode_with_report_at("cli_report_failure", "0.04");

    assert_eq!(decode.status.code(), Some(1));
    assert!(
        !dir.join("restored.bin").exists(),
        "a failed decode must not write a file"
    );

    let report = read_report(&dir);
    assert_eq!(report.blocks, 105);
    assert!(report.failed_blocks > 0, "no failed block in {report:?}");
    assert!(report.failed_blocks <= report.blocks);
}

#[test]
fn a_decode_of_a_clean_design_reports_zero_corrections() {
    let (dir, _data, decode) = decode_with_report_at("cli_report_clean", "0");

    assert!(decode.status.success(), "decode failed: {decode:?}");
    let text = fs::read_to_string(dir.join("report.json")).unwrap();
    assert_eq!(
        text.trim(),
        r#"{"blocks":105,"corrected_bytes":0,"failed_blocks":0}"#
    );
}

#[test]
fn decode_without_report_writes_no_report() {
    let dir = work_dir("cli_no_report");
    let original = dir.join("original.bin");
    let fasta = dir.join("design.fasta");
    fs::write(&original, b"hello").unwrap();
    codec(&[
        "encode",
        original.to_str().unwrap(),
        fasta.to_str().unwrap(),
    ]);

    let decode = codec(&[
        "decode",
        fasta.to_str().unwrap(),
        dir.join("restored.bin").to_str().unwrap(),
    ]);

    assert!(decode.status.success());
    // Only the three files this test made.
    assert_eq!(fs::read_dir(&dir).unwrap().count(), 3);
}
