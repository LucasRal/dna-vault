// Runs on the server before a page is served (Next.js calls this file the
// proxy). It has one job: when users sign in (AUTH_MODE=oidc), a browser
// with no session is sent to /auth/login before it sees any page.
//
// In token mode it lets everything through: nothing changes.
//
// It only looks at pages. The portal's own routes under /api answer 401 by
// themselves (lib/server/platform.ts), and the routes under /auth are how
// one signs in, so they must stay reachable signed out.
import { NextResponse, type NextRequest } from "next/server";

import { readSession } from "@/lib/server/auth/session";
import { settings } from "@/lib/server/auth/settings";

export async function proxy(request: NextRequest) {
  let current;
  try {
    current = settings();
  } catch {
    // Misconfigured: let the request through. The routes say so clearly
    // (500 "not configured"), which is more useful than a redirect loop.
    return NextResponse.next();
  }
  if (current.mode === "token") return NextResponse.next();

  // "Is there a session?" means: is there a cookie that opens with our key.
  // Whether its access token is still valid is checked when it is used.
  if (await readSession(request, current)) return NextResponse.next();

  const wanted = request.nextUrl.pathname + request.nextUrl.search;
  // Built from PORTAL_URL: behind Docker, request.url may show an internal
  // host name that the browser could not follow.
  return NextResponse.redirect(`${current.portalUrl}/auth/login?return_to=${encodeURIComponent(wanted)}`, 303);
}

export const config = {
  // Every path except: /api, /auth, the framework's own files, and anything
  // with a dot in it (icon.svg and other files).
  matcher: ["/((?!api|auth|_next|.*\\..*).*)"],
};
