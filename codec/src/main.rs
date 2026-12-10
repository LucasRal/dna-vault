// The program is deliberately thin: it reads the arguments and the files, and
// leaves all the logic to the library (lib.rs), where it is tested.
// `codec::` refers to that library.

use std::fs;
use std::path::PathBuf;
use std::process::ExitCode;

use clap::{Parser, Subcommand};
use rand::SeedableRng;
use rand::rngs::StdRng;

// RUST IDEA (derive macros from a crate): `#[derive(Parser)]` makes clap write
// the argument-reading code from the shape of this struct. The `///` comments
// become the text of `codec --help`.

/// Encodes files into DNA strands (FASTA) and back.
#[derive(Parser)]
#[command(name = "codec", version)]
struct Cli {
    #[command(subcommand)]
    command: Command,
}

// An enum again: the program runs exactly one of these commands, and each
// variant carries its own arguments.
#[derive(Subcommand)]
enum Command {
    /// Turn a file into DNA strands (FASTA)
    Encode {
        /// The file to encode
        input: PathBuf,
        /// Where to write the FASTA file
        output: PathBuf,
    },
    /// Turn DNA strands (FASTA) back into the original file
    Decode {
        /// The FASTA file to decode
        input: PathBuf,
        /// Where to write the recovered file
        output: PathBuf,
        /// Also write what the repair did, as JSON, on success and on failure
        // `Option<PathBuf>` makes the option optional: `None` when absent.
        #[arg(long)]
        report: Option<PathBuf>,
    },
    /// Simulate read errors: replace a share of the letters of a FASTA file
    Corrupt {
        /// The FASTA file to damage
        input: PathBuf,
        /// Where to write the damaged FASTA file
        output: PathBuf,
        /// The share of letters to replace, from 0 to 1 (0.01 means 1%)
        // `long` makes this an option written `--rate 0.01`, not a position.
        // `value_parser` names the function that checks and converts the text.
        #[arg(long, value_parser = parse_rate)]
        rate: f64,
        /// The seed of the random generator: the same seed gives the same file
        #[arg(long)]
        seed: u64,
    },
}

/// Reads a rate typed on the command line and checks it is between 0 and 1.
fn parse_rate(text: &str) -> Result<f64, String> {
    // `parse` knows which type to produce from the type we ask for here.
    let rate: f64 = text
        .parse()
        .map_err(|_| format!("'{text}' is not a number"))?;

    if (0.0..=1.0).contains(&rate) {
        Ok(rate)
    } else {
        Err(format!("the rate must be between 0 and 1, got {rate}"))
    }
}

// Returning `ExitCode` from `main` sets the exit code of the program:
// 0 for success, 1 for failure.
fn main() -> ExitCode {
    // Reads the arguments. On wrong usage, clap prints help and exits itself.
    let cli = Cli::parse();

    match run(cli.command) {
        Ok(()) => ExitCode::SUCCESS,
        Err(message) => {
            // `eprintln!` writes to stderr, keeping stdout clean.
            eprintln!("codec: error: {message}");
            ExitCode::FAILURE
        }
    }
}

/// Runs one command. `Ok(())` means "done, nothing to return": `()` is the
/// empty value. The error is a ready-to-print message.
fn run(command: Command) -> Result<(), String> {
    match command {
        Command::Encode { input, output } => {
            // RUST IDEA (map_err then ?): `fs::read` fails with an
            // `std::io::Error`, but this function returns a `String` error.
            // `map_err` converts one into the other with a closure (`|e| ...`
            // is a small unnamed function taking the error `e`); then `?`
            // returns it if there is one.
            let data =
                fs::read(&input).map_err(|e| format!("cannot read {}: {e}", input.display()))?;

            let fasta = codec::encode(&data);

            fs::write(&output, fasta)
                .map_err(|e| format!("cannot write {}: {e}", output.display()))?;
        }
        Command::Decode {
            input,
            output,
            report,
        } => {
            let fasta = fs::read_to_string(&input)
                .map_err(|e| format!("cannot read {}: {e}", input.display()))?;

            let (result, numbers) = codec::decode_with_report(&fasta);

            // The report is written first, and in both cases: it is how the
            // caller learns how close a failed decode was. It holds three
            // counts and never a byte of the file.
            //
            // `if let Some(path) = report` runs only when the option was given.
            if let Some(path) = report {
                // `to_string` can fail for some types (a map with keys that
                // are not text, for example), so it returns a Result.
                let json = serde_json::to_string(&numbers)
                    .map_err(|e| format!("cannot write the report: {e}"))?;
                fs::write(&path, json + "\n")
                    .map_err(|e| format!("cannot write {}: {e}", path.display()))?;
            }

            // If decoding failed, `?` leaves `run` here: the line that writes
            // the output file below is never reached (rule 5).
            let data = result.map_err(|e| format!("cannot decode {}: {e}", input.display()))?;

            fs::write(&output, data)
                .map_err(|e| format!("cannot write {}: {e}", output.display()))?;
        }
        Command::Corrupt {
            input,
            output,
            rate,
            seed,
        } => {
            let fasta = fs::read_to_string(&input)
                .map_err(|e| format!("cannot read {}: {e}", input.display()))?;

            // Build the generator from the seed. `mut` because drawing
            // numbers changes it; `&mut rng` lends it to `corrupt` for that.
            let mut rng = StdRng::seed_from_u64(seed);
            let noisy = codec::noise::corrupt(&fasta, rate, &mut rng);

            fs::write(&output, noisy)
                .map_err(|e| format!("cannot write {}: {e}", output.display()))?;
        }
    }

    Ok(())
}
