// @vitest-environment jsdom
import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { aPackage, aRecovery, failedRecoveryPackage, restoredPackage } from "@/test/fixtures";
import { RecoveryCard } from "./recovery-card";

afterEach(cleanup);

describe("RecoveryCard", () => {
  it("shows nothing when the file was never asked back", () => {
    const { container } = render(<RecoveryCard pkg={aPackage()} />);
    expect(container.textContent).toBe("");
  });

  it("says it is waiting for the lab's approval", () => {
    render(<RecoveryCard pkg={aPackage({ status: "recovery_requested", latest_recovery: aRecovery() })} />);

    expect(screen.getByText("Waiting for the lab to approve reading")).toBeTruthy();
    expect(screen.queryByRole("button", { name: /download/i })).toBeNull();
  });

  it("shows the corrected bytes, the blocks and the error rate of a success", () => {
    render(<RecoveryCard pkg={restoredPackage()} />);

    expect(screen.getByText("Recovered intact")).toBeTruthy();
    expect(screen.getByTestId("corrected-bytes").textContent).toBe("5,362");
    expect(screen.getByTestId("blocks").textContent).toBe("524 of 524 parts repaired");
    expect(screen.getByTestId("error-rate").textContent).toBe("1%");
  });

  it("shows the failure reason, the counts, and that nothing was delivered", () => {
    render(<RecoveryCard pkg={failedRecoveryPackage()} />);

    expect(screen.getByRole("alert").textContent).toContain("445 of 524 blocks could not be repaired");
    expect(screen.getByTestId("blocks").textContent).toBe("445 of 524 parts beyond repair");
    expect(screen.getByTestId("error-rate").textContent).toBe("4%");
    expect(screen.getByText(/nothing was delivered/i)).toBeTruthy();
  });

  it("opens a failure with what matters most: the file is still safe", () => {
    render(<RecoveryCard pkg={failedRecoveryPackage()} />);

    expect(screen.getByText("This read failed. Your file is still safe.")).toBeTruthy();
    expect(screen.getByText(/you can ask again/i)).toBeTruthy();
  });

  it("tells a waiting customer there is nothing to do", () => {
    render(<RecoveryCard pkg={aPackage({ status: "recovery_requested", latest_recovery: aRecovery() })} />);

    expect(screen.getByRole("status").textContent).toContain("Nothing for you to do");
  });

  it("says 'Nothing was delivered' exactly once, though the platform's reason says it too", () => {
    const { container } = render(<RecoveryCard pkg={failedRecoveryPackage()} />);

    expect(container.textContent?.match(/nothing was delivered/gi)).toHaveLength(1);
    // The reason itself is still there, whole.
    expect(screen.getByRole("alert").textContent).toContain("445 of 524 blocks could not be repaired.");
  });

  it("renders its children (the download) for a restored file, never for a failed one", () => {
    const download = <button>Download and decrypt</button>;

    const waiting = render(<RecoveryCard pkg={restoredPackage()}>{download}</RecoveryCard>);
    expect(screen.getByRole("button", { name: "Download and decrypt" })).toBeTruthy();
    waiting.unmount();

    render(<RecoveryCard pkg={failedRecoveryPackage()}>{download}</RecoveryCard>);
    expect(screen.queryByRole("button", { name: "Download and decrypt" })).toBeNull();
  });
});
