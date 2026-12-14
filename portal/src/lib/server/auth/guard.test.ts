import { describe, expect, it } from "vitest";

import { guard } from "./guard";
import { seal, sessionCookies, type Session } from "./session";
import { SECRET, SETTINGS, TOKENS } from "./testing";

const page = (path: string, cookie = "") => new Request(`http://internal-host:3000${path}`, { headers: cookie ? { Cookie: cookie } : {} });

async function sessionCookie(): Promise<string> {
  const session: Session = { idToken: TOKENS.idToken, accessToken: TOKENS.accessToken, expiresAt: 0, name: "Ada Lovelace", sub: "user-1" };
  return sessionCookies(await seal(session, SECRET), SETTINGS)
    .map((line) => line.split(";")[0])
    .join("; ");
}

describe("the page guard", () => {
  it("lets every page through when nobody signs in (token mode)", async () => {
    for (const path of ["/", "/packages/abc"]) expect(await guard(page(path), { mode: "token" }), path).toBeNull();
  });

  it("has no welcome page in token mode: it goes home", async () => {
    expect(await guard(page("/welcome"), { mode: "token" })).toBe("/");
  });

  it("sends a signed-out visitor to the welcome page, remembering what they wanted", async () => {
    expect(await guard(page("/"), SETTINGS)).toBe("/welcome");
    expect(await guard(page("/packages/abc?x=1"), SETTINGS)).toBe("/welcome?return_to=%2Fpackages%2Fabc%3Fx%3D1");
  });

  it("shows the welcome page to a signed-out visitor", async () => {
    expect(await guard(page("/welcome"), SETTINGS)).toBeNull();
    expect(await guard(page("/welcome?return_to=%2Fpackages%2Fabc"), SETTINGS)).toBeNull();
  });

  it("lets a signed-in user through, and spares them the welcome page", async () => {
    const cookie = await sessionCookie();
    expect(await guard(page("/packages/abc", cookie), SETTINGS)).toBeNull();
    expect(await guard(page("/welcome", cookie), SETTINGS)).toBe("/");
  });

  it("does not take a cookie it cannot open for a session", async () => {
    expect(await guard(page("/", "dv_session.0=not-a-session"), SETTINGS)).toBe("/welcome");
  });
});
