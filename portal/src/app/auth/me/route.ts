// GET /auth/me: the signed-in name, for the header. In token mode, says so.
import { connection } from "next/server";

import { me } from "@/lib/server/auth/handlers";
import { currentAuth } from "@/lib/server/auth";
import { route } from "@/lib/server/auth/routes";

const whenSigningIn = route(me);

export async function GET(request: Request): Promise<Response> {
  // Answered per request, never frozen at build time (see routes.ts).
  await connection();
  let tokenMode = false;
  try {
    tokenMode = currentAuth() === null;
  } catch {
    // Misconfigured: route() answers that, below.
  }
  if (tokenMode) return Response.json({ mode: "token" }, { headers: { "Cache-Control": "no-store" } });
  return whenSigningIn(request);
}
