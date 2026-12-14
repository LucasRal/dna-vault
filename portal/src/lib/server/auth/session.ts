// The session: what the portal remembers about a signed-in browser.
//
// There is no session table on the server. Everything is in a cookie:
//
//   - ENCRYPTED (AES-256-GCM, the same algorithm the browser uses for
//     files). The cookie holds the user's tokens, and the browser keeps it
//     on the user's disk: without encryption, anything that reads that disk
//     reads the tokens. GCM also SEALS it: a cookie that was altered by one
//     bit does not open at all.
//   - HttpOnly: JavaScript cannot read it (document.cookie does not show
//     it). A script injected into a page could not steal the session.
//   - SameSite=Lax: the browser sends it on a normal navigation to the
//     portal, but not on a request that another site makes in the
//     background (its forms, its images, its fetch calls).
//   - Secure when the portal is on https: never sent over plain http.
//
// The key that encrypts it is derived from SESSION_SECRET and exists only
// on the server.

import type { OidcSettings } from "./settings";

export type Session = {
  /** Proves who signed in. Kept for one thing: signing out at the provider. */
  idToken: string;
  /** Sent to the platform's API with each call, for this user. */
  accessToken: string;
  /** Exchanged for a new access token when that one expires. */
  refreshToken?: string;
  /** When the access token stops being valid (milliseconds since 1970). */
  expiresAt: number;
  /** For the header: "Signed in as ...". */
  name: string;
  /** The user's identifier at the provider. */
  sub: string;
};

/** What must survive between /auth/login and /auth/callback. */
export type LoginTransaction = { state: string; nonce: string; verifier: string; returnTo: string };

export const SESSION_COOKIE = "dv_session";
export const TRANSACTION_COOKIE = "dv_login";

const SESSION_SECONDS = 8 * 60 * 60;
const TRANSACTION_SECONDS = 10 * 60;

// A browser refuses a cookie over about 4096 bytes, name and attributes
// included. Three tokens, encrypted, can be longer: the value is cut into
// pieces, each in its own cookie (dv_session.0, dv_session.1, ...).
const CHUNK = 3500;
const MAX_CHUNKS = 4;

async function key(secret: string): Promise<CryptoKey> {
  // SHA-256 turns a secret of any length into exactly the 32 bytes that
  // AES-256 wants. (Fine for a long random secret; a password a person
  // chose would need a slow derivation instead.)
  const digest = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(secret));
  return crypto.subtle.importKey("raw", digest, "AES-GCM", false, ["encrypt", "decrypt"]);
}

/** Encrypts a value. The result is safe to put in a cookie. */
export async function seal(value: unknown, secret: string): Promise<string> {
  // A new random IV each time: the same session never gives the same bytes.
  const iv = crypto.getRandomValues(new Uint8Array(12));
  const plain = new TextEncoder().encode(JSON.stringify(value));
  const sealed = new Uint8Array(await crypto.subtle.encrypt({ name: "AES-GCM", iv }, await key(secret), plain));
  return Buffer.concat([iv, sealed]).toString("base64url");
}

/** Decrypts a sealed value. Anything wrong with it gives null, never an error. */
export async function open<T>(sealed: string, secret: string): Promise<T | null> {
  try {
    const bytes = Buffer.from(sealed, "base64url");
    if (bytes.length < 12 + 16) return null;
    const plain = await crypto.subtle.decrypt({ name: "AES-GCM", iv: bytes.subarray(0, 12) }, await key(secret), bytes.subarray(12));
    return JSON.parse(new TextDecoder().decode(plain)) as T;
  } catch {
    return null;
  }
}

const attributes = (settings: OidcSettings, maxAge: number) =>
  `Path=/; HttpOnly; SameSite=Lax; Max-Age=${maxAge}${settings.portalUrl.startsWith("https://") ? "; Secure" : ""}`;

/** The Set-Cookie lines that store a sealed value under a name. */
function store(name: string, sealed: string, settings: OidcSettings, maxAge: number): string[] {
  const pieces = sealed.match(new RegExp(`.{1,${CHUNK}}`, "g")) ?? [];
  if (pieces.length > MAX_CHUNKS) throw new Error(`the ${name} cookie would need ${pieces.length} pieces`);
  const lines = pieces.map((piece, i) => `${name}.${i}=${piece}; ${attributes(settings, maxAge)}`);
  // A shorter value than last time must not leave an old piece behind.
  for (let i = pieces.length; i < MAX_CHUNKS; i++) lines.push(`${name}.${i}=; ${attributes(settings, 0)}`);
  return lines;
}

/** The Set-Cookie lines that remove a cookie. */
export const clearCookies = (name: string, settings: OidcSettings): string[] => store(name, "", settings, 0);

export const sessionCookies = (sealed: string, settings: OidcSettings): string[] => store(SESSION_COOKIE, sealed, settings, SESSION_SECONDS);

export const transactionCookies = (sealed: string, settings: OidcSettings): string[] =>
  store(TRANSACTION_COOKIE, sealed, settings, TRANSACTION_SECONDS);

/** Reads a (possibly cut up) cookie from a request. */
export function readCookie(request: Request, name: string): string | null {
  const sent = new Map<string, string>();
  for (const pair of (request.headers.get("Cookie") ?? "").split(";")) {
    const at = pair.indexOf("=");
    if (at > 0) sent.set(pair.slice(0, at).trim(), pair.slice(at + 1).trim());
  }
  let value = "";
  for (let i = 0; i < MAX_CHUNKS; i++) {
    const piece = sent.get(`${name}.${i}`);
    if (!piece) break;
    value += piece;
  }
  return value || null;
}

export async function readSession(request: Request, settings: OidcSettings): Promise<Session | null> {
  const sealed = readCookie(request, SESSION_COOKIE);
  return sealed ? open<Session>(sealed, settings.sessionSecret) : null;
}
