import { defineConfig } from "vitest/config";

// Most tests here are about bytes and requests, not about rendering, so they
// run in plain Node: it has the same Web Crypto API (crypto.subtle), fetch,
// Request and Response as a browser.
//
// The few component tests (*.test.tsx) need a page to render into. They ask
// for one with a first-line comment, `// @vitest-environment jsdom`: jsdom is
// a browser's DOM written in JavaScript, without a real browser.
export default defineConfig({
  // Understand the "@/..." import alias declared in tsconfig.json.
  resolve: { tsconfigPaths: true },
  // tsconfig.json says jsx: "preserve" (Next compiles JSX itself). Here
  // nothing comes after, so JSX is compiled by the test runner.
  oxc: { jsx: { runtime: "automatic" } },
  test: {
    environment: "node",
    include: ["src/**/*.test.{ts,tsx}"],
    setupFiles: ["src/test/setup.ts"],
  },
});
