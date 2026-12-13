import type { ReactNode } from "react";

/**
 * A panel of limited height that scrolls inside itself, in a roomy window.
 *
 * Three things a plain `overflow: auto` does not give:
 *
 *   - it shows that there is more: a fade at the bottom edge. The fade is a
 *     `sticky` strip over the last lines; the content ends with as much
 *     padding, so the very last line can be scrolled clear of it;
 *   - it can be reached and scrolled with the keyboard: tabIndex 0 puts it
 *     in the Tab order (arrow keys then scroll it), role and aria-label tell
 *     a screen reader what it is, and the focus ring shows where you are;
 *   - in a small window it is not limited at all: `limit` is a class with
 *     the `roomy:` prefix, so the content takes its full height and the
 *     page scrolls.
 */
export function ScrollRegion(props: { label: string; limit: string; className?: string; children: ReactNode }) {
  return (
    <div
      role="region"
      aria-label={props.label}
      tabIndex={0}
      className={
        "relative rounded-lg outline-none focus-visible:ring-[3px] focus-visible:ring-ring/50 roomy:overflow-y-auto " +
        props.limit +
        (props.className ? " " + props.className : "")
      }
    >
      <div className="roomy:pb-6">{props.children}</div>
      <div aria-hidden className="pointer-events-none sticky bottom-0 hidden h-6 bg-gradient-to-t from-card to-transparent roomy:block" />
    </div>
  );
}
