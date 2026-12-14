// Turns a handler from handlers.ts into a route, and decides what a route
// under /auth/ does when nobody signs in at all (token mode).
import { connection } from "next/server";

import type { Auth } from "./access";
import { currentAuth } from "./index";

type Handler = (request: Request, auth: Auth) => Promise<Response>;

export function route(handler: Handler): (request: Request) => Promise<Response> {
  return async (request) => {
    // DECIDED AT EACH REQUEST, NOT AT BUILD TIME
    //
    // Next.js may run a GET route once while building the image and serve
    // that same answer forever. The image is built with no AUTH_MODE, so
    // the answer would be "token mode: 404", whatever the container is
    // later started with. connection() says: wait for a real request.
    await connection();

    let auth: Auth | null;
    try {
      auth = currentAuth();
    } catch (error) {
      console.error("portal:", error instanceof Error ? error.message : error);
      return new Response("The portal's sign-in is not configured.", { status: 500, headers: { "Cache-Control": "no-store" } });
    }
    // Token mode: these addresses do not exist.
    if (!auth) return new Response("Not found", { status: 404, headers: { "Cache-Control": "no-store" } });
    try {
      return await handler(request, auth);
    } catch (error) {
      // Most likely the provider could not be reached for its discovery
      // document. Logged here; the browser gets a fixed sentence.
      console.error("portal: sign-in failed:", error instanceof Error ? error.message : error);
      return new Response("The identity provider could not be reached. Try again in a moment.", {
        status: 502,
        headers: { "Cache-Control": "no-store" },
      });
    }
  };
}
