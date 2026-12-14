# Identity notes

Notes on logins, written while adding an identity provider to DNA vault.
Lesson 7.1 only runs the provider on this machine. Nothing in the portal or
the API uses it yet.

## Vocabulary (lesson 7.0)

**Who and what**

| Word | Meaning |
| --- | --- |
| Identity | Who someone is, as a system knows them: an identifier and some facts (name, email). |
| Authentication | Proving who you are. "Is this really Lucas?" Often shortened to authn. |
| Authorization | Deciding what you may do. "May Lucas download this file?" Often shortened to authz. |
| Identity provider (IdP) | The one program that knows the users and signs them in. Every other program asks it, and none of them sees a password. |
| Factor | One kind of proof: something you know (a password), have (a phone, a key) or are (a fingerprint). |
| MFA | Multi-factor authentication: two or more factors of different kinds. |
| Session | The provider's memory that this browser signed in a moment ago, kept in a cookie. |
| SSO | Single sign-on: one session at the provider serves several applications. |

**The protocols**

| Word | Meaning |
| --- | --- |
| OAuth 2.0 | A standard way for an application to get a token that lets it call an API for a user. It is about authorization. |
| OpenID Connect (OIDC) | A layer on top of OAuth 2.0 that adds authentication: the application also learns who signed in. |
| Client (application) | A program registered at the provider that asks for sign-ins. The portal will be one. |
| Client ID / client secret | The client's public name, and its password. A program that runs in a browser cannot keep a secret. |
| Redirect URI | The address the provider sends the browser back to after sign-in. Registered in advance, so a token is never sent elsewhere. |
| Authorization code flow | The browser comes back with a short-lived code; the application exchanges that code for tokens, away from the address bar. |
| PKCE | An addition to that flow: the application proves that it is the one that started the sign-in. It protects the code if it is intercepted. |
| Scope | What the application asks for: `openid` (who is it), `profile`, `email`. |
| Discovery document | A file at `/.well-known/openid-configuration` listing the provider's addresses and keys. Applications read it instead of being configured by hand. |

**The tokens**

| Word | Meaning |
| --- | --- |
| ID token | Says who signed in. For the application that asked, not for an API. |
| Access token | Shown to an API with each call. Short-lived. |
| Refresh token | Exchanged for a new access token without signing in again. Long-lived, so kept carefully. |
| JWT | A token format: three parts (header, content, signature) that anyone can read and nobody can alter without breaking the signature. |
| Claim | One fact inside a token: `sub` (the user's identifier), `iss`, `aud`, `exp`. |
| Issuer (`iss`) | The provider's public address, written in every token. An API refuses a token whose issuer is not the one it expects. |
| Audience (`aud`) | Who the token is for. An API refuses a token meant for another. |
| JWKS | The provider's public keys, published so that an API can check a signature without calling the provider. |

**Words of this provider**

| Word | Meaning |
| --- | --- |
| Instance | One whole installation: its users, settings and keys. We have one. |
| Organization | A group of users and their settings inside an instance (a customer company, for example). |
| Project | A group of applications that share roles. |
| Application | A client, in the sense above. |
| Human user / service user | A person who signs in / a program with its own identity. |
| Personal access token (PAT) | A long-lived token of a service user. The Login app has one. |
| Console | The provider's administration pages. |

I wrote this list from the usual definitions, not from your own 7.0 notes,
which I have not seen. Correct it where yours differ.

## What each container does

`make auth-up` starts four containers. They exist only under the Compose
profile `auth`; a plain `docker compose up` does not start them.

| Container | What it is | What it does |
| --- | --- | --- |
| `zitadel-postgres` | PostgreSQL 17 | The provider's own database: users, password hashes, settings, signing keys (encrypted). It is not the vault's database: another container, another volume, another network. |
| `zitadel-api` | The provider | The OpenID Connect endpoints, the APIs and the console. Everything that decides is here. |
| `zitadel-login` | The Login app | The sign-in screens: user name, password, second factor. A separate web app that asks `zitadel-api` to do the checking. |
| `zitadel-proxy` | A reverse proxy | The one door, `http://localhost:8081`. It sends each request to the provider or to the Login app by its path (`identity/proxy-routes.yml`). |

How a request travels:

```
browser ──▶ zitadel-proxy :8081 ──┬─ /ui/v2/login/…  ──▶ zitadel-login ──▶ zitadel-api
                                  └─ everything else ──▶ zitadel-api ──▶ zitadel-postgres
```

Only the proxy has a port on this machine, and only on the loopback address
(`127.0.0.1`): another computer on the network cannot reach it.

### Why a proxy at all

The provider and the Login app are two programs, but a browser must see one
site: the cookie set on the sign-in screen has to be sent to the provider
too, and a browser ties a cookie to one address. The proxy gives them that
one address.

### What happens at the first start

`start-from-init` does three things in order:

1. **init**: with the database administrator's password, it creates the
   database `zitadel` and a user `zitadel` that has rights on that database
   only. After this, the provider works as that user.
2. **setup**: it writes the first data: the instance, the first organization
   and its administrator, and a service user for the Login app, whose token
   it saves into a volume shared with `zitadel-login`.
3. **start**: it serves.

At later starts, steps 1 and 2 find their work done and do nothing. That is
why several settings are read **at the first start only**.

## The settings

All are in `.env.example`, with defaults for local development.

| Setting | What it is | Read |
| --- | --- | --- |
| `ZITADEL_PORT` | The port on this machine (8081; the vault's API has 8080). | Every start, but see below. |
| `ZITADEL_MASTERKEY` | The master key, exactly 32 characters. | Every start. Must never change. |
| `ZITADEL_ADMIN_PASSWORD` | The first administrator's password. | First start only. |
| `ZITADEL_COOKIE_SECRET` | Signs the Login app's cookie, 32 characters or more. | Every start. |
| `ZITADEL_DB_ADMIN_PASSWORD` | The database administrator's password. | First start only. |
| `ZITADEL_DB_PASSWORD` | The password of the provider's own database user. | First start only. |

### The master key

The provider keeps secrets in its database. Its guide calls them "sensitive
data at rest"; the plainest example is the private keys that sign tokens.
(Which other values are covered, such as the seeds of second factors, is my
understanding and not something I checked in its source.) A copy of the
database (a backup, a stolen disk) must not be enough to use them, so they
are stored encrypted. The master key is what encrypts them, and it is given
to the program at start; it is never in the database.

Two consequences:

- **It can never change.** With another key, the program cannot read what
  the first one encrypted. The provider's guide says it in one line: once
  initialized with a master key, it cannot be changed without losing access
  to encrypted data.
- **It must be kept apart from the database.** A backup of the database
  without the key is useless to restore; the same backup with the key next
  to it protects nothing.

It must be exactly 32 characters: the guide requires it for a new
installation, and `make lint` checks our default. The likely reason is that
the 32 characters are used as a 256-bit key (32 bytes); I did not verify
that in the provider's source.

Passwords of users are a different matter: they are hashed (one-way), not
encrypted, and the master key plays no part in that.

### The address is part of the identity

`ZITADEL_EXTERNALDOMAIN`, `ZITADEL_EXTERNALPORT` and
`ZITADEL_EXTERNALSECURE` (set in `docker-compose.yml`) say how people reach
the provider: `http://localhost:8081`. The provider writes that address into
every token as the issuer, and finds its instance from the `Host` header of
each request. If the address in the browser differs from these three
settings, sign-in fails. Changing `ZITADEL_PORT` on a provider that has
already run therefore means starting again from empty volumes.

### The cookie secret

The Login app remembers a sign-in in progress in a cookie. The secret signs
that cookie, so a browser cannot write or alter one. Unlike the master key
it protects nothing that is stored: changing it only makes people who were
half-way through signing in start again.

### Two database passwords

The database administrator can do anything in that PostgreSQL server; the
provider only needs its own database. So the administrator's password is
used once, to create a lesser user, and the provider then runs as that
user. The provider's guide uses the administrator for everything and notes
that production should not; here it is done the careful way from the start.

## What differs from the provider's guide

| The guide | Here | Why |
| --- | --- | --- |
| Port 8080 | Port 8081 | The vault's API has 8080. |
| A Compose file of its own | Profile `auth` in ours | One file, and it stays off unless asked for. |
| Version v4.16.0 in its example | v4.22.0 | The current release on the day this was written (9 December 2026). |
| Routes as labels, read by the proxy through the Docker socket | Routes in a file | The socket lets a container control Docker itself. A file is enough for four routes. |
| One database user for everything | An administrator and a lesser user | See above. |
| First password left to its default | Passed on purpose | The guide's own file does not hand its setting to the container. |
| The master key on the command line | In an environment variable | No quoting to get wrong. |
| A network named after the product | A network `identity` | No service of the vault is on it. |

Left out, because nothing here needs them yet: the HTTPS modes, the cache
and the tracing.

## Commands

| Command | What it does |
| --- | --- |
| `make auth-up` | Starts the four containers, waits until they are healthy, prints the console's address and the first login. |
| `make auth-down` | Stops and removes the four containers. The volumes stay, so the next `auth-up` finds the same users and settings. |

`make demo` resets the vault's own containers and volumes. A dry run of its
reset command showed that it does not touch these four containers or their
volumes.

To start the provider from nothing (new master key, new first password):

```
make auth-down
docker volume rm dna-vault_zitadel-postgres-data dna-vault_zitadel-bootstrap
make auth-up
```

Both volumes go together: the second one holds the Login app's token, which
belongs to the first one's data.

## Things to look at in the console

- `http://localhost:8081/.well-known/openid-configuration`: the discovery
  document. Find the issuer and the address of the keys.
- `http://localhost:8081/oauth/v2/keys`: the public keys (JWKS).
- In the console, the default organization and its one human user: the
  first administrator created by the setup step.

# Lesson 7.2: signing in from the portal

The portal can now send users to the provider to sign in. It is off by
default (`AUTH_MODE=token`: everything as before). With `AUTH_MODE=oidc`:

- a browser with no session is sent to `/welcome`, which offers to sign in
  or to create an account;
- the portal's routes send the platform's API the **user's own access
  token**, in place of the shared `CUSTOMER_TOKEN`.

The API checks that token itself, and each user has their own list of
files (see "The API checks the token" below).

## The flow, in five steps

This is the **authorization code flow with PKCE**. The code is in
`portal/src/lib/server/auth/handlers.ts`, with the same numbers.

```
 browser                      portal (server)                 provider
    │ 1. GET /auth/login            │                              │
    │──────────────────────────────▶│ makes state, nonce, verifier │
    │ ◀── 303 to the provider, with state, nonce, hash(verifier) ──│
    │ 2. the user signs in ───────────────────────────────────────▶│
    │ ◀── 303 back to /auth/callback?code=...&state=... ───────────│
    │ 3. GET /auth/callback         │                              │
    │──────────────────────────────▶│ state = the one I sent?      │
    │                               │ 4. code + verifier ─────────▶│
    │                               │ ◀── ID, access, refresh ─────│
    │ ◀── 5. 303 to the page, with the encrypted session cookie    │
```

1. **Login.** The portal makes three random values and sends the browser to
   the provider.
2. **Sign-in.** The user types their password at the provider. The portal
   takes no part: it never sees a password.
3. **Callback.** The browser comes back with a one-time **code**. The
   portal first checks the **state**.
4. **Exchange.** The portal's server gives the provider the code and the
   verifier, and receives the tokens. This call does not pass through the
   browser.
5. **Session.** The tokens are put in an encrypted cookie.

### Why a code, and not the tokens directly

What comes back in step 3 is in the address bar: it lands in the browser's
history and can be seen by extensions. A code is harmless there: it works
once, for a minute or so, and only together with the verifier. The tokens
travel in step 4, from server to server.

### The three random values

| Value | Where it goes | What it stops |
| --- | --- | --- |
| `state` | To the provider and back, in the URL. A copy stays in a cookie. | Someone making your browser finish **their** sign-in (you would then work in their account). The callback must answer the question this browser asked. |
| `nonce` | To the provider, which writes it inside the ID token. | An ID token from another sign-in being replayed here. |
| PKCE verifier | Stays with the portal; only its SHA-256 hash (the challenge) is sent in step 1. Shown in step 4. | Someone who intercepts the code using it: they do not have the verifier, and a hash cannot be turned back. |

Between steps 1 and 3 they wait in a cookie (`dv_login`), encrypted, for
ten minutes at most.

## Creating an account from the portal

A signed-out visitor lands on `/welcome`, with two buttons: **Sign in** and
**Create account**. The second goes to `/auth/register`, which is step 1
again with one more parameter: `prompt=create`. It is a standard OpenID
Connect parameter that asks the provider for its registration screen
instead of its sign-in screen.

The form is the provider's, at the provider's address. The portal never
sees the new password, just as it never sees an existing one. When the
account exists, the provider sends the browser to the same
`/auth/callback`, and steps 3 to 5 run unchanged: the new user arrives
signed in.

A registration form inside the portal would be possible, but the portal's
server would then receive the password and need an administrator's token
to create the user. That is a lot of power for a screen the provider
already has.

Two things to know:

- Whether people may register at all is the provider's decision (its login
  settings, "registration allowed"), not the portal's.
- A new account normally confirms its email with a code. The local
  provider has no mail server, so that code is not delivered. Mark the
  email as verified in the console, or configure a mail server there.

## The scopes

| Scope | What it asks for |
| --- | --- |
| `openid` | "This is a sign-in." Without it there is no ID token. |
| `profile`, `email` | The user's name and email, as claims. |
| `offline_access` | A refresh token. |
| `urn:zitadel:iam:org:project:id:<project id>:aud` | This provider's own scope: put the project in the access token's audience (`aud`), so that the token is **meant for our API**. The API will refuse a token meant for anything else. |

## The session cookie

There is no session table. The session is the cookie `dv_session`:

| Property | Why |
| --- | --- |
| Encrypted (AES-256-GCM, key from `SESSION_SECRET`) | It holds the tokens and sits on the user's disk. GCM also seals it: one changed bit and it does not open. |
| `HttpOnly` | JavaScript cannot read it. A script injected into a page cannot steal the session. |
| `SameSite=Lax` | Sent on a normal navigation to the portal, not on a request another site makes in the background. |
| `Secure` when `PORTAL_URL` is https | Never sent over plain http. |
| Cut into pieces (`dv_session.0`, `.1`, ...) | A browser refuses a cookie over about 4 KB, and three tokens can be longer. |

The page never holds a token. To show the name, the header asks
`/auth/me`, which answers with the name and nothing else. Tests check that
no response puts a token in a body, a redirect or a readable cookie.

## Refreshing

An access token is short-lived on purpose. Thirty seconds before it
expires, the portal exchanges the refresh token for a new one (server to
server) and writes the new session cookie on the same response.

One detail matters: a page asks several things at once, and all arrive with
the same expired session. A refresh token may be accepted only once, so the
first request starts the refresh and the others wait for the same answer
(`access.ts`). If the refresh is refused, the routes answer 401 with the
code `signed_out`, and the page goes to `/auth/login`.

## Signing out

Removing our cookie is not enough: the provider still remembers the
browser, and the next `/auth/login` would sign in again without asking. So
`POST /auth/logout` removes the cookie **and** sends the browser to the
provider's sign-out address (`end_session_endpoint`), with the ID token as
a hint of whose session to end. The provider then sends the browser back.
It is a POST so that a link on another site cannot sign someone out.

## Two addresses for one provider

The browser reaches the provider at `http://localhost:8081`. The portal's
server runs in a container, where `localhost` is the container itself. So:

- addresses given to the **browser** (sign-in, sign-out) are the public
  ones, from the discovery document;
- calls made **by the portal's server** (discovery, the exchange, the
  refresh, the keys) go to `OIDC_INTERNAL_URL` (`http://zitadel-proxy`),
  with a header `x-zitadel-instance-host: localhost:8081` that tells the
  provider which public site is meant.

In Compose the portal and the provider's proxy share a network
(`identity-door`) that holds nothing else: the portal can reach the door,
not the provider's database.

## Something Next.js does that bit me

A GET route can be run **once, while the image is built**, and its answer
served forever. The image is built with no `AUTH_MODE`, so `/auth/login`
answered "404, token mode" even in a container started with
`AUTH_MODE=oidc`. The fix is one line, `await connection()`, which means
"wait for a real request". `make e2e` now checks the built image.

## Switching it on

In the provider's console (`make auth-up`), in the portal's application:

| Setting | Value |
| --- | --- |
| Type | Web, with PKCE (no secret), or Code with a secret |
| Redirect URI | `<PORTAL_URL>/auth/callback`, for example `http://localhost:3300/auth/callback` |
| Post-logout URI | `<PORTAL_URL>/`, for example `http://localhost:3300/` |
| Development mode | On (it allows `http://`) |
| Refresh token | Enabled |
| Access token type | JWT, if you want to read its claims on the debug page |

Then in `.env`:

```
AUTH_MODE=oidc
OIDC_CLIENT_ID=<the application's Client ID>
ZITADEL_PROJECT_ID=<the project's id>
PORTAL_URL=http://localhost:3300
AUTH_DEBUG=true
```

and `docker compose up -d --build portal`. `PORTAL_URL` must be the address
you type in the browser, port included.

## The debug page

`/auth/debug` exists only with `AUTH_DEBUG=true`. It shows the header and
the payload of the ID token and of the access token, decoded. It never
shows a token: the signature is left out, and the refresh token is not
shown at all. If the access token is not a JWT, it says so: the provider
issues opaque access tokens unless the application asks for JWT.

Things to look for: `iss` (the issuer), `aud` (the client for the ID
token, the project for the access token), `sub` (the user), `exp`, and the
`nonce` in the ID token.

# The API checks the token

With `AUTH_MODE=oidc` the API no longer accepts the shared
`CUSTOMER_TOKEN`. Every request to `/packages` must carry a signed-in
user's access token, and the API checks it **itself**. The portal having
signed the user in is not enough: anyone can call the API directly.

The code is `api/internal/usertoken/usertoken.go`, standard library only.

## How a signature can be checked without asking the provider

The provider signs each token with a **private key** that never leaves it,
and publishes the matching **public keys** at an address listed in its
discovery document (`jwks_uri`). A public key can check a signature; it
cannot make one. So the API fetches the public keys once, keeps them in
memory, and checks every token with no network call.

The token's header names the key that signed it (`kid`). The provider
replaces its keys from time to time, so an unknown `kid` is worth fetching
the keys again, but at most once a minute: otherwise anyone could make the
API call the provider at will by inventing key names.

## The five checks

| Check | What it stops |
| --- | --- |
| Signed with RS256 by a published key | A token somebody wrote or changed. |
| `iss` is our provider | A token from another provider. |
| `aud` contains our project | A real token of our provider, issued for another application. This is what the audience scope in step 1 was for. |
| `exp` is in the future | A token that was valid once. |
| `sub` is present | A token that names no user. |

The algorithm is fixed by the API, never read from the token. Two classic
attacks rely on a verifier that obeys the header: `alg: none` (no
signature at all), and `alg: HS256` signed with our public key used as a
shared secret. Both are in the tests.

## Whose files

The user's id is the `sub` claim. It becomes the `owner` of what they
upload, and every query filters on it, so someone else's file answers 404,
exactly like a file that does not exist. In token mode the owner is still
`demo`, so files stored before signing in belong to `demo` and do not show
for a signed-in user.

## When the provider is down

If the keys cannot be fetched, the API answers 503 `identity_unavailable`,
not 401: the token may be fine, we could not check it, and the user should
not be signed out for our outage. Once the keys are in memory, the
provider being down changes nothing until the API restarts.

## What the API does not do

- It does not ask the provider whether a token was revoked. A token stays
  valid until it expires, even after sign-out. That is the usual trade for
  checking locally; shorter tokens make the window smaller.
- It does not tell an access token from an ID token: with this provider
  both carry the project in `aud`. Both are held only in the portal's
  encrypted session.

