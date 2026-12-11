// GET /api/health: tells Docker the portal's server is up. It says nothing
// about the platform behind it.
export function GET() {
  return Response.json({ status: "ok" });
}
