import { describe, expect, it } from "vitest";

import { settings } from "./settings";

const OIDC = {
  AUTH_MODE: "oidc",
  OIDC_ISSUER: "http://localhost:8081",
  OIDC_CLIENT_ID: "client-123",
  ZITADEL_PROJECT_ID: "project-456",
  PORTAL_URL: "http://localhost:3300",
  SESSION_SECRET: "a-session-secret-of-32-chars-or-more",
};

describe("settings", () => {
  it("is token mode when nothing is said", () => {
    expect(settings({})).toEqual({ mode: "token" });
    expect(settings({ AUTH_MODE: "" })).toEqual({ mode: "token" });
    expect(settings({ AUTH_MODE: "token", OIDC_ISSUER: "ignored" })).toEqual({ mode: "token" });
  });

  it("refuses a mode it does not know, instead of guessing", () => {
    expect(() => settings({ AUTH_MODE: "oauth" })).toThrow(/AUTH_MODE/);
  });

  it("reads the oidc settings", () => {
    expect(settings(OIDC)).toEqual({
      mode: "oidc",
      issuer: "http://localhost:8081",
      clientId: "client-123",
      clientSecret: undefined,
      projectId: "project-456",
      internalUrl: undefined,
      portalUrl: "http://localhost:3300",
      sessionSecret: OIDC.SESSION_SECRET,
      debug: false,
    });
    expect(settings({ ...OIDC, OIDC_CLIENT_SECRET: "s", OIDC_INTERNAL_URL: "http://zitadel-proxy", AUTH_DEBUG: "true" })).toMatchObject({
      clientSecret: "s",
      internalUrl: "http://zitadel-proxy",
      debug: true,
    });
  });

  it("names the setting that is missing in oidc mode", () => {
    for (const name of ["OIDC_ISSUER", "OIDC_CLIENT_ID", "ZITADEL_PROJECT_ID", "PORTAL_URL", "SESSION_SECRET"]) {
      expect(() => settings({ ...OIDC, [name]: "" }), name).toThrow(new RegExp(name));
    }
  });

  it("refuses a session secret that is too short to be one", () => {
    expect(() => settings({ ...OIDC, SESSION_SECRET: "short" })).toThrow(/SESSION_SECRET.*32/);
  });
});
