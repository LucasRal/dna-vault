# Portal notes

How the portal's screens tell the demo, and how the browser test plays it.
Each entry says where it first appears in the code.

## How the screen maps to the demo steps

The demo is told in six steps (the package lifecycle in `docs/plan.md`). The
detail page of a package shows where it is, and each step has one place on
the screen where it becomes visible.

| Demo step | Package status | What the audience sees on the portal | Who acts, and where |
| --- | --- | --- | --- |
| 1. Encrypt and upload | `uploaded` | Upload page: sizes, checksum, the key file being saved | Customer, in the browser |
| 2. Encode as DNA | `encoded`, `awaiting_write` | "DNA design": the first strands, in four colours | Codec worker |
| 3. Lab approval | `awaiting_write` | "Waiting for lab approval" | **Operator, on the lab's page** |
| 4. Write and verify | `written` | Timeline: written, read-back verified | Lab, then worker |
| 5. Purge | `vaulted` | "Design purged" where the strands were, and the "Platform copies deleted" badge | Worker |
| 6. Recover | `recovery_requested`, `restored` | "Waiting for lab approval", then the result card | Customer, **operator**, worker, browser |

Steps 3 and 6 are where the presenter switches to the operator page. Both
pages update by themselves, so nothing has to be reloaded in front of the
audience.

The two endings of step 6 are the same card:

- **1% read errors:** "Recovered intact", wrong bytes corrected, `524 of 524
  repaired`, then download and decrypt.
- **4% read errors:** "Recovery failed", the reason, `445 of 524 beyond
  repair`, and "Nothing was delivered". There is no download to click.

First seen: `portal/src/components/demo-steps.tsx` (the table as a comment),
`portal/src/components/package-detail.tsx` (lesson 5.2).

## From a package to the screen: three pure functions

The page does not decide anything while drawing. Three functions in
`portal/src/lib/packages.ts` turn a package into what is shown, and they are
tested without a browser:

| Function | Question it answers |
| --- | --- |
| `pollInterval(pkg)` | When to ask the platform again: 2 s while a step is in progress, 15 s for a restored file (it expires by itself), never once vaulted or failed |
| `recoveryView(pkg)` | Which recovery card: none, waiting for the lab, decoding, restored, failed |
| `timeline(events)` | The audit events as lines, in the demo's words |

`recoveryView` returns a different shape for each state. The `failed` shape
has no `canDownload` field at all, so the card cannot show a download for a
failure by mistake: the compiler refuses the code. That is rule 5, in types.

`pollInterval` is given to TanStack Query as `refetchInterval`. It is a
function of the last answer, so polling stops by itself at `vaulted` and
starts again when a recovery is requested.

First seen: `portal/src/lib/packages.ts`.

## The timeline comes from the audit trail

The platform records an event for every step (`audit_events`), and keeps them
after the purge. `GET /packages/{id}/events` returns them; the portal maps
each action name to a title. So after vaulting, when the platform holds no
file and no design, the page can still tell the whole story.

An action the page does not know is shown by its raw name, never dropped: a
trail with holes would be worse than an unpolished line.

First seen: `api/internal/httpapi/events.go`, `timeline` in
`portal/src/lib/packages.ts`.

## Download and decrypt: the order matters

The platform hands a restored file over once, then deletes its copy. So the
decrypt panel works in this order:

1. The customer chooses the key file. It is checked (a key file? this
   package's?) **before** anything is downloaded.
2. The encrypted bytes are downloaded, through the portal's route handler.
   The platform's copy is gone from this moment.
3. The bytes are decrypted in the browser and the original file is saved.

The downloaded bytes stay in the page until step 3 has worked. With a wrong
key, the customer picks another key file and step 3 runs again on the same
bytes. The page also offers to save the encrypted file, to decrypt it later.

Three checks, three different sentences:

| Check | Catches | Needs the key? |
| --- | --- | --- |
| Is it this package's key file? | The wrong file chosen | No |
| SHA-256 equals the upload's | A byte changed on the way | No |
| The AES-GCM tag | A wrong key; and a changed byte even if the checksum were forged | Yes |

First seen: `portal/src/lib/recover.ts`, `portal/src/components/decrypt-panel.tsx`.

## Component tests with jsdom

Most portal tests run in plain Node. The two component tests start with
`// @vitest-environment jsdom`: jsdom is a browser's document written in
JavaScript, with no real browser. Testing Library renders a component into
it and finds things the way a person does (`getByRole("alert")`,
`getByLabelText(/key file/i)`).

The decrypt panel's tests use a real encrypted file and a real key file, and
replace only the two edges: the download (a function that returns the bytes)
and the save (a function that records the call). So the errors on screen are
the real ones.

First seen: `portal/src/components/decrypt-panel.test.tsx`.

## How the Playwright test drives two pages

`make e2e-ui` starts the stack and runs `portal/e2e/demo.spec.ts`: the whole
demo in a real browser.

Playwright has three levels:

| Level | What it is | In this test |
| --- | --- | --- |
| Browser | One browser program | One |
| Context | A separate profile: own cookies, credentials, downloads | Two: `customer` and `operator` |
| Page | A tab in a context | One each: `portal` and `lab` |

The customer and the operator are two people on two sites, so each gets a
context. The operator's carries the HTTP basic auth password
(`httpCredentials`); the customer's carries nothing.

```ts
const customer = await browser.newContext({ acceptDownloads: true });
const operator = await browser.newContext({ httpCredentials: { username: "operator", password } });
const portal = await customer.newPage();
const lab = await operator.newPage();
```

Then the test alternates between the two variables: click on `portal`,
approve on `lab`, look at `portal` again. Both stay open the whole time.

Three things to know:

- **No sleeps.** `await expect(locator).toHaveText(...)` keeps trying until
  the page shows it or the timeout ends. That is how the test waits for the
  worker and the lab.
- **A download is an event.** Start listening before the click that causes
  it: `const d = page.waitForEvent("download"); await click(); await d;`.
  The key file and the decrypted file are both caught this way, and the
  decrypted file is compared with the original byte for byte.
- **The operator page is never reloaded.** Every job has to appear by
  itself, which checks the 3-second refresh.

When the test fails, a trace is kept in `portal/test-results/`:
`npx playwright show-trace <trace.zip>` replays it step by step, with the
page as it was at each action.

First seen: `portal/e2e/demo.spec.ts`, `scripts/e2e-ui.sh`.

## The operator page refreshes itself

The lab's page is plain HTML from Go's standard library. A few lines of
script fetch the same page every 3 seconds and swap in its list part
(`#live`). There is no second format: it is the page the server already
renders, escaped by `html/template`.

A round is skipped while a field has the focus or holds something typed, so
the form is never pulled from under the operator. A decision is still only
a form POST made by a click.

First seen: `lab/internal/operator/page.html`.
