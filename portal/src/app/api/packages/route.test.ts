import { afterEach, describe, expect, it, vi } from "vitest";

import { POST } from "./route";

// What the route handler sent to the API.
type Forwarded = { url: string; headers: Headers; body: Uint8Array };

function fakeApi(respond: () => Response | Promise<Response>) {
  const forwarded: Forwarded[] = [];
  vi.stubGlobal("fetch", async (input: RequestInfo | URL, init?: RequestInit) => {
    const request = new Request(input, init);
    forwarded.push({
      url: request.url,
      headers: request.headers,
      body: new Uint8Array(await request.arrayBuffer()),
    });
    return respond();
  });
  return forwarded;
}

function browserRequest(query: string, headers: Record<string, string> = {}) {
  return new Request("http://portal.test/api/packages" + query, {
    method: "POST",
    headers: { "Content-Type": "application/octet-stream", "X-Content-SHA256": "ab".repeat(32), ...headers },
    body: new TextEncoder().encode("encrypted bytes"),
  });
}

const packageJson = { id: "3f2b8c1e-5d4a-4f6b-9c7d-8e9f0a1b2c3d", status: "uploaded" };

afterEach(() => {
  vi.unstubAllGlobals();
  vi.unstubAllEnvs();
});

describe("POST /api/packages", () => {
  it("adds the customer token on the server and forwards the body unchanged", async () => {
    vi.stubEnv("API_URL", "http://api:8080");
    vi.stubEnv("CUSTOMER_TOKEN", "server-side-token");
    const forwarded = fakeApi(() => Response.json(packageJson, { status: 201 }));

    const response = await POST(browserRequest("?file_name=report.pdf.enc&id=" + packageJson.id));

    expect(response.status).toBe(201);
    expect(await response.json()).toEqual(packageJson);
    const [call] = forwarded;
    expect(call.url).toBe("http://api:8080/packages?file_name=report.pdf.enc&id=" + packageJson.id);
    expect(call.headers.get("authorization")).toBe("Bearer server-side-token");
    expect(call.headers.get("x-content-sha256")).toBe("ab".repeat(32));
    expect(call.headers.get("content-type")).toBe("application/octet-stream");
    expect(new TextDecoder().decode(call.body)).toBe("encrypted bytes");
  });

  it("never sends the token back to the browser", async () => {
    vi.stubEnv("API_URL", "http://api:8080");
    vi.stubEnv("CUSTOMER_TOKEN", "server-side-token");
    fakeApi(() => Response.json(packageJson, { status: 201, headers: { "X-Echo": "server-side-token" } }));

    const response = await POST(browserRequest("?file_name=a.enc"));

    const everything = JSON.stringify(Object.fromEntries(response.headers)) + (await response.text());
    expect(everything).not.toContain("server-side-token");
  });

  it("ignores credentials and extra parameters sent by the browser", async () => {
    vi.stubEnv("API_URL", "http://api:8080");
    vi.stubEnv("CUSTOMER_TOKEN", "server-side-token");
    const forwarded = fakeApi(() => Response.json(packageJson, { status: 201 }));

    await POST(
      browserRequest("?file_name=a.enc&owner=someone-else", { Authorization: "Bearer forged", Cookie: "session=1" }),
    );

    const [call] = forwarded;
    expect(call.headers.get("authorization")).toBe("Bearer server-side-token");
    expect(call.headers.get("cookie")).toBeNull();
    expect(new URL(call.url).searchParams.has("owner")).toBe(false);
  });

  it("passes the platform's refusals on as they are", async () => {
    vi.stubEnv("API_URL", "http://api:8080");
    vi.stubEnv("CUSTOMER_TOKEN", "server-side-token");
    const refusal = { error: { code: "checksum_mismatch", message: "The SHA-256 of the body differs." } };
    fakeApi(() => Response.json(refusal, { status: 422 }));

    const response = await POST(browserRequest("?file_name=a.enc"));

    expect(response.status).toBe(422);
    expect(await response.json()).toEqual(refusal);
  });

  it("answers 502 when the platform cannot be reached", async () => {
    vi.stubEnv("API_URL", "http://api:8080");
    vi.stubEnv("CUSTOMER_TOKEN", "server-side-token");
    fakeApi(() => Promise.reject(new TypeError("fetch failed")));

    const response = await POST(browserRequest("?file_name=a.enc"));

    expect(response.status).toBe(502);
    expect((await response.json()).error.code).toBe("internal");
  });

  it("answers 500 without calling anything when it is not configured", async () => {
    vi.stubEnv("API_URL", "");
    vi.stubEnv("CUSTOMER_TOKEN", "");
    const forwarded = fakeApi(() => Response.json(packageJson, { status: 201 }));

    const response = await POST(browserRequest("?file_name=a.enc"));

    expect(response.status).toBe(500);
    expect(forwarded.length).toBe(0);
  });
});
