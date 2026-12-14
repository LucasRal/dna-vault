// The portal's sign-in, as the rest of the server sees it.
import type { Auth } from "./access";
import { settings } from "./settings";
import { zitadel } from "./zitadel";

let built: { key: string; auth: Auth } | undefined;

/**
 * The sign-in machinery, or null in token mode (nobody signs in). Throws if
 * AUTH_MODE=oidc is not fully configured.
 */
export function currentAuth(): Auth | null {
  const current = settings();
  if (current.mode === "token") return null;
  // Built once and kept, so the discovery document is fetched once. The
  // key makes a changed environment (a test, mostly) build a new one.
  const key = JSON.stringify(current);
  if (built?.key !== key) built = { key, auth: { settings: current, provider: zitadel(current) } };
  return built.auth;
}
