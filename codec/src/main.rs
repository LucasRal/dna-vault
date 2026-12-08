// The program is deliberately thin: all logic lives in the library (lib.rs),
// where it can be tested. `codec::` refers to that library.
fn main() {
    println!("{}: not implemented", codec::name());
}
