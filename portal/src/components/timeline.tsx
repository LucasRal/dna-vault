import { ScrollRegion } from "@/components/scroll-region";
import { timeline, type PackageEvent } from "@/lib/packages";

/**
 * What happened to the package, from the platform's audit trail. The trail
 * outlives the purge: after vaulting, the files are gone from the platform
 * and this list is what remains.
 *
 * The newest event is first: during the demo the question is "what just
 * happened?", and after two recoveries the list is twenty lines long. Each
 * event is one line (time, what, who), with its detail under it in small.
 */
export function Timeline({ events }: { events: PackageEvent[] }) {
  // toReversed returns a new array: the caller's list is left as it is.
  const steps = timeline(events).toReversed();
  if (steps.length === 0) return <p className="text-sm text-muted-foreground">Nothing recorded yet.</p>;
  return (
    <ScrollRegion label="What happened" limit="roomy:max-h-56">
      <ol className="space-y-1.5" data-testid="timeline">
        {steps.map((step) => (
          <li key={step.id} className="grid grid-cols-[0.625rem_1fr] items-baseline gap-x-2.5">
            <span
              aria-hidden
              className={
                "size-2.5 translate-y-0.5 rounded-full " +
                (step.tone === "problem" ? "bg-destructive" : step.tone === "ok" ? "bg-primary" : "border-2 border-primary bg-card")
              }
            />
            <div className="min-w-0">
              <p data-testid="line" className="text-sm">
                <time dateTime={step.at} className="tabular-nums text-muted-foreground">
                  {new Date(step.at).toLocaleTimeString("en-GB")}
                </time>
                {" · "}
                <span className={"font-medium " + (step.tone === "problem" ? "text-destructive" : "")}>{step.title}</span>
                <span className="text-muted-foreground"> · by {step.who}</span>
              </p>
              {step.note && (
                <p data-testid="note" className="text-xs text-muted-foreground">
                  {step.note}
                </p>
              )}
            </div>
          </li>
        ))}
      </ol>
    </ScrollRegion>
  );
}
