// Shared test data: one package in each state the detail page has to show.
import type { DecodeReport, Package, Recovery } from "@/lib/packages";

export const PACKAGE_ID = "3f2b8c1e-5d4a-4f6b-9c7d-8e9f0a1b2c3d";

export function aPackage(over: Partial<Package> = {}): Package {
  return {
    id: PACKAGE_ID,
    file_name: "report.pdf.enc",
    size_bytes: 100_028,
    sha256: "0".repeat(64),
    status: "vaulted",
    failure_reason: null,
    strand_count: 4454,
    purged_at: "2026-12-14T09:00:10Z",
    latest_recovery: null,
    created_at: "2026-12-14T09:00:00Z",
    updated_at: "2026-12-14T09:00:10Z",
    ...over,
  };
}

export function aRecovery(over: Partial<Recovery> = {}): Recovery {
  return {
    id: "9a8b7c6d-1111-4222-8333-444455556666",
    package_id: PACKAGE_ID,
    status: "requested",
    error_rate: null,
    read_seed: null,
    report: null,
    expires_at: null,
    downloaded_at: null,
    failure_reason: null,
    created_at: "2026-12-14T09:05:00Z",
    finished_at: null,
    ...over,
  };
}

export const GOOD_REPORT: DecodeReport = { blocks: 524, corrected_bytes: 5362, failed_blocks: 0 };
export const BAD_REPORT: DecodeReport = { blocks: 524, corrected_bytes: 1264, failed_blocks: 445 };

export const restoredPackage = () =>
  aPackage({
    status: "restored",
    latest_recovery: aRecovery({
      status: "restored",
      error_rate: 0.01,
      read_seed: 7,
      report: GOOD_REPORT,
      expires_at: "2026-12-14T10:05:20Z",
      finished_at: "2026-12-14T09:05:20Z",
    }),
  });

export const failedRecoveryPackage = () =>
  aPackage({
    status: "vaulted",
    latest_recovery: aRecovery({
      status: "failed",
      error_rate: 0.04,
      read_seed: 42,
      report: BAD_REPORT,
      // The platform's own sentence, as the worker writes it.
      failure_reason: "The read had too many errors: 445 of 524 blocks could not be repaired. Nothing was delivered.",
      finished_at: "2026-12-14T09:07:00Z",
    }),
  });
