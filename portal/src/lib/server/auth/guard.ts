// Decides, for one request for a PAGE, whether the browser must be sent
// somewhere else first. It returns the path to go to, or null: carry on.
//
//   token mode   Nobody signs in. Every page is served; the welcome page
//                has no reason to exist and goes home.
//   oidc mode    A page needs a session. Without one, the visitor lands on
//                /welcome, where they choose: sign in, or create an
//                account. With one, /welcome goes home.
//
// "A session" means a cookie that opens with our key. Whether its access
// token is still valid is checked when it is used (access.ts).
//
// The answer is a path. The caller (proxy.ts) turns it into a full address,
// from the portal's public address and not from request.url: behind Docker
// that may show an internal host name the browser could not follow.
import { readSession } from "./session";
import type { Settings } from "./settings";

const WELCOME = "/welcome";

export async function guard(request: Request, settings: Settings): Promise<string | null> {
  const url = new URL(request.url);
  const onWelcome = url.pathname === WELCOME;

  if (settings.mode === "token") return onWelcome ? "/" : null;

  const signedIn = (await readSession(request, settings)) !== null;
  if (signedIn) return onWelcome ? "/" : null;
  if (onWelcome) return null;

  // Remember the page that was asked for, so the visitor lands on it after
  // signing in. The home page is where they land anyway.
  const wanted = url.pathname + url.search;
  return wanted === "/" ? WELCOME : `${WELCOME}?return_to=${encodeURIComponent(wanted)}`;
}
