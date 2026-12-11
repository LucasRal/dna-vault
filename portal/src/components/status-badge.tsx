import { Badge } from "@/components/ui/badge";
import type { PackageStatus } from "@/lib/packages";

// The platform's status names are for programs. These are the same eight
// states in the words used when presenting the demo.
const LABELS: Record<PackageStatus, { label: string; variant: "default" | "secondary" | "destructive" | "outline" }> = {
  uploaded: { label: "Received", variant: "secondary" },
  encoded: { label: "Encoded", variant: "secondary" },
  awaiting_write: { label: "Waiting for the lab", variant: "outline" },
  written: { label: "Written, being verified", variant: "secondary" },
  vaulted: { label: "Vaulted", variant: "default" },
  recovery_requested: { label: "Recovery in progress", variant: "outline" },
  restored: { label: "Ready to download", variant: "default" },
  failed: { label: "Failed", variant: "destructive" },
};

export function StatusBadge({ status, testId = "status" }: { status: PackageStatus; testId?: string }) {
  const { label, variant } = LABELS[status];
  return (
    <Badge variant={variant} data-testid={testId} data-status={status} className="text-sm">
      {label}
    </Badge>
  );
}
