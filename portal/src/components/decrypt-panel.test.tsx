// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { encryptFile, exportKeyFile, generateKey, sha256Hex } from "@/lib/crypto";
import { ApiError } from "@/lib/packages";
import { aPackage } from "@/test/fixtures";
import { DecryptPanel } from "./decrypt-panel";

afterEach(cleanup);

const PLAIN = new TextEncoder().encode("the original file");

// A real encrypted file and its real key file: the panel runs the real
// decryption, so these tests see the real errors.
async function setUp() {
  const key = await generateKey();
  const encrypted = await encryptFile(key, PLAIN);
  const pkg = aPackage({ status: "restored", sha256: await sha256Hex(encrypted) });
  const keyFile = await exportKeyFile(key, { packageId: pkg.id, fileName: "report.pdf" });
  const wrongKeyFile = await exportKeyFile(await generateKey(), { packageId: pkg.id, fileName: "report.pdf" });
  const download = vi.fn(async () => ({ bytes: encrypted.slice(), sha256: pkg.sha256 }));
  const save = vi.fn();
  return { pkg, encrypted, keyFile, wrongKeyFile, download, save };
}

// What the browser does when the customer picks a file.
function choose(text: string, name = "report.pdf.key.json") {
  const file = new File([text], name, { type: "application/json" });
  fireEvent.change(screen.getByLabelText(/key file/i), { target: { files: [file] } });
}

describe("DecryptPanel", () => {
  it("downloads, decrypts and saves the original file under its original name", async () => {
    const { pkg, keyFile, download, save } = await setUp();
    render(<DecryptPanel pkg={pkg} download={download} save={save} />);

    choose(keyFile);

    await waitFor(() => expect(save).toHaveBeenCalledTimes(1));
    const [name, bytes] = save.mock.calls[0];
    expect(name).toBe("report.pdf");
    expect(Array.from(bytes as Uint8Array)).toEqual(Array.from(PLAIN));
    expect(screen.getByRole("status").textContent).toMatch(/decrypted/i);
  });

  it("refuses a file that is not a key file, and downloads nothing", async () => {
    const { pkg, download, save } = await setUp();
    render(<DecryptPanel pkg={pkg} download={download} save={save} />);

    choose("just some text", "notes.txt");

    expect((await screen.findByRole("alert")).textContent).toMatch(/not a key file/i);
    expect(download).not.toHaveBeenCalled();
    expect(save).not.toHaveBeenCalled();
  });

  it("refuses the key file of another package before spending the one download", async () => {
    const { pkg, keyFile, download, save } = await setUp();
    render(<DecryptPanel pkg={pkg} download={download} save={save} />);

    choose(keyFile.replace(pkg.id, "11111111-2222-4333-8444-555555555555"));

    expect((await screen.findByRole("alert")).textContent).toMatch(/belongs to another file/i);
    expect(download).not.toHaveBeenCalled();
    expect(save).not.toHaveBeenCalled();
  });

  it("a wrong key shows a clear error, saves nothing, and the right key still works", async () => {
    const { pkg, keyFile, wrongKeyFile, download, save } = await setUp();
    render(<DecryptPanel pkg={pkg} download={download} save={save} />);

    choose(wrongKeyFile);
    expect((await screen.findByRole("alert")).textContent).toMatch(/does not open this file/i);
    expect(save).not.toHaveBeenCalled();

    // The platform's copy is gone after the first download. The bytes are
    // still in the page, so a second try does not download again.
    choose(keyFile);
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1));
    expect(download).toHaveBeenCalledTimes(1);
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("a changed byte shows a clear error and saves nothing", async () => {
    const { pkg, encrypted, keyFile, save } = await setUp();
    const changed = encrypted.slice();
    changed[30] ^= 0x01;
    const download = vi.fn(async () => ({ bytes: changed, sha256: pkg.sha256 }));
    render(<DecryptPanel pkg={pkg} download={download} save={save} />);

    choose(keyFile);

    expect((await screen.findByRole("alert")).textContent).toMatch(/not the one you uploaded/i);
    expect(save).not.toHaveBeenCalled();
  });

  it("says so when the restored file is no longer there", async () => {
    const { pkg, keyFile, save } = await setUp();
    const download = vi.fn(async () => {
      throw new ApiError("The restored file is no longer available. Ask for the file again.", "restore_gone", 410);
    });
    render(<DecryptPanel pkg={pkg} download={download} save={save} />);

    choose(keyFile);

    expect((await screen.findByRole("alert")).textContent).toMatch(/no longer available/i);
    expect(save).not.toHaveBeenCalled();
  });
});
