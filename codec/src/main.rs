// The program is deliberately thin: it reads the arguments and the files, and
// leaves all the logic to the library (lib.rs), where it is tested.
// `codec::` refers to that library.

use std::fs;
use std::path::PathBuf;
use std::process::ExitCode;

use clap::{Parser, Subcommand};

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
    },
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
        Command::Decode { input, output } => {
            let fasta = fs::read_to_string(&input)
                .map_err(|e| format!("cannot read {}: {e}", input.display()))?;

            // If decoding fails, `?` leaves `run` here: the line that writes
            // the output file below is never reached (rule 5).
            let data = codec::decode(&fasta)
                .map_err(|e| format!("cannot decode {}: {e}", input.display()))?;

            fs::write(&output, data)
                .map_err(|e| format!("cannot write {}: {e}", output.display()))?;
        }
    }

    Ok(())
}
