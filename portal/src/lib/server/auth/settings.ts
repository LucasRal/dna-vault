// How users are known to the portal: AUTH_MODE.
//
//   token (the default)  Nobody signs in. Every call to the platform carries
//                        the one CUSTOMER_TOKEN, as before lesson 7.2.
//   oidc                 Users sign in at the identity provider (OpenID
//                        Connect). Every call carries that user's own token.
//
// Read from the server's environment at request time. None of these names
// starts with NEXT_PUBLIC_, so none is ever put in the browser bundle.

export type TokenSettings = { mode: "token" };

export type OidcSettings = {
  mode: "oidc";
  /** The provider's public address. It is also the "iss" of every token. */
  issuer: string;
  /** The portal's name at the provider (the application's Client ID). */
  clientId: string;
  /** Only if the application was created with a secret. PKCE needs none. */
  clientSecret?: string;
  /** The provider's project that stands for our API: see the audience scope. */
  projectId: string;
  /** How THIS SERVER reaches the provider, when the public address does not
   *  work from where it runs (inside Docker, "localhost" is the container). */
  internalUrl?: string;
  /** The portal's public address: where the provider sends the browser back. */
  portalUrl: string;
  /** Encrypts the session cookie. 32 characters or more. */
  sessionSecret: string;
  /** Switches the /auth/debug page on. Off unless asked for. */
  debug: boolean;
};

export type Settings = TokenSettings | OidcSettings;

type Env = Record<string, string | undefined>;

export function settings(env: Env = process.env): Settings {
  const mode = env.AUTH_MODE || "token";
  if (mode === "token") return { mode: "token" };
  // A typo must not silently fall back to "everyone is the demo customer".
  if (mode !== "oidc") throw new Error(`AUTH_MODE must be "token" or "oidc" (got "${mode}")`);

  const required = (name: string): string => {
    const value = env[name];
    if (!value) throw new Error(`AUTH_MODE=oidc needs ${name}`);
    return value;
  };

  const sessionSecret = required("SESSION_SECRET");
  if (sessionSecret.length < 32) throw new Error("SESSION_SECRET must have 32 characters or more");

  return {
    mode: "oidc",
    issuer: required("OIDC_ISSUER").replace(/\/$/, ""),
    clientId: required("OIDC_CLIENT_ID"),
    clientSecret: env.OIDC_CLIENT_SECRET || undefined,
    projectId: required("ZITADEL_PROJECT_ID"),
    internalUrl: env.OIDC_INTERNAL_URL?.replace(/\/$/, "") || undefined,
    portalUrl: required("PORTAL_URL").replace(/\/$/, ""),
    sessionSecret,
    debug: env.AUTH_DEBUG === "true",
  };
}
