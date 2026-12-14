// @vitest-environment jsdom
import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";

import { WelcomeActions } from "@/components/welcome";

afterEach(cleanup);

describe("the welcome page's two ways in", () => {
  it("offers to sign in and to create an account", () => {
    render(<WelcomeActions returnTo={null} />);
    expect(screen.getByRole("link", { name: "Sign in" }).getAttribute("href")).toBe("/auth/login");
    expect(screen.getByRole("link", { name: "Create account" }).getAttribute("href")).toBe("/auth/register");
  });

  it("carries the page the visitor wanted through both", () => {
    render(<WelcomeActions returnTo="/packages/abc?x=1" />);
    expect(screen.getByRole("link", { name: "Sign in" }).getAttribute("href")).toBe("/auth/login?return_to=%2Fpackages%2Fabc%3Fx%3D1");
    expect(screen.getByRole("link", { name: "Create account" }).getAttribute("href")).toBe(
      "/auth/register?return_to=%2Fpackages%2Fabc%3Fx%3D1",
    );
  });
});
