# DNA vault: build plan

Last updated: 13 December 2026. Part 1 is the approach (why, what, in which order). Part 2 is the technical specification that the block specs in `docs/specs/` are written from.

# Part 1: Approach

## Goal and demo

The main goal is to show a technical reviewer that the builder understands how a managed DNA data-protection service works, end to end: client-side encryption, encoding into DNA, offline custody, and deliberate, authorized recovery. Every demo step is chosen to prove one part of that concept (see the mapping below).

The build target is a working prototype by Wednesday 23 December 2026, demoable in about eight minutes and runnable from a clean start with one command.

The demo story: a file is encrypted in the browser, encoded into DNA letters (A, C, G, T), written to an isolated simulated lab after operator approval, purged from the platform, then recovered intact through 1% injected read errors. At 4% errors the decode fails and nothing corrupted is delivered.

It also has to teach. Rust is new, so the codec is built slowly and explained, and every block ends with a short learning note.

## How the demo maps to the product concept

Each demo step demonstrates one idea from the service's publicly described workflow, or from a reasoned guess about how it must work. The guesses are labelled, so they can be raised as questions during the demo.

| Demo step | What the audience sees | Product idea it proves | Basis |
| --- | --- | --- | --- |
| 1. Upload | Key saved on the user's machine; only encrypted bytes on the network | The customer encrypts before data leaves their environment; the provider only ever holds a scrambled package | Public |
| 2. Encode | Status changes; preview of A, C, G, T strands | The encrypted package is turned into a DNA design by a codec, with error correction | Public (encoding); the design as an intermediate file is inferred |
| 3. Write | Operator approves on the lab page; sequence lands in the vault | Writing is an industrial process that people supervise; the DNA is held offline, apart from the cloud | Public (supervision, offline custody); per-run approval inferred |
| 4. Purge | The platform's object store is empty; only metadata remains | The database is not the storage; digital copies go once the DNA is written and verified | Inferred, not public |
| 5. Request recovery | Customer asks; operator must approve before any read | Recovery is deliberate and authorized, not self-service | Public |
| 6. Recover at 1% | Read errors repaired, checksum matches, file decrypted in the browser | Sequencing is noisy, so the codec must repair errors; only the customer can decrypt | Science is public; the error model is a simplification |
| 7. Fail at 4% | Decode refuses; nothing corrupted is delivered | Integrity over availability: a failed recovery is reported, never faked | Design principle of the prototype |
| 8. Closing slide | Where the prototype is simplified | Honest scope: substitutions only, letter-by-letter strands instead of pre-made DNA blocks, no real lab | Stated openly |

Two architecture ideas run under every step, both inferred:

- **Control layer vs lab.** The portal and API handle orders, identity, tracking and approvals. They never touch the molecules.
- **The lab pulls; the cloud never reaches in.** A lab-side agent fetches jobs and reports status back, so the platform has no line into the lab.

## Confirmed vs assumed

**Confirmed (decided, from the project context)**

- Scope: browser encryption, Go API, PostgreSQL, object store, Rust codec with Reed-Solomon, simulated pull-only lab with operator approval, Docker Compose.
- Out of scope: real synthesis and sequencing, insertions and deletions, Kubernetes, billing.
- Six non-negotiable rules: key never leaves the browser; the lab calls the platform, never the reverse; purge after vaulting; operator approval for every lab write and read; a failed decode is a failure, never wrong data; no third-party names.
- Budget: one developer, 8 working days, Monday 14 to Wednesday 23 December.
- Nothing is built yet. Rust is installed.

**Assumed (to check)**

- The demo happens on or after 23 December. The real demo date is not known yet, and it drives everything below.
- The developer is comfortable with Go and Next.js, so the risk sits in Rust and in wiring the parts together.
- Codec thresholds: clean recovery at 1% substituted letters, failure from about 2 to 3% depending on file size. These come from the block maths and are measured on day 2.
- Deployment target is a single Linux server running Compose, not Kubernetes.

## Architecture

Three zones with one-way trust: the browser holds the key, the platform holds orders and temporary files, the lab holds the DNA. Every arrow into the lab starts from the lab.

```
Customer browser        Platform                                Simulated lab
----------------        --------------------------------        -------------------
Portal (holds key) ---> API ---> PostgreSQL (orders, jobs)  <--- Lab service (pulls jobs,
                         |        ^                               injects read errors)
                         v        | claims jobs                  Operator page
                        Object    Codec worker ---> Codec (Rust)  Vault
                        store <---+
```

The portal sends only encrypted bytes to the API. The codec worker claims jobs from PostgreSQL and runs the Rust codec; the lab pulls its write and read jobs from the API.

| Component | Built with | Job | Calls |
| --- | --- | --- | --- |
| Portal | Next.js, TypeScript, Web Crypto (AES-GCM 256) | Encrypt in the browser, upload, track, request recovery, decrypt | API |
| API | Go, Gin, OpenAPI spec first | Packages, recovery requests, lab job endpoints, purge, audit | PostgreSQL, object store |
| Job queue | A `jobs` table in PostgreSQL | Hand work between API, codec worker and lab | (polled) |
| Codec worker | Go process | Claim an encode or decode job, run the codec, store the result | Codec CLI, PostgreSQL, object store |
| Codec | Rust command-line program | `encode` bytes to strands with Reed-Solomon; `decode` and repair, or fail cleanly | Nothing (pure computation) |
| Lab service | Go, server-rendered operator page | Pull write and read jobs, ask the operator, keep the vault, inject read errors | API only |
| Login (optional) | Zitadel container | OIDC with MFA | API, portal |

**Running it on the Mac and deploying later.** The same `docker-compose.yml` runs locally and on a server. Four habits keep that true:

1. Every component has its own multi-stage Dockerfile. The codec is compiled in a Rust stage and copied into the codec worker image, so nothing depends on tools installed on the Mac.
2. All settings come from environment variables, with a committed `.env.example`. No host paths; data lives in named volumes.
3. Images are built for both `linux/arm64` (Apple Silicon) and `linux/amd64` (a typical server) with `docker buildx`.
4. Health checks gate start-up order, and Zitadel sits behind a Compose profile, so it can be switched off without editing files.

**Object store.** Use any small S3-compatible store behind the standard S3 client, so it can be swapped. MinIO's community edition went into maintenance mode in late 2025 ([InfoQ](https://www.infoq.com/news/2025/12/minio-s3-api-alternatives)), so I suggest SeaweedFS (Apache 2.0) in single-container S3 mode, with Garage as the fallback. This is a recommendation, not yet tested.

## Why these choices

- **The codec is a CLI, not a service.** It reads bytes and writes strands, nothing else. That keeps Rust small while you learn it: no async, no web framework, no database. You can test it alone with `cargo test` and drive it from the shell. The Go worker just runs the binary.
- **Rust for the codec.** Error correction is bit-level work where a silent mistake corrupts data. Rust's type system makes you handle every failure: `decode` returns a `Result`, so "could not repair" is a value the caller must deal with, not an exception someone forgets. That is rule 5 enforced by the compiler.
- **Reed-Solomon, not erasure coding.** Read errors hit unknown letters, so the code must find and fix errors, not only fill known gaps. The `reed-solomon` crate fits (to confirm on day 1 with a test); `reed-solomon-erasure` only repairs known gaps and is the wrong tool. Beyond 32 bad bytes a block can be "repaired" into wrong data, which is why the SHA-256 check after decode is mandatory.
- **A jobs table instead of a message broker.** PostgreSQL already runs, and `SELECT … FOR UPDATE SKIP LOCKED` gives safe job claiming with one less container. It also makes the pull-only lab natural: the lab claims jobs over HTTP like any worker.
- **OpenAPI written first.** The portal, the lab and the tests all code against one contract, so blocks can be built in separate sessions without drifting.
- **Encryption in the browser with Web Crypto.** Built into every browser, no library to trust, and the key file stays on the user's machine.

**How Rust will be learned.** One concept at a time, in the order the codec needs them: `Vec<u8>` and slices, ownership and borrowing, `Result` and `?`, iterators, modules and tests, then traits and a crate. Each gets a short entry in `docs/learning/rust-notes.md` when it first appears in the code.

## Deliverables

Seven deliverables, each built in its own Claude Code session and branch, each finished only when its check passes in `make test` or `scripts/e2e.sh`.

| # | Deliverable | Dates (2026) | Done when |
| --- | --- | --- | --- |
| D0 | Foundation: repo, harness, Makefile, Compose with PostgreSQL | Sun 13 Dec | `make test`, `make lint`, `make e2e` pass from a clean checkout |
| D1 | Rust codec CLI with Reed-Solomon and a corruption tool | Mon 14 to Tue 15 Dec | Round trip is identical for empty, 1-byte and 1 MB files; 1% errors recover; 10% errors fail with a clear error; real threshold measured and written down |
| D2 | Platform core: OpenAPI spec, schema, API, object store, jobs table, codec worker, all in Compose | Wed 16 to Thu 17 Dec | An upload with `curl` reaches `encoded` automatically |
| D3 | Lab service: pull-only agent, operator page, vault, read-back check, purge | Fri 18 Dec | A package reaches `vaulted` and the object store is empty |
| D4 | Recovery backend: decode jobs, error injection, failure path, audit events | Mon 21 Dec | `e2e.sh` recovers a file at 1% errors and fails cleanly at 4%, with no browser involved |
| D5 | Portal: browser encryption, key file, upload, status list, recovery, decryption | Tue 22 Dec | The demo steps 1 to 7 work in the browser |
| D6 | Demo readiness: walkthrough script, README, name check, deploy test, two rehearsals | Wed 23 Dec | The demo runs twice from `docker compose up` on a clean machine, and once on a Linux server |

## Priority order and timeline

Build the riskiest, least familiar parts first, and have the whole backend proven by a script before any UI exists. That puts the codec first (new language, core of the demo) and the portal last (familiar ground, fastest to build).

This changes one thing from the earlier day plan: the lab and recovery move ahead of the portal. By Monday 21 December the hard guarantees (error repair, clean failure, purge, pull-only lab, approval) are tested end to end. If anything slips after that, the demo still has a working core and only the screens are at risk.

**Never cut:** browser encryption, the purge, the pull-only lab link, operator approval, the failure case, one-command start.

**Cut in this order if time runs short:**

1. Zitadel and MFA (my recommendation: plan without it, add it on 23 December only if ahead)
2. Audit history screen (keep the audit events in the database)
3. Visual polish
4. Key file handling (keep the key in the page for the demo)
5. The Linux server deploy test (keep the multi-arch build)

**Buffer.** There is none inside the eight days. Wednesday 23 December is the only slack, and the days after it if the demo date allows.

## Risks and open questions

| Risk | Effect | Response |
| --- | --- | --- |
| Rust takes longer than two days | D2 onward slips | Keep the codec to the spec, no stretch goals; the Go worker can call a stub until the codec lands |
| Error thresholds differ from the estimate | Demo numbers wrong | Measure on day 2 and set the demo's 1% and 4% from the measurement |
| A badly damaged block is "repaired" into wrong data | Rule 5 broken | SHA-256 compared after every decode; a mismatch is a failure |
| Portal gets only one day | Screens unfinished | Backend is already proven by script; cut list above |
| Mac-only behaviour leaks in | Deploy breaks | Everything runs in containers from day 3; multi-arch build on day 8 |

**Thresholds, worked out.** A letter carries 2 bits, so a byte is 4 letters. At 1% letter errors about 4% of bytes are wrong, roughly 10 per 255-byte block, well under the 32 a block can fix. At 4% letter errors about 15% of bytes are wrong, roughly 38 per block, so decoding fails. These are averages and get checked on day 2. The foundation spec's 10% failure test stays as the safe unit test; 4% is the live demo value.

**Open questions**

- [ ] When is the demo, and is there a slot before the late-December decision?
- [ ] Which Linux server, if any, should the deploy test target?

# Part 2: Technical specification

## Non-negotiable rules

1. Files are encrypted in the browser; the key never reaches the server.
2. The lab always calls the platform; the platform never calls the lab.
3. After vaulting, the platform deletes its copies of the file and the design.
4. No write or read happens in the lab without operator approval.
5. A failed decode is reported as a failure; corrupted data is never delivered.
6. Independent demo: no third-party company or product names in the demo's content. Tool names (Rust, Go, PostgreSQL, Docker) are fine.

## Scope

| In scope | Out of scope |
| --- | --- |
| Portal: upload, tracking, recovery request | Real DNA synthesis and sequencing |
| Encryption in the browser; the key never leaves it | Block-based (enzymatic assembly) DNA writing |
| Go API, PostgreSQL, object store | Kubernetes, production hardening |
| Rust codec with error correction | Insertions and deletions in reads (substitutions only) |
| Simulated lab: pull-only agent, operator approval, vault, error injection | Billing, compliance features |

## Stack

| Layer | Choice |
| --- | --- |
| Frontend | Next.js, React, TypeScript, Tailwind, shadcn, TanStack Query |
| Encryption | Browser Web Crypto API, AES-GCM 256 |
| Login | Zitadel in a container, with MFA (optional, first item to cut) |
| Backend | Go, Gin, OpenAPI spec written first |
| Database | PostgreSQL, pgx, goose migrations |
| File storage | Small S3-compatible store (SeaweedFS suggested), via the standard S3 client |
| Codec | Rust command-line program: `encode`, `decode`, `corrupt` |
| Job queue | A `jobs` table in PostgreSQL, claimed with `FOR UPDATE SKIP LOCKED` |
| Codec worker | Go process that claims a job and runs the Rust program |
| Lab | One Go service with a server-rendered operator page |
| Running it | Docker Compose; images for linux/arm64 and linux/amd64 |

## Package lifecycle

1. **Upload.** The browser encrypts and sends the file; the API stores it and queues an encode job.
2. **Encode.** The codec worker produces the DNA design (FASTA).
3. **Pull and approve.** The lab agent claims the write job; an operator approves.
4. **Write and check.** The lab saves the sequence in the vault, reads it back once at 0% errors, and the platform confirms the checksum.
5. **Purge.** The API deletes the file and design from the object store. Only metadata remains.
6. **Recover.** On customer request and operator approval, the lab reads the sequence with injected errors, the codec repairs them, and the browser decrypts.

Package statuses: `uploaded`, `encoded`, `awaiting_write`, `written`, `vaulted`, `recovery_requested`, `restored`, or `failed` at any step before the check passes.

Two rules about failure:

- **A verified package never fails.** Once the read-back is confirmed, the platform starts deleting its copies, so the vault may hold the only one. If the purge is interrupted, it is retried without limit until the package is `vaulted`. The database refuses `failed` for a verified package.
- **Failed packages are cleaned up after `FAILED_RETENTION` (24 hours by default).** Until then the upload, the design and the read stay, to look into the failure. Then the worker deletes them, sets `purged_at` and records a `package.purged` audit event. The package stays `failed`, with its reason. The rule is the same for every failure: at encoding, on the operator's rejection, or at verification.
- **A failed verification asks the lab to discard the sequence.** By then the sequence is in the vault, and the platform cannot delete there (rule 2). In the transaction that fails the package, it queues a `discard` job. The lab pulls it; the operator approves (the vault file is deleted, a missing file is fine) or rejects with a reason (the file stays). The package is `failed` either way. Audit events: `discard.requested`, `discard.claimed`, then `package.discarded` or `discard.rejected`.

Tables: `packages`, `jobs`, `recovery_requests`, `audit_events`. Users come from the identity provider (or a fixed demo user when login is cut).

API: customer endpoints under `/packages`; lab agent endpoints under `/lab/jobs` with a separate token. The codec has no HTTP endpoint. The exact contract is written as an OpenAPI file in block D2.

## Codec specification

- **Input:** the encrypted bytes. The codec prepends a header: format version (1 byte), original length (8 bytes, big-endian), SHA-256 of the original (32 bytes).
- **Error correction:** blocks of 191 data bytes plus 64 Reed-Solomon parity bytes, 255 bytes in total; the last block is padded with zeros. Each block corrects up to 32 wrong bytes at unknown positions.
- **Mapping:** 2 bits per letter, most significant bits first: 00 = A, 01 = C, 10 = G, 11 = T.
- **Output:** strands of 120 letters (30 bytes) in a FASTA file, titles `>strand_000001`, ... in order.
- **Integrity:** decode checks length and SHA-256 and returns an error on mismatch, never partial or wrong data. The platform also records a SHA-256 at upload and compares it after recovery.
- **CLI:** `codec encode <in> <out>`, `codec decode <in> <out>` (exit code 1 and no output file on failure), `codec corrupt <in> <out> --rate <r> --seed <n>` (substitutions only, titles untouched).
- **Overhead:** 1.34 times the input; about 5.3 letters per input byte.
- **Expected tolerance:** clean recovery at 1% substituted letters; failure from about 2 to 3%, lower for larger files (every block must decode). Measured in lesson 1.4 and recorded in `docs/specs/codec-threshold.md`.
- **Known simplifications, stated openly:** substitutions only; strand order kept by the file; no sequence constraints (such as GC balance or repeated letters).
- **Stretch goals, in order:** a strand index inside each strand; random strand loss with a second layer of error correction.

## Acceptance tests for the codec (D1)

- Round trip returns identical bytes for an empty file, a 1-byte file and a 1 MB file.
- Decode succeeds at 1% substituted letters.
- Decode fails with a clear error, never wrong output, at 10% substituted letters.

## Working rules

- Done is a command that passes: write the test before the code; a task is done only when `make test` and `make lint` pass.
- One fresh Claude Code session per block, on its own git branch. Ask for a plan first, then implement in small steps.
- Explain Rust concepts where they first appear and add a note to `docs/learning/rust-notes.md`.
