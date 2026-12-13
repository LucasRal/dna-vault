import { Dna, Download, Hourglass, Loader2, TriangleAlert, type LucideIcon } from "lucide-react";

import { Badge } from "@/components/ui/badge";
import type { PackageStatus } from "@/lib/packages";

// The platform's status names are for programs. These are the same eight
// states in the words used when presenting the demo.
//
// Each state belongs to one of five families, and a family has its own icon
// and tint. From the back of a room the question is "is it my turn, is it
// working, is it done?", and the family answers it before the words are read.
// The icon carries the meaning too, so the colour is never alone.
type Family = "working" | "waiting" | "stored" | "ready" | "failed";

const FAMILIES: Record<Family, { icon: LucideIcon; className: string; spin?: boolean }> = {
  // The platform is doing something by itself.
  working: { icon: Loader2, spin: true, className: "border-sky-300 bg-sky-50 text-sky-900" },
  // A person at the lab has to decide.
  waiting: { icon: Hourglass, className: "border-amber-300 bg-amber-50 text-amber-900" },
  // At rest, in the vault.
  stored: { icon: Dna, className: "border-emerald-300 bg-emerald-50 text-emerald-900" },
  // The customer can act now.
  ready: { icon: Download, className: "border-transparent bg-primary text-primary-foreground" },
  failed: { icon: TriangleAlert, className: "border-destructive/40 bg-destructive/10 text-destructive" },
};

const LABELS: Record<PackageStatus, { label: string; family: Family }> = {
  uploaded: { label: "Received", family: "working" },
  encoded: { label: "Converted to DNA", family: "working" },
  awaiting_write: { label: "Waiting for the lab", family: "waiting" },
  written: { label: "Written, being checked", family: "working" },
  vaulted: { label: "Stored as DNA", family: "stored" },
  recovery_requested: { label: "Getting it back", family: "waiting" },
  restored: { label: "Ready to download", family: "ready" },
  failed: { label: "Failed", family: "failed" },
};

export function StatusBadge({ status, testId = "status" }: { status: PackageStatus; testId?: string }) {
  const { label, family } = LABELS[status];
  const { icon: Icon, className, spin } = FAMILIES[family];
  return (
    // `key`: when the status changes, React builds a new element, and the
    // "changed" animation (globals.css) plays once to catch the eye.
    <Badge key={status} variant="outline" data-testid={testId} data-status={status} className={"changed h-6 gap-1.5 px-2.5 text-sm " + className}>
      <Icon aria-hidden className={spin ? "animate-spin" : undefined} />
      {label}
    </Badge>
  );
}

