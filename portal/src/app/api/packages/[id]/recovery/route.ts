// POST /api/packages/{id}/recovery: ask for the file back.
import { forward } from "@/lib/server/platform";

type Context = { params: Promise<{ id: string }> };

export async function POST(request: Request, context: Context): Promise<Response> {
  const { id } = await context.params;
  return forward(request, { id, method: "POST", path: (safe) => `/packages/${safe}/recovery` });
}
