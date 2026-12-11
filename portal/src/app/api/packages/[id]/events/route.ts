// GET /api/packages/{id}/events: the audit trail the timeline is drawn from.
import { forward } from "@/lib/server/platform";

type Context = { params: Promise<{ id: string }> };

export async function GET(request: Request, context: Context): Promise<Response> {
  const { id } = await context.params;
  return forward(request, { id, path: (safe) => `/packages/${safe}/events` });
}
