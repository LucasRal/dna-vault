# Portal

The customer's web page. It encrypts a file in the browser, hands the key file
to the customer, and uploads the encrypted bytes. The encryption key never
leaves the browser.

Built with Next.js (App Router), TypeScript, Tailwind, shadcn/ui components
and TanStack Query. Encryption uses the browser's own Web Crypto API.

## Where things are

| Path | What it is |
| --- | --- |
| `src/lib/crypto.ts` | AES-GCM encryption, SHA-256, the key file. Start here. |
| `src/lib/upload.ts` | `prepareUpload` (uses the key, no network) and `uploadPackage` (uses the network, never sees the key) |
| `src/app/api/packages/route.ts` | The route handler: adds the customer token on the server and streams the body to the API |
| `src/lib/packages.ts` | The package shapes, the calls to the portal's routes, and what a package becomes on screen (polling, recovery card, timeline) |
| `src/lib/recover.ts` | From the downloaded bytes and the key file to the original file, with one clear error per check |
| `src/lib/server/platform.ts` | The forwarding shared by every route handler under `/api/packages` |
| `src/components/upload-panel.tsx` | The three steps of the upload page |
| `src/components/package-detail.tsx` | One package: steps, timeline, DNA preview, recovery, decryption |
| `e2e/demo.spec.ts` | The whole demo in a real browser, on two pages |

## Commands

| Command | What it does |
| --- | --- |
| `npm run dev` | Development server on http://localhost:3000 |
| `npm test` | Unit and component tests (Vitest) |
| `npm run typecheck` | TypeScript, types only |
| `npm run lint` | ESLint |
| `npm run build` | Production build (standalone output, used by the Dockerfile) |

From the repository root, `make test` and `make lint` include the portal, and
`make e2e-ui` starts the stack and runs the browser test (`npx playwright
test` alone expects a running stack; see `scripts/e2e-ui.sh`).

## Settings

Both are read by the portal's **server**, at request time. Neither is ever
sent to the browser.

| Variable | Meaning |
| --- | --- |
| `API_URL` | Where the server finds the API, for example `http://api:8080` in Compose |
| `CUSTOMER_TOKEN` | The bearer token the server adds to requests to the API |

For `npm run dev`, put them in `portal/.env.local` (not committed).
