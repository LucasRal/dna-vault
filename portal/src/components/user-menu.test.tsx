// @vitest-environment jsdom
import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";

import { UserMenuView } from "@/components/user-menu";

afterEach(cleanup);

describe("the header's corner", () => {
  it("says Demo when nobody signs in (token mode), as before", () => {
    render(<UserMenuView who={{ mode: "token" }} />);
    expect(screen.getByText("Demo")).toBeTruthy();
    expect(screen.queryByRole("button")).toBeNull();
  });

  it("shows the signed-in name and a Sign out button that POSTs", () => {
    render(<UserMenuView who={{ mode: "oidc", signedIn: true, name: "Ada Lovelace" }} />);

    expect(screen.getByText("Ada Lovelace")).toBeTruthy();
    const button = screen.getByRole("button", { name: "Sign out" });
    const form = button.closest("form")!;
    // A real form, so signing out works without any script, and by POST.
    expect(form.getAttribute("action")).toBe("/auth/logout");
    expect(form.getAttribute("method")).toBe("post");
  });

  it("offers to sign in when nobody is", () => {
    render(<UserMenuView who={{ mode: "oidc", signedIn: false }} />);
    expect(screen.getByRole("link", { name: "Sign in" }).getAttribute("href")).toBe("/auth/login");
  });

  it("shows nothing while it does not know yet", () => {
    const { container } = render(<UserMenuView who={undefined} />);
    expect(container.textContent).toBe("");
  });
});
