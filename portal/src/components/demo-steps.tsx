import { Check } from "lucide-react";

import type { Package } from "@/lib/packages";

// HOW THE SCREEN MAPS TO THE DEMO
//
// The demo is told in six steps (docs/plan.md, "Package lifecycle"). This
// strip shows them, and the package's status says how far it has come:
//
//   step shown        status that means "done"          who acts
//   1 Encrypt, upload uploaded                          the customer, in the browser
//   2 Encode as DNA   encoded, awaiting_write           the codec worker
//   3 Lab approval    (the lab took the job and wrote)  the operator, on the lab's page
//   4 Write, verify   written                           the lab, then the worker
//   5 Purge, vaulted  vaulted                           the worker
//   6 Recover         restored, then vaulted again      customer, operator, worker, browser
//
// Steps 3 and 6 are where the presenter switches to the operator's page.
// Each step names who acts. "Who has to do something now?" is the question a
// first-time viewer asks most, and the answer changes at steps 3 and 6.
const STEPS = [
  { label: "Encrypt and upload", by: "You" },
  { label: "Convert to DNA", by: "Platform" },
  { label: "Lab approval", by: "Lab" },
  { label: "Write to DNA and check", by: "Lab" },
  { label: "Delete platform copies", by: "Platform" },
  { label: "Get it back", by: "You" },
] as const;

/** How many steps are done, and which one is being waited on. */
function progress(pkg: Package): { done: number; active: number | null } {
  const recovered = pkg.latest_recovery?.status === "restored";
  switch (pkg.status) {
    case "uploaded":
      return { done: 1, active: 1 };
    case "encoded":
      return { done: 2, active: 2 };
    case "awaiting_write":
      return { done: 2, active: 2 };
    case "written":
      return { done: 4, active: 4 };
    case "vaulted":
      return { done: recovered ? 6 : 5, active: null };
    case "recovery_requested":
      return { done: 5, active: 5 };
    case "restored":
      return { done: 6, active: null };
    case "failed":
      return { done: 0, active: null };
  }
}

export function DemoSteps({ pkg }: { pkg: Package }) {
  if (pkg.status === "failed") return null;
  const { done, active } = progress(pkg);
  return (
    <ol className="grid grid-cols-2 gap-2 roomy:grid-cols-6" aria-label="Steps of the demo">
      {STEPS.map(({ label, by }, index) => {
        const state = index < done ? "done" : index === active ? "active" : "todo";
        return (
          <li
            // The state is part of the key: a step that changes state is
            // drawn anew, and the "changed" animation plays once.
            key={label + state}
            aria-current={state === "active" ? "step" : undefined}
            className={
              (state === "todo" ? "" : "changed ") +
              "flex items-start gap-1.5 rounded-lg border px-2.5 py-1.5 text-sm leading-snug " +
              (state === "done"
                ? "border-primary/30 bg-primary/10 font-medium"
                : state === "active"
                  ? "border-primary bg-card font-medium"
                  : "bg-card text-muted-foreground")
            }
          >
            {/* The number (or the tick) and the label side by side: one
                line per step where the label fits, to save height. */}
            <span className="flex h-5 shrink-0 items-center gap-1 text-xs text-muted-foreground">
              {state === "done" ? <Check aria-hidden className="size-3.5 text-primary" /> : <span>{index + 1}</span>}
              {state === "active" && <span className="size-1.5 animate-pulse rounded-full bg-primary" />}
            </span>
            <span className="min-w-0">
              {label}
              <span className="text-xs font-normal text-muted-foreground"> · {by}</span>
            </span>
          </li>
        );
      })}
    </ol>
  );
}
