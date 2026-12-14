// GET /auth/register: like /auth/login, but the provider opens its
// "create an account" screen (see lib/server/auth/handlers.ts).
import { register } from "@/lib/server/auth/handlers";
import { route } from "@/lib/server/auth/routes";

export const GET = route(register);
