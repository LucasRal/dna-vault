// SIGNING IN WITH OPENID CONNECT: THE AUTHORIZATION CODE FLOW, WITH PKCE
//
// The portal never sees a password. The user types it at the identity
// provider; the portal only learns the result. Five steps:
//
//   1. LOGIN      The portal sends the browser to the provider, with three
//                 random values it will check later (state, nonce, and the
//                 hash of a PKCE verifier).            login(), register()
//   2. SIGN-IN    The user signs in at the provider. The portal takes no
//                 part in this step: not its page, not its server.
//   3. CALLBACK   The provider sends the browser back to the portal with a
//                 one-time code. The portal checks that the state is the
//                 one it sent.                                   callback()
//   4. EXCHANGE   The portal's SERVER swaps the code and the verifier for
//                 tokens, directly with the provider. The tokens never pass
//                 through the address bar.                       callback()
//   5. SESSION    The tokens go into an encrypted cookie. From then on,
//                 each call to the platform's API carries the user's access
//                 token (lib/server/platform.ts), refreshed when it expires
//                 (access.ts).
//
// Each function below takes the request and what it depends on, and returns
// a Response. The route files under app/auth/ are one line each.

import { timingSafeEqual } from "node:crypto";

import * as oidc from "openid-client";

import type { Auth } from "./access";
import {
  clearCookies,
  open,
  readCookie,
  readSession,
  seal,
  SESSION_COOKIE,
  sessionCookies,
  TRANSACTION_COOKIE,
  transactionCookies,
  type LoginTransaction,
  type Session,
} from "./session";

const NO_STORE = { "Cache-Control": "no-store" };

function redirect(location: string, cookies: string[] = []): Response {
  // 303 See Other: "now GET that address", whatever the method was.
  const headers = new Headers({ Location: location, ...NO_STORE });
  for (const line of cookies) headers.append("Set-Cookie", line);
  return new Response(null, { status: 303, headers });
}

/** A short page for a sign-in that did not work. It shows nothing that came
 *  from the URL: a fixed sentence and a link to try again. */
function refused(message: string, cookies: string[] = []): Response {
  const headers = new Headers({ "Content-Type": "text/html; charset=utf-8", ...NO_STORE });
  for (const line of cookies) headers.append("Set-Cookie", line);
  const page = `<!doctype html><html lang="en"><meta charset="utf-8"><title>Sign-in failed</title>
<body style="font:16px/1.5 system-ui,sans-serif;max-width:32rem;margin:4rem auto;padding:0 1rem">
<h1 style="font-size:1.25rem">Sign-in did not work</h1><p>${message}</p><p><a href="/auth/login">Try again</a></p></body></html>`;
  return new Response(page, { status: 400, headers });
}

/** Only a path inside the portal: "/packages/abc". Anything else is "/". */
function safeReturnTo(value: string | null): string {
  // "//host" and "/\host" are read by browsers as another site. A sign-in
  // link that sent people elsewhere afterwards would be a gift to phishing.
  if (!value || !/^\/(?![/\\])/.test(value)) return "/";
  return value;
}

const sameText = (a: string, b: string): boolean => {
  const [x, y] = [Buffer.from(a), Buffer.from(b)];
  return x.length === y.length && timingSafeEqual(x, y);
};

/**
 * STEP 1. GET /auth/login: send the browser to the provider.
 */
export function login(request: Request, auth: Auth): Promise<Response> {
  return start(request, auth);
}

/**
 * GET /auth/register: the same step 1, with one more word for the provider.
 *
 * "prompt=create" is a standard OpenID Connect parameter: open the screen
 * that creates an account, not the one that signs in. The form is the
 * provider's, on the provider's address: the portal never sees the new
 * password, exactly as it never sees an existing one. When the account is
 * made, the provider sends the browser to the same /auth/callback, and
 * steps 3 to 5 run unchanged: the new user arrives signed in.
 */
export function register(request: Request, auth: Auth): Promise<Response> {
  return start(request, auth, "create");
}

async function start(request: Request, auth: Auth, prompt?: string): Promise<Response> {
  const { settings, provider } = auth;

  // Three values, new at every sign-in, each closing one door:
  //
  //   state     Comes back in step 3. The portal checks it is the one it
  //             sent FROM THIS BROWSER. Without it, an attacker could make
  //             your browser finish THEIR sign-in (you would then be
  //             working in their account without knowing).
  //   nonce     Written by the provider inside the ID token. It ties the
  //             token to this sign-in: a token issued for another sign-in
  //             cannot be replayed here.
  //   verifier  PKCE. Only its SHA-256 hash (the "challenge") is sent now.
  //             The verifier itself is shown in step 4. Someone who
  //             intercepts the code in step 3 cannot use it: they do not
  //             have the verifier, and a hash cannot be turned back.
  const state = oidc.randomState();
  const nonce = oidc.randomNonce();
  const verifier = oidc.randomPKCECodeVerifier();
  const challenge = await oidc.calculatePKCECodeChallenge(verifier);

  const scope = [
    "openid", // "this is a sign-in": gives an ID token
    "profile", // the user's name
    "email",
    "offline_access", // gives a refresh token
    // This provider's own scope: "make the access token valid for the
    // project with this id". It puts the project in the token's audience
    // (aud), and our API will accept only tokens meant for it.
    `urn:zitadel:iam:org:project:id:${settings.projectId}:aud`,
  ].join(" ");

  const to = await provider.authorizationUrl({ state, nonce, challenge, scope, prompt, redirectUri: `${settings.portalUrl}/auth/callback` });

  // The three values must be found again in step 3, by this browser only.
  // They travel in an encrypted cookie that lasts ten minutes.
  const transaction: LoginTransaction = { state, nonce, verifier, returnTo: safeReturnTo(new URL(request.url).searchParams.get("return_to")) };
  return redirect(to.toString(), transactionCookies(await seal(transaction, settings.sessionSecret), settings));
}

/**
 * STEPS 3 AND 4. GET /auth/callback?code=...&state=...: the browser is back.
 */
export async function callback(request: Request, auth: Auth): Promise<Response> {
  const { settings, provider } = auth;
  const now = (auth.now ?? Date.now)();
  const params = new URL(request.url).searchParams;
  // Whatever happens next, this sign-in attempt is over: its cookie goes.
  const done = clearCookies(TRANSACTION_COOKIE, settings);

  const sealed = readCookie(request, TRANSACTION_COOKIE);
  const transaction = sealed ? await open<LoginTransaction>(sealed, settings.sessionSecret) : null;
  if (!transaction) return refused("This sign-in was not started from this browser, or it took too long.", done);

  // STEP 3: is this the answer to OUR question? Compared in constant time,
  // and before anything else is done with the request.
  if (!sameText(params.get("state") ?? "", transaction.state)) return refused("The answer does not match the sign-in that was started.", done);

  // The provider reports a refusal the same way: ?error=access_denied.
  if (params.has("error") || !params.has("code")) return refused("The identity provider did not sign you in.", done);

  // STEP 4: code + verifier -> tokens, server to server. The address given
  // to the library is rebuilt from PORTAL_URL: behind Docker or a proxy,
  // request.url may show an internal host, and the redirect address must be
  // exactly the one used in step 1.
  let tokens;
  try {
    tokens = await provider.exchange({
      callbackUrl: new URL(`${settings.portalUrl}/auth/callback?${params}`),
      state: transaction.state,
      nonce: transaction.nonce,
      verifier: transaction.verifier,
    });
  } catch (error) {
    console.error("portal: the code could not be exchanged:", error instanceof Error ? error.message : error);
    return refused("The identity provider did not confirm the sign-in.", done);
  }
  if (!tokens.idToken || !tokens.claims) return refused("The identity provider did not say who signed in.", done);

  // STEP 5: the session. The tokens leave this function only inside the
  // encrypted cookie; the response has no body.
  const session: Session = {
    idToken: tokens.idToken,
    accessToken: tokens.accessToken,
    refreshToken: tokens.refreshToken,
    expiresAt: now + tokens.expiresIn * 1000,
    name: tokens.claims.name || tokens.claims.preferred_username || tokens.claims.email || "Signed in",
    sub: tokens.claims.sub,
  };
  return redirect(transaction.returnTo, [...sessionCookies(await seal(session, settings.sessionSecret), settings), ...done]);
}

/**
 * POST /auth/logout: end the session here AND at the provider.
 *
 * Removing our cookie alone would not sign the user out: the provider still
 * remembers the browser, and the next /auth/login would sign in again
 * without asking. So the browser is sent to the provider's own sign-out
 * address, which then sends it back to the portal.
 *
 * It is a POST because it changes something: a link or an image on another
 * page must not be able to sign someone out.
 */
export async function logout(request: Request, auth: Auth): Promise<Response> {
  const { settings, provider } = auth;
  const cleared = [...clearCookies(SESSION_COOKIE, settings), ...clearCookies(TRANSACTION_COOKIE, settings)];
  const session = await readSession(request, settings);
  if (!session) return redirect("/", cleared);
  try {
    const to = await provider.endSessionUrl({ idToken: session.idToken, postLogoutRedirectUri: `${settings.portalUrl}/` });
    return redirect(to.toString(), cleared);
  } catch (error) {
    // The provider cannot be reached: the user is at least signed out here.
    console.error("portal: could not build the provider's sign-out address:", error instanceof Error ? error.message : error);
    return redirect("/", cleared);
  }
}

/** GET /auth/me: what the page may know about the session. A name. */
export async function me(request: Request, auth: Auth): Promise<Response> {
  const session = await readSession(request, auth.settings);
  const body = session ? { mode: "oidc", signedIn: true, name: session.name } : { mode: "oidc", signedIn: false };
  return Response.json(body, { headers: NO_STORE });
}

const escape = (text: string) => text.replace(/[&<>"']/g, (c) => `&#${c.charCodeAt(0)};`);

/** The two readable parts of a JWT, as text. Never the third (the signature). */
function describe(token: string): string {
  const parts = token.split(".");
  if (parts.length !== 3) {
    return "<p>This token is opaque: a random reference, not a JWT. There is nothing to decode. Only the provider knows what it stands for. (In the console, the application's token settings can switch the access token to JWT.)</p>";
  }
  const show = (label: string, part: string) => {
    let text: string;
    try {
      const value = JSON.parse(Buffer.from(part, "base64url").toString("utf8"));
      // Dates in a token are seconds since 1970. Shown next to the number.
      for (const name of ["exp", "iat", "nbf", "auth_time"]) {
        if (typeof value[name] === "number") value[`${name} (as a date)`] = new Date(value[name] * 1000).toISOString();
      }
      text = JSON.stringify(value, null, 2);
    } catch {
      text = "(could not be read)";
    }
    return `<h3>${label}</h3><pre>${escape(text)}</pre>`;
  };
  return (
    show("Header: how it is signed", parts[0]) +
    show("Payload: the claims", parts[1]) +
    "<p class=note>The third part, the signature, is not shown: with it, this page would display a usable token.</p>"
  );
}

/**
 * GET /auth/debug: a page for learning, only when AUTH_DEBUG=true. It shows
 * what is INSIDE the two tokens, decoded. It never shows a token: the
 * signature is left out, and the refresh token is not shown at all.
 */
export async function debug(request: Request, auth: Auth): Promise<Response> {
  if (!auth.settings.debug) return new Response("Not found", { status: 404, headers: NO_STORE });
  const session = await readSession(request, auth.settings);
  if (!session) return redirect("/auth/login?return_to=%2Fauth%2Fdebug");

  const page = `<!doctype html><html lang="en"><meta charset="utf-8"><title>Tokens (debug)</title>
<style>body{font:16px/1.5 system-ui,sans-serif;max-width:52rem;margin:2rem auto;padding:0 1rem;color:#1d2628}
pre{background:#f4f1ea;padding:1rem;border-radius:8px;overflow:auto}h2{margin-top:2.5rem}.note{color:#566264}</style>
<h1>What the portal holds for ${escape(session.name)}</h1>
<p class=note>A development page (AUTH_DEBUG=true). The tokens themselves stay in the encrypted cookie; this is their decoded content.</p>
<h2>ID token</h2><p>Says who signed in. For the portal (its audience is the portal's client id). Never sent to the API.</p>${describe(session.idToken)}
<h2>Access token</h2><p>Sent to the platform's API with each call. Its audience should include the project.</p>${describe(session.accessToken)}
<p>Expires at ${escape(new Date(session.expiresAt).toISOString())}. ${session.refreshToken ? "A refresh token is held, and will be used then." : "No refresh token is held: the user will have to sign in again."}</p>
<p><a href="/">Back to the portal</a></p></html>`;
  return new Response(page, { headers: { "Content-Type": "text/html; charset=utf-8", ...NO_STORE } });
}
