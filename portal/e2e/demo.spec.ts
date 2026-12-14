// The whole demo, driven through two real pages in a real browser:
//
//   - the PORTAL, as the customer;
//   - the LAB'S OPERATOR PAGE, as the operator.
//
// HOW ONE TEST DRIVES TWO PAGES
//
// Playwright has three levels: a browser, contexts, pages. A CONTEXT is like
// a separate browser profile: its own cookies, its own credentials, its own
// downloads. A PAGE is a tab in a context.
//
// The customer and the operator are two different people on two different
// sites, so they get one context each. The operator's context carries the
// operator's password (HTTP basic auth); the customer's has nothing. Neither
// can see the other's session, exactly as with two people at two computers.
//
// The test then simply alternates: do something on `portal`, do something on
// `lab`, look at `portal` again. Both pages stay open the whole time and
// both keep updating by themselves (the portal polls every 2 seconds, the
// operator page every 3), so the test never reloads anything. Assertions
// such as `await expect(x).toBeVisible()` keep trying until the page shows
// it, or until the timeout: that is how the test "waits" for the worker and
// the lab without a single sleep.
import { readFile } from "node:fs/promises";
import { randomBytes } from "node:crypto";

import { expect, test, type Locator, type Page } from "@playwright/test";

const LAB_URL = process.env.LAB_URL ?? "http://127.0.0.1:8090";
const OPERATOR_PASSWORD = process.env.OPERATOR_PASSWORD ?? "";

// 100 kB of random bytes: 524 blocks, enough for a 4% read to be hopeless.
const ORIGINAL = randomBytes(100_000);
const FILE_NAME = "demo-report.bin";

/**
 * The package's status, as its detail page shows it. (Not the badge in the
 * list: after a navigation Next keeps the previous page in the document,
 * hidden, so a locator must say which page's element it means.)
 */
const status = (portal: Page) => portal.getByTestId("package-status");

/** A picture of a page at this point of the story, kept in test-results/. */
// fullPage false: what the window shows, without scrolling.
const picture = (page: Page, name: string, fullPage = true) =>
  page.screenshot({ path: `test-results/pictures/${name}.png`, fullPage });

// NO SCROLLING FOR WHAT MATTERS
//
// The demo runs in a 1280 x 720 window (Playwright's default size, and a
// common projector size). On every screen, the current state and its main
// action must be on screen without scrolling the page. onScreen checks it:
// with the page scrolled to the top, the element's bottom edge is inside
// the window.
async function onScreen(page: Page, target: Locator, what: string) {
  await page.evaluate(() => window.scrollTo(0, 0));
  await expect(target, what).toBeVisible();
  const box = await target.boundingBox();
  const height = page.viewportSize()!.height;
  expect(box, what).not.toBeNull();
  expect(box!.y, `${what}: starts on screen`).toBeGreaterThanOrEqual(0);
  expect(Math.round(box!.y + box!.height), `${what}: ends on screen (${height}px high)`).toBeLessThanOrEqual(height);
}

/** The card of this package's job on the operator page. */
const jobOf = (lab: Page, packageId: string): Locator => lab.locator(`section.job[data-package="${packageId}"]`);

test("store a file, recover it at 1%, and get nothing at 4%", async ({ browser }, testInfo) => {
  // Two people, two contexts.
  const customer = await browser.newContext({ acceptDownloads: true });
  const operator = await browser.newContext({ httpCredentials: { username: "operator", password: OPERATOR_PASSWORD } });
  const portal = await customer.newPage();
  const lab = await operator.newPage();

  // The operator opens their page first, and never reloads it: every job
  // below has to appear by itself (the 3-second refresh).
  await lab.goto(LAB_URL);
  await expect(lab.getByRole("heading", { name: "Lab operator" })).toBeVisible();

  // The only requests the customer's browser makes to the portal's routes,
  // recorded to check at the end that the key was in none of them.
  const sent: string[] = [];
  portal.on("request", (request) => {
    sent.push(request.url() + "\n" + JSON.stringify(request.headers()) + "\n" + (request.postDataBuffer()?.toString("latin1") ?? ""));
  });

  let keyFilePath = "";
  let packageId = "";

  await test.step("the customer encrypts a file in the browser and gets the key file", async () => {
    await portal.goto("/");
    expect(portal.viewportSize()).toEqual({ width: 1280, height: 720 });
    await onScreen(portal, portal.getByLabel("File to store"), "home, empty: the file field");
    await picture(portal, "0a-home-empty", false);
    await portal.getByLabel("File to store").setInputFiles({ name: FILE_NAME, mimeType: "application/octet-stream", buffer: ORIGINAL });

    // The key file is saved by the page itself. A download is an event:
    // start listening BEFORE the click that causes it.
    // Step 1 is done: it folds to one line with the file's name and size.
    await expect(portal.getByRole("button", { name: /Choose a file.*demo-report\.bin.*100 kB/ })).toBeVisible();
    await expect(portal.getByLabel("File to store")).toHaveCount(0);
    await onScreen(portal, portal.getByRole("button", { name: "Encrypt in this browser" }), "home, file chosen: the Encrypt button");
    await picture(portal, "0b-home-file-chosen", false);

    const keyFile = portal.waitForEvent("download");
    await portal.getByRole("button", { name: "Encrypt in this browser" }).click();
    const download = await keyFile;
    expect(download.suggestedFilename()).toBe(`${FILE_NAME}.key.json`);
    keyFilePath = testInfo.outputPath("key.json");
    await download.saveAs(keyFilePath);
  });

  await test.step("the upload is refused until the customer confirms they have the key file", async () => {
    const upload = portal.getByRole("button", { name: "Upload encrypted file", exact: true });
    await expect(upload).toBeDisabled();
    // After encryption, the warning, the checkbox and the Upload button are
    // all on screen; the sizes and the fingerprint are folded away.
    await onScreen(portal, portal.getByLabel(/I have the key file/), "home, encrypted: the key file checkbox");
    await onScreen(portal, upload, "home, encrypted: the Upload button");
    await expect(portal.getByText("Technical details").first()).toBeVisible();
    await expect(portal.getByText("Original size")).toBeHidden();
    await picture(portal, "0c-home-encrypted", false);

    // click, not check: once ticked, step 2 folds and the box is no longer
    // on the page, so check() would wait for a state it can never read.
    await portal.getByLabel(/I have the key file/).click();
    // Step 2 is done: one line, and the Upload button is still there.
    await expect(portal.getByRole("button", { name: /Encrypt it.*Encrypted, key file downloaded/ })).toBeVisible();
    await upload.click();

    await onScreen(portal, portal.getByRole("link", { name: "Follow this file" }), "home, uploaded: the link to follow the file");
    await picture(portal, "0d-home-uploaded", false);
    // The list of files says how many there are.
    await expect(portal.getByRole("heading", { name: /Your files \(\d+\)/ })).toBeVisible();

    await portal.getByRole("link", { name: "Follow this file" }).click();
    await expect(portal).toHaveURL(/\/packages\/[0-9a-f-]{36}$/);
    // textContent, not innerText: the reference is in a folded block, and
    // innerText gives nothing for text that is not displayed.
    packageId = ((await portal.getByTestId("package-id").textContent()) ?? "").trim();
    expect(JSON.parse(await readFile(keyFilePath, "utf8")).package_id).toBe(packageId);
  });

  await test.step("the worker encodes it: the DNA design appears, and the package waits for the lab", async () => {
    await expect(status(portal)).toHaveAttribute("data-status", "awaiting_write");
    await expect(portal.getByTestId("design")).toContainText(">strand_000001");
    await expect(portal.getByTestId("copies-deleted")).toHaveCount(0);
    await onScreen(portal, portal.getByTestId("state-card"), "detail, waiting for the lab: the state card");
    await picture(portal, "1-waiting-for-the-lab");
    await picture(portal, "1-waiting-for-the-lab-window", false);
  });

  await test.step("the operator approves the write, on a page that was never reloaded", async () => {
    const job = jobOf(lab, packageId);
    await expect(job).toContainText("Write this DNA sequence to the vault");
    await onScreen(lab, job.getByRole("button", { name: "Print DNA" }), "operator, write request: the Print button");
    await picture(lab, "2-operator-write-job", false);

    // Preview: the first strands of the design, and nothing is written.
    await job.getByRole("button", { name: "Preview DNA" }).click();
    // The preview opens inside the card, and the buttons stay where they were.
    await expect(job.locator(".preview")).toContainText("not written yet");
    await expect(job.locator(".preview")).toContainText("Strand 1");
    await onScreen(lab, job.getByRole("button", { name: "Print DNA" }), "operator, preview open: the Print button");
    await expect(status(portal)).toHaveAttribute("data-status", "awaiting_write");
    await picture(lab, "2b-operator-preview", false);

    // Print: the page stays, and shows the strands going through.
    await job.getByRole("button", { name: "Print DNA" }).click();
    await expect(job.getByRole("progressbar")).toBeVisible();
    await expect(job).toContainText("Printing strand");
    await picture(lab, "2c-operator-printing", false);

    // The end of the print is said, and stays on record.
    await expect(lab.locator(".done")).toContainText("Printed.", { timeout: 60_000 });
    await expect(lab.locator(".done")).toContainText("strands are now stored as DNA");
    await expect(lab.getByRole("region", { name: "Recent decisions and the vault" })).toContainText("Printed.");
    await expect(lab.getByRole("heading", { name: "Stored as DNA (1)" })).toBeVisible();
    await picture(lab, "2d-operator-printed", false);
  });

  await test.step("the package is vaulted: design purged, platform copies deleted", async () => {
    await expect(status(portal)).toHaveAttribute("data-status", "vaulted", { timeout: 60_000 });
    await expect(portal.getByTestId("copies-deleted")).toBeVisible();
    await expect(portal.getByTestId("design-purged")).toContainText("Deleted from the platform");
    await expect(portal.getByTestId("design")).toHaveCount(0);
    for (const title of ["Converted to DNA", "Written to the vault", "Check passed", "Platform copies deleted", "Stored as DNA"]) {
      await expect(portal.getByTestId("timeline")).toContainText(title);
    }
    await onScreen(portal, portal.getByRole("button", { name: "Ask for the file back" }), "detail, stored: the button to get the file back");
    await picture(portal, "3-vaulted");
    await picture(portal, "3-vaulted-window", false);
  });

  await test.step("recovery at 1%: asked, approved by the operator, repaired", async () => {
    await portal.getByRole("button", { name: /Ask for the file back|Read the DNA again/ }).click();
    await expect(portal.getByText("Waiting for the lab to approve reading")).toBeVisible();

    const job = jobOf(lab, packageId);
    await expect(job).toContainText("Read this DNA");
    await onScreen(lab, job.getByRole("button", { name: "Read DNA" }), "operator, read request: the Read button");
    await job.getByLabel("Errors in this read (%)").fill("1");
    await job.getByRole("button", { name: "Read DNA" }).click();
    await expect(lab.locator(".done")).toHaveText("Read sent to the platform, with 1% errors.");

    const card = portal.getByTestId("recovery-card");
    await expect(card).toContainText("Recovered intact", { timeout: 60_000 });
    await expect(card.getByTestId("error-rate")).toHaveText("1%");
    await expect(card.getByTestId("blocks")).toHaveText("524 of 524 parts repaired");
    // About 1% of 133,620 bytes; the exact count depends on the lab's seed.
    const corrected = Number((await card.getByTestId("corrected-bytes").innerText()).replaceAll(",", ""));
    expect(corrected).toBeGreaterThan(2000);
    await onScreen(portal, card.getByLabel(/key file/), "detail, recovered: the key file field");
    // Asking again is folded to one line while a result is shown.
    await expect(portal.getByRole("button", { name: "Read the DNA again" })).toBeHidden();
    await picture(portal, "4-recovered-at-1-percent");
    await picture(portal, "4-recovered-window", false);
  });

  await test.step("a wrong key file is refused, and the right one still works", async () => {
    const card = portal.getByTestId("recovery-card");
    // The same key file with its key replaced: right package, wrong key.
    const keyFile = JSON.parse(await readFile(keyFilePath, "utf8"));
    const wrong = { ...keyFile, key: randomBytes(32).toString("base64") };
    await card.getByLabel(/key file/).setInputFiles({ name: "wrong.key.json", mimeType: "application/json", buffer: Buffer.from(JSON.stringify(wrong)) });
    await expect(card.getByRole("alert")).toContainText("does not open this file");
    await picture(portal, "5-wrong-key");

    // The platform's copy is gone already; the page still holds the bytes.
    const saved = portal.waitForEvent("download");
    await card.getByLabel(/key file/).setInputFiles(keyFilePath);
    const download = await saved;

    expect(download.suggestedFilename()).toBe(FILE_NAME);
    const recovered = await readFile(await download.path());
    expect(recovered.equals(ORIGINAL), "the decrypted file is the original, byte for byte").toBe(true);
    await expect(card.getByRole("status")).toContainText("Decrypted and downloaded");
    await expect(status(portal)).toHaveAttribute("data-status", "vaulted");
    await picture(portal, "6-decrypted");
  });

  await test.step("recovery at 4% with seed 42: a failure, and nothing to download", async () => {
    await portal.getByText("Need it again?").click();
    await portal.getByRole("button", { name: /Ask for the file back|Read the DNA again/ }).click();
    await expect(portal.getByText("Waiting for the lab to approve reading")).toBeVisible();

    const job = jobOf(lab, packageId);
    await expect(job).toContainText("Read this DNA");
    await job.getByLabel("Errors in this read (%)").fill("4");
    // The seed is out of the way until someone wants the same read again.
    await job.getByText("Replay options").click();
    await job.getByLabel("Seed").fill("42");
    // Typing stops the refresh, and the page says so.
    await expect(lab.locator("#refresh-note")).toHaveText("Paused while you type.");
    await picture(lab, "7-operator-read-job", false);
    await job.getByRole("button", { name: "Read DNA" }).click();
    await expect(lab.locator(".done")).toHaveText("Read sent to the platform, with 4% errors.");

    const card = portal.getByTestId("recovery-card");
    await expect(card).toContainText("This read failed. Your file is still safe.", { timeout: 60_000 });
    await expect(card.getByRole("alert")).toContainText("could not be repaired");
    await expect(card.getByTestId("error-rate")).toHaveText("4%");
    await expect(card.getByTestId("blocks")).toContainText("beyond repair");
    // Said once: by the card, not a second time inside the platform's reason.
    await expect(card.getByText(/nothing was delivered/i)).toHaveCount(1);
    expect((await card.innerText()).match(/nothing was delivered/gi)).toHaveLength(1);

    // Nothing on the page offers a download...
    await expect(card.getByLabel(/key file/)).toHaveCount(0);
    await expect(portal.getByRole("button", { name: /download/i })).toHaveCount(0);
    // ...and asking the route directly gives no bytes either.
    const direct = await portal.request.get(`/api/packages/${packageId}/download`);
    expect(direct.status()).toBe(409);
    expect((await direct.body()).length).toBeLessThan(500);

    // The package is back in the vault, and can be asked for again.
    await expect(status(portal)).toHaveAttribute("data-status", "vaulted");
    await onScreen(portal, portal.getByText("This read failed. Your file is still safe."), "detail, failed read: the title");
    await onScreen(portal, portal.getByTestId("blocks"), "detail, failed read: the numbers");
    await picture(portal, "8-failed-window", false);

    // The timeline: about twenty events by now, the newest first, in a
    // region of bounded height that scrolls by itself and takes the focus.
    const timeline = portal.getByRole("region", { name: "What happened" });
    await expect(portal.getByRole("heading", { name: /What happened \((1[89]|2\d)\)/ })).toBeVisible();
    await expect(timeline.locator("li").first()).toContainText("Recovery failed: nothing delivered");
    expect(await timeline.evaluate((el) => el.scrollHeight > el.clientHeight), "the timeline scrolls inside itself").toBe(true);
    await timeline.focus();
    await expect(timeline).toBeFocused();

    await portal.getByText("Need it again?").click();
    await expect(portal.getByRole("button", { name: "Read the DNA again" })).toBeEnabled();
    await expect(portal.getByTestId("timeline")).toContainText("Recovery failed: nothing delivered");

    // A SMALL WINDOW (under 700px high, or under 900px wide): back to one
    // column and ordinary page scrolling, with no height limits.
    await portal.setViewportSize({ width: 1036, height: 693 });
    expect(await timeline.evaluate((el) => el.scrollHeight > el.clientHeight), "small window: the timeline is not cut").toBe(false);
    const state = await portal.getByTestId("state-card").boundingBox();
    const side = await timeline.boundingBox();
    expect(side!.y, "small window: one column, the timeline under the state card").toBeGreaterThan(state!.y + state!.height - 1);
    await picture(portal, "9-small-window");
    await portal.setViewportSize({ width: 1280, height: 720 });
    await picture(portal, "8-failed-at-4-percent");
  });

  await test.step("the key was in no request the browser made", async () => {
    const key: string = JSON.parse(await readFile(keyFilePath, "utf8")).key;
    const raw = Buffer.from(key, "base64");
    const forms = [key, encodeURIComponent(key), raw.toString("base64url"), raw.toString("hex"), raw.toString("latin1")];
    expect(sent.length).toBeGreaterThan(10);
    for (const request of sent) {
      for (const form of forms) expect(request.includes(form), "a request contains the key").toBe(false);
    }
  });

  await customer.close();
  await operator.close();
});
