import { describe, expect, it } from "vitest";
import { aPackage, aRecovery, failedRecoveryPackage, PACKAGE_ID, restoredPackage } from "@/test/fixtures";
import {
  ApiError,
  downloadRestored,
  getDesignPreview,
  pollInterval,
  recoveryView,
  requestRecovery,
  timeline,
  type PackageEvent,
} from "./packages";

const json = (body: unknown, status = 200) => Response.json(body, { status });
const answering = (response: Response): typeof fetch => async () => response;

describe("pollInterval", () => {
  it("is 2 seconds while a step is in progress", () => {
    for (const status of ["uploaded", "encoded", "awaiting_write", "written", "recovery_requested"] as const) {
      expect(pollInterval(aPackage({ status })), status).toBe(2000);
    }
  });

  it("stops when nothing more will happen by itself", () => {
    expect(pollInterval(aPackage({ status: "vaulted" }))).toBe(false);
    expect(pollInterval(aPackage({ status: "failed" }))).toBe(false);
    expect(pollInterval(undefined)).toBe(false);
  });

  it("keeps a slow watch on a restored file, which expires by itself", () => {
    expect(pollInterval(restoredPackage())).toBe(15_000);
  });
});

describe("recoveryView", () => {
  it("is empty when the file was never asked back", () => {
    expect(recoveryView(aPackage())).toEqual({ state: "none" });
  });

  it("waits for the lab until the read has arrived, then decodes", () => {
    const asked = aPackage({ status: "recovery_requested", latest_recovery: aRecovery() });
    expect(recoveryView(asked).state).toBe("waiting_for_lab");

    const read = aPackage({ status: "recovery_requested", latest_recovery: aRecovery({ error_rate: 0.01, read_seed: 7 }) });
    expect(recoveryView(read).state).toBe("decoding");
  });

  it("offers the download only while a restored file is waiting", () => {
    expect(recoveryView(restoredPackage())).toMatchObject({ state: "restored", canDownload: true, errorRate: 0.01 });

    // Downloaded already: the result is still shown, the download is not.
    const done = restoredPackage();
    done.status = "vaulted";
    done.latest_recovery!.downloaded_at = "2026-12-14T09:06:00Z";
    expect(recoveryView(done)).toMatchObject({ state: "restored", canDownload: false });
  });

  it("carries the reason and the counts of a failure, and never a download", () => {
    const view = recoveryView(failedRecoveryPackage());
    expect(view).toMatchObject({
      state: "failed",
      // The platform ends its reason with "Nothing was delivered." The card
      // says that itself, once, so the reason is shown without it.
      reason: "The read had too many errors: 445 of 524 blocks could not be repaired.",
      errorRate: 0.04,
      report: { blocks: 524, failed_blocks: 445 },
    });
    expect(view).not.toHaveProperty("canDownload");
  });
});

describe("timeline", () => {
  const event = (id: number, action: string, detail: Record<string, unknown> = {}): PackageEvent => ({
    id,
    actor: "worker",
    action,
    detail,
    created_at: `2026-12-14T09:00:${String(id).padStart(2, "0")}Z`,
  });

  it("turns audit events into the steps of the demo, in order", () => {
    const steps = timeline([
      event(1, "package.uploaded"),
      event(2, "package.encoded", { strand_count: 4454 }),
      event(3, "package.awaiting_write"),
      event(4, "design.fetched"),
      event(5, "reads.received"),
      event(6, "package.written"),
      event(7, "package.verified"),
      event(8, "package.purged"),
      event(9, "package.vaulted"),
    ]);

    expect(steps.map((s) => s.title)).toEqual([
      "Encrypted file received",
      "Converted to DNA",
      "Sent to the lab",
      "Lab fetched the DNA sequence",
      "Lab sent back what it wrote, to be checked",
      "Written to the vault",
      "Check passed",
      "Platform copies deleted",
      "Stored as DNA",
    ]);
    expect(steps[1].note).toBe("4,454 strands");
    expect(steps.every((s) => s.tone === "ok")).toBe(true);
  });

  it("shows a failed recovery with its reason, as a problem", () => {
    const [asked, read, failed] = timeline([
      event(10, "recovery.requested"),
      event(11, "recovery.read", { error_rate: 0.04, seed: 42 }),
      event(12, "recovery.failed", { reason: "445 of 524 blocks could not be repaired." }),
    ]);
    expect(asked.title).toBe("You asked for the file back");
    expect(read.note).toBe("4% of letters misread · seed 42");
    expect(failed).toMatchObject({ tone: "problem", note: "445 of 524 blocks could not be repaired." });
  });

  it("does not say 'nothing delivered' twice on one line", () => {
    const [failed] = timeline([event(1, "recovery.failed", { reason: "The read could not be decoded. Nothing was delivered." })]);
    expect(failed.title).toBe("Recovery failed: nothing delivered");
    expect(failed.note).toBe("The read could not be decoded.");
  });

  it("tells what became of the sequence of a package that failed verification", () => {
    const steps = timeline([
      event(1, "package.failed", { step: "verify", reason: "The sequence does not match the file." }),
      event(2, "discard.requested"),
      event(3, "discard.claimed"),
      event(4, "package.discarded"),
    ]);
    expect(steps.map((s) => s.title)).toEqual([
      "Failed",
      "Lab asked to delete the DNA",
      "Lab saw the delete request",
      "DNA deleted from the vault",
    ]);

    const [refused] = timeline([event(5, "discard.rejected", { reason: "Keep it." })]);
    expect(refused).toMatchObject({ title: "Lab kept the DNA", note: "Keep it.", tone: "info" });
  });

  it("says who did each step in plain words: you, the lab or the platform", () => {
    const steps = timeline([
      { ...event(1, "package.uploaded"), actor: "customer:demo" },
      { ...event(2, "package.encoded"), actor: "worker" },
      { ...event(3, "write.claimed"), actor: "lab" },
    ]);
    expect(steps.map((s) => s.who)).toEqual(["you", "the platform", "the lab"]);
  });

  it("names the lab's read by what it is for: the check of a write, or a recovery", () => {
    const [afterWrite, forRecovery] = timeline([
      event(1, "reads.received", { job_id: "j1" }),
      event(2, "reads.received", { job_id: "j2", error_rate: 0.01, seed: 7 }),
    ]);
    expect(afterWrite.title).toBe("Lab sent back what it wrote, to be checked");
    expect(forRecovery.title).toBe("Lab sent its read of the DNA");
  });

  it("shows an event it does not know by its name, never hides it", () => {
    expect(timeline([event(1, "something.new")])[0].title).toBe("something.new");
  });
});

describe("getDesignPreview", () => {
  it("returns the strands when the design exists", async () => {
    const preview = await getDesignPreview(PACKAGE_ID, answering(new Response(">strand_000001\nACGT\n")));
    expect(preview).toEqual({ state: "ready", fasta: ">strand_000001\nACGT\n" });
  });

  it("tells 'not encoded yet' (409) from 'design purged' (410)", async () => {
    const error = (code: string) => ({ error: { code, message: "x" } });
    expect(await getDesignPreview(PACKAGE_ID, answering(json(error("invalid_status"), 409)))).toEqual({ state: "not_yet" });
    expect(await getDesignPreview(PACKAGE_ID, answering(json(error("design_purged"), 410)))).toEqual({ state: "purged" });
  });
});

describe("requestRecovery", () => {
  it("posts to the portal's own route and reports the platform's refusal", async () => {
    const calls: [string, RequestInit | undefined][] = [];
    const refuse: typeof fetch = async (input, init) => {
      calls.push([String(input), init]);
      return json({ error: { code: "invalid_status", message: "The package is not in the vault." } }, 409);
    };

    const attempt = requestRecovery(PACKAGE_ID, refuse);

    await expect(attempt).rejects.toBeInstanceOf(ApiError);
    await expect(attempt).rejects.toMatchObject({ status: 409, message: "The package is not in the vault." });
    expect(calls[0][0]).toBe(`/api/packages/${PACKAGE_ID}/recovery`);
    expect(calls[0][1]?.method).toBe("POST");
  });
});

describe("downloadRestored", () => {
  it("returns the bytes and the checksum the platform announced", async () => {
    const bytes = new Uint8Array([1, 2, 3]);
    const response = new Response(bytes, { headers: { "X-Content-SHA256": "ab".repeat(32) } });
    expect(await downloadRestored(PACKAGE_ID, answering(response))).toEqual({ bytes, sha256: "ab".repeat(32) });
  });

  it("says so when the restored file is gone", async () => {
    const gone = json({ error: { code: "restore_gone", message: "The restored file is no longer available. Ask for the file again." } }, 410);
    await expect(downloadRestored(PACKAGE_ID, answering(gone))).rejects.toMatchObject({ code: "restore_gone", status: 410 });
  });
});
