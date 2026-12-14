import { describe, expect, it } from "vitest";

import { accessToken } from "./access";
import { open, readCookie, seal, SESSION_COOKIE, sessionCookies, type Session } from "./session";
import { fakeProvider, SECRET, SETTINGS, TOKENS } from "./testing";

const NOW = 1_800_000_000_000;

async function requestWith(session: Partial<Session>) {
  const full: Session = {
    idToken: TOKENS.idToken,
    accessToken: TOKENS.accessToken,
    refreshToken: TOKENS.refreshToken,
    expiresAt: NOW + 600_000,
    name: "Ada Lovelace",
    sub: "user-1",
    ...session,
  };
  const lines = sessionCookies(await seal(full, SECRET), SETTINGS);
  const cookie = lines.map((line) => line.split(";")[0]).join("; ");
  return new Request("http://localhost:3300/api/packages", { headers: { Cookie: cookie } });
}

const deps = () => ({ settings: SETTINGS, provider: fakeProvider(), now: () => NOW });

describe("accessToken", () => {
  it("gives the token of the session while it is valid, and asks the provider nothing", async () => {
    const d = deps();

    const result = await accessToken(await requestWith({}), d);

    expect(result).toEqual({ token: TOKENS.accessToken, cookies: [] });
    expect(d.provider.refreshed).toHaveLength(0);
  });

  it("gives nothing without a session", async () => {
    expect(await accessToken(new Request("http://localhost:3300/api/packages"), deps())).toBeNull();
  });

  it("refreshes an expired token and stores the new ones in the cookie", async () => {
    const d = deps();

    const result = await accessToken(await requestWith({ expiresAt: NOW - 1000 }), d);

    expect(d.provider.refreshed).toEqual([TOKENS.refreshToken]);
    expect(result!.token).not.toBe(TOKENS.accessToken);
    expect(result!.cookies.length).toBeGreaterThan(0);
    for (const line of result!.cookies) expect(line).toMatch(/;\s*HttpOnly/i);

    const cookie = result!.cookies.map((line) => line.split(";")[0]).join("; ");
    const stored = await open<Session>(readCookie(new Request("http://x/", { headers: { Cookie: cookie } }), SESSION_COOKIE)!, SECRET);
    expect(stored).toMatchObject({ accessToken: result!.token, refreshToken: "refresh-token-BBBB", name: "Ada Lovelace" });
  });

  it("refreshes a little before the end, not after a call has already failed", async () => {
    const d = deps();
    // Its own refresh token: an answer is kept a minute per refresh token,
    // and the test before this one already used the default one.
    await accessToken(await requestWith({ expiresAt: NOW + 5_000, refreshToken: "refresh-token-EARLY" }), d);
    expect(d.provider.refreshed).toEqual(["refresh-token-EARLY"]);
  });

  it("asks the provider once when several requests arrive with the same expired session", async () => {
    // The detail page asks four things at once. A refresh token can be used
    // one time: four refreshes would leave three requests signed out.
    const d = deps();
    const request = () => requestWith({ expiresAt: NOW - 1000, refreshToken: "refresh-token-SHARED" });

    const results = await Promise.all([accessToken(await request(), d), accessToken(await request(), d), accessToken(await request(), d)]);

    expect(d.provider.refreshed).toEqual(["refresh-token-SHARED"]);
    expect(new Set(results.map((r) => r!.token)).size).toBe(1);
  });

  it("signs out when the refresh is refused", async () => {
    const d = deps();
    d.provider.failRefresh = true;

    const result = await accessToken(await requestWith({ expiresAt: NOW - 1000, refreshToken: "refresh-token-REVOKED" }), d);

    expect(result).toBeNull();
  });

  it("signs out when the token expired and there is nothing to refresh it with", async () => {
    const d = deps();
    expect(await accessToken(await requestWith({ expiresAt: NOW - 1000, refreshToken: undefined }), d)).toBeNull();
    expect(d.provider.refreshed).toHaveLength(0);
  });
});
