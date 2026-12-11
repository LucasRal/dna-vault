// POST /api/packages: the browser's upload, passed on to the platform.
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

const PLATFORM_ERROR = { code: "internal", message: "The platform could not be reached. Try again in a moment." };

export async function POST(request: Request): Promise<Response> {
  // Read at request time, from the server's environment. Neither name
  // starts with NEXT_PUBLIC_, so neither is ever put in the browser bundle.
  const apiUrl = process.env.API_URL;
  const token = process.env.CUSTOMER_TOKEN;
  if (!apiUrl || !token) {
    console.error("portal: API_URL and CUSTOMER_TOKEN must be set");
    return Response.json({ error: { code: "internal", message: "The portal is not configured." } }, { status: 500 });
  }

  // Build the outgoing request from scratch, copying only what is expected.
  // Nothing else the browser sent (cookies, an Authorization header of its
  // own, extra parameters) travels further.
  const incoming = new URL(request.url);
  const target = new URL("/packages", apiUrl);
  for (const name of ["file_name", "id"]) {
    const value = incoming.searchParams.get(name);
    if (value !== null) target.searchParams.set(name, value);
  }

  const headers = new Headers({
    Authorization: `Bearer ${token}`,
    "Content-Type": "application/octet-stream",
  });
  const checksum = request.headers.get("X-Content-SHA256");
  if (checksum) headers.set("X-Content-SHA256", checksum);

  let upstream: Response;
  try {
    upstream = await fetch(target, {
      method: "POST",
      headers,
      body: request.body,
      // Required by fetch when the body is a stream: the request is sent
      // while it is still being read ("half duplex").
      duplex: "half",
    } as RequestInit & { duplex: "half" });
  } catch (error) {
    console.error("portal: upload to the platform failed:", error);
    return Response.json({ error: PLATFORM_ERROR }, { status: 502 });
  }

  // Pass the answer on: its status and its JSON body. The headers are NOT
  // copied wholesale; only the two the browser has a use for.
  const answer = new Headers({ "Content-Type": upstream.headers.get("Content-Type") ?? "application/json" });
  const location = upstream.headers.get("Location");
  if (location) answer.set("Location", location);
  return new Response(upstream.body, { status: upstream.status, headers: answer });
}
