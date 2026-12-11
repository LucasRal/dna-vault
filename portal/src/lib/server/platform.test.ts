import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { forward } from "./platform";

const ID = "3f2b8c1e-5d4a-4f6b-9c7d-8e9f0a1b2c3d";

describe("forward", () => {
  let sent: Request[];

  beforeEach(() => {
    sent = [];
    vi.stubEnv("API_URL", "http://api:8080");
    vi.stubEnv("CUSTOMER_TOKEN", "server-side-token");
    vi.stubGlobal("fetch", async (input: RequestInfo | URL, init?: RequestInit) => {
      sent.push(new Request(input, init));
      return new Response('{"ok":true}', {
        status: 200,
        headers: { "Content-Type": "application/json", "X-Content-SHA256": "ab".repeat(32), "Set-Cookie": "a=b", Server: "x" },
      });
    });
  });
  afterEach(() => {
    vi.unstubAllEnvs();
    vi.unstubAllGlobals();
  });

  const browser = (url: string, init?: RequestInit) =>
    new Request(url, { headers: { Authorization: "Bearer forged", Cookie: "session=1" }, ...init });

  it("adds the token on the server and drops what the browser sent", async () => {
    await forward(browser(`http://portal/api/packages/${ID}`), { path: `/packages/${ID}` });

    expect(sent).toHaveLength(1);
    expect(sent[0].url).toBe(`http://api:8080/packages/${ID}`);
    expect(sent[0].method).toBe("GET");
    expect(sent[0].headers.get("Authorization")).toBe("Bearer server-side-token");
    expect(sent[0].headers.get("Cookie")).toBeNull();
  });

  it("copies only the query parameters it was told to", async () => {
    await forward(browser(`http://portal/api/x?strands=8&owner=someone`), { path: `/packages/${ID}/design-preview`, query: ["strands"] });

    expect(new URL(sent[0].url).search).toBe("?strands=8");
  });

  it("refuses an id that is not a UUID without calling the platform", async () => {
    for (const id of ["nope", "../lab/jobs/claim", ID.toUpperCase(), `${ID}/../x`]) {
      const response = await forward(browser("http://portal/api/x"), { id, path: (safe) => `/packages/${safe}` });
      expect(response.status, id).toBe(400);
    }
    expect(sent).toHaveLength(0);
  });

  it("passes the answer on with only the headers the browser has a use for, never cached", async () => {
    const response = await forward(browser("http://portal/api/x"), { id: ID, path: (id) => `/packages/${id}/download` });

    expect(response.status).toBe(200);
    expect(await response.text()).toBe('{"ok":true}');
    expect(response.headers.get("X-Content-SHA256")).toBe("ab".repeat(32));
    expect(response.headers.get("Cache-Control")).toBe("no-store");
    expect(response.headers.get("Set-Cookie")).toBeNull();
    expect(response.headers.get("Server")).toBeNull();
  });

  it("never lets the token out, even when the platform is down", async () => {
    vi.stubGlobal("fetch", async () => {
      throw new Error("connect ECONNREFUSED, token server-side-token");
    });
    const quiet = vi.spyOn(console, "error").mockImplementation(() => {});

    const response = await forward(browser("http://portal/api/x"), { path: "/packages" });

    expect(response.status).toBe(502);
    expect(await response.text()).not.toContain("server-side-token");
    quiet.mockRestore();
  });

  it("answers 500 when the portal has no token to add", async () => {
    vi.stubEnv("CUSTOMER_TOKEN", "");
    const quiet = vi.spyOn(console, "error").mockImplementation(() => {});

    const response = await forward(browser("http://portal/api/x"), { path: "/packages" });

    expect(response.status).toBe(500);
    expect(sent).toHaveLength(0);
    quiet.mockRestore();
  });
});
