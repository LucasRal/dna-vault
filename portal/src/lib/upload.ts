// The two halves of an upload, kept apart on purpose:
//
//   prepareUpload   everything that involves the KEY. No network at all.
//   uploadPackage   everything that involves the NETWORK. It is given the
//                   encrypted bytes and never sees the key.
//
// The second function could not leak the key even by mistake: the key is not
// among its inputs. A test checks it anyway, on the bytes actually sent.

import { encryptFile, exportKeyFile, generateKey, sha256Hex } from "./crypto";

/** A file encrypted and ready to send, with its key file. */
export type PreparedUpload = {
  /** Chosen here, so the key file can name its package before the upload. */
  packageId: string;
  /** The original file name, as written in the key file. */
  originalName: string;
  /** The name sent to the platform: the original name plus ".enc". */
  uploadName: string;
  originalSize: number;
  /** IV + ciphertext + tag. This is all the platform ever receives. */
  encrypted: Uint8Array<ArrayBuffer>;
  /** SHA-256 of `encrypted`, as hex. */
  sha256: string;
  /** The key file, as JSON text. It stays in the browser. */
  keyFile: string;
  keyFileName: string;
};

/** Encrypts a file in the browser and builds its key file. Sends nothing. */
export async function prepareUpload(file: { name: string; bytes: BufferSource }): Promise<PreparedUpload> {
  const key = await generateKey();
  // A random (version 4) UUID, from the same secure generator as the key.
  const packageId = crypto.randomUUID();

  const encrypted = await encryptFile(key, file.bytes);
  // The checksum is of the ENCRYPTED bytes: it is what the platform stores,
  // encodes into DNA and gives back. A checksum of the plain file would tell
  // the platform something about the content (it could recognise a known
  // file), so it is never computed for the server.
  const sha256 = await sha256Hex(encrypted);
  const keyFile = await exportKeyFile(key, { packageId, fileName: file.name });

  // `key` goes out of scope here. What remains of it is the text of the key
  // file, which the page hands to the customer and to nobody else.
  return {
    packageId,
    originalName: file.name,
    uploadName: file.name + ".enc",
    originalSize: file.bytes.byteLength,
    encrypted,
    sha256,
    keyFile,
    keyFileName: keyFileNameFor(file.name),
  };
}

function keyFileNameFor(fileName: string): string {
  // Keep the name readable and safe as a file name on any system.
  const safe = fileName.replace(/[^A-Za-z0-9._-]+/g, "_").slice(0, 80) || "file";
  return `${safe}.key.json`;
}

/** What the platform says about a package (the fields this page uses). */
export type PackageSummary = {
  id: string;
  file_name: string;
  size_bytes: number;
  sha256: string;
  status: string;
  created_at: string;
};

/** The platform refused the upload, or could not be reached. */
export class UploadError extends Error {
  constructor(
    message: string,
    readonly code: string,
    readonly status: number,
  ) {
    super(message);
    this.name = "UploadError";
  }
}

/**
 * Sends the encrypted bytes to the portal's own route (/api/packages), which
 * adds the customer token on the server and passes them on to the platform.
 */
export async function uploadPackage(prepared: PreparedUpload, fetcher: typeof fetch = fetch): Promise<PackageSummary> {
  const query = new URLSearchParams({ file_name: prepared.uploadName, id: prepared.packageId });

  let response: Response;
  try {
    response = await fetcher(`/api/packages?${query}`, {
      method: "POST",
      headers: {
        "Content-Type": "application/octet-stream",
        "X-Content-SHA256": prepared.sha256,
      },
      body: prepared.encrypted,
    });
  } catch {
    throw new UploadError("The portal could not be reached. Check your connection and try again.", "network", 0);
  }

  const body: unknown = await response.json().catch(() => null);
  if (!response.ok) {
    const error = (body as { error?: { code?: string; message?: string } } | null)?.error;
    throw new UploadError(
      error?.message ?? `The upload failed (${response.status}).`,
      error?.code ?? "unknown",
      response.status,
    );
  }
  return body as PackageSummary;
}
