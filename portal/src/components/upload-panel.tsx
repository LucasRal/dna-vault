"use client";

import { useMutation, useQueryClient } from "@tanstack/react-query";
import { CheckCircle2, Download, FileKey2, Lock, TriangleAlert, Upload } from "lucide-react";
import Link from "next/link";
import { useRef, useState } from "react";

import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button, buttonVariants } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { formatBytes, saveFile } from "@/lib/save-file";
import { type PreparedUpload, prepareUpload, uploadPackage } from "@/lib/upload";

function saveKeyFile(prepared: PreparedUpload) {
  saveFile(prepared.keyFileName, prepared.keyFile, "application/json");
}

export function UploadPanel() {
  const fileInput = useRef<HTMLInputElement>(null);
  const [file, setFile] = useState<File | null>(null);
  const [keySaved, setKeySaved] = useState(false);

  // Step 2: encrypt in the browser, then hand the key file to the customer.
  // Nothing is sent anywhere in this step.
  const encryption = useMutation({
    mutationFn: async (chosen: File) => {
      const prepared = await prepareUpload({ name: chosen.name, bytes: await chosen.arrayBuffer() });
      // The key file is saved BEFORE any upload is possible: nobody should
      // end up with a file on the platform and no key for it.
      saveKeyFile(prepared);
      return prepared;
    },
  });
  const prepared = encryption.data;

  // Step 3: send the encrypted bytes. The key is not an input of this call.
  // (Written as an arrow function: useMutation passes a second argument,
  // which must not be taken for uploadPackage's optional `fetcher`.)
  const queryClient = useQueryClient();
  const upload = useMutation({
    mutationFn: (ready: PreparedUpload) => uploadPackage(ready),
    // The list of packages on this page is now out of date.
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ["packages"] }),
  });
  const uploaded = upload.data;

  function reset() {
    setFile(null);
    setKeySaved(false);
    encryption.reset();
    upload.reset();
    if (fileInput.current) fileInput.current.value = "";
  }

  function choose(chosen: File | null) {
    setFile(chosen);
    setKeySaved(false);
    encryption.reset();
    upload.reset();
  }

  if (uploaded && prepared) {
    return (
      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2 text-lg">
            <CheckCircle2 className="size-5 text-primary" aria-hidden />
            Uploaded
          </CardTitle>
          <CardDescription>
            The platform holds the encrypted bytes and will encode them into DNA. It cannot read them.
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-5">
          <Facts
            rows={[
              ["File", prepared.originalName],
              ["Package", <code key="id">{uploaded.id}</code>],
              ["Status", <Badge key="status" variant="secondary">{uploaded.status}</Badge>],
              ["Size sent", formatBytes(uploaded.size_bytes)],
              ["SHA-256 of what was sent", <Checksum key="sha" value={uploaded.sha256} />],
            ]}
          />
          <KeyReminder />
          <div className="flex flex-wrap gap-2">
            <Link href={`/packages/${uploaded.id}`} className={buttonVariants()}>
              Follow this package
            </Link>
            <Button variant="outline" onClick={() => saveKeyFile(prepared)}>
              <Download aria-hidden /> Save the key file again
            </Button>
            <Button variant="outline" onClick={reset}>
              Upload another file
            </Button>
          </div>
        </CardContent>
      </Card>
    );
  }

  return (
    <Card>
      <CardHeader>
        <CardTitle className="text-lg">Store a file</CardTitle>
        <CardDescription>Three steps. The file is encrypted before it leaves this page.</CardDescription>
      </CardHeader>
      <CardContent className="space-y-6">
        <Step number={1} title="Choose a file" done={file !== null}>
          <input
            ref={fileInput}
            type="file"
            aria-label="File to store"
            disabled={encryption.isPending || upload.isPending}
            onChange={(event) => choose(event.target.files?.[0] ?? null)}
            className="block w-full cursor-pointer rounded-lg border border-input bg-background text-sm file:mr-3 file:cursor-pointer file:border-0 file:border-r file:border-input file:bg-secondary file:px-3 file:py-2 file:text-sm file:font-medium"
          />
          {file && !prepared && (
            <p className="text-sm text-muted-foreground">
              {file.name}, {formatBytes(file.size)}. Still only on this computer.
            </p>
          )}
        </Step>

        <Step number={2} title="Encrypt it and save your key file" done={Boolean(prepared)}>
          {!prepared && (
            <Button disabled={!file || encryption.isPending} onClick={() => file && encryption.mutate(file)}>
              <Lock aria-hidden /> {encryption.isPending ? "Encrypting…" : "Encrypt in this browser"}
            </Button>
          )}
          {encryption.isError && <Problem title="The file could not be encrypted" error={encryption.error} />}
          {prepared && (
            <div className="space-y-4">
              <Facts
                rows={[
                  ["Original size", formatBytes(prepared.originalSize)],
                  ["Encrypted size", `${formatBytes(prepared.encrypted.length)}: 12 bytes of IV and a 16-byte tag were added`],
                  ["SHA-256 of the encrypted bytes", <Checksum key="sha" value={prepared.sha256} />],
                ]}
              />
              <Alert>
                <FileKey2 aria-hidden />
                <AlertTitle>
                  Your key file was saved as <code>{prepared.keyFileName}</code>
                </AlertTitle>
                <AlertDescription>
                  Keep it somewhere safe. It is the only way to read this file again, and it exists nowhere else:
                  if it is lost, nobody can recover the file.
                </AlertDescription>
              </Alert>
              <Button variant="outline" size="sm" onClick={() => saveKeyFile(prepared)}>
                <Download aria-hidden /> Save it again
              </Button>
              <label className="flex items-start gap-2 text-sm">
                <input
                  type="checkbox"
                  className="mt-0.5 size-4 accent-primary"
                  checked={keySaved}
                  disabled={upload.isPending}
                  onChange={(event) => setKeySaved(event.target.checked)}
                />
                <span>I have the key file, and I understand it cannot be replaced.</span>
              </label>
            </div>
          )}
        </Step>

        <Step number={3} title="Upload the encrypted file" done={false}>
          <Button
            disabled={!prepared || !keySaved || upload.isPending}
            onClick={() => prepared && upload.mutate(prepared)}
          >
            <Upload aria-hidden /> {upload.isPending ? "Uploading…" : "Upload"}
          </Button>
          {upload.isError && <Problem title="The upload did not go through" error={upload.error} />}
        </Step>
      </CardContent>
    </Card>
  );
}

function Step(props: { number: number; title: string; done: boolean; children: React.ReactNode }) {
  return (
    <section className="grid grid-cols-[2rem_1fr] gap-x-3">
      <span
        aria-hidden
        className={
          "flex size-7 items-center justify-center rounded-full text-sm font-semibold " +
          (props.done ? "bg-primary text-primary-foreground" : "bg-secondary text-secondary-foreground")
        }
      >
        {props.number}
      </span>
      <div className="space-y-3">
        <h3 className="pt-0.5 font-medium">{props.title}</h3>
        {props.children}
      </div>
    </section>
  );
}

function Facts({ rows }: { rows: [string, React.ReactNode][] }) {
  return (
    <dl className="grid gap-x-4 gap-y-2 text-sm sm:grid-cols-[11rem_1fr]">
      {rows.map(([label, value]) => (
        <div key={label} className="contents">
          <dt className="text-muted-foreground">{label}</dt>
          <dd className="min-w-0 break-words">{value}</dd>
        </div>
      ))}
    </dl>
  );
}

function Checksum({ value }: { value: string }) {
  return <code className="font-mono text-xs break-all">{value}</code>;
}

function KeyReminder() {
  return (
    <Alert>
      <FileKey2 aria-hidden />
      <AlertTitle>Keep your key file</AlertTitle>
      <AlertDescription>
        You will need it to read the file when you ask for it back. It was never sent, so it cannot be sent
        to you again.
      </AlertDescription>
    </Alert>
  );
}

function Problem({ title, error }: { title: string; error: Error }) {
  return (
    <Alert variant="destructive">
      <TriangleAlert aria-hidden />
      <AlertTitle>{title}</AlertTitle>
      <AlertDescription>{error.message}</AlertDescription>
    </Alert>
  );
}
