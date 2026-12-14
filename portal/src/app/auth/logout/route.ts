// POST /auth/logout: ends the session here and at the provider. POST only.
import { logout } from "@/lib/server/auth/handlers";
import { route } from "@/lib/server/auth/routes";

export const POST = route(logout);
