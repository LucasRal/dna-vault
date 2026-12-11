// The last step of the whole demo: from the encrypted bytes the platform
// gave back, and the key file the customer kept, to the original file.
//
// Three checks stand between the download and a saved file. Each one answers
// a different question, and each has its own sentence for the customer:
//
//   1. Is this a key file, and is it THIS package's?   (before any download)
//   2. Are these the bytes that were uploaded?         (SHA-256, no key needed)
//   3. Does the key open them?                         (the AES-GCM tag)
//
// Check 2 could be done by anyone, and the platform already did it twice.
// Check 3 is the one only this browser can do, because only it has the key.
// If it fails, decryptFile returns nothing at all: there is no "damaged
// file" to save (rule 5).

import { decryptFile, DecryptionError, importKeyFile, KeyFileError, sha256Hex } from "./crypto";
import type { Package } from "./packages";

export type RecoverErrorKind = "not_a_key_file" | "other_package" | "changed_bytes" | "wrong_key";

export class RecoverError extends Error {
  constructor(
    readonly kind: RecoverErrorKind,
    message: string,
  ) {
    super(message);
    this.name = "RecoverError";
  }
}

export type OpenedKeyFile = { key: CryptoKey; fileName: string };

/**
 * Check 1. Needs no download, so it runs first: the platform hands the
 * restored file over once, and that one time should not be spent on the
 * wrong key file.
 */
export async function readKeyFile(keyFileText: string, pkg: Pick<Package, "id">): Promise<OpenedKeyFile> {
  let info: Awaited<ReturnType<typeof importKeyFile>>;
  try {
    info = await importKeyFile(keyFileText);
  } catch (error) {
    if (error instanceof KeyFileError) throw new RecoverError("not_a_key_file", error.message);
    throw error;
  }
  if (info.packageId !== pkg.id) {
    throw new RecoverError(
      "other_package",
      `This key file is for another package (${info.packageId}, "${info.fileName}"). Choose the key file saved when this package was uploaded.`,
    );
  }
  return { key: info.key, fileName: info.fileName };
}

/** Checks 2 and 3. Returns the original bytes, or throws; never anything in between. */
export async function decryptRecovered(
  opened: OpenedKeyFile,
  encrypted: Uint8Array<ArrayBuffer>,
  pkg: Pick<Package, "sha256">,
): Promise<Uint8Array<ArrayBuffer>> {
  if ((await sha256Hex(encrypted)) !== pkg.sha256) {
    throw new RecoverError(
      "changed_bytes",
      "The downloaded data is not the bytes you uploaded: its checksum is different. Nothing was saved. Ask for the file again.",
    );
  }
  try {
    return await decryptFile(opened.key, encrypted);
  } catch (error) {
    if (!(error instanceof DecryptionError)) throw error;
    // AES-GCM does not say whether the key or the data is wrong. The
    // checksum matched, so the data is what was uploaded: it is the key.
    throw new RecoverError(
      "wrong_key",
      "This key does not open this file. Nothing was saved. Choose the key file saved when this package was uploaded.",
    );
  }
}

/** Both steps in one call, for when the bytes are already there. */
export async function openRecovered(input: {
  keyFileText: string;
  encrypted: Uint8Array<ArrayBuffer>;
  pkg: Pick<Package, "id" | "sha256">;
}): Promise<{ plain: Uint8Array<ArrayBuffer>; fileName: string }> {
  const opened = await readKeyFile(input.keyFileText, input.pkg);
  return { plain: await decryptRecovered(opened, input.encrypted, input.pkg), fileName: opened.fileName };
}
