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
const picture = (page: Page, name: string) =>
  page.screenshot({ path: `test-results/pictures/${name}.png`, fullPage: true });

/** The card of this package's job on the operator page. */
const jobOf = (lab: Page, packageId: string): Locator => lab.locator("section.job", { hasText: packageId });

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
    await portal.getByLabel("File to store").setInputFiles({ name: FILE_NAME, mimeType: "application/octet-stream", buffer: ORIGINAL });

    // The key file is saved by the page itself. A download is an event:
    // start listening BEFORE the click that causes it.
    const keyFile = portal.waitForEvent("download");
    await portal.getByRole("button", { name: "Encrypt in this browser" }).click();
    const download = await keyFile;
    expect(download.suggestedFilename()).toBe(`${FILE_NAME}.key.json`);
    keyFilePath = testInfo.outputPath("key.json");
    await download.saveAs(keyFilePath);
  });

  await test.step("the upload is refused until the customer confirms they have the key file", async () => {
    const upload = portal.getByRole("button", { name: "Upload", exact: true });
    await expect(upload).toBeDisabled();
    await portal.getByLabel(/I have the key file/).check();
    await upload.click();

    await portal.getByRole("link", { name: "Follow this package" }).click();
    await expect(portal).toHaveURL(/\/packages\/[0-9a-f-]{36}$/);
    packageId = (await portal.getByTestId("package-id").innerText()).trim();
    expect(JSON.parse(await readFile(keyFilePath, "utf8")).package_id).toBe(packageId);
  });

  await test.step("the worker encodes it: the DNA design appears, and the package waits for the lab", async () => {
    await expect(status(portal)).toHaveAttribute("data-status", "awaiting_write");
    await expect(portal.getByTestId("design")).toContainText(">strand_000001");
    await expect(portal.getByTestId("copies-deleted")).toHaveCount(0);
    await picture(portal, "1-waiting-for-the-lab");
  });

  await test.step("the operator approves the write, on a page that was never reloaded", async () => {
    const job = jobOf(lab, packageId);
    await expect(job).toContainText("Write a sequence to the vault");
    await picture(lab, "2-operator-write-job");

    // Preview: the first strands of the design, and nothing is written.
    await job.getByRole("button", { name: "Preview" }).click();
    await expect(lab.locator("#preview")).toContainText("Not written yet");
    await expect(lab.locator("#preview")).toContainText(">strand_000001");
    await expect(status(portal)).toHaveAttribute("data-status", "awaiting_write");
    await picture(lab, "2b-operator-preview");

    // Print: the page stays, and shows the strands going through.
    await job.getByRole("button", { name: "Print" }).click();
    await expect(job.getByRole("progressbar")).toBeVisible();
    await expect(job).toContainText("Printing strand");
    await picture(lab, "2c-operator-printing");
  });

  await test.step("the package is vaulted: design purged, platform copies deleted", async () => {
    await expect(status(portal)).toHaveAttribute("data-status", "vaulted", { timeout: 60_000 });
    await expect(portal.getByTestId("copies-deleted")).toBeVisible();
    await expect(portal.getByTestId("design-purged")).toContainText("Design purged");
    await expect(portal.getByTestId("design")).toHaveCount(0);
    for (const title of ["Encoded as DNA", "Written to the vault", "Read-back verified", "Platform copies deleted", "Vaulted"]) {
      await expect(portal.getByTestId("timeline")).toContainText(title);
    }
    await picture(portal, "3-vaulted");
  });

  await test.step("recovery at 1%: asked, approved by the operator, repaired", async () => {
    await portal.getByRole("button", { name: "Request recovery" }).click();
    await expect(portal.getByText("Waiting for lab approval")).toBeVisible();

    const job = jobOf(lab, packageId);
    await expect(job).toContainText("Read a sequence back");
    await job.getByLabel("Read errors (%)").fill("1");
    await job.getByRole("button", { name: "Approve" }).click();

    const card = portal.getByTestId("recovery-card");
    await expect(card).toContainText("Recovered intact", { timeout: 60_000 });
    await expect(card.getByTestId("error-rate")).toHaveText("1%");
    await expect(card.getByTestId("blocks")).toHaveText("524 of 524 repaired");
    // About 1% of 133,620 bytes; the exact count depends on the lab's seed.
    const corrected = Number((await card.getByTestId("corrected-bytes").innerText()).replaceAll(",", ""));
    expect(corrected).toBeGreaterThan(2000);
    await picture(portal, "4-recovered-at-1-percent");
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
    await expect(card.getByRole("status")).toContainText("Decrypted and saved");
    await expect(status(portal)).toHaveAttribute("data-status", "vaulted");
    await picture(portal, "6-decrypted");
  });

  await test.step("recovery at 4% with seed 42: a failure, and nothing to download", async () => {
    await portal.getByRole("button", { name: "Request recovery" }).click();
    await expect(portal.getByText("Waiting for lab approval")).toBeVisible();

    const job = jobOf(lab, packageId);
    await expect(job).toContainText("Read a sequence back");
    await job.getByLabel("Read errors (%)").fill("4");
    await job.getByLabel("Seed").fill("42");
    await picture(lab, "7-operator-read-job");
    await job.getByRole("button", { name: "Approve" }).click();

    const card = portal.getByTestId("recovery-card");
    await expect(card).toContainText("Recovery failed", { timeout: 60_000 });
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
    await expect(portal.getByRole("button", { name: "Request recovery" })).toBeEnabled();
    await expect(portal.getByTestId("timeline")).toContainText("Recovery failed: nothing delivered");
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
