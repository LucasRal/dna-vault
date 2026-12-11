// /api/packages: the browser's upload (POST) and its list of packages (GET),
// passed on to the platform.
//
// WHY A ROUTE HANDLER, AND NOT A DIRECT CALL TO THE API
//
// The platform's API wants a bearer token (CUSTOMER_TOKEN). If the browser
// called the API itself, the token would have to be in the page's JavaScript,
// where anyone can read it with "view source". Anything shipped to a browser
// is public.
//
// So the browser calls this handler, on the portal's own origin, with no
// credential at all, and the handler adds the token on the server:
//
//     browser  --(encrypted bytes)-->  portal server  --(+ token)-->  API
//
// Two secrets, two different places, and they never meet:
//
//   - the ENCRYPTION KEY exists only in the browser. This handler receives
//     ciphertext; it could not read the file if it wanted to.
//   - the API TOKEN exists only on the server. The browser never sees it.
//
// It also means the API needs no CORS rules and is not exposed to browsers at
// all: inside Docker the portal reaches it by its internal name (API_URL).
//
// The body is streamed: `request.body` is a stream of the bytes as they
// arrive, and it is handed to fetch as it is. The file is never held whole
// in the portal's memory, and never written to its disk.
//
// The forwarding itself is in lib/server/platform.ts, shared with the other
// routes under /api/packages.

import { forward } from "@/lib/server/platform";

export function POST(request: Request): Promise<Response> {
  return forward(request, {
    method: "POST",
    path: "/packages",
    query: ["file_name", "id"],
    headers: ["Content-Type", "X-Content-SHA256"],
    body: true,
  });
}

export function GET(request: Request): Promise<Response> {
  return forward(request, { path: "/packages" });
}
