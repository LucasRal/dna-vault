"use client";

import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowLeft, RotateCcw, ShieldCheck, TriangleAlert } from "lucide-react";
import Link from "next/link";
import { useParams } from "next/navigation";
import { useState } from "react";

import { DecryptPanel } from "@/components/decrypt-panel";
import { DemoSteps } from "@/components/demo-steps";
import { DesignPreview } from "@/components/design-preview";
import { RecoveryCard } from "@/components/recovery-card";
import { StatusBadge } from "@/components/status-badge";
import { Timeline } from "@/components/timeline";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import {
  ApiError,
  getDesignPreview,
  getEvents,
  getPackage,
  pollInterval,
  recoveryView,
  requestRecovery,
  type Package,
} from "@/lib/packages";
import { formatBytes } from "@/lib/save-file";

export function PackageDetail() {
  const { id } = useParams<{ id: string }>();
  const queryClient = useQueryClient();

  // POLLING
  //
  // The page never "waits" for anything. It asks for the package again every
  // 2 seconds while a step is in progress, and draws whatever comes back.
  // refetchInterval is a function of the last answer, so the polling stops
  // by itself when the package is vaulted, and starts again when a recovery
  // is requested (pollInterval is in lib/packages.ts, with its tests).
  const pkg = useQuery({
    queryKey: ["packages", id],
    queryFn: () => getPackage(id),
    refetchInterval: (query) => pollInterval(query.state.data),
    // A 404 will not get better by asking three more times.
    retry: (count, error) => !(error instanceof ApiError && error.status === 404) && count < 2,
  });

  // The timeline and the preview change when the package does. Their query
  // keys include what they depend on (the status, the time of the last
  // change, the recovery's state), so a change in the package asks for them
  // again; while a step is in progress they are polled too, because the lab
  // records events (it took the design, it sent its read) that do not move
  // the package's status.
  const stamp = pkg.data ? [pkg.data.status, pkg.data.updated_at, pkg.data.latest_recovery?.status ?? null, pkg.data.latest_recovery?.downloaded_at ?? null] : [];
  const events = useQuery({
    queryKey: ["packages", id, "events", ...stamp],
    queryFn: () => getEvents(id),
    enabled: pkg.isSuccess,
    refetchInterval: pollInterval(pkg.data),
    placeholderData: (previous) => previous,
  });
  const preview = useQuery({
    queryKey: ["packages", id, "design", pkg.data?.status ?? null, pkg.data?.purged_at ?? null],
    queryFn: () => getDesignPreview(id),
    enabled: pkg.isSuccess,
    placeholderData: (previous) => previous,
  });

  const recovery = useMutation({
    mutationFn: () => requestRecovery(id),
    // The answer is the new recovery request; the package itself changed
    // too. Marking the queries stale makes them fetch at once.
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ["packages"] }),
  });

  // The decrypt panel holds the downloaded bytes. Once it has started, it
  // must stay on screen even though the package goes back to "vaulted" the
  // moment the download is done. It is remembered per recovery request.
  const [openedFor, setOpenedFor] = useState<string | null>(null);

  if (pkg.isPending) return <p className="text-muted-foreground">Loading…</p>;
  if (pkg.isError) {
    return (
      <div className="space-y-4">
        <Back />
        <Alert variant="destructive">
          <TriangleAlert aria-hidden />
          <AlertTitle>This package cannot be shown</AlertTitle>
          <AlertDescription>{pkg.error.message}</AlertDescription>
        </Alert>
      </div>
    );
  }

  const data: Package = pkg.data;
  const view = recoveryView(data);
  const recoveryId = data.latest_recovery?.id ?? null;
  const showDecrypt = view.state === "restored" && (view.canDownload || openedFor === recoveryId);
  const canAsk = data.status === "vaulted" || data.status === "restored";

  return (
    <div className="space-y-6">
      <Back />

      <div className="flex flex-wrap items-center gap-3">
        <h1 className="min-w-0 truncate text-3xl font-semibold tracking-tight">{data.file_name}</h1>
        <StatusBadge status={data.status} testId="package-status" />
        {data.purged_at && data.status !== "failed" && (
          <Badge variant="outline" className="gap-1 text-sm" data-testid="copies-deleted">
            <ShieldCheck aria-hidden className="size-3.5" /> Platform copies deleted
          </Badge>
        )}
      </div>

      <DemoSteps pkg={data} />

      {data.status === "failed" && (
        <Alert variant="destructive">
          <TriangleAlert aria-hidden />
          <AlertTitle>This package failed and is not in the vault</AlertTitle>
          <AlertDescription>
            {data.failure_reason}
            {data.purged_at ? " Its files have been deleted from the platform." : " Its files are deleted after a retention period."}
          </AlertDescription>
        </Alert>
      )}

      <div className="grid gap-6 lg:grid-cols-[minmax(0,3fr)_minmax(0,2fr)]">
        <div className="space-y-6">
          {data.status === "awaiting_write" && (
            <Card>
              <CardHeader>
                <CardTitle className="text-lg">Waiting for lab approval</CardTitle>
                <CardDescription>
                  The design is ready. Nothing is written to the vault until the lab operator approves it on the
                  lab&apos;s own page.
                </CardDescription>
              </CardHeader>
            </Card>
          )}

          <RecoveryCard pkg={data}>
            {showDecrypt && (
              // `key`: a new recovery request gets a fresh panel, with no
              // bytes or error left over from the previous one.
              <DecryptPanel
                key={recoveryId}
                pkg={data}
                onDownloaded={() => {
                  setOpenedFor(recoveryId);
                  void queryClient.invalidateQueries({ queryKey: ["packages"] });
                }}
              />
            )}
          </RecoveryCard>

          {canAsk && (
            <Card>
              <CardHeader>
                <CardTitle className="text-lg">{view.state === "none" ? "Get the file back" : "Ask again"}</CardTitle>
                <CardDescription>
                  The lab reads the DNA after its operator approves. Reading adds errors; the codec repairs them, or
                  reports that it cannot.
                </CardDescription>
              </CardHeader>
              <CardContent className="space-y-3">
                <Button onClick={() => recovery.mutate()} disabled={recovery.isPending}>
                  <RotateCcw aria-hidden /> Request recovery
                </Button>
                {view.state === "restored" && view.canDownload && (
                  <p className="text-sm text-muted-foreground">
                    Asking again ends the download that is waiting: the restored copy is deleted.
                  </p>
                )}
                {recovery.isError && <p className="text-sm text-destructive">{recovery.error.message}</p>}
              </CardContent>
            </Card>
          )}

          <Card>
            <CardHeader>
              <CardTitle className="text-lg">What happened</CardTitle>
              <CardDescription>From the platform&apos;s audit trail. It is kept after the files are deleted.</CardDescription>
            </CardHeader>
            <CardContent>
              {events.isError ? (
                <p className="text-sm text-destructive">{events.error.message}</p>
              ) : (
                <Timeline events={events.data ?? []} />
              )}
            </CardContent>
          </Card>
        </div>

        <div className="space-y-6">
          <Card>
            <CardHeader>
              <CardTitle className="text-lg">DNA design</CardTitle>
              <CardDescription>
                {data.strand_count !== null
                  ? `${data.strand_count.toLocaleString("en-US")} strands of A, C, G and T.`
                  : "Not encoded yet."}
              </CardDescription>
            </CardHeader>
            <CardContent>
              <DesignPreview preview={preview.data} purged={data.purged_at !== null} />
            </CardContent>
          </Card>

          <Card>
            <CardHeader>
              <CardTitle className="text-lg">What the platform knows</CardTitle>
              <CardDescription>Never the content, and never the key.</CardDescription>
            </CardHeader>
            <CardContent>
              <dl className="grid grid-cols-[max-content_1fr] gap-x-4 gap-y-2 text-sm">
                <dt className="text-muted-foreground">Package</dt>
                <dd>
                  <code className="break-all text-xs" data-testid="package-id">
                    {data.id}
                  </code>
                </dd>
                <dt className="text-muted-foreground">Encrypted size</dt>
                <dd>{formatBytes(data.size_bytes)}</dd>
                <dt className="text-muted-foreground">SHA-256</dt>
                <dd>
                  <code className="break-all text-xs">{data.sha256}</code>
                </dd>
                <dt className="text-muted-foreground">Uploaded</dt>
                <dd>{new Date(data.created_at).toLocaleString("en-GB")}</dd>
              </dl>
            </CardContent>
          </Card>
        </div>
      </div>
    </div>
  );
}

function Back() {
  return (
    <Link href="/" className="inline-flex items-center gap-1 text-sm text-muted-foreground hover:text-foreground">
      <ArrowLeft aria-hidden className="size-4" /> All packages
    </Link>
  );
}
