// GET /api/packages/{id}/design-preview: the first strands of the design, as text.
import { forward } from "@/lib/server/platform";

type Context = { params: Promise<{ id: string }> };

export async function GET(request: Request, context: Context): Promise<Response> {
  const { id } = await context.params;
  return forward(request, { id, query: ["strands"], path: (safe) => `/packages/${safe}/design-preview` });
}
