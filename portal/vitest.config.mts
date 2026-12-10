import { defineConfig } from "vitest/config";

// The tests here are about bytes and requests, not about rendering, so they
// run in plain Node: it has the same Web Crypto API (crypto.subtle), fetch,
// Request and Response as a browser.
export default defineConfig({
  // Understand the "@/..." import alias declared in tsconfig.json.
  resolve: { tsconfigPaths: true },
  test: {
    environment: "node",
    include: ["src/**/*.test.ts"],
  },
});
