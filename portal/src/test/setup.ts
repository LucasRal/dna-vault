// Runs before every test file.
//
// jsdom brings its own `crypto` with random numbers only: no crypto.subtle.
// The component tests decrypt for real, so they get Node's Web Crypto, the
// same API a browser has.
import { webcrypto } from "node:crypto";

if (!globalThis.crypto?.subtle) {
  Object.defineProperty(globalThis, "crypto", { value: webcrypto, configurable: true });
}
