// @vitest-environment jsdom
import { cleanup, render, screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";

import { Timeline } from "@/components/timeline";
import type { PackageEvent } from "@/lib/packages";

afterEach(cleanup);

const event = (id: number, action: string, detail: Record<string, unknown> = {}): PackageEvent => ({
  id,
  actor: "worker",
  action,
  detail,
  created_at: `2026-12-14T09:00:${String(id).padStart(2, "0")}Z`,
});

describe("the timeline", () => {
  it("shows the newest event first", () => {
    render(<Timeline events={[event(1, "package.uploaded"), event(2, "package.encoded", { strand_count: 4454 }), event(3, "package.vaulted")]} />);

    const lines = screen.getAllByRole("listitem").map((li) => li.textContent ?? "");
    expect(lines[0]).toContain("Stored as DNA");
    expect(lines[2]).toContain("Encrypted file received");
  });

  it("puts the time, what happened and who did it on one line, and the detail under it", () => {
    render(<Timeline events={[event(2, "package.encoded", { strand_count: 4454 })]} />);

    const line = screen.getByRole("listitem");
    expect(within(line).getByTestId("line").textContent).toMatch(/\d\d:\d\d:\d\d.*Converted to DNA.*by the platform/);
    expect(within(line).getByTestId("note").textContent).toBe("4,454 strands");
  });

  it("is a region that the keyboard can reach and scroll", () => {
    render(<Timeline events={[event(1, "package.uploaded")]} />);

    const region = screen.getByRole("region", { name: "What happened" });
    expect(region.getAttribute("tabindex")).toBe("0");
  });
});
