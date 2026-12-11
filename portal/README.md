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
| `src/components/upload-panel.tsx` | The three steps of the upload page |

## Commands

| Command | What it does |
| --- | --- |
| `npm run dev` | Development server on http://localhost:3000 |
| `npm test` | Unit tests (Vitest) |
| `npm run typecheck` | TypeScript, types only |
| `npm run lint` | ESLint |
| `npm run build` | Production build (standalone output, used by the Dockerfile) |

From the repository root, `make test` and `make lint` include the portal.

## Settings

Both are read by the portal's **server**, at request time. Neither is ever
sent to the browser.

| Variable | Meaning |
| --- | --- |
| `API_URL` | Where the server finds the API, for example `http://api:8080` in Compose |
| `CUSTOMER_TOKEN` | The bearer token the server adds to requests to the API |

For `npm run dev`, put them in `portal/.env.local` (not committed).

## Not built yet

The package list, the recovery request and the decryption of a recovered file
come in the next lessons of block D5.
