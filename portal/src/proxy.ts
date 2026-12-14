// Runs on the server before a page is served (Next.js calls this file the
// proxy). It asks one question: must this browser go somewhere else first?
// The answer is in lib/server/auth/guard.ts, where it is tested.
//
// It only looks at pages. The portal's own routes under /api answer 401 by
// themselves (lib/server/platform.ts), and the routes under /auth are how
// one signs in, so they must stay reachable signed out.
import { NextResponse, type NextRequest } from "next/server";

import { guard } from "@/lib/server/auth/guard";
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
  const to = await guard(request, current);
  if (to === null) return NextResponse.next();
  // The framework wants a full address here, and request.url cannot give
  // it: behind Docker it may show an internal host name. In oidc mode the
  // portal's public address is a setting. In token mode there is none, so
  // it is rebuilt from the Host header, which is what the browser typed.
  const base =
    current.mode === "oidc"
      ? current.portalUrl
      : `${request.headers.get("x-forwarded-proto") ?? "http"}://${request.headers.get("host") ?? request.nextUrl.host}`;
  return NextResponse.redirect(`${base}${to}`, 303);
}

export const config = {
  // Every path except: /api, /auth, the framework's own files, and anything
  // with a dot in it (icon.svg and other files).
  matcher: ["/((?!api|auth|_next|.*\\..*).*)"],
};
