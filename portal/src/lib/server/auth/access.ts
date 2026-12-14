// The access token to use for one request, refreshed if it is about to
// expire.
//
// An access token is short-lived on purpose: if one leaks, it is soon
// useless. The refresh token is what makes that bearable: it is exchanged,
// from server to server, for a new access token, without the user seeing
// anything. The browser never holds either; both stay in the encrypted
// cookie.

import type { Provider } from "./provider";
import { readSession, seal, sessionCookies, type Session } from "./session";
import type { OidcSettings } from "./settings";

export type Auth = { settings: OidcSettings; provider: Provider; now?: () => number };

/** Refresh this long before the end, so a call never leaves with a token
 *  that expires on the way. */
const MARGIN_MS = 30_000;

// ONE REFRESH FOR MANY REQUESTS
//
// A page asks several things at once, and all of them arrive with the same
// expired session. A provider may accept a refresh token only once: if each
// request refreshed for itself, the first would win and the others would be
// signed out. So the first one starts the refresh, and the others wait for
// the same answer. The answer is kept a minute, for requests that were
// already on their way with the old cookie.
const KEEP_MS = 60_000;
const refreshing = new Map<string, { at: number; result: Promise<Session | null> }>();

function refreshed(session: Session, auth: Auth, now: number): Promise<Session | null> {
  for (const [token, entry] of refreshing) if (now - entry.at > KEEP_MS) refreshing.delete(token);

  const key = session.refreshToken!;
  let entry = refreshing.get(key);
  if (!entry) {
    const result = auth.provider.refresh(key).then(
      (tokens): Session => ({
        ...session,
        accessToken: tokens.accessToken,
        // Some providers answer with a new refresh token each time
        // (rotation), some keep the same one.
        refreshToken: tokens.refreshToken ?? session.refreshToken,
        idToken: tokens.idToken ?? session.idToken,
        expiresAt: now + tokens.expiresIn * 1000,
      }),
      (error) => {
        // Refused: the user signed out elsewhere, was disabled, or stayed
        // away too long. The answer is the same: sign in again.
        console.error("portal: the access token could not be refreshed:", error instanceof Error ? error.message : error);
        return null;
      },
    );
    entry = { at: now, result };
    refreshing.set(key, entry);
  }
  return entry.result;
}

/**
 * Returns the access token for this request, and the Set-Cookie lines to
 * send back if the session changed. Null means: not signed in.
 */
export async function accessToken(request: Request, auth: Auth): Promise<{ token: string; cookies: string[] } | null> {
  const now = (auth.now ?? Date.now)();
  const session = await readSession(request, auth.settings);
  if (!session) return null;

  if (session.expiresAt - now > MARGIN_MS) return { token: session.accessToken, cookies: [] };
  if (!session.refreshToken) return null;

  const fresh = await refreshed(session, auth, now);
  if (!fresh) return null;
  return { token: fresh.accessToken, cookies: sessionCookies(await seal(fresh, auth.settings.sessionSecret), auth.settings) };
}
