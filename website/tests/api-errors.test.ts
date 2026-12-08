import { afterEach, expect, test } from "bun:test";
import { RequestError, SessionExpiredError, getAgentPAT, getRawConfig, sessionEvents } from "../src/lib/api";

const realFetch = globalThis.fetch;

afterEach(() => {
  globalThis.fetch = realFetch;
});

function stubFetch(body: string, init: ResponseInit) {
  globalThis.fetch = (async () => new Response(body, init)) as typeof fetch;
}

test("a plain-text 404 is a RequestError with the status, not a JSON parse error", async () => {
  // The mux answers an unknown route with the Go text "404 page not found".
  // Parsing that as JSON used to throw first, so callers that treat a 404 as
  // "this feature is off" never saw the status.
  stubFetch("404 page not found\n", { status: 404, headers: { "Content-Type": "text/plain" } });
  const failure = await getAgentPAT().catch((err: unknown) => err);
  expect(failure).toBeInstanceOf(RequestError);
  expect((failure as RequestError).status).toBe(404);
  expect((failure as Error).message).not.toContain("Unexpected non-whitespace");
  expect((failure as Error).message).toBe("Not found");
});

test("a non-JSON failure never shows the raw body as its message", async () => {
  stubFetch("<html>upstream exploded</html>", { status: 502, headers: { "Content-Type": "text/html" } });
  const failure = await getAgentPAT().catch((err: unknown) => err);
  expect(failure).toBeInstanceOf(RequestError);
  expect((failure as RequestError).status).toBe(502);
  expect((failure as Error).message).toBe("Request failed");
});

// No page checks for an expired session: the request that finds out tells the
// app, which returns to sign-in. Both the shared request path and a route read
// outside it must announce it.
test("a 401 announces the expired session once, whichever request found it", async () => {
  let announced = 0;
  const count = () => announced++;
  sessionEvents.addEventListener("expired", count);
  try {
    stubFetch(JSON.stringify({ title: "Not authenticated" }), { status: 401 });
    expect(await getAgentPAT().catch((err: unknown) => err)).toBeInstanceOf(SessionExpiredError);
    expect(announced).toBe(1);
    expect(await getRawConfig().catch((err: unknown) => err)).toBeInstanceOf(SessionExpiredError);
    expect(announced).toBe(2);
  } finally {
    sessionEvents.removeEventListener("expired", count);
  }
});
