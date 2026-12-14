# Deploying to one Linux server

The stack runs on a single Linux server with Docker Compose. Your Mac builds
the images and pushes them to a registry; the server pulls and runs them. The
server needs Docker and nothing else: no source code, no compiler.

```text
your Mac                         registry (ghcr.io)             the server
make images  ---- push ---->     4 images, 2 platforms   <---- pull ----  docker compose
scripts/deploy.sh  ------------- ssh: 3 small files, then start ------->  ~/dna-vault
scripts/smoke.sh   ------------- https, like any visitor --------------> ports 80, 443
```

## What is different in production

The programs are the same as on your Mac. What changes is around them. Each
point is explained again where it is written, in `docker-compose.prod.yml`
and `deploy/Caddyfile`.

| | On your Mac (`docker-compose.yml`) | On the server (`docker-compose.prod.yml`) | Why |
| --- | --- | --- | --- |
| Images | Built from the source | Pulled from the registry at `IMAGE_TAG` | The server runs exactly the bytes that were tested, and an older tag can be put back |
| Open ports | Each service on `127.0.0.1` | Only the proxy: 80 and 443 | One door. The database, the object store and the api cannot be reached from outside at all |
| HTTPS | None | Automatic certificates, http redirected | Passwords and files travel on the internet |
| Secrets | Defaults such as `dev-customer-token` | Required, random, generated on the server | A forgotten setting stops the start instead of running with a known password |
| Networks | One, shared by all | Three: `edge`, `app`, `data` | A service reaches only what it needs. The lab and the proxy have no route to the database |
| Restarts | None | `unless-stopped` | The stack comes back after a crash or a reboot |
| Logs | Unlimited | 3 files of 10 MB per service | Logs cannot fill the disk |
| Portal access | Open | Behind a password, at the proxy | The portal has no login; open on the internet, anyone could store files |

`make lint` runs `scripts/check-prod-compose.sh`, which resolves the
production file without starting it and fails if one of these properties is
lost, or if a setting exists in the development file and not in this one.

## Before you start

You need:

- **A Linux server** with a public IP address, 2 GB of memory or more, either
  `amd64` or `arm64`, and SSH access as a user who can run `docker`.
- **Two DNS names** pointing to it: one for the portal (`DOMAIN`) and one for
  the operator page (`OPERATOR_DOMAIN`), for example `vault.example.org` and
  `lab.example.org`. Two names, because a browser treats them as two sites:
  a page on one cannot act on the other.
- **A registry account** on ghcr.io (your GitHub account) and an access token.

## Steps for a fresh server

### 1. Point the two names at the server

Create an `A` record for each name with the server's IP address. Check from
your Mac before going on; certificates cannot be issued until this answers:

```sh
dig +short vault.example.org lab.example.org
```

### 2. Install Docker on the server

Follow Docker's install instructions for your distribution (the Engine, with
the Compose plugin). Then let your user run it, and check:

```sh
sudo usermod -aG docker "$USER"    # then log out and in again
docker compose version
```

### 3. Open ports 22, 80 and 443, and only those

In your provider's firewall, allow inbound TCP 22 (SSH), 80 and 443, and UDP
443 (HTTP/3). Port 80 must stay open: the certificate issuer uses it to check
that you control the name, and it redirects visitors to https.

Prefer the provider's firewall to a firewall on the server itself: Docker
publishes ports by writing its own network rules, which a host firewall such
as `ufw` does not see by default. The stack does not depend on the firewall
anyway (only 80 and 443 are published), but the smoke test checks.

### 4. Log in to the registry, on your Mac and on the server

Create a personal access token (classic) on GitHub with the `write:packages`
scope, for pushing. Then, on your Mac:

```sh
echo "$TOKEN" | docker login ghcr.io -u <owner> --password-stdin
```

Images pushed to ghcr.io are private at first. Either make the four packages
public in the registry's settings after the first push, or log in on the
server too, with a token that has only `read:packages`:

```sh
ssh <ssh-host> 'docker login ghcr.io -u <owner> --password-stdin' <<< "$READ_TOKEN"
```

### 5. Build and push the images

On your Mac, from a clean commit:

```sh
make test && make lint
make images IMAGE_PREFIX=ghcr.io/<owner>/dna-vault
```

This builds four images (`-api`, `-worker`, `-lab`, `-portal`) for
`linux/amd64` and `linux/arm64` and pushes them under the current git commit
as tag. It takes several minutes the first time: the Rust and Go programs
are compiled once per platform.

### 6. Deploy

```sh
DOMAIN=vault.example.org OPERATOR_DOMAIN=lab.example.org \
IMAGE_PREFIX=ghcr.io/<owner>/dna-vault \
scripts/deploy.sh <ssh-host>
```

The script copies three files to `~/dna-vault` on the server
(`docker-compose.prod.yml`, `Caddyfile`, `server-setup.sh`) and runs the last
one there. On this first run it writes `~/dna-vault/.env` with random
secrets; then it pulls the images, starts the stack and waits until every
service is healthy.

The secrets are generated **on the server** and never leave it. `.env` is
readable by its owner only. Keep it: it holds the only copy.

The first start takes a little longer: the proxy asks for the two
certificates.

### 7. Read the two passwords

```sh
ssh <ssh-host> "grep -E '^(PORTAL_USER|PORTAL_PASSWORD|OPERATOR_PASSWORD)=' dna-vault/.env"
```

- The portal: `https://<DOMAIN>`, user `demo`, `PORTAL_PASSWORD`.
- The operator page: `https://<OPERATOR_DOMAIN>`, user `operator`,
  `OPERATOR_PASSWORD`.

### 8. Check from outside

```sh
PORTAL_PASSWORD=... OPERATOR_URL=https://lab.example.org \
scripts/smoke.sh https://vault.example.org
```

It checks, as a visitor from the internet would see it: HTTPS with a trusted
certificate, the redirect from http, the password on both pages, an upload
through the portal that reaches `awaiting_write`, and that ports 8080 (api),
5432 (database), 8333 (object store), 3000, 8090 and 2019 are **not**
reachable.

It leaves one package named `smoke-test.bin.enc` waiting for the operator.
Reject it on the operator page.

### 9. Run the demo once

Open the portal, store a file, approve the write on the operator page,
recover at 1% and at 4%. This is the "once on a Linux server" of block D6.

## Later

| To | Do |
| --- | --- |
| Deploy a new version | `make images IMAGE_PREFIX=...`, then `scripts/deploy.sh <ssh-host>`. The server's `.env` keeps everything else; only `IMAGE_TAG` changes |
| Go back to an older version | `IMAGE_TAG=<older commit> scripts/deploy.sh <ssh-host>` |
| See the state | `ssh <ssh-host> 'cd dna-vault && docker compose ps'` |
| Read logs | `ssh <ssh-host> 'cd dna-vault && docker compose logs --tail 100 api'` |
| Stop, keeping the data | `ssh <ssh-host> 'cd dna-vault && docker compose down'` |

**Never add `--volumes` to `down` on the server** unless you mean to erase
everything. The volumes hold the database, the object store, the
certificates, and `vault-data`: the only copy of every vaulted sequence.

## Rehearsing without a server

The same files run on your Mac, with names under `.localhost` (the proxy then
signs its own certificates) and other ports:

```sh
make images PUSH=--load PLATFORMS=linux/arm64 IMAGE_PREFIX=local/dna-vault IMAGE_TAG=rehearsal
mkdir /tmp/rehearsal && cp docker-compose.prod.yml deploy/Caddyfile deploy/server-setup.sh /tmp/rehearsal/
cd /tmp/rehearsal
export COMPOSE_PROJECT_NAME=dna-vault-rehearsal HTTP_PORT=8088 HTTPS_PORT=8443
DOMAIN=portal.localhost OPERATOR_DOMAIN=operator.localhost \
IMAGE_PREFIX=local/dna-vault IMAGE_TAG=rehearsal DEPLOY_SKIP_PULL=1 ./server-setup.sh
```

Then, from the repository (`SMOKE_INSECURE=1` accepts the self-signed
certificate; list in `SMOKE_PORTS` only ports nothing else on your Mac uses):

```sh
SMOKE_INSECURE=1 PORTAL_PASSWORD="$(grep '^PORTAL_PASSWORD=' /tmp/rehearsal/.env | cut -d= -f2)" \
SMOKE_PORTS="8080 8333 8090 2019" scripts/smoke.sh https://portal.localhost:8443
```

Remove it with `docker compose down --volumes` in `/tmp/rehearsal`, with the
same `COMPOSE_PROJECT_NAME` exported. That name matters: without it the
rehearsal would use the project name `dna-vault`, the same as your
development stack.

## What this deployment is not

It is a demo on one server. Known limits, on purpose:

- **No backups.** Losing the server's disk loses the vault.
- **One shared password for the portal**, at the proxy. There are no
  accounts; every visitor with the password is the same customer.
- **The lab is on the same server.** Networks keep it away from the database
  and the object store, but a real lab would be on its own machine and reach
  the api over the internet.
- **One server.** A restart of the server is a short outage.
- **Certificates need the public internet.** The issuer limits how many
  certificates one name gets per week; do not delete the `caddy-data` volume
  between deploys.

## A server that already has a proxy

The steps above assume the stack's own proxy can take ports 80 and 443. On a
server where another program already serves other sites on them (nginx, for
example), the stack's proxy moves behind it:

| Setting | Value | Effect |
| --- | --- | --- |
| `BIND_PREFIX` | `127.0.0.1:` (with the colon) | The proxy's ports are published on the loopback address only |
| `HTTP_PORT` | a free port, for example `3600` | Where the other proxy forwards to |
| `HTTPS_PORT` | another free port | Published but unused in this mode |
| `SITE_SCHEME` | `http://` | The stack's proxy answers plain HTTP and asks for no certificate |

The other proxy holds the certificates and forwards both names, with the
`Host` header unchanged. The portal's password, the headers and the routing
by name stay in the stack's proxy.

Without a registry, the images can be built on the developer's machine for
the server's processor and sent over SSH:

```bash
make images PUSH=--load PLATFORMS=linux/amd64 IMAGE_PREFIX=local/dna-vault
TAG=$(git rev-parse --short HEAD)
docker save local/dna-vault-{api,worker,lab,portal}:$TAG | gzip | ssh <ssh-host> 'gunzip | docker load'
```

First deploy:

```bash
DOMAIN=<portal name> OPERATOR_DOMAIN=<operator name> \
IMAGE_PREFIX=local/dna-vault DEPLOY_SKIP_PULL=1 \
BIND_PREFIX=127.0.0.1: HTTP_PORT=3600 HTTPS_PORT=3601 SITE_SCHEME=http:// \
scripts/deploy.sh <ssh-host>
```

Then, once both names point to the server, on the server (nginx with
certbot):

```bash
cd ~/dna-vault && sudo ./server-nginx.sh
```

It writes one site file of its own, checks the whole nginx configuration
before reloading, and asks for the two certificates.

## The identity provider on the server

Optional. Without it the server runs as described above: nobody signs in,
and the portal is behind its password.

The provider is a second Compose file, `docker-compose.identity.yml`, read
together with the first. It is a file and not a profile because every
secret in it is required, and Compose checks required values even for a
profile that is switched off. It publishes no port: the stack's one proxy
forwards a third public name to it.

### 1. Start the provider

Point a third name to the server (a DNS A record), then:

```bash
AUTH_DOMAIN=<provider name> scripts/deploy.sh <ssh-host>
```

The first time, the set-up script adds the provider's settings to the
server's `.env`: the master key (never change it), a one-time password for
the first administrator, the database passwords, and the portal's session
secret. It also sets `COMPOSE_FILE` to both files. The vault keeps running
in token mode.

On a server where nginx owns ports 80 and 443, run
`cd ~/dna-vault && sudo ./server-nginx.sh` again: it adds a site file and a
certificate for the new name and leaves the first two alone.

The administrator is `zitadel-admin@zitadel.<provider name>`. Read the
one-time password on the server:

```bash
ssh <ssh-host> "grep '^ZITADEL_ADMIN_PASSWORD=' dna-vault/.env"
```

The provider asks for a new password at the first sign-in.

### 2. Set up the console

At `https://<provider name>/ui/console`: a project, and in it a Web
application with PKCE, redirect URI `https://<portal name>/auth/callback`,
post-logout URI `https://<portal name>/`, refresh token enabled, access
token type JWT, and the user's profile in the ID token. Development mode
stays off: the addresses are https.

Two decisions belong here, because the site is public:

- **Who may register.** Registration is allowed by default. Switch it off,
  or limit it, in the console's login settings.
- **Mail.** A new account confirms its address with a code sent by mail.
  Until a mail server is configured in the console, nobody can finish
  registering by themselves.

### 3. Switch sign-in on

```bash
AUTH_MODE=oidc OIDC_CLIENT_ID=<client id> ZITADEL_PROJECT_ID=<project id> \
scripts/deploy.sh <ssh-host>
```

The portal, the API and the proxy read the same `AUTH_MODE`: the portal
sends users to sign in, the API accepts only their tokens, and the proxy
stops asking for the portal's password. The set-up script refuses the
switch, and changes nothing, if an id is missing.

Files stored before the switch belong to the owner `demo` and are not
shown to signed-in users. `AUTH_MODE=token scripts/deploy.sh <ssh-host>`
switches back.

