import { describe, expect, it } from "vitest";
import { aPackage } from "@/test/fixtures";
import { encryptFile, exportKeyFile, generateKey, sha256Hex } from "./crypto";
import { openRecovered, RecoverError } from "./recover";

// What a customer has after an upload: the package, its key file, and (after
// a recovery) the encrypted bytes back from the platform.
async function stored(plain = new TextEncoder().encode("the original file")) {
  const key = await generateKey();
  const encrypted = await encryptFile(key, plain);
  const pkg = aPackage({ sha256: await sha256Hex(encrypted), file_name: "report.pdf.enc" });
  const keyFile = await exportKeyFile(key, { packageId: pkg.id, fileName: "report.pdf" });
  return { plain, encrypted, pkg, keyFile };
}

async function kindOf(attempt: Promise<unknown>): Promise<string> {
  const error = await attempt.then(
    () => null,
    (e: unknown) => e,
  );
  expect(error).toBeInstanceOf(RecoverError);
  return (error as RecoverError).kind;
}

describe("openRecovered", () => {
  it("gives back the original bytes and the original file name", async () => {
    const { plain, encrypted, pkg, keyFile } = await stored();

    const opened = await openRecovered({ keyFileText: keyFile, encrypted, pkg });

    expect(opened.plain).toEqual(plain);
    expect(opened.fileName).toBe("report.pdf");
  });

  it("refuses a file that is not a key file, before anything else", async () => {
    const { encrypted, pkg } = await stored();
    expect(await kindOf(openRecovered({ keyFileText: "hello", encrypted, pkg }))).toBe("not_a_key_file");
    expect(await kindOf(openRecovered({ keyFileText: '{"version":1}', encrypted, pkg }))).toBe("not_a_key_file");
  });

  it("refuses the key file of another package, and says which one it is for", async () => {
    const { encrypted, pkg } = await stored();
    const other = await stored();
    const otherKeyFile = other.keyFile.replace(other.pkg.id, "11111111-2222-4333-8444-555555555555");

    const attempt = openRecovered({ keyFileText: otherKeyFile, encrypted, pkg });

    expect(await kindOf(attempt)).toBe("other_package");
    // By the name of the file it opens: a name the customer recognises,
    // where an id would mean nothing to them.
    await expect(attempt).rejects.toThrow(/belongs to another file \("[^"]+"\)/);
  });

  it("a wrong key gives an error, never bytes", async () => {
    const { encrypted, pkg } = await stored();
    // Right package id, wrong key: as if the key file had been edited.
    const wrong = await exportKeyFile(await generateKey(), { packageId: pkg.id, fileName: "report.pdf" });

    const attempt = openRecovered({ keyFileText: wrong, encrypted, pkg });

    expect(await kindOf(attempt)).toBe("wrong_key");
    await expect(attempt).rejects.toThrow(/key/i);
  });

  it("a changed byte is caught by the checksum, before decryption is tried", async () => {
    const { encrypted, pkg, keyFile } = await stored();
    const changed = encrypted.slice();
    changed[20] ^= 0x01;

    expect(await kindOf(openRecovered({ keyFileText: keyFile, encrypted: changed, pkg }))).toBe("changed_bytes");
  });

  it("and if the checksum were fooled too, the tag still refuses the changed byte", async () => {
    const { encrypted, pkg, keyFile } = await stored();
    const changed = encrypted.slice();
    changed[20] ^= 0x01;
    // The worst case: whoever changed the bytes also controls the checksum.
    const fooled = { ...pkg, sha256: await sha256Hex(changed) };

    expect(await kindOf(openRecovered({ keyFileText: keyFile, encrypted: changed, pkg: fooled }))).toBe("wrong_key");
  });
});
