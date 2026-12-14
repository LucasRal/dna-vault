// What the portal needs from an identity provider, and nothing more. The
// real one (zitadel.ts) speaks OpenID Connect over the network; the tests
// use one that answers from memory.

export type Tokens = {
  /** Absent from some refresh answers: the previous one is then kept. */
  idToken?: string;
  accessToken: string;
  refreshToken?: string;
  /** Seconds until the access token expires. */
  expiresIn: number;
  /** The checked content of the ID token. */
  claims?: { sub: string; name?: string; preferred_username?: string; email?: string };
};

export interface Provider {
  /** The address to send the browser to, so the user can sign in. */
  authorizationUrl(params: {
    state: string;
    nonce: string;
    challenge: string;
    redirectUri: string;
    scope: string;
    /** "create": open the registration screen instead of the sign-in one. */
    prompt?: string;
  }): Promise<URL>;
  /** Swaps the code the browser came back with for tokens. */
  exchange(params: { callbackUrl: URL; state: string; nonce: string; verifier: string }): Promise<Tokens>;
  /** Swaps a refresh token for a new access token. */
  refresh(refreshToken: string): Promise<Tokens>;
  /** The address that ends the user's session at the provider. */
  endSessionUrl(params: { idToken: string; postLogoutRedirectUri: string }): Promise<URL>;
}
