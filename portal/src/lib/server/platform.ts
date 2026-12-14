// The one place where the portal's server talks to the platform's API.
//
// Every route handler under /api/packages calls forward(). It builds the
// outgoing request from scratch: the path it was told, the query parameters
// it was told, and a bearer token added here, on the server. Nothing else
// the browser sent travels further: not its cookies, not an Authorization
// header of its own.
//
// WHICH TOKEN (AUTH_MODE, see lib/server/auth/settings.ts)
//
//   token  The one CUSTOMER_TOKEN from the server's environment.
//   oidc   The access token of the user who signed in, taken from their
//          encrypted session cookie, and refreshed first if it is about to
//          expire. A browser with no session gets 401 and calls nothing. (See api/packages/route.ts for why the
// browser does not call the API itself.)
//
// This file is under lib/server/ and reads process.env: it must only ever be
// imported by route handlers, never by a component.

import { accessToken } from "./auth/access";
import { currentAuth } from "./auth";
import { clearCookies, SESSION_COOKIE } from "./auth/session";

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;

/** Headers of the platform's answer that the browser has a use for. */
const PASSED_ON = ["Content-Type", "Location", "X-Content-SHA256", "Content-Disposition", "Content-Length"];

function problem(status: number, code: string, message: string, cookies: string[] = []): Response {
  const headers = new Headers({ "Cache-Control": "no-store" });
  for (const line of cookies) headers.append("Set-Cookie", line);
  return Response.json({ error: { code, message } }, { status, headers });
}

export type Forward = {
  /** The API path, or a function of the checked package id. */
  path: string | ((id: string) => string);
  /** A package id from the URL. Checked here, before it is put in a path. */
  id?: string;
  method?: "GET" | "POST";
  /** Names of the query parameters to copy. */
  query?: string[];
  /** Names of the request headers to copy. */
  headers?: string[];
  /** Pass the request body on, as a stream. */
  body?: boolean;
};

export async function forward(request: Request, options: Forward): Promise<Response> {
  // Read at request time, from the server's environment. Neither name
  // starts with NEXT_PUBLIC_, so neither is ever put in the browser bundle.
  const apiUrl = process.env.API_URL;
  let token = process.env.CUSTOMER_TOKEN;
  // Set-Cookie lines for the browser, when the session was refreshed.
  let sessionCookies: string[] = [];

  let auth;
  try {
    auth = currentAuth();
  } catch (error) {
    console.error("portal:", error instanceof Error ? error.message : error);
    return problem(500, "internal", "The portal is not configured.");
  }
  if (auth) {
    // Users sign in: the token is theirs, from their session. The shared
    // CUSTOMER_TOKEN plays no part, and neither does an Authorization
    // header the browser may have sent.
    const access = await accessToken(request, auth);
    if (!access) {
      return problem(401, "signed_out", "You are signed out. Sign in again.", clearCookies(SESSION_COOKIE, auth.settings));
    }
    token = access.token;
    sessionCookies = access.cookies;
  }
  if (!apiUrl || !token) {
    console.error("portal: API_URL and CUSTOMER_TOKEN must be set");
    return problem(500, "internal", "The portal is not configured.");
  }

  // The id comes from the URL, so from anyone. Only a canonical UUID can
  // become part of a path: "../lab/jobs/claim" stops here.
  let path: string;
  if (typeof options.path === "string") {
    path = options.path;
  } else {
    if (!options.id || !UUID.test(options.id)) {
      return problem(400, "bad_request", "The package id must be a UUID.");
    }
    path = options.path(options.id);
  }

  const incoming = new URL(request.url);
  const target = new URL(path, apiUrl);
  for (const name of options.query ?? []) {
    const value = incoming.searchParams.get(name);
    if (value !== null) target.searchParams.set(name, value);
  }

  const headers = new Headers({ Authorization: `Bearer ${token}` });
  for (const name of options.headers ?? []) {
    const value = request.headers.get(name);
    if (value !== null) headers.set(name, value);
  }

  const init: RequestInit & { duplex?: "half" } = { method: options.method ?? "GET", headers, cache: "no-store" };
  if (options.body) {
    // A stream: the bytes are handed on as they arrive, never held whole in
    // the portal's memory. fetch requires `duplex` for a streamed body.
    init.body = request.body;
    init.duplex = "half";
  }

  let upstream: Response;
  try {
    upstream = await fetch(target, init);
  } catch (error) {
    // Logged on the server only. The browser gets a fixed sentence.
    console.error(`portal: ${init.method} ${path} failed:`, error);
    return problem(502, "internal", "The platform could not be reached. Try again in a moment.");
  }

  // The answer's status and body, with a short list of headers. "no-store":
  // a status that changes every few seconds must never come from a cache.
  const answer = new Headers({ "Cache-Control": "no-store" });
  for (const name of PASSED_ON) {
    const value = upstream.headers.get(name);
    if (value !== null) answer.set(name, value);
  }
  for (const line of sessionCookies) answer.append("Set-Cookie", line);
  return new Response(upstream.body, { status: upstream.status, headers: answer });
}
