import { timeline, type PackageEvent } from "@/lib/packages";

/**
 * What happened to the package, from the platform's audit trail. The trail
 * outlives the purge: after vaulting, the files are gone from the platform
 * and this list is what remains.
 */
export function Timeline({ events }: { events: PackageEvent[] }) {
  const steps = timeline(events);
  if (steps.length === 0) return <p className="text-sm text-muted-foreground">Nothing recorded yet.</p>;
  return (
    <ol className="space-y-0" data-testid="timeline">
      {steps.map((step, index) => (
        <li key={step.id} className="grid grid-cols-[5.5rem_1rem_1fr] gap-x-3">
          <time dateTime={step.at} className="pt-0.5 text-right text-sm tabular-nums text-muted-foreground">
            {new Date(step.at).toLocaleTimeString("en-GB")}
          </time>
          {/* The dot, and the line down to the next one. */}
          <span className="flex flex-col items-center">
            <span
              className={
                "mt-1.5 size-2.5 rounded-full " +
                (step.tone === "problem" ? "bg-destructive" : step.tone === "ok" ? "bg-primary" : "border-2 border-primary bg-card")
              }
            />
            {index < steps.length - 1 && <span className="w-px flex-1 bg-border" />}
          </span>
          <div className="pb-4">
            <p className={"font-medium " + (step.tone === "problem" ? "text-destructive" : "")}>{step.title}</p>
            <p className="text-sm text-muted-foreground">
              {step.note ? `${step.note} · ` : ""}by {step.who}
            </p>
          </div>
        </li>
      ))}
    </ol>
  );
}
