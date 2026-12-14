# DNA vault

A learning and demo prototype of a vault that stores encrypted files as DNA
sequences. A file is encrypted in the browser, encoded into DNA letters
(A, C, G, T), written to an isolated simulated lab after operator approval,
purged from the platform, then recovered intact through injected read errors.

The full plan is in `docs/plan.md`. Block specs are in `docs/specs/`.

## Architecture: three zones, one-way trust

| Zone | Folder | Holds | Built with |
| --- | --- | --- | --- |
| Browser | `portal/` | The encryption key and the plain file | Next.js, TypeScript, Web Crypto |
| Platform | `api/`, `codec/` | Orders, jobs, temporary encrypted files | Go API, PostgreSQL, Rust codec CLI |
| Lab | `lab/` | The DNA sequences (the vault) | Go service with an operator page |

- The portal sends only encrypted bytes to the API. The browser calls the
  portal's own route handlers, which add the customer token on the server;
  the token is never in the page and the key is never in a request
  (`portal/src/lib/upload.test.ts` checks the second).
- `AUTH_MODE` (portal) is `token` by default: nobody signs in. With `oidc`,
  users sign in at the identity provider (`portal/src/lib/server/auth/`,
  routes under `/auth/`), their tokens stay in an encrypted `HttpOnly`
  cookie, and the route handlers send the user's access token instead of
  the customer token.
- `AUTH_MODE` (API) follows the same setting. With `oidc` it checks each
  user's access token itself (`api/internal/usertoken/`: signature against
  the provider's public keys, issuer, audience, expiry), refuses the
  customer token, and the user's id is the owner of their packages: a user
  sees only their own.
- The codec is a command-line program (pure computation, no network). A Go
  worker (`api/cmd/worker`, same module as the API) claims jobs from
  PostgreSQL and runs it.
- A recovered file waits on the platform only until it is downloaded once, or
  for `RESTORE_TTL` (1 hour by default); then the copy is deleted and the
  package is `vaulted` again.
- A package whose read-back was verified never becomes `failed`: its purge is
  retried until it is `vaulted`. A failed package keeps its files for
  `FAILED_RETENTION` (24 hours by default), then the worker deletes them.
- A failed verification queues a `discard` job in the same transaction. The
  lab pulls it, and the operator approves (the vault file is deleted) or
  rejects with a reason. The package stays `failed` either way.
- Every arrow into the lab starts from the lab: it pulls its jobs from the API.
  The API holds no address for the lab; `api/internal/config/rule2_test.go`
  fails if one appears. The lab (`lab/`, its own Go module, standard library
  only) keeps the vault on a volume that no other service mounts. Its image
  also carries the codec, used only to simulate read errors on a recovery.

## Commands

| Command | What it does |
| --- | --- |
| `make test` | Runs the Rust, Go and portal (Vitest) tests |
| `make test-integration` | Starts PostgreSQL and runs the Go tests that need a real database |
| `make lint` | `cargo fmt --check`, `cargo clippy -D warnings`, `go vet`, `gofmt`, validates `api/openapi.yaml`, runs `tsc` and `eslint` on the portal, and checks `docker-compose.prod.yml` and the `auth` profile of `docker-compose.yml` |
| `make fmt` | Formats Rust and Go code |
| `make e2e` | Runs `scripts/e2e.sh`: starts the stack in Docker on its own ports and checks it end to end |
| `make e2e-ui` | Runs `scripts/e2e-ui.sh`: starts the stack and drives the portal and the operator page in a real browser (Playwright, `portal/e2e/`) |
| `make demo` | Runs `scripts/demo.sh`: removes this project's containers and volumes, builds, starts, waits for health, writes `/tmp/demo-10k.bin` and `/tmp/demo-100k.bin`, prints the addresses and the operator login |
| `make demo-check` | `make demo`, then the browser test against that running stack |
| `scripts/name-check.sh` | Searches tracked files, git history and built images for the words in `.forbidden-words` (yours, gitignored); `make lint` runs it when that file exists. It never prints the words |
| `make images IMAGE_PREFIX=...` | Builds the four images for `linux/amd64` and `linux/arm64` and pushes them to the registry (`PUSH=` builds without pushing) |
| `scripts/deploy.sh <ssh-host>` | Deploys `docker-compose.prod.yml` to one Linux server; `scripts/smoke.sh <url>` checks it from outside. With `AUTH_DOMAIN=<name>` it also runs the identity provider there (`docker-compose.identity.yml`); with `AUTH_MODE=oidc` and the two ids it switches sign-in on. Steps in `docs/deploy.md` |
| `make auth-up` / `make auth-down` | Starts or stops the identity provider (Compose profile `auth`, four containers of its own) at `http://localhost:8081`; nothing else uses it yet. Notes in `docs/learning/identity-notes.md` |
| `docker compose up -d --build` | Starts PostgreSQL, the object store, the API, the codec worker, the lab and the portal (settings from `.env`, see `.env.example`) |

## Non-negotiable rules

1. Files are encrypted in the browser; the key never reaches the server.
2. The lab always calls the platform; the platform never calls the lab.
3. After vaulting, the platform deletes its copies of the file and the design.
4. No write or read happens in the lab without operator approval.
5. A failed decode is a failure; corrupted data is never delivered.
6. Independent demo: no third-party company or product names anywhere in the
   demo's content. Tool names (Rust, Go, PostgreSQL, Docker) are fine.

## Working rules

- Test before code: write the failing test first.
- Done means `make test` and `make lint` pass.
- Small changes, one step at a time.
- One git branch per block (see the deliverables in `docs/plan.md`).
- Every service runs in Docker, takes its settings from environment variables,
  and is built for `linux/arm64` and `linux/amd64`.
