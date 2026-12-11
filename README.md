# DNA vault

A vault that stores encrypted files as DNA sequences: a learning and demo
prototype. A file is encrypted in the browser, encoded into the letters A, C,
G and T, written to an isolated simulated lab after an operator approves, and
deleted from the platform. It is then read back with errors and recovered intact.

There is no real DNA here: the lab is a program that keeps the sequences in a
folder and adds read errors on request. Everything around it is real.

## Three zones, one-way trust

```text
  BROWSER (portal)              PLATFORM                          LAB
  holds the key                 holds orders, jobs and            holds the sequences
  and the plain file            temporary encrypted files         (the vault)

 +------------------+         +----------------------+         +-------------------+
 |  encrypt         | ------> |  API                 | <------ |  lab agent        |
 |  AES-GCM 256     | cipher- |   |          |       |  pulls  |   |               |
 |                  |  text   |   v          v       |  jobs   |   v               |
 |  key file        |  only   |  database  object    |         |  operator page    |
 |  stays here      |         |            store     |         |  (approve/reject) |
 |                  |         |   ^                  |         |   |               |
 |  decrypt         | <------ |  worker + codec      |         |   v               |
 |                  | cipher- |  (encode, decode,    |         |  vault            |
 +------------------+  text   |   verify, purge)     |         +-------------------+
                              +----------------------+
       the key never                                    every arrow into the lab
       crosses this line  ->  |                      |  <-  starts from the lab
```

- **Browser.** The only place with the key and the readable file.
- **Platform.** Sees encrypted bytes only, and keeps them only until the
  package is vaulted.
- **Lab.** Keeps the sequences. It calls the platform to fetch its work; the
  platform has no address for it and cannot call it.

## Quick start

You need Docker. Then:

```sh
make demo
```

It removes this project's earlier containers and volumes, builds and starts
everything, waits until it is healthy, writes two files to store
(`/tmp/demo-10k.bin` and `/tmp/demo-100k.bin`), and prints the addresses of
the portal, the operator page and the object store, with the operator's
login. If a port is already used on your machine it says which, and how to
choose another one (for example `PORTAL_PORT=3001 make demo`).

Stop with `docker compose down`. Settings are in `.env.example`.

## The demo, step by step

Keep two windows open: the portal and the operator page. Both update by
themselves.

| # | Where | Do | What it shows |
| --- | --- | --- | --- |
| 1 | Portal | Choose `/tmp/demo-100k.bin`, **Encrypt in this browser** | Sizes, checksum, and the key file being saved. Nothing has been sent yet |
| 2 | Portal | Tick "I have the key file", **Upload**, then **Follow this package** | Only encrypted bytes leave the browser |
| 3 | Portal | Wait a second | "Encoded as DNA": the first strands, in four letters |
| 4 | Operator page | **Approve** the write job | Nothing is written without the operator |
| 5 | Portal | Watch the timeline | Written, read-back verified, then "Design purged" and "Platform copies deleted": the vault holds the only copy |
| 6 | Portal | **Request recovery** | "Waiting for lab approval": nothing is read without the operator |
| 7 | Operator page | Read errors **1**, **Approve** | The lab reads a copy with 1% of wrong letters |
| 8 | Portal | Read the result card, choose the key file | About 5,300 wrong bytes corrected in 524 blocks; the file is decrypted in the browser and is identical to the original |
| 9 | Portal, operator page | **Request recovery** again; read errors **4**, seed **42**, **Approve** | "Recovery failed": 445 of 524 blocks beyond repair. Nothing was delivered, and there is nothing to download |

For the object store's side of step 5, `make demo` prints a command that
lists what the platform holds: nothing, once the package is vaulted.

`make demo-check` runs `make demo` and then plays these steps once in a real
browser, as a rehearsal.

## The six rules

1. Files are encrypted in the browser; the key never reaches the server.
2. The lab always calls the platform; the platform never calls the lab.
3. After vaulting, the platform deletes its copies of the file and the design.
4. No write or read happens in the lab without operator approval.
5. A failed decode is a failure; corrupted data is never delivered.
6. Independent demo: no third-party company or product names anywhere in the
   demo's content. Tool names (Rust, Go, PostgreSQL, Docker) are fine.

Each rule is checked by tests, not only stated. For example: a test searches
every request the browser makes for the key (rule 1); a test fails if the
API's configuration gains an address for the lab (rule 2); the end-to-end
check lists the object store after vaulting (rule 3).

## Known simplifications

Stated openly, because a demo that hides them would mislead:

- **No real lab.** The lab is a program. Writing is saving a file; reading
  is copying it with random wrong letters.
- **Substitutions only.** Read errors replace a letter by another. Real
  sequencing also inserts and deletes letters, which this codec does not handle.
- **Strand order is kept by the file.** Real strands come back in any order
  and need an index.
- **No sequence constraints.** Real DNA synthesis avoids long runs of one
  letter and unbalanced G/C content; this encoding does not.
- **Letter-by-letter strands**, not pre-made DNA blocks.
- **One fixed customer.** There is no login; one token stands for the customer.
- **The file name is not hidden.** It is sent as it is, with the encrypted bytes.
- **Not production software.** No backups, one machine, no billing.

## Measured thresholds

The codec corrects up to 32 wrong bytes in each block of 255 (Reed-Solomon,
191 data bytes and 64 check bytes). How much read noise that survives was
measured, 20 runs per cell (`docs/specs/codec-threshold.md`):

| File size | 1.0% | 1.5% | 2.0% | 2.5% | 4.0% |
| --- | --- | --- | --- | --- | --- |
| 10 KB | 20/20 | 20/20 | 18/20 | 2/20 | 0/20 |
| 100 KB | 20/20 | 20/20 | 2/20 | 0/20 | 0/20 |
| 1 MB | 20/20 | 17/20 | 0/20 | 0/20 | 0/20 |

For a 100 KB file: every run passed up to 1.5%, every run failed from 2.5%.
The demo recovers at **1%** and fails at **4%**, both far from the edge, and
with a fixed seed the outcome does not depend on chance.

## Running the tests

| Command | What it checks |
| --- | --- |
| `make test` | Unit tests: the codec (Rust), the API and the lab (Go), the portal (Vitest) |
| `make test-integration` | The Go tests that need a real PostgreSQL |
| `make lint` | Formatting, static checks, the API contract, TypeScript and eslint |
| `make e2e` | The whole stack in Docker, driven with curl, on its own ports |
| `make e2e-ui` | The whole demo in a real browser, on the portal and the operator page |
| `make demo-check` | `make demo`, then the browser test against that same stack |

`make e2e` and `make e2e-ui` start their own stack on their own ports and
remove it afterwards; they do not touch the demo's data.

## Where things are

| Folder | What |
| --- | --- |
| `portal/` | The customer's pages (Next.js, TypeScript). Encryption is in `portal/src/lib/crypto.ts` |
| `api/` | The platform's API and worker (Go), and the contract in `api/openapi.yaml` |
| `codec/` | The DNA codec (Rust): encode, decode with error correction, corrupt |
| `lab/` | The simulated lab and its operator page (Go, standard library only) |
| `docs/plan.md` | The plan. `docs/learning/` holds the notes written along the way |
