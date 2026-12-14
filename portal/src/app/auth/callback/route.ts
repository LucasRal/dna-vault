// GET /auth/callback: steps 3 and 4. The provider sends the browser here.
import { callback } from "@/lib/server/auth/handlers";
import { route } from "@/lib/server/auth/routes";

export const GET = route(callback);
