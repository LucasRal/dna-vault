// What the pages know about packages: the shapes the platform returns, the
// calls to the portal's own routes, and three small pure functions that turn
// a package into what the screen shows (how often to ask again, the recovery
// card, the timeline).
//
// Nothing here knows the encryption key. These calls carry ids and statuses,
// and, for the download, encrypted bytes.

export type PackageStatus =
  | "uploaded"
  | "encoded"
  | "awaiting_write"
  | "written"
  | "vaulted"
  | "recovery_requested"
  | "restored"
  | "failed";

export type DecodeReport = { blocks: number; corrected_bytes: number; failed_blocks: number };

export type Recovery = {
  id: string;
  package_id: string;
  status: "requested" | "restored" | "failed";
  error_rate: number | null;
  read_seed: number | null;
  report: DecodeReport | null;
  expires_at: string | null;
  downloaded_at: string | null;
  failure_reason: string | null;
  created_at: string;
  finished_at: string | null;
};

export type Package = {
  id: string;
  file_name: string;
  size_bytes: number;
  sha256: string;
  status: PackageStatus;
  failure_reason: string | null;
  strand_count: number | null;
  purged_at: string | null;
  latest_recovery: Recovery | null;
  created_at: string;
  updated_at: string;
};

export type PackageEvent = {
  id: number;
  actor: string;
  action: string;
  detail: Record<string, unknown>;
  created_at: string;
};

/** A refusal from the platform (or the portal), in its one error format. */
export class ApiError extends Error {
  constructor(
    message: string,
    readonly code: string,
    readonly status: number,
  ) {
    super(message);
    this.name = "ApiError";
  }
}

async function call(fetcher: typeof fetch, path: string, init?: RequestInit): Promise<Response> {
  let response: Response;
  try {
    response = await fetcher(path, init);
  } catch {
    throw new ApiError("The portal could not be reached. Check your connection.", "network", 0);
  }
  return response;
}

async function refusal(response: Response): Promise<ApiError> {
  const body = (await response.json().catch(() => null)) as { error?: { code?: string; message?: string } } | null;
  return new ApiError(
    body?.error?.message ?? `The request failed (${response.status}).`,
    body?.error?.code ?? "unknown",
    response.status,
  );
}

async function getJSON<T>(fetcher: typeof fetch, path: string, init?: RequestInit): Promise<T> {
  const response = await call(fetcher, path, init);
  if (!response.ok) throw await refusal(response);
  return (await response.json()) as T;
}

export async function listPackages(fetcher: typeof fetch = fetch): Promise<Package[]> {
  return (await getJSON<{ packages: Package[] }>(fetcher, "/api/packages")).packages;
}

export function getPackage(id: string, fetcher: typeof fetch = fetch): Promise<Package> {
  return getJSON<Package>(fetcher, `/api/packages/${id}`);
}

export async function getEvents(id: string, fetcher: typeof fetch = fetch): Promise<PackageEvent[]> {
  return (await getJSON<{ events: PackageEvent[] }>(fetcher, `/api/packages/${id}/events`)).events;
}

export function requestRecovery(id: string, fetcher: typeof fetch = fetch): Promise<Recovery> {
  return getJSON<Recovery>(fetcher, `/api/packages/${id}/recovery`, { method: "POST" });
}

/**
 * The design has three lives: not made yet (409), there to look at (200), and
 * deleted (410). The last one is not an error for the page: it is the proof
 * of the purge, so it comes back as a state and not as an exception.
 */
export type DesignPreview = { state: "ready"; fasta: string } | { state: "not_yet" } | { state: "purged" };

export async function getDesignPreview(id: string, fetcher: typeof fetch = fetch): Promise<DesignPreview> {
  const response = await call(fetcher, `/api/packages/${id}/design-preview?strands=6`);
  if (response.status === 409) return { state: "not_yet" };
  if (response.status === 410) return { state: "purged" };
  if (!response.ok) throw await refusal(response);
  return { state: "ready", fasta: await response.text() };
}

/**
 * Downloads the recovered ENCRYPTED bytes. The platform deletes its copy as
 * soon as it has sent them: this call works once per recovery.
 */
export async function downloadRestored(
  id: string,
  fetcher: typeof fetch = fetch,
): Promise<{ bytes: Uint8Array<ArrayBuffer>; sha256: string | null }> {
  const response = await call(fetcher, `/api/packages/${id}/download`);
  if (!response.ok) throw await refusal(response);
  return { bytes: new Uint8Array(await response.arrayBuffer()), sha256: response.headers.get("X-Content-SHA256") };
}

// ---------------------------------------------------------------------------
// From a package to what the screen shows
// ---------------------------------------------------------------------------

/** Statuses in which something is expected to happen without the customer. */
const IN_PROGRESS: ReadonlySet<PackageStatus> = new Set(["uploaded", "encoded", "awaiting_write", "written", "recovery_requested"]);

export function isInProgress(pkg: Pick<Package, "status"> | undefined): boolean {
  return pkg !== undefined && IN_PROGRESS.has(pkg.status);
}

/**
 * How long to wait before asking the platform again, in milliseconds, or
 * false to stop asking. Given to TanStack Query as `refetchInterval`.
 *
 *   - a step is in progress (a job is queued, or the lab has to decide):
 *     every 2 seconds, so the screen follows the demo;
 *   - a restored file is waiting: it expires by itself, so a slow watch;
 *   - vaulted or failed: nothing changes until the customer acts. Stop.
 */
export function pollInterval(pkg: Pick<Package, "status"> | undefined): number | false {
  if (isInProgress(pkg)) return 2000;
  if (pkg?.status === "restored") return 15_000;
  return false;
}

/** What the recovery card shows. One shape per state, and nothing optional. */
export type RecoveryView =
  | { state: "none" }
  | { state: "waiting_for_lab"; askedAt: string }
  | { state: "decoding"; askedAt: string; errorRate: number }
  | {
      state: "restored";
      errorRate: number | null;
      seed: number | null;
      report: DecodeReport | null;
      /** True only while the platform still holds the restored file. */
      canDownload: boolean;
      expiresAt: string | null;
      downloadedAt: string | null;
    }
  | { state: "failed"; reason: string; errorRate: number | null; seed: number | null; report: DecodeReport | null };

/**
 * The platform ends the reason of a failed recovery with "Nothing was
 * delivered." The screen says that itself, once and prominently, so the
 * reason is shown without that last sentence.
 */
export function withoutDeliveredNote(reason: string): string {
  return reason.replace(/\s*Nothing was delivered\.?\s*$/i, "");
}

export function recoveryView(pkg: Package): RecoveryView {
  const r = pkg.latest_recovery;
  if (!r) return { state: "none" };
  switch (r.status) {
    case "requested":
      // The lab reports its error rate with its read. Before that, nothing
      // has been read: the request waits for the operator.
      return r.error_rate === null
        ? { state: "waiting_for_lab", askedAt: r.created_at }
        : { state: "decoding", askedAt: r.created_at, errorRate: r.error_rate };
    case "restored":
      return {
        state: "restored",
        errorRate: r.error_rate,
        seed: r.read_seed,
        report: r.report,
        // The failed shape below has no such field at all: there is no way
        // to write "download" for a failed recovery by mistake.
        canDownload: pkg.status === "restored" && r.downloaded_at === null,
        expiresAt: r.expires_at,
        downloadedAt: r.downloaded_at,
      };
    case "failed":
      return {
        state: "failed",
        reason: withoutDeliveredNote(r.failure_reason ?? "The recovery failed."),
        errorRate: r.error_rate,
        seed: r.read_seed,
        report: r.report,
      };
  }
}

export type TimelineStep = { id: number; at: string; title: string; note?: string; who: string; tone: "ok" | "problem" | "info" };

const count = (n: unknown) => (typeof n === "number" ? n.toLocaleString("en-US") : undefined);
export const percent = (rate: number) => `${Number((rate * 100).toFixed(2))}%`;
const text = (value: unknown) => (typeof value === "string" && value !== "" ? value : undefined);

type Describe = {
  title: string;
  /** For an action whose meaning depends on its detail; wins over `title`. */
  titleFor?: (detail: Record<string, unknown>) => string;
  tone?: TimelineStep["tone"];
  note?: (detail: Record<string, unknown>) => string | undefined;
};

// One entry per audit action. The titles are the demo's steps, in the words
// used when presenting it.
//
// THE WORDS. One word per thing, on every screen: the customer stores a
// "file"; what the lab writes is "DNA" (a "DNA sequence" when the letters
// are meant); the two other parties are "the platform" and "the lab". Plain
// verbs: "delete" (not purge), "check" (not verify), "errors" (not wrong
// bytes). The platform's own names (package, design, read-back) stay in the
// code and in the API; they do not appear on the screen.
const STEPS: Record<string, Describe> = {
  "package.uploaded": { title: "Encrypted file received" },
  "package.encoded": { title: "Converted to DNA", note: (d) => (count(d.strand_count) ? `${count(d.strand_count)} strands` : undefined) },
  "package.awaiting_write": { title: "Sent to the lab" },
  "write.claimed": { title: "Lab saw the write request", tone: "info" },
  // Recorded each time the lab fetches the sequence: for a preview, and
  // for the write itself. So it does not say "started writing".
  "design.fetched": { title: "Lab fetched the DNA sequence" },
  // The lab sends a read in two situations. After a write: what it reads
  // back from the vault, for the platform to check. For a recovery: its
  // read with errors, which carries the error rate.
  "reads.received": {
    title: "Lab sent back what it wrote, to be checked",
    titleFor: (d) => (typeof d.error_rate === "number" ? "Lab sent its read of the DNA" : "Lab sent back what it wrote, to be checked"),
  },
  "package.written": { title: "Written to the vault" },
  "package.verified": { title: "Check passed" },
  "package.purged": {
    title: "Platform copies deleted",
    note: (d) => (d.reason === "failed" ? "After the waiting period of a file that failed" : undefined),
  },
  "package.vaulted": { title: "Stored as DNA" },
  "package.failed": { title: "Failed", tone: "problem", note: (d) => text(d.reason) },
  "job.requeued": { title: "A step was retried", tone: "info" },
  // A package that failed after its sequence was written: the lab is asked
  // to delete it, and an operator decides.
  "discard.requested": { title: "Lab asked to delete the DNA", tone: "info" },
  "discard.claimed": { title: "Lab saw the delete request", tone: "info" },
  "package.discarded": { title: "DNA deleted from the vault" },
  "discard.rejected": { title: "Lab kept the DNA", tone: "info", note: (d) => text(d.reason) },
  "recovery.requested": { title: "You asked for the file back", tone: "info" },
  "read.claimed": { title: "Lab saw the read request", tone: "info" },
  "recovery.read": {
    title: "Lab read the DNA",
    note: (d) =>
      typeof d.error_rate === "number"
        ? `${percent(d.error_rate)} of letters misread${d.seed !== undefined ? ` · seed ${String(d.seed)}` : ""}`
        : undefined,
  },
  "recovery.restored": {
    title: "Recovered intact",
    note: (d) => {
      const report = d.report as Partial<DecodeReport> | undefined;
      return count(report?.corrected_bytes) ? `${count(report?.corrected_bytes)} errors corrected` : undefined;
    },
  },
  "recovery.failed": {
    title: "Recovery failed: nothing delivered",
    tone: "problem",
    note: (d) => (text(d.reason) ? withoutDeliveredNote(text(d.reason)!) : undefined),
  },
  "recovery.downloaded": { title: "Downloaded; platform copy deleted" },
  "recovery.expired": { title: "Not downloaded in time; platform copy deleted", tone: "info" },
};

/** The audit trail's actors, as the three parties the customer knows. */
function who(actor: string): string {
  if (actor.startsWith("customer")) return "you";
  if (actor === "lab") return "the lab";
  return "the platform"; // the API and its worker
}

/**
 * Turns the audit events into the lines of the timeline. An action this page
 * does not know is shown by its raw name: a trail with holes would be worse
 * than an unpolished line.
 */
export function timeline(events: PackageEvent[]): TimelineStep[] {
  return events.map((event) => {
    const known = STEPS[event.action];
    return {
      id: event.id,
      at: event.created_at,
      title: known?.titleFor?.(event.detail ?? {}) ?? known?.title ?? event.action,
      note: known?.note?.(event.detail ?? {}),
      who: who(event.actor),
      tone: known?.tone ?? (known ? "ok" : "info"),
    };
  });
}
