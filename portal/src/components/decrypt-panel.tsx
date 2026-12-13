"use client";

import { CheckCircle2, Download, FileKey2, Loader2, TriangleAlert } from "lucide-react";
import { useRef, useState } from "react";

import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { downloadRestored, type Package } from "@/lib/packages";
import { decryptRecovered, readKeyFile } from "@/lib/recover";
import { saveFile } from "@/lib/save-file";

type Downloaded = { bytes: Uint8Array<ArrayBuffer>; sha256: string | null };

type Props = {
  pkg: Pick<Package, "id" | "sha256" | "file_name">;
  /** Replaced in tests. By default: the portal's download route. */
  download?: () => Promise<Downloaded>;
  /** Replaced in tests. By default: make the browser save a file. */
  save?: (name: string, bytes: Uint8Array<ArrayBuffer>) => void;
  /** Called once the platform's copy has been fetched (and so deleted). */
  onDownloaded?: () => void;
};

type Phase =
  | { name: "idle" }
  | { name: "working"; what: string }
  | { name: "error"; message: string }
  | { name: "done"; fileName: string; size: number };

/**
 * Download and decrypt, in this order:
 *
 *   1. the customer chooses the key file, and it is checked (is it a key
 *      file? is it this package's?) BEFORE anything is downloaded;
 *   2. the encrypted bytes are downloaded. The platform deletes its copy at
 *      that moment: it can be done once;
 *   3. the bytes are decrypted here and the original file is saved.
 *
 * Because of step 2, the downloaded bytes are kept in this component until
 * decryption has worked. If the key turns out to be wrong, the customer
 * picks another key file and step 3 runs again on the same bytes, without a
 * second download (there would be nothing left to download).
 *
 * The key is read from the file, used, and dropped. It is never sent: the
 * only request this component makes is the GET of step 2.
 */
export function DecryptPanel({ pkg, download, save, onDownloaded }: Props) {
  const [phase, setPhase] = useState<Phase>({ name: "idle" });
  // A ref and not state: nothing on screen depends on the bytes themselves.
  const held = useRef<Downloaded | null>(null);
  const [holding, setHolding] = useState(false);
  const input = useRef<HTMLInputElement>(null);

  const fetchBytes = download ?? (() => downloadRestored(pkg.id));
  const saveBytes = save ?? ((name, bytes) => saveFile(name, bytes, "application/octet-stream"));

  async function open(file: File) {
    try {
      setPhase({ name: "working", what: "Checking the key file" });
      const opened = await readKeyFile(await file.text(), pkg);

      if (!held.current) {
        setPhase({ name: "working", what: "Downloading the encrypted file" });
        held.current = await fetchBytes();
        setHolding(true);
        onDownloaded?.();
      }

      setPhase({ name: "working", what: "Decrypting in this browser" });
      const plain = await decryptRecovered(opened, held.current.bytes, pkg);

      saveBytes(opened.fileName, plain);
      held.current = null;
      setHolding(false);
      setPhase({ name: "done", fileName: opened.fileName, size: plain.byteLength });
    } catch (error) {
      setPhase({ name: "error", message: error instanceof Error ? error.message : "Something went wrong." });
    } finally {
      // So that choosing the same file again fires a change event.
      if (input.current) input.current.value = "";
    }
  }

  if (phase.name === "done") {
    return (
      <div role="status" className="flex items-start gap-2 rounded-lg border bg-background p-3">
        <CheckCircle2 aria-hidden className="mt-0.5 size-5 shrink-0 text-primary" />
        <p>
          <strong>Decrypted and downloaded</strong> as <code>{phase.fileName}</code> ({phase.size.toLocaleString("en-US")}{" "}
          bytes). The seal is intact: this is exactly the file you encrypted.
        </p>
      </div>
    );
  }

  const working = phase.name === "working";
  return (
    <div className="space-y-3 rounded-lg border bg-background p-3">
      <div>
        <label htmlFor={`key-file-${pkg.id}`} className="flex items-center gap-2 font-medium">
          <FileKey2 aria-hidden className="size-4" />
          {holding ? "Choose another key file" : "Download and decrypt: choose your key file"}
        </label>
        <p className="text-sm text-muted-foreground">
          Choose the key file you got when you stored this file (<code>.key.json</code>). It is read here and never
          sent. This downloads the encrypted file to this page; the platform then deletes its copy.
        </p>
      </div>
      <input
        ref={input}
        id={`key-file-${pkg.id}`}
        type="file"
        accept=".json,application/json"
        disabled={working}
        onChange={(event) => {
          const file = event.target.files?.[0];
          if (file) void open(file);
        }}
        className="block w-full text-sm file:mr-3 file:rounded-md file:border file:bg-card file:px-3 file:py-1.5 file:text-sm file:font-medium"
      />

      {working && (
        <p role="status" className="flex items-center gap-2 text-sm text-muted-foreground">
          <Loader2 aria-hidden className="size-4 animate-spin" /> {phase.what}…
        </p>
      )}

      {phase.name === "error" && (
        <Alert variant="destructive">
          <TriangleAlert aria-hidden />
          <AlertTitle>Not decrypted</AlertTitle>
          <AlertDescription>{phase.message}</AlertDescription>
        </Alert>
      )}

      {holding && !working && (
        <p className="text-sm text-muted-foreground">
          The encrypted file is now only in this page. Keep this page open, or{" "}
          <Button
            variant="link"
            size="sm"
            className="h-auto p-0"
            onClick={() => held.current && saveBytes(pkg.file_name, held.current.bytes)}
          >
            <Download aria-hidden /> save the encrypted file
          </Button>{" "}
          to decrypt it later.
        </p>
      )}
    </div>
  );
}
