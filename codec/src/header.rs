//! The header: 41 bytes written in front of the data, so that decoding can
//! check it got back exactly what was encoded.
//!
//! Layout: version (1 byte), original length (8 bytes, big-endian),
//! SHA-256 of the original data (32 bytes).

// RUST IDEA (use): `use` brings names into scope so we can write `Sha256`
// instead of `sha2::Sha256`. `sha2` is a crate (a dependency in Cargo.toml).
// `crate::` means "the root of our own library", where `CodecError` lives.
use crate::CodecError;
use sha2::{Digest, Sha256};

/// The only format version this codec writes and reads.
pub const FORMAT_VERSION: u8 = 1;

/// The size of the header in bytes: 1 + 8 + 32.
pub const HEADER_LEN: usize = 41;

/// What we know about the original data, stored next to it.
///
/// RUST IDEA (struct): a `struct` groups named fields into one type, like a
/// TypeScript object type. Where an enum is "one of these", a struct is "all
/// of these together".
///
/// `[u8; 32]` is an array of exactly 32 bytes: the size is part of the type,
/// so a SHA-256 of the wrong length cannot even be written.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Header {
    pub version: u8,
    pub length: u64,
    pub sha256: [u8; 32],
}

// RUST IDEA (impl): an `impl` block holds the functions that belong to a type.
// - Without `self` (like `for_data`) they are called on the type:
//   `Header::for_data(...)`. That is how constructors are written.
// - With `&self` (like `to_bytes`) they are methods called on a value:
//   `header.to_bytes()`. `&self` borrows the header: we only read it.
impl Header {
    /// Builds the header that describes `data`.
    pub fn for_data(data: &[u8]) -> Header {
        Header {
            version: FORMAT_VERSION,
            // `as u64` converts the length (a `usize`) to the 8-byte number
            // of the format.
            length: data.len() as u64,
            sha256: sha256_of(data),
        }
    }

    /// The header as the 41 bytes that go in the file.
    ///
    /// Returns a new `Vec<u8>` owned by the caller, who can then append the
    /// data to it.
    pub fn to_bytes(&self) -> Vec<u8> {
        let mut bytes = Vec::with_capacity(HEADER_LEN);
        bytes.push(self.version);
        // Big-endian: most significant byte first, the usual order in files
        // and network formats.
        bytes.extend_from_slice(&self.length.to_be_bytes());
        bytes.extend_from_slice(&self.sha256);
        bytes
    }

    /// Reads a header from the first 41 bytes of `bytes`. More bytes may
    /// follow (the data); they are ignored here.
    ///
    /// Borrows the bytes (`&[u8]`) and returns a `Result`: the bytes come from
    /// a file we do not control, so they can be too short or of another version.
    pub fn from_bytes(bytes: &[u8]) -> Result<Header, CodecError> {
        if bytes.len() < HEADER_LEN {
            return Err(CodecError::HeaderTooShort {
                length: bytes.len(),
            });
        }

        let version = bytes[0];
        if version != FORMAT_VERSION {
            return Err(CodecError::UnsupportedVersion { version });
        }

        // `bytes[1..9]` is a slice: a view of bytes 1 to 8. To turn it into a
        // number we need an array of exactly 8 bytes, so we copy it into one.
        let mut length_bytes = [0u8; 8];
        length_bytes.copy_from_slice(&bytes[1..9]);
        let length = u64::from_be_bytes(length_bytes);

        let mut sha256 = [0u8; 32];
        sha256.copy_from_slice(&bytes[9..HEADER_LEN]);

        // `version` alone is short for `version: version`.
        Ok(Header {
            version,
            length,
            sha256,
        })
    }
}

/// The SHA-256 checksum of `data`: 32 bytes that change completely if a
/// single bit of the data changes.
pub fn sha256_of(data: &[u8]) -> [u8; 32] {
    // `digest` comes from the `Digest` trait imported above; `.into()`
    // converts the crate's own array type into a plain `[u8; 32]`.
    Sha256::digest(data).into()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn header_for_empty_data_has_the_known_sha256() {
        let header = Header::for_data(&[]);
        assert_eq!(header.version, 1);
        assert_eq!(header.length, 0);
        // SHA-256 of nothing is a published constant; it starts with e3b0c442.
        assert_eq!(header.sha256[..4], [0xe3, 0xb0, 0xc4, 0x42]);
    }

    #[test]
    fn to_bytes_lays_out_version_then_length_then_sha256() {
        let header = Header {
            version: 1,
            length: 258, // 0x0102
            sha256: [0xAB; 32],
        };
        let bytes = header.to_bytes();

        assert_eq!(bytes.len(), HEADER_LEN);
        assert_eq!(bytes[0], 1);
        // Big-endian: the most significant byte comes first.
        assert_eq!(bytes[1..9], [0, 0, 0, 0, 0, 0, 1, 2]);
        assert_eq!(bytes[9..41], [0xAB; 32]);
    }

    #[test]
    fn from_bytes_reverses_to_bytes() {
        let header = Header::for_data(b"hello");
        assert_eq!(Header::from_bytes(&header.to_bytes()), Ok(header));
    }

    #[test]
    fn from_bytes_ignores_what_follows_the_header() {
        let header = Header::for_data(b"hello");
        let mut bytes = header.to_bytes();
        bytes.extend_from_slice(b"hello");
        assert_eq!(Header::from_bytes(&bytes), Ok(header));
    }

    #[test]
    fn too_few_bytes_is_an_error() {
        assert_eq!(
            Header::from_bytes(&[1, 2, 3]),
            Err(CodecError::HeaderTooShort { length: 3 })
        );
    }

    #[test]
    fn an_unknown_version_is_an_error() {
        let mut bytes = Header::for_data(b"hello").to_bytes();
        bytes[0] = 9;
        assert_eq!(
            Header::from_bytes(&bytes),
            Err(CodecError::UnsupportedVersion { version: 9 })
        );
    }
}
