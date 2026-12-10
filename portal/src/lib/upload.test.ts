import { describe, expect, it } from "vitest";

import { decryptFile, importKeyFile, sha256Hex } from "./crypto";
import { UploadError, prepareUpload, uploadPackage } from "./upload";

// A stand-in for fetch that records everything the browser would send.
type Sent = { url: string; headers: Record<string, string>; body: Uint8Array };

function recordingFetch(respond: () => Response = created) {
  const sent: Sent[] = [];
  const fetcher: typeof fetch = async (input, init) => {
    const request = new Request(new URL(String(input), "http://portal.test"), init);
    sent.push({
      url: request.url,
      headers: Object.fromEntries(request.headers),
      body: new Uint8Array(await request.arrayBuffer()),
    });
    return respond();
  };
  return { fetcher, sent };
}

function created() {
  return Response.json({ id: "x", status: "uploaded" }, { status: 201 });
}

/** Does `haystack` contain the bytes of `needle`, anywhere? */
function containsBytes(haystack: Uint8Array, needle: Uint8Array) {
  outer: for (let i = 0; i + needle.length <= haystack.length; i++) {
    for (let j = 0; j < needle.length; j++) {
      if (haystack[i + j] !== needle[j]) continue outer;
    }
    return true;
  }
  return false;
}

const plain = new TextEncoder().encode("the customer's file, in the clear, only ever in the browser");

describe("prepareUpload", () => {
  it("encrypts the file and builds the key file, before anything is sent", async () => {
    const prepared = await prepareUpload({ name: "report.pdf", bytes: plain });

    expect(prepared.packageId).toMatch(/^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/);
    expect(prepared.uploadName).toBe("report.pdf.enc");
    expect(prepared.sha256).toBe(await sha256Hex(prepared.encrypted));
    expect(prepared.encrypted.length).toBe(plain.length + 28);

    // The key file alone is enough to get the file back.
    const imported = await importKeyFile(prepared.keyFile);
    expect(imported.packageId).toBe(prepared.packageId);
    expect(imported.fileName).toBe("report.pdf");
    expect(await decryptFile(imported.key, prepared.encrypted)).toEqual(plain);
  });
});

describe("uploadPackage", () => {
  it("never puts the key, or the plain file, in any request", async () => {
    const { fetcher, sent } = recordingFetch();
    const prepared = await prepareUpload({ name: "report.pdf", bytes: plain });

    await uploadPackage(prepared, fetcher);

    // The key in every form it could travel in.
    const keyBase64: string = JSON.parse(prepared.keyFile).key;
    const keyBytes = Uint8Array.from(atob(keyBase64), (c) => c.charCodeAt(0));
    const keyHex = Array.from(keyBytes, (b) => b.toString(16).padStart(2, "0")).join("");
    const keyBase64Url = keyBase64.replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
    const forms = [keyBase64, keyBase64Url, encodeURIComponent(keyBase64), keyHex];

    expect(keyBytes.length).toBe(32);
    expect(sent.length).toBe(1);
    for (const request of sent) {
      const metadata = request.url + "\n" + JSON.stringify(request.headers);
      const bodyAsText = new TextDecoder("latin1").decode(request.body);
      for (const form of forms) {
        expect(metadata).not.toContain(form);
        expect(bodyAsText).not.toContain(form);
      }
      expect(containsBytes(request.body, keyBytes)).toBe(false);
      // Nor the file in the clear.
      expect(containsBytes(request.body, plain)).toBe(false);
    }
  });

  it("sends exactly the encrypted bytes, with their checksum, to the portal's own route", async () => {
    const { fetcher, sent } = recordingFetch();
    const prepared = await prepareUpload({ name: "my report.pdf", bytes: plain });

    const result = await uploadPackage(prepared, fetcher);

    expect(result.status).toBe("uploaded");
    const [request] = sent;
    const url = new URL(request.url);
    // Same origin, and no token: the browser does not have one.
    expect(url.origin + url.pathname).toBe("http://portal.test/api/packages");
    expect(url.searchParams.get("file_name")).toBe("my report.pdf.enc");
    expect(url.searchParams.get("id")).toBe(prepared.packageId);
    expect(request.headers["authorization"]).toBeUndefined();
    expect(request.headers["x-content-sha256"]).toBe(prepared.sha256);
    expect(request.headers["content-type"]).toBe("application/octet-stream");
    expect(request.body).toEqual(prepared.encrypted);
  });

  it("turns a refusal into an error with the platform's message", async () => {
    const { fetcher } = recordingFetch(() =>
      Response.json({ error: { code: "too_large", message: "The file is larger than 5 MB." } }, { status: 413 }),
    );
    const prepared = await prepareUpload({ name: "big.bin", bytes: plain });

    const failure = await uploadPackage(prepared, fetcher).catch((e) => e);

    expect(failure).toBeInstanceOf(UploadError);
    expect(failure.code).toBe("too_large");
    expect(failure.message).toBe("The file is larger than 5 MB.");
  });
});
