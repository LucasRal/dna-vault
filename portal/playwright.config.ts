import { defineConfig } from "@playwright/test";

// The browser test of the whole demo (e2e/demo.spec.ts). It needs the stack
// to be running: `make e2e-ui` starts it, sets the addresses below, runs
// this, and takes the stack down again.
export default defineConfig({
  testDir: "e2e",
  // One long story, told once, in order: no parallel runs and no retries. A
  // retry would start a second upload on a stack that already has one.
  fullyParallel: false,
  workers: 1,
  retries: 0,
  // Whole test: several steps wait for a worker or for the lab.
  timeout: 180_000,
  // One assertion: `expect(...)` keeps trying for this long before failing.
  expect: { timeout: 30_000 },
  reporter: [["list"]],
  outputDir: "test-results",
  use: {
    baseURL: process.env.PORTAL_URL ?? "http://127.0.0.1:3000",
    // Kept only when the test fails: a recording to step through, with the
    // page as it was at each action.
    trace: "retain-on-failure",
    screenshot: "only-on-failure",
  },
});
