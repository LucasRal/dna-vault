// GET /auth/debug: the decoded claims of the tokens. Only with AUTH_DEBUG=true.
import { debug } from "@/lib/server/auth/handlers";
import { route } from "@/lib/server/auth/routes";

export const GET = route(debug);
