// Encryption in the browser, with the Web Crypto API (crypto.subtle). It is
// built into every browser and into Node, so there is no library to trust,
// and the same code runs in the page and in the tests.
//
// Rule 1 of the project lives in this file: a file is encrypted HERE, in the
// customer's browser, and the key never reaches a server.
//
// AES-GCM IN ONE PAGE
//
// AES is a block cipher: with a key, it scrambles 16 bytes into 16 other
// bytes. GCM is a "mode": the recipe that turns that small building block
// into the encryption of a file of any length. It does two jobs at once.
//
//   1. Secrecy (the "counter" half). AES is not applied to the file. It is
//      applied to a counter: IV+1, IV+2, IV+3... which gives a long stream of
//      random-looking bytes, and that stream is XORed with the file. So the
//      ciphertext is exactly as long as the file, byte for byte: no padding.
//
//   2. Integrity (the "Galois" half). While encrypting, GCM also computes a
//      16-byte TAG from the key, the IV and every byte of the ciphertext.
//      To decrypt, it recomputes the tag first. If one bit of the IV, the
//      ciphertext or the tag changed, the tags differ and decryption FAILS:
//      no bytes are returned at all. This is "authenticated encryption".
//
// What we store and send is therefore three things glued together:
//
//      [ IV: 12 bytes ][ ciphertext: same length as the file ][ tag: 16 bytes ]
//
// THE IV (initialization vector, also called nonce)
//
// The IV is the starting point of the counter. It is NOT secret, which is
// why it can sit in front of the ciphertext for everyone to see. But it must
// NEVER be used twice with the same key. Two files encrypted with the same
// key and IV use the same stream, so XORing the two ciphertexts cancels the
// stream and reveals the XOR of the two files; it also lets an attacker forge
// tags. So every encryption draws a fresh random IV. 12 bytes is the size GCM
// is designed for.
//
// Here each file gets its own key as well, so a key meets exactly one IV.
// The random IV is still what makes two encryptions of one file different.
//
// THE TAG, AND RULE 5
//
// The tag is the last line of defence of "corrupted data is never
// delivered". The platform checks SHA-256 checksums at every step, but those
// are computed by servers. The tag is checked in the browser, with a key no
// server has ever seen: if the bytes that come back are not exactly the ones
// that left, the browser refuses to decrypt them.

/** The algorithm, as written in the key file. */
export const ALGORITHM = "AES-GCM-256";
/** The version of the key file format. */
export const KEY_FILE_VERSION = 1;
/** Bytes of IV in front of the ciphertext. */
export const IV_LENGTH = 12;
/** Bytes of authentication tag at the end. */
export const TAG_LENGTH = 16;

const KEY_BYTES = 32; // 256 bits

/** Decryption refused: wrong key, or the data is not what was encrypted. */
export class DecryptionError extends Error {
  constructor(message = "The file could not be decrypted: the key is wrong, or the data was changed.") {
    super(message);
    this.name = "DecryptionError";
  }
}

/** The file given is not a valid key file. */
export class KeyFileError extends Error {
  constructor(message: string) {
    super(message);
    this.name = "KeyFileError";
  }
}

/** What a key file says about the package it belongs to. */
export type KeyFileInfo = {
  packageId: string;
  /** The name of the original file, before encryption. */
  fileName: string;
};

/**
 * Makes a new random 256-bit key. One key per file.
 *
 * `extractable: true` allows exporting the key bytes, which the key file
 * needs. The key is made by the browser's own secure random generator.
 */
export function generateKey(): Promise<CryptoKey> {
  return crypto.subtle.generateKey({ name: "AES-GCM", length: 256 }, true, ["encrypt", "decrypt"]);
}

/**
 * Encrypts a file. Returns IV + ciphertext + tag as one array of bytes:
 * 28 bytes longer than the file.
 */
export async function encryptFile(key: CryptoKey, plain: BufferSource): Promise<Uint8Array<ArrayBuffer>> {
  // A fresh random IV for every call. Never a counter kept somewhere, never
  // a constant: random, from the secure generator.
  const iv = crypto.getRandomValues(new Uint8Array(IV_LENGTH));

  // Web Crypto returns the ciphertext with the tag already appended.
  const sealed = await crypto.subtle.encrypt({ name: "AES-GCM", iv, tagLength: TAG_LENGTH * 8 }, key, plain);

  // Put the IV in front, so that whoever decrypts finds it with the data.
  const out = new Uint8Array(IV_LENGTH + sealed.byteLength);
  out.set(iv, 0);
  out.set(new Uint8Array(sealed), IV_LENGTH);
  return out;
}

/**
 * Decrypts what `encryptFile` produced. Throws `DecryptionError` if the key
 * is wrong or if a single bit of the data changed: it never returns bytes it
 * could not authenticate.
 */
export async function decryptFile(key: CryptoKey, data: BufferSource): Promise<Uint8Array<ArrayBuffer>> {
  const bytes = toBytes(data);
  if (bytes.length < IV_LENGTH + TAG_LENGTH) {
    throw new DecryptionError("The file is too short to be an encrypted file.");
  }
  const iv = bytes.slice(0, IV_LENGTH);
  const sealed = bytes.slice(IV_LENGTH);

  try {
    const plain = await crypto.subtle.decrypt({ name: "AES-GCM", iv, tagLength: TAG_LENGTH * 8 }, key, sealed);
    return new Uint8Array(plain);
  } catch {
    // Web Crypto says only "OperationError", on purpose: telling WHY it
    // failed (bad key? bad tag?) would help an attacker. We do the same.
    throw new DecryptionError();
  }
}

/** The SHA-256 of some bytes, as 64 lower-case hex characters. */
export async function sha256Hex(data: BufferSource): Promise<string> {
  const digest = new Uint8Array(await crypto.subtle.digest("SHA-256", data));
  return Array.from(digest, (byte) => byte.toString(16).padStart(2, "0")).join("");
}

// WHY A KEY FILE
//
// The key is 32 random bytes. Nobody can remember that, and the platform must
// not keep it: a platform that stores both the file and its key can read the
// file, and so can anyone who breaks into it. So the key has to live with the
// customer, in a form they can keep and bring back: a small file.
//
// The consequence is stated plainly in the page: lose the key file and the
// file is gone for good. Nobody can help, and that is the proof that nobody
// else can read it.
//
// The file is JSON so that a person can open it and see what it is. Besides
// the key it says which package it opens and what the file was called, so
// that months later the right key can be matched to the right package.

/** The key file as text (JSON), ready to be saved by the customer. */
export async function exportKeyFile(key: CryptoKey, info: KeyFileInfo): Promise<string> {
  const raw = new Uint8Array(await crypto.subtle.exportKey("raw", key));
  const keyFile = {
    version: KEY_FILE_VERSION,
    algorithm: ALGORITHM,
    key: toBase64(raw),
    package_id: info.packageId,
    file_name: info.fileName,
  };
  return JSON.stringify(keyFile, null, 2) + "\n";
}

/** Reads a key file back. Throws `KeyFileError` if it is not a valid one. */
export async function importKeyFile(text: string): Promise<KeyFileInfo & { key: CryptoKey }> {
  let parsed: unknown;
  try {
    parsed = JSON.parse(text);
  } catch {
    throw new KeyFileError("This is not a key file. Choose the .key.json file you got when you stored this file.");
  }
  if (typeof parsed !== "object" || parsed === null || Array.isArray(parsed)) {
    throw new KeyFileError("This is not a key file. Choose the .key.json file you got when you stored this file.");
  }
  const file = parsed as Record<string, unknown>;

  if (file.version !== KEY_FILE_VERSION) {
    throw new KeyFileError("This key file has a version this page does not know.");
  }
  if (file.algorithm !== ALGORITHM) {
    throw new KeyFileError("This key file is for another algorithm.");
  }
  if (typeof file.package_id !== "string" || !UUID.test(file.package_id)) {
    throw new KeyFileError("This key file does not say which file it opens.");
  }
  if (typeof file.file_name !== "string" || file.file_name === "") {
    throw new KeyFileError("This key file does not name a file.");
  }
  if (typeof file.key !== "string" || !BASE64.test(file.key)) {
    throw new KeyFileError("The key in this key file is not valid.");
  }
  const raw = fromBase64(file.key);
  if (raw.length !== KEY_BYTES) {
    throw new KeyFileError("The key in this key file does not have the right length.");
  }

  // Not extractable this time: a key that was read back only needs to
  // decrypt, and the page has no reason to be able to read its bytes again.
  const key = await crypto.subtle.importKey("raw", raw, { name: "AES-GCM" }, false, ["encrypt", "decrypt"]);
  return { key, packageId: file.package_id, fileName: file.file_name };
}

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;
const BASE64 = /^(?:[A-Za-z0-9+/]{4})*(?:[A-Za-z0-9+/]{2}==|[A-Za-z0-9+/]{3}=)?$/;

function toBytes(data: BufferSource): Uint8Array<ArrayBuffer> {
  // A copy, so that the caller's bytes are never modified.
  if (data instanceof ArrayBuffer) return new Uint8Array(data.slice(0));
  return new Uint8Array(data.buffer.slice(data.byteOffset, data.byteOffset + data.byteLength) as ArrayBuffer);
}

// Base64 writes 3 bytes as 4 printable characters, so that binary data can
// sit inside JSON. btoa and atob work on "binary strings" (one character per
// byte), hence the conversions.
function toBase64(bytes: Uint8Array): string {
  return btoa(String.fromCharCode(...bytes));
}

function fromBase64(text: string): Uint8Array<ArrayBuffer> {
  return Uint8Array.from(atob(text), (character) => character.charCodeAt(0));
}
