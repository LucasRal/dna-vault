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
