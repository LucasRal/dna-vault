import { createHash } from "node:crypto";
import { describe, expect, it } from "vitest";

import { callback, debug, login, logout, me, register } from "./handlers";
import { open, readCookie, SESSION_COOKIE, TRANSACTION_COOKIE, type LoginTransaction, type Session } from "./session";
import { cookieHeader, fakeProvider, RAW_TOKENS, SECRET, setCookies, SETTINGS, TOKENS, visible } from "./testing";

const deps = (over: Partial<typeof SETTINGS> = {}) => {
  const provider = fakeProvider();
  return { settings: { ...SETTINGS, ...over }, provider, now: () => 1_800_000_000_000 };
};

const get = (url: string, cookie = "") => new Request(url, { headers: cookie ? { Cookie: cookie } : {} });

/** Goes through /auth/login and returns what the browser now holds. */
async function started(d = deps(), returnTo = "") {
  const response = await login(get(`http://localhost:3300/auth/login${returnTo}`), d);
  const cookie = cookieHeader(response);
  const transaction = await open<LoginTransaction>(readCookie(get("http://x/", cookie), TRANSACTION_COOKIE)!, SECRET);
  return { d, response, cookie, transaction: transaction!, to: new URL(response.headers.get("Location")!) };
}

/** Goes through login and a correct callback. */
async function signedIn(d = deps()) {
  const start = await started(d);
  const back = await callback(get(`http://localhost:3300/auth/callback?code=CODE&state=${start.transaction.state}`, start.cookie), d);
  return { d, start, back, cookie: cookieHeader(start.response, back) };
}

describe("/auth/login", () => {
  it("sends the browser to the provider with state, nonce and a PKCE challenge", async () => {
    const { response, to, transaction } = await started();

    expect(response.status).toBe(303);
    expect(to.origin + to.pathname).toBe("http://localhost:8081/oauth/v2/authorize");
    expect(to.searchParams.get("redirect_uri")).toBe("http://localhost:3300/auth/callback");
    expect(to.searchParams.get("state")).toBe(transaction.state);
    expect(to.searchParams.get("nonce")).toBe(transaction.nonce);
    expect(transaction.state.length).toBeGreaterThanOrEqual(32);
    expect(transaction.nonce).not.toBe(transaction.state);

    // The challenge is the SHA-256 of the verifier. Only the challenge travels.
    const challenge = createHash("sha256").update(transaction.verifier).digest("base64url");
    expect(to.searchParams.get("code_challenge")).toBe(challenge);
    expect(to.toString()).not.toContain(transaction.verifier);
  });

  it("asks for who the user is, for a refresh token, and for a token meant for our API", async () => {
    const { to } = await started();

    expect(to.searchParams.get("scope")!.split(" ").sort()).toEqual(
      ["email", "offline_access", "openid", "profile", "urn:zitadel:iam:org:project:id:project-456:aud"].sort(),
    );
  });

  it("keeps the verifier in an encrypted cookie that no script can read", async () => {
    const { response, transaction } = await started();

    const lines = setCookies(response);
    expect(lines.length).toBeGreaterThan(0);
    for (const line of lines) {
      expect(line).toMatch(/;\s*HttpOnly/i);
      expect(line).toMatch(/;\s*SameSite=Lax/i);
      expect(line).toMatch(/;\s*Path=\//i);
      expect(line).not.toContain(transaction.verifier);
      expect(line).not.toContain(transaction.state);
    }
    expect(await response.text()).not.toContain(transaction.verifier);
  });

  it("makes new values at each sign-in", async () => {
    const [a, b] = [await started(), await started()];
    expect(a.transaction.state).not.toBe(b.transaction.state);
    expect(a.transaction.verifier).not.toBe(b.transaction.verifier);
  });

  it("remembers where to return to, but only inside the portal", async () => {
    const inside = await started(deps(), "?return_to=%2Fpackages%2Fabc");
    expect(inside.transaction.returnTo).toBe("/packages/abc");

    for (const bad of ["https://evil.example/", "//evil.example/", "/\\evil.example", "packages"]) {
      const outside = await started(deps(), `?return_to=${encodeURIComponent(bad)}`);
      expect(outside.transaction.returnTo, bad).toBe("/");
    }
  });
});

describe("/auth/register", () => {
  it("is the same flow, asking the provider for its registration screen", async () => {
    const d = deps();
    const response = await register(get("http://localhost:3300/auth/register?return_to=%2Fpackages%2Fabc"), d);
    const to = new URL(response.headers.get("Location")!);

    expect(response.status).toBe(303);
    expect(to.searchParams.get("prompt")).toBe("create");
    // Everything a sign-in has: the same checks apply when the new user comes back.
    for (const name of ["state", "nonce", "code_challenge", "redirect_uri", "scope"]) expect(to.searchParams.get(name), name).toBeTruthy();
    const transaction = await open<LoginTransaction>(readCookie(get("http://x/", cookieHeader(response)), TRANSACTION_COOKIE)!, SECRET);
    expect(transaction!.state).toBe(to.searchParams.get("state"));
    expect(transaction!.returnTo).toBe("/packages/abc");
    for (const line of setCookies(response)) expect(line).toMatch(/;\s*HttpOnly/i);
  });

  it("a plain sign-in does not ask for it", async () => {
    const { to } = await started();
    expect(to.searchParams.has("prompt")).toBe(false);
  });

  it("ends in the same callback, and a session", async () => {
    const d = deps();
    const start = await register(get("http://localhost:3300/auth/register"), d);
    const cookie = cookieHeader(start);
    const state = new URL(start.headers.get("Location")!).searchParams.get("state");

    const back = await callback(get(`http://localhost:3300/auth/callback?code=CODE&state=${state}`, cookie), d);

    expect(back.status).toBe(303);
    expect(readCookie(get("http://x/", cookieHeader(start, back)), SESSION_COOKIE)).not.toBeNull();
  });
});

describe("/auth/callback", () => {
  it("refuses a state that is not the one it sent, without asking for tokens", async () => {
    const { d, cookie } = await started();

    const response = await callback(get("http://localhost:3300/auth/callback?code=CODE&state=someone-elses-state", cookie), d);

    expect(response.status).toBe(400);
    expect(d.provider.exchanged).toHaveLength(0);
    expect(setCookies(response).some((line) => line.startsWith(`${SESSION_COOKIE}`) && !/max-age=0/i.test(line))).toBe(false);
  });

  it("refuses a callback that no sign-in of this browser started", async () => {
    const d = deps();

    const response = await callback(get("http://localhost:3300/auth/callback?code=CODE&state=anything"), d);

    expect(response.status).toBe(400);
    expect(d.provider.exchanged).toHaveLength(0);
  });

  it("refuses when the provider reports an error, and shows nothing from the URL", async () => {
    const { d, cookie, transaction } = await started();

    const response = await callback(
      get(`http://localhost:3300/auth/callback?error=access_denied&error_description=%3Cscript%3E&state=${transaction.state}`, cookie),
      d,
    );

    expect(response.status).toBe(400);
    expect(await response.text()).not.toContain("<script>");
    expect(d.provider.exchanged).toHaveLength(0);
  });

  it("swaps the code and the verifier for tokens and opens a session", async () => {
    const { d, start, back, cookie } = await signedIn();

    // What was asked of the provider: the code's URL, with OUR state, nonce and verifier.
    expect(d.provider.exchanged).toHaveLength(1);
    expect(d.provider.exchanged[0].callbackUrl.searchParams.get("code")).toBe("CODE");
    expect(d.provider.exchanged[0].state).toBe(start.transaction.state);
    expect(d.provider.exchanged[0].nonce).toBe(start.transaction.nonce);
    expect(d.provider.exchanged[0].verifier).toBe(start.transaction.verifier);

    expect(back.status).toBe(303);
    expect(back.headers.get("Location")).toBe("/");

    const session = await open<Session>(readCookie(get("http://x/", cookie), SESSION_COOKIE)!, SECRET);
    expect(session).toMatchObject({
      accessToken: TOKENS.accessToken,
      idToken: TOKENS.idToken,
      refreshToken: TOKENS.refreshToken,
      name: "Ada Lovelace",
      expiresAt: 1_800_000_000_000 + 3600 * 1000,
    });
    // The sign-in in progress is over: its cookie is removed.
    expect(readCookie(get("http://x/", cookie), TRANSACTION_COOKIE)).toBeNull();
  });

  it("puts no token where a page's script could read it", async () => {
    const { back } = await signedIn();

    const exposed = await visible(back);
    for (const token of RAW_TOKENS) expect(exposed).not.toContain(token);

    for (const line of setCookies(back)) {
      expect(line).toMatch(/;\s*HttpOnly/i);
      expect(line).toMatch(/;\s*SameSite=Lax/i);
      // Encrypted: the tokens are not readable in the cookie either.
      for (const token of RAW_TOKENS) expect(line).not.toContain(token);
      expect(line).not.toContain(Buffer.from(TOKENS.accessToken).toString("base64url").slice(0, 40));
    }
  });

  it("keeps each cookie under the size a browser accepts", async () => {
    const { back } = await signedIn();
    for (const line of setCookies(back)) expect(line.length).toBeLessThanOrEqual(4096);
  });

  it("marks its cookies Secure when the portal is served over https", async () => {
    const { back } = await signedIn(deps({ portalUrl: "https://vault.example.org" }));
    for (const line of setCookies(back)) expect(line).toMatch(/;\s*Secure/i);
  });

  it("returns to the page the user wanted", async () => {
    const d = deps();
    const start = await started(d, "?return_to=%2Fpackages%2Fabc");
    const back = await callback(get(`http://localhost:3300/auth/callback?code=CODE&state=${start.transaction.state}`, start.cookie), d);
    expect(back.headers.get("Location")).toBe("/packages/abc");
  });
});

describe("the session cookie", () => {
  it("cannot be opened with another secret, nor after being altered", async () => {
    const { cookie } = await signedIn();
    const sealed = readCookie(get("http://x/", cookie), SESSION_COOKIE)!;

    expect(await open(sealed, "another-secret-of-32-characters-or-more")).toBeNull();
    const altered = sealed.slice(0, 30) + (sealed[30] === "A" ? "B" : "A") + sealed.slice(31);
    expect(await open(altered, SECRET)).toBeNull();
    expect(await open("not-a-cookie", SECRET)).toBeNull();
  });
});

describe("/auth/logout", () => {
  it("ends the session here and at the provider", async () => {
    const { d, cookie } = await signedIn();

    const response = await logout(new Request("http://localhost:3300/auth/logout", { method: "POST", headers: { Cookie: cookie } }), d);

    expect(response.status).toBe(303);
    const to = new URL(response.headers.get("Location")!);
    expect(to.origin + to.pathname).toBe("http://localhost:8081/oidc/v1/end_session");
    expect(to.searchParams.get("post_logout_redirect_uri")).toBe("http://localhost:3300/");
    // The browser is left with no session.
    expect(readCookie(get("http://x/", cookieHeader(new Response(null, { headers: { "Set-Cookie": "" } }), response)), SESSION_COOKIE)).toBeNull();
    expect(setCookies(response).some((line) => line.startsWith(SESSION_COOKIE) && /max-age=0/i.test(line))).toBe(true);
  });

  it("without a session, just goes home", async () => {
    const response = await logout(new Request("http://localhost:3300/auth/logout", { method: "POST" }), deps());
    expect(response.status).toBe(303);
    expect(response.headers.get("Location")).toBe("/");
  });
});

describe("/auth/me", () => {
  it("gives the name and nothing else", async () => {
    const { d, cookie } = await signedIn();

    const response = await me(get("http://localhost:3300/auth/me", cookie), d);

    expect(await response.clone().json()).toEqual({ mode: "oidc", signedIn: true, name: "Ada Lovelace" });
    const exposed = await visible(response);
    for (const token of RAW_TOKENS) expect(exposed).not.toContain(token);
    expect(response.headers.get("Cache-Control")).toBe("no-store");
  });

  it("says so when nobody is signed in", async () => {
    const response = await me(get("http://localhost:3300/auth/me"), deps());
    expect(await response.json()).toEqual({ mode: "oidc", signedIn: false });
  });
});

describe("/auth/debug", () => {
  it("does not exist unless it was switched on", async () => {
    const { d, cookie } = await signedIn();
    const response = await debug(get("http://localhost:3300/auth/debug", cookie), d);
    expect(response.status).toBe(404);
  });

  it("shows the claims of both tokens, never a token itself", async () => {
    const d = deps({ debug: true });
    const { cookie } = await signedIn(d);

    const response = await debug(get("http://localhost:3300/auth/debug", cookie), d);

    expect(response.status).toBe(200);
    const page = await response.text();
    for (const expected of ["Ada Lovelace", "project-456", "RS256", "key-1", "user-1"]) expect(page).toContain(expected);
    for (const token of RAW_TOKENS) expect(page).not.toContain(token);
    // Not even the two readable parts glued back together.
    expect(page).not.toContain(TOKENS.accessToken.split(".").slice(0, 2).join("."));
    expect(response.headers.get("Cache-Control")).toBe("no-store");
  });

  it("sends a signed-out visitor to sign in", async () => {
    const response = await debug(get("http://localhost:3300/auth/debug"), deps({ debug: true }));
    expect(response.status).toBe(303);
    expect(response.headers.get("Location")).toBe("/auth/login?return_to=%2Fauth%2Fdebug");
  });
});
