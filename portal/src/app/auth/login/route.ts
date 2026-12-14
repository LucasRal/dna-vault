// GET /auth/login: step 1 of the sign-in (see lib/server/auth/handlers.ts).
import { login } from "@/lib/server/auth/handlers";
import { route } from "@/lib/server/auth/routes";

export const GET = route(login);
