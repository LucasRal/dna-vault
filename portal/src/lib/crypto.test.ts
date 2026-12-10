import { describe, expect, it } from "vitest";

import {
  DecryptionError,
  IV_LENGTH,
  KeyFileError,
  TAG_LENGTH,
  decryptFile,
  encryptFile,
  exportKeyFile,
  generateKey,
  importKeyFile,
  sha256Hex,
} from "./crypto";

const text = (s: string) => new TextEncoder().encode(s);

describe("encryptFile and decryptFile", () => {
  it("gives back the same bytes after a round trip", async () => {
    const key = await generateKey();
    const plain = crypto.getRandomValues(new Uint8Array(10_000));

    const encrypted = await encryptFile(key, plain);
    const decrypted = await decryptFile(key, encrypted);

    expect(decrypted).toEqual(plain);
  });

  it("produces the IV, then the ciphertext, then the tag", async () => {
    const key = await generateKey();
    const plain = text("hello");

    const encrypted = await encryptFile(key, plain);

    // 12 bytes of IV in front, 16 bytes of tag at the end, and in between
    // exactly as many bytes as the file: AES-GCM does not pad.
    expect(IV_LENGTH).toBe(12);
    expect(TAG_LENGTH).toBe(16);
    expect(encrypted.length).toBe(12 + plain.length + 16);
    // And the content is not readable.
    expect(new TextDecoder().decode(encrypted)).not.toContain("hello");
  });

  it("works on an empty file", async () => {
    const key = await generateKey();

    const encrypted = await encryptFile(key, new Uint8Array(0));

    expect(encrypted.length).toBe(12 + 16);
    expect(await decryptFile(key, encrypted)).toEqual(new Uint8Array(0));
  });

  it("encrypts one file to two different results", async () => {
    const key = await generateKey();
    const plain = text("the same file, encrypted twice with the same key");

    const first = await encryptFile(key, plain);
    const second = await encryptFile(key, plain);

    // A fresh random IV each time: the IVs differ, and so does every byte
    // that follows. Someone comparing uploads cannot tell they are one file.
    expect(first.slice(0, IV_LENGTH)).not.toEqual(second.slice(0, IV_LENGTH));
    expect(first.slice(IV_LENGTH)).not.toEqual(second.slice(IV_LENGTH));
    expect(await decryptFile(key, first)).toEqual(plain);
    expect(await decryptFile(key, second)).toEqual(plain);
  });

  it("fails to decrypt when one byte changed, wherever it is", async () => {
    const key = await generateKey();
    const encrypted = await encryptFile(key, text("a file that must come back exact"));

    // One byte in the IV, one in the ciphertext, one in the tag.
    for (const position of [0, IV_LENGTH + 5, encrypted.length - 1]) {
      const damaged = encrypted.slice();
      damaged[position] ^= 0x01; // flip a single bit

      await expect(decryptFile(key, damaged)).rejects.toBeInstanceOf(DecryptionError);
    }
  });

  it("fails to decrypt with another key", async () => {
    const encrypted = await encryptFile(await generateKey(), text("secret"));

    await expect(decryptFile(await generateKey(), encrypted)).rejects.toBeInstanceOf(DecryptionError);
  });

  it("fails on data too short to hold an IV and a tag", async () => {
    const key = await generateKey();

    await expect(decryptFile(key, new Uint8Array(27))).rejects.toBeInstanceOf(DecryptionError);
  });
});

describe("generateKey", () => {
  it("makes a 256-bit AES-GCM key, different every time", async () => {
    const a = new Uint8Array(await crypto.subtle.exportKey("raw", await generateKey()));
    const b = new Uint8Array(await crypto.subtle.exportKey("raw", await generateKey()));

    expect(a.length).toBe(32);
    expect(a).not.toEqual(b);
  });
});

describe("sha256Hex", () => {
  it("matches the known SHA-256 values", async () => {
    expect(await sha256Hex(new Uint8Array(0))).toBe(
      "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
    );
    expect(await sha256Hex(text("abc"))).toBe(
      "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad",
    );
  });
});

describe("the key file", () => {
  const about = { packageId: "3f2b8c1e-5d4a-4f6b-9c7d-8e9f0a1b2c3d", fileName: "report.pdf" };

  it("is a small JSON file with five fields", async () => {
    const key = await generateKey();

    const parsed = JSON.parse(await exportKeyFile(key, about));

    expect(Object.keys(parsed).sort()).toEqual(["algorithm", "file_name", "key", "package_id", "version"]);
    expect(parsed.version).toBe(1);
    expect(parsed.algorithm).toBe("AES-GCM-256");
    expect(parsed.package_id).toBe(about.packageId);
    expect(parsed.file_name).toBe("report.pdf");
    // 32 bytes in base64 are 44 characters.
    expect(parsed.key).toMatch(/^[A-Za-z0-9+/]{43}=$/);
  });

  it("brings the key back: what one key encrypted, the imported one decrypts", async () => {
    const key = await generateKey();
    const encrypted = await encryptFile(key, text("kept safe"));

    const imported = await importKeyFile(await exportKeyFile(key, about));

    expect(imported.packageId).toBe(about.packageId);
    expect(imported.fileName).toBe("report.pdf");
    expect(await decryptFile(imported.key, encrypted)).toEqual(text("kept safe"));
  });

  it("refuses a file that is not a key file", async () => {
    const good = JSON.parse(await exportKeyFile(await generateKey(), about));
    const bad = [
      "not json",
      "[]",
      JSON.stringify({ ...good, version: 2 }),
      JSON.stringify({ ...good, algorithm: "AES-CBC" }),
      JSON.stringify({ ...good, key: "dG9vIHNob3J0" }), // "too short"
      JSON.stringify({ ...good, key: "***" }),
      JSON.stringify({ ...good, package_id: "abc" }),
      JSON.stringify({ ...good, file_name: "" }),
    ];

    for (const content of bad) {
      await expect(importKeyFile(content)).rejects.toBeInstanceOf(KeyFileError);
    }
  });
});
