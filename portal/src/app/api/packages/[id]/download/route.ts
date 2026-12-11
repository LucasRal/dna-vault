// GET /api/packages/{id}/download: the recovered ENCRYPTED bytes, streamed through.
// The portal's server sees ciphertext only; decryption happens in the browser.
import { forward } from "@/lib/server/platform";

type Context = { params: Promise<{ id: string }> };

export async function GET(request: Request, context: Context): Promise<Response> {
  const { id } = await context.params;
  return forward(request, { id, path: (safe) => `/packages/${safe}/download` });
}
