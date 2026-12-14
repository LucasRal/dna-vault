// The real identity provider, reached with the openid-client library. The
// library does the parts that are easy to get subtly wrong: reading the
// discovery document, building the requests, and CHECKING the answers (the
// ID token's signature, issuer, audience, expiry and nonce).

import * as client from "openid-client";

import type { Provider, Tokens } from "./provider";
import type { OidcSettings } from "./settings";

/**
 * DISCOVERY. The provider publishes a document at
 * <issuer>/.well-known/openid-configuration listing its addresses (where to
 * send the browser, where to swap a code, where its public keys are). It is
 * fetched once and kept: the addresses do not change while it runs.
 */
function discover(settings: OidcSettings): Promise<client.Configuration> {
  const options: client.DiscoveryRequestOptions = {
    // The library refuses plain http unless told otherwise. Local
    // development has no certificate; a real deployment is https.
    execute: settings.issuer.startsWith("http://") ? [client.allowInsecureRequests] : [],
  };

  if (settings.internalUrl) {
    // THE TWO ADDRESSES OF THE PROVIDER
    //
    // The browser reaches the provider at its public address (the issuer,
    // http://localhost:8081 on this machine). This server may not be able
    // to: inside Docker, "localhost" is the portal's own container.
    //
    // So calls made BY THIS SERVER go to an internal address, with a header
    // telling the provider which public site is meant (it serves several
    // and picks one by name). Addresses given to the BROWSER (the sign-in
    // page, the sign-out page) are not fetched here, and stay public.
    const internal = settings.internalUrl;
    const publicHost = new URL(settings.issuer).host;
    options[client.customFetch] = (url, init) => {
      const target = url.startsWith(settings.issuer) ? internal + url.slice(settings.issuer.length) : url;
      const headers = { ...init.headers, "x-zitadel-instance-host": publicHost };
      return fetch(target, { ...init, headers } as RequestInit);
    };
  }

  return client.discovery(
    new URL(settings.issuer),
    settings.clientId,
    undefined,
    // How the portal proves it is the registered application when it swaps
    // a code: with its secret if it has one, otherwise with nothing but
    // PKCE (the verifier is then the proof).
    settings.clientSecret ? client.ClientSecretBasic(settings.clientSecret) : client.None(),
    options,
  );
}

function tokensOf(answer: client.TokenEndpointResponse & client.TokenEndpointResponseHelpers): Tokens {
  const claims = answer.claims();
  return {
    idToken: answer.id_token,
    accessToken: answer.access_token,
    refreshToken: answer.refresh_token,
    // The provider says how long the access token lasts. Five minutes is
    // assumed if it does not, so that a refresh is tried soon.
    expiresIn: answer.expiresIn() ?? 300,
    claims: claims && {
      sub: claims.sub,
      name: typeof claims.name === "string" ? claims.name : undefined,
      preferred_username: typeof claims.preferred_username === "string" ? claims.preferred_username : undefined,
      email: typeof claims.email === "string" ? claims.email : undefined,
    },
  };
}

export function zitadel(settings: OidcSettings): Provider {
  let found: Promise<client.Configuration> | undefined;
  const configuration = () => {
    // Asked at the first use, not at start-up: the portal must start even
    // if the provider is not up yet. A failure is forgotten, so the next
    // request tries again.
    found ??= discover(settings).catch((error) => {
      found = undefined;
      throw error;
    });
    return found;
  };

  return {
    async authorizationUrl({ state, nonce, challenge, redirectUri, scope, prompt }) {
      return client.buildAuthorizationUrl(await configuration(), {
        redirect_uri: redirectUri,
        scope,
        state,
        nonce,
        code_challenge: challenge,
        code_challenge_method: "S256",
        ...(prompt ? { prompt } : {}),
      });
    },

    async exchange({ callbackUrl, state, nonce, verifier }) {
      // One call to the provider's token endpoint, from server to server:
      // "here is the code, and the verifier whose hash you were shown".
      // The library then checks the ID token before handing anything back:
      // signed by the provider's key, issued by our issuer, meant for our
      // client, not expired, and carrying OUR nonce.
      const answer = await client.authorizationCodeGrant(await configuration(), callbackUrl, {
        pkceCodeVerifier: verifier,
        expectedState: state,
        expectedNonce: nonce,
        idTokenExpected: true,
      });
      return tokensOf(answer);
    },

    async refresh(refreshToken) {
      return tokensOf(await client.refreshTokenGrant(await configuration(), refreshToken));
    },

    async endSessionUrl({ idToken, postLogoutRedirectUri }) {
      return client.buildEndSessionUrl(await configuration(), {
        // The hint tells the provider whose session to end, without asking.
        id_token_hint: idToken,
        post_logout_redirect_uri: postLogoutRedirectUri,
      });
    },
  };
}
