//! Strands: the letters cut into pieces of 120 and written as a FASTA file.
//!
//! FASTA is a plain text format: a title line starting with `>`, then the
//! letters, repeated for each strand.
//!
//! ```text
//! >strand_000001
//! ACGT...
//! >strand_000002
//! ACGT...
//! ```

use crate::CodecError;

/// The number of letters in a strand (the last strand may be shorter).
pub const STRAND_LEN: usize = 120;

/// Cuts `letters` into strands of 120 and writes them as FASTA text.
///
/// Borrows the letters (`&str`) and returns a new `String` owned by the caller.
pub fn to_fasta(letters: &str) -> String {
    let mut fasta = String::new();

    for (position, letter) in letters.chars().enumerate() {
        // Every 120 letters, start a new strand: close the previous line and
        // write the next title.
        if position.is_multiple_of(STRAND_LEN) {
            if position > 0 {
                fasta.push('\n');
            }
            // `{:06}` prints the number with 6 digits, padded with zeros.
            fasta.push_str(&format!(">strand_{:06}\n", position / STRAND_LEN + 1));
        }
        fasta.push(letter);
    }

    if !letters.is_empty() {
        fasta.push('\n');
    }

    fasta
}

/// Reads FASTA text and returns all the letters, joined in title order.
///
/// Titles must be `>strand_000001`, `>strand_000002`, ... with none missing
/// and none repeated. Their order in the file does not matter.
pub fn parse_fasta(fasta: &str) -> Result<String, CodecError> {
    // Each strand as a pair (a "tuple"): its number, then its letters.
    let mut strands: Vec<(usize, String)> = Vec::new();

    // RUST IDEA (iterator chain): each step takes the items of the step
    // before and passes on new ones. Nothing runs until the `for` loop asks
    // for items, one at a time, so no intermediate list is built.
    //
    //   lines()       the text, one line at a time (handles \n and \r\n)
    //   map(..)       transform each item: here, trim the spaces around it
    //   enumerate()   pair each item with its position: (0, line), (1, line)
    //   filter(..)    keep only the items for which the test is true
    //
    // `|(_, line)| !line.is_empty()` is a closure: a small unnamed function.
    // Its parameter is between the bars; `_` means "ignore this part".
    // `enumerate` comes before `filter` so that blank lines still count in
    // the line numbers we report.
    let lines = fasta
        .lines()
        .map(str::trim)
        .enumerate()
        .filter(|(_, line)| !line.is_empty());

    for (position, text) in lines {
        let line = position + 1; // people count lines from 1

        // `if let` is a `match` with a single interesting case: "if this is
        // `Some`, call what is inside `title` and run the block".
        if let Some(title) = text.strip_prefix('>') {
            // RUST IDEA (? on a Result): `parse_title` gives an Option, and
            // `ok_or` turns its `None` into our error. Then `?` either unwraps
            // the number, or returns the error from `parse_fasta` right here.
            let index = parse_title(title).ok_or(CodecError::MalformedFasta {
                line,
                reason: "a title must look like >strand_000001",
            })?;
            strands.push((index, String::new()));
        } else {
            // A line of letters belongs to the strand opened by the last title.
            // `last_mut` lends us that strand for modification, if there is one.
            match strands.last_mut() {
                Some((_, letters)) => letters.push_str(text),
                None => {
                    return Err(CodecError::MalformedFasta {
                        line,
                        reason: "letters before the first title",
                    });
                }
            }
        }
    }

    // Put the strands in title order. The closure says what to sort by.
    strands.sort_by_key(|(index, _)| *index);

    let mut letters = String::new();
    for (position, (index, strand)) in strands.iter().enumerate() {
        // After sorting, strand number 1 must be first, number 2 second...
        // Anything else means a strand is missing or repeated.
        let expected = position + 1;
        if *index != expected {
            return Err(CodecError::StrandOutOfSequence {
                expected,
                found: *index,
            });
        }
        if strand.is_empty() {
            return Err(CodecError::EmptyStrand { index: *index });
        }
        letters.push_str(strand);
    }

    Ok(letters)
}

/// Reads the strand number from a title such as `strand_000042` (the `>` is
/// already removed). Returns `None` if the title has another shape.
///
/// Not `pub`: only this file uses it.
fn parse_title(title: &str) -> Option<usize> {
    // RUST IDEA (? on an Option): `?` works on `Option` too. If the prefix is
    // not there, `strip_prefix` gives `None` and `?` returns `None` from this
    // function at once. Otherwise we get the rest of the title.
    let digits = title.strip_prefix("strand_")?;

    // `all` is true if the test holds for every character.
    if digits.len() != 6 || !digits.chars().all(|c| c.is_ascii_digit()) {
        return None;
    }

    // `parse` returns a Result; `.ok()` turns it into an Option, dropping the
    // error detail we do not need.
    digits.parse().ok()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn no_letters_gives_an_empty_file() {
        assert_eq!(to_fasta(""), "");
    }

    #[test]
    fn a_short_text_is_one_strand() {
        assert_eq!(to_fasta("ACGT"), ">strand_000001\nACGT\n");
    }

    #[test]
    fn letters_are_cut_every_120() {
        let letters = "A".repeat(120) + &"C".repeat(120) + "GT";
        let fasta = to_fasta(&letters);
        let lines: Vec<&str> = fasta.lines().collect();

        assert_eq!(lines.len(), 6);
        assert_eq!(lines[0], ">strand_000001");
        assert_eq!(lines[1], "A".repeat(120));
        assert_eq!(lines[2], ">strand_000002");
        assert_eq!(lines[3], "C".repeat(120));
        assert_eq!(lines[4], ">strand_000003");
        assert_eq!(lines[5], "GT");
    }

    #[test]
    fn parse_reverses_to_fasta() {
        let letters = "ACGT".repeat(100); // 400 letters, 4 strands
        assert_eq!(parse_fasta(&to_fasta(&letters)), Ok(letters));
    }

    #[test]
    fn strands_are_joined_in_title_order_not_file_order() {
        let fasta = ">strand_000002\nGGGG\n>strand_000001\nAAAA\n";
        assert_eq!(parse_fasta(fasta), Ok("AAAAGGGG".to_string()));
    }

    #[test]
    fn blank_lines_and_windows_line_endings_are_accepted() {
        let fasta = ">strand_000001\r\nAAAA\r\n\r\n>strand_000002\r\nCCCC\r\n";
        assert_eq!(parse_fasta(fasta), Ok("AAAACCCC".to_string()));
    }

    #[test]
    fn letters_before_the_first_title_are_an_error() {
        assert!(matches!(
            parse_fasta("ACGT\n>strand_000001\nACGT\n"),
            Err(CodecError::MalformedFasta { line: 1, .. })
        ));
    }

    #[test]
    fn a_title_in_the_wrong_shape_is_an_error() {
        for title in [">strand_1", ">strand_00000x", ">chunk_000001", ">"] {
            let fasta = format!(">strand_000001\nACGT\n{title}\nACGT\n");
            assert!(
                matches!(
                    parse_fasta(&fasta),
                    Err(CodecError::MalformedFasta { line: 3, .. })
                ),
                "accepted the title {title}"
            );
        }
    }

    #[test]
    fn a_missing_strand_is_an_error() {
        let fasta = ">strand_000001\nAAAA\n>strand_000003\nCCCC\n";
        assert_eq!(
            parse_fasta(fasta),
            Err(CodecError::StrandOutOfSequence {
                expected: 2,
                found: 3
            })
        );
    }

    #[test]
    fn a_repeated_strand_is_an_error() {
        let fasta = ">strand_000001\nAAAA\n>strand_000001\nCCCC\n";
        assert_eq!(
            parse_fasta(fasta),
            Err(CodecError::StrandOutOfSequence {
                expected: 2,
                found: 1
            })
        );
    }

    #[test]
    fn a_title_with_no_letters_is_an_error() {
        let fasta = ">strand_000001\nAAAA\n>strand_000002\n";
        assert_eq!(
            parse_fasta(fasta),
            Err(CodecError::EmptyStrand { index: 2 })
        );
    }
}
