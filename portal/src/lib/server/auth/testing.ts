// Shared by the auth tests: a provider that never touches the network, and
// small readers for what a response sets.
import type { Provider, Tokens } from "./provider";
import type { OidcSettings } from "./settings";

export const SECRET = "test-session-secret-of-32-chars-or-more";

export const SETTINGS: OidcSettings = {
  mode: "oidc",
  issuer: "http://localhost:8081",
  clientId: "client-123",
  projectId: "project-456",
  portalUrl: "http://localhost:3300",
  sessionSecret: SECRET,
  debug: false,
};

/** A JWT-shaped string. The signature is not checked by anything here. */
export function jwt(payload: object, signature = "SIGNATURE-PART"): string {
  const part = (value: object) => Buffer.from(JSON.stringify(value)).toString("base64url");
  return `${part({ alg: "RS256", kid: "key-1", typ: "JWT" })}.${part(payload)}.${signature}`;
}

export const TOKENS: Tokens & { idToken: string; refreshToken: string } = {
  idToken: jwt({ iss: SETTINGS.issuer, sub: "user-1", aud: "client-123", name: "Ada Lovelace", nonce: "n" }, "ID-SIGNATURE"),
  accessToken: jwt({ iss: SETTINGS.issuer, sub: "user-1", aud: ["project-456"], exp: 2_000_000_000 }, "ACCESS-SIGNATURE"),
  refreshToken: "refresh-token-AAAA",
  expiresIn: 3600,
  claims: { sub: "user-1", name: "Ada Lovelace", email: "ada@example.org" },
};

export type Fake = Provider & {
  exchanged: Array<{ callbackUrl: URL; state: string; nonce: string; verifier: string }>;
  refreshed: string[];
  failRefresh: boolean;
};

export function fakeProvider(): Fake {
  const fake: Fake = {
    exchanged: [],
    refreshed: [],
    failRefresh: false,
    async authorizationUrl(params) {
      const url = new URL("http://localhost:8081/oauth/v2/authorize");
      url.searchParams.set("client_id", SETTINGS.clientId);
      url.searchParams.set("response_type", "code");
      url.searchParams.set("redirect_uri", params.redirectUri);
      url.searchParams.set("scope", params.scope);
      url.searchParams.set("state", params.state);
      url.searchParams.set("nonce", params.nonce);
      url.searchParams.set("code_challenge", params.challenge);
      url.searchParams.set("code_challenge_method", "S256");
      if (params.prompt) url.searchParams.set("prompt", params.prompt);
      return url;
    },
    async exchange(params) {
      fake.exchanged.push(params);
      return TOKENS;
    },
    async refresh(refreshToken) {
      fake.refreshed.push(refreshToken);
      // Slow on purpose: two requests arriving together must both be waiting.
      await new Promise((resolve) => setTimeout(resolve, 20));
      if (fake.failRefresh) throw new Error("invalid_grant");
      return {
        ...TOKENS,
        accessToken: jwt({ iss: SETTINGS.issuer, sub: "user-1", aud: ["project-456"], round: 2 }, "ACCESS-SIGNATURE-2"),
        refreshToken: "refresh-token-BBBB",
      };
    },
    async endSessionUrl(params) {
      const url = new URL("http://localhost:8081/oidc/v1/end_session");
      url.searchParams.set("id_token_hint", params.idToken);
      url.searchParams.set("post_logout_redirect_uri", params.postLogoutRedirectUri);
      return url;
    },
  };
  return fake;
}

/** Every Set-Cookie line of a response. */
export const setCookies = (response: Response): string[] => response.headers.getSetCookie();

/** The Cookie header a browser would send back after this response. */
export function cookieHeader(...responses: Response[]): string {
  const jar = new Map<string, string>();
  for (const response of responses) {
    for (const line of setCookies(response)) {
      const [pair, ...attributes] = line.split(";");
      const at = pair.indexOf("=");
      const name = pair.slice(0, at);
      const value = pair.slice(at + 1);
      const gone = value === "" || attributes.some((a) => /^\s*max-age=0$/i.test(a));
      if (gone) jar.delete(name);
      else jar.set(name, value);
    }
  }
  return [...jar].map(([name, value]) => `${name}=${value}`).join("; ");
}

/** Everything of a response that a script in a page could read. */
export async function visible(response: Response): Promise<string> {
  const body = await response.clone().text();
  const readable = setCookies(response).filter((line) => !/;\s*httponly/i.test(line));
  return [body, response.headers.get("Location") ?? "", ...readable].join("\n");
}

export const RAW_TOKENS = [TOKENS.idToken, TOKENS.accessToken, TOKENS.refreshToken, "ID-SIGNATURE", "ACCESS-SIGNATURE"];
