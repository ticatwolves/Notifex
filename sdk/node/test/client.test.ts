import { createServer, type IncomingMessage } from "node:http";
import { inspect } from "node:util";
import type { AddressInfo } from "node:net";
import { afterEach, describe, expect, it } from "vitest";
import { Notifex, NotifexConfigError, NotifexError, NotifexNetworkError, VERSION, type NotifexOptions, type TriggerInput } from "../src/index.js";
import { uuidv7 } from "../src/uuid.js";

// Built from repeats so it is never key-shaped.
const KEY = `nfx_dev_${"a".repeat(12)}_${"b".repeat(49)}`;
const SECRET = "b".repeat(49);
const UUID_V7 = /^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;

interface Sent { url: string; method: string; headers: Headers; body: unknown }
type Step = Response | Error | (() => Response);

/** A fetch that answers with the next step in turn and records each request. */
function fakeFetch(steps: Step[]) {
  const sent: Sent[] = [];
  const f = (async (input: string | URL | Request, init?: RequestInit) => {
    sent.push({ url: String(input), method: init?.method ?? "GET", headers: new Headers(init?.headers), body: init?.body ? JSON.parse(String(init.body)) : undefined });
    const step = steps[sent.length - 1];
    if (!step) throw new Error(`unexpected request ${sent.length}`);
    if (step instanceof Error) throw step;
    return typeof step === "function" ? step() : step.clone();
  }) as typeof fetch;
  return { f, sent };
}

const json = (status: number, body: unknown, headers: Record<string, string> = {}) =>
  new Response(JSON.stringify(body), { status, headers: { "content-type": "application/json", ...headers } });
const apiError = (status: number, code: string, headers: Record<string, string> = {}) =>
  json(status, { error: { code, message: "m", request_id: "req_1" } }, headers);
const netError = (code: string) => Object.assign(new TypeError("fetch failed"), { cause: Object.assign(new Error(code), { code }) });

const ACCEPTED = {
  run_id: "run_1", status: "accepted",
  notifications: [
    { id: "ntf_1", channel: "email", recipient_ref: "u1", status: "queued" },
    { id: "ntf_2", channel: "sms", recipient_ref: "u1", status: "failed", error: { code: "platform_sms_daily_limit", message: "limit", retry_after: "2026-12-15T00:00:00Z" } },
  ],
};
const NOTIFICATION = {
  id: "ntf_9", run_id: "run_1", channel: "email", status: "queued", recipient_masked: "a***@e***.com", recipient_ref: "u1", attempt: 0,
  payload_expired: false, replay_of: "ntf_1", terminal_at: null, created_at: "2026-12-14T00:00:00Z", events: [{ type: "accepted", at: "2026-12-14T00:00:00Z", detail: { provider: "ses" } }],
};

function client(steps: Step[], opts: NotifexOptions = {}) {
  const { f, sent } = fakeFetch(steps);
  const slept: number[] = [];
  const c = new Notifex({ apiKey: KEY, baseUrl: "https://api.example.com", fetch: f, sleep: async (ms) => { slept.push(ms); return true; }, ...opts });
  return { c, sent, slept };
}

const trig = (): TriggerInput => ({ workflow: "order", recipients: [{ id: "u1", email: "a@example.com", phone: "+919876543210" }], payload: { id: "A1" } });

const saved = { key: process.env["NOTIFEX_API_KEY"], url: process.env["NOTIFEX_API_URL"] };
afterEach(() => {
  for (const [k, v] of [["NOTIFEX_API_KEY", saved.key], ["NOTIFEX_API_URL", saved.url]] as const) {
    if (v === undefined) delete process.env[k];
    else process.env[k] = v;
  }
});

describe("configuration", () => {
  it.each([
    ["https", "https://api.example.com/", true],
    ["path prefix", "https://example.com/notifex", true],
    ["http localhost", "http://localhost:8080", true],
    ["http 127.0.0.1", "http://127.0.0.1:8080", true],
    ["http ::1", "http://[::1]:8080", true],
    ["http remote", "http://api.example.com", false],
    ["http lookalike", "http://localhost.evil.test", false],
    ["other scheme", "ftp://api.example.com", false],
    ["relative", "api.example.com", false],
    ["credentials", "https://u:p@api.example.com", false],
    ["query", "https://api.example.com?x=1", false],
    ["fragment", "https://api.example.com#x", false],
  ])("%s", (_, url, ok) => {
    const make = () => new Notifex({ apiKey: "k", baseUrl: url });
    if (ok) expect(make).not.toThrow();
    else expect(make).toThrow(NotifexConfigError);
  });
  it("needs a key and a URL; reads the environment; options win", () => {
    delete process.env["NOTIFEX_API_KEY"];
    delete process.env["NOTIFEX_API_URL"];
    expect(() => new Notifex({ baseUrl: "https://api.example.com" })).toThrow(NotifexConfigError);
    expect(() => new Notifex({ apiKey: "  ", baseUrl: "https://api.example.com" })).toThrow(NotifexConfigError);
    expect(() => new Notifex({ apiKey: "k" })).toThrow(NotifexConfigError);
    process.env["NOTIFEX_API_KEY"] = "from-env";
    process.env["NOTIFEX_API_URL"] = "https://env.example.com";
    expect(String(new Notifex())).toContain("https://env.example.com");
  });
});

describe("the key is never shown", () => {
  it("in string forms of the client", () => {
    const c = new Notifex({ apiKey: KEY, baseUrl: "https://api.example.com" });
    for (const s of [String(c), `${c}`, inspect(c), inspect(c, { showHidden: true, depth: 5 }), JSON.stringify({ c }), Object.keys(c).join()]) {
      expect(s).not.toContain(SECRET);
    }
  });
  it("in errors", async () => {
    const { c } = client([apiError(401, "unauthenticated")]);
    const e1 = await c.whoami().catch((e: unknown) => e);
    const { c: c2 } = client([netError("ECONNRESET")], { retry: { maxAttempts: 1 } });
    const e2 = await c2.trigger(trig()).catch((e: unknown) => e);
    for (const e of [e1, e2]) expect(inspect(e, { depth: 5 })).not.toContain(SECRET);
  });
});

describe("trigger", () => {
  it("sends the request and maps the result", async () => {
    const { c, sent } = client([json(202, ACCEPTED)]);
    const at = new Date("2026-12-15T10:00:00Z");
    const res = await c.trigger({ ...trig(), channels: ["email", "sms"], scheduleAt: at, context: { trace: "t1" },
      recipients: [{ id: "u1", email: "a@example.com", phone: "+919876543210", pushTokens: ["tok"] }] });
    const r = sent[0]!;
    expect(r.method).toBe("POST");
    expect(r.url).toBe("https://api.example.com/v1/trigger");
    expect(r.headers.get("authorization")).toBe(`Bearer ${KEY}`);
    expect(r.headers.get("notifex-client")).toBe(`sdk:node/${VERSION}`);
    expect(r.headers.get("content-type")).toBe("application/json");
    expect(r.headers.get("idempotency-key")).toMatch(UUID_V7);
    expect(r.headers.get("idempotency-key")).toBe(res.idempotencyKey);
    expect(r.body).toEqual({
      workflow: "order", payload: { id: "A1" }, context: { trace: "t1" }, channels: ["email", "sms"], schedule_at: "2026-12-15T10:00:00.000Z",
      recipients: [{ id: "u1", email: "a@example.com", phone: "+919876543210", push_tokens: ["tok"] }],
    });
    expect(res.runId).toBe("run_1");
    expect(res.notifications).toHaveLength(2);
    const rej = res.rejected();
    expect(rej).toHaveLength(1);
    expect(rej[0]!.error?.code).toBe("platform_sms_daily_limit");
    expect(rej[0]!.error?.retryAt).toEqual(new Date("2026-12-15T00:00:00Z"));
  });
  it("uses the caller's key as given", async () => {
    const { c, sent } = client([json(202, ACCEPTED)]);
    const res = await c.trigger({ ...trig(), idempotencyKey: "order-A1-attempt" });
    expect(sent[0]!.headers.get("idempotency-key")).toBe("order-A1-attempt");
    expect(res.idempotencyKey).toBe("order-A1-attempt");
  });
  it("validates input before any request", async () => {
    const { c, sent } = client([]);
    for (const p of [
      c.trigger({ workflow: "", recipients: [{ email: "a@example.com" }] }),
      c.trigger({ workflow: "order", recipients: [] }),
      c.getRun(""), c.cancelRun(""), c.getNotification(""), c.replayNotification(""), c.getWorkflow(""),
    ]) await expect(p).rejects.toBeInstanceOf(NotifexConfigError);
    expect(sent).toHaveLength(0);
  });
});

describe("retries", () => {
  it("keep one idempotency key, with bounded jittered backoff", async () => {
    const { c, sent, slept } = client([apiError(503, "unavailable"), apiError(502, "internal"), json(202, ACCEPTED)]);
    const res = await c.trigger(trig());
    expect(sent).toHaveLength(3);
    expect(new Set(sent.map((s) => s.headers.get("idempotency-key")))).toEqual(new Set([res.idempotencyKey]));
    expect(slept).toHaveLength(2);
    slept.forEach((ms, i) => { expect(ms).toBeGreaterThanOrEqual(0); expect(ms).toBeLessThan(200 * 2 ** i); });
  });
  it("wait out a short Retry-After and return a long one", async () => {
    let t = client([apiError(429, "rate_limited", { "retry-after": "2" }), json(202, ACCEPTED)]);
    await t.c.trigger(trig());
    expect(t.slept).toEqual([2000]);

    t = client([apiError(429, "rate_limited", { "retry-after": "60" })]);
    const e = (await t.c.trigger(trig()).catch((x: unknown) => x)) as NotifexError;
    expect(e).toBeInstanceOf(NotifexError);
    expect(e.retryAfterMs).toBe(60_000);
    expect(t.slept).toEqual([]);

    // A per-notification limit resetting far ahead isn't slept on.
    t = client([json(429, { error: { code: "platform_sms_daily_limit", message: "m", retry_after: "2099-01-01T00:00:00Z" } })]);
    const e2 = (await t.c.trigger(trig()).catch((x: unknown) => x)) as NotifexError;
    expect(e2.retryAt).toEqual(new Date("2099-01-01T00:00:00Z"));
    expect(t.sent).toHaveLength(1);

    t = client([apiError(503, "unavailable", { "retry-after": "10" })], { retry: { maxRetryAfterMs: 5000 } });
    await expect(t.c.whoami()).rejects.toBeInstanceOf(NotifexError);
    expect(t.sent).toHaveLength(1);
  });
  it.each([[400, "validation_failed"], [401, "unauthenticated"], [403, "workflow_not_exposed"], [404, "workflow_not_found"],
    [409, "idempotency_conflict"], [409, "workflow_not_active"]])("never retry %i %s", async (status, code) => {
    const { c, sent } = client([apiError(status, code)]);
    const e = (await c.trigger(trig()).catch((x: unknown) => x)) as NotifexError;
    expect(e).toBeInstanceOf(NotifexError);
    expect([e.status, e.code, e.requestId]).toEqual([status, code, "req_1"]);
    expect(sent).toHaveLength(1);
  });
  it("stop after maxAttempts", async () => {
    let t = client([apiError(503, "unavailable"), apiError(503, "unavailable"), apiError(503, "unavailable")]);
    await expect(t.c.trigger(trig())).rejects.toMatchObject({ status: 503 });
    expect(t.sent).toHaveLength(3);
    t = client([apiError(503, "unavailable")], { retry: { maxAttempts: 1 } });
    await expect(t.c.trigger(trig())).rejects.toBeInstanceOf(NotifexError);
    expect(t.sent).toHaveLength(1);
  });
  it("retry network errors for trigger", async () => {
    for (const code of ["ECONNREFUSED", "ECONNRESET"]) {
      const { c, sent } = client([netError(code), json(202, ACCEPTED)]);
      await c.trigger(trig());
      expect(sent).toHaveLength(2);
    }
  });
  it("replay only when provably unsent", async () => {
    let t = client([apiError(503, "unavailable")]);
    await expect(t.c.replayNotification("ntf_1")).rejects.toMatchObject({ status: 503 });
    expect(t.sent).toHaveLength(1);
    t = client([apiError(429, "rate_limited", { "retry-after": "1" }), json(202, NOTIFICATION)]);
    expect((await t.c.replayNotification("ntf_1")).replayOf).toBe("ntf_1");
    expect(t.sent[0]!.headers.get("idempotency-key")).toBeNull();
    t = client([netError("ECONNREFUSED"), json(202, NOTIFICATION)]);
    await t.c.replayNotification("ntf_1");
    expect(t.sent).toHaveLength(2);
    t = client([netError("ECONNRESET")]);
    await expect(t.c.replayNotification("ntf_1")).rejects.toBeInstanceOf(NotifexNetworkError);
    expect(t.sent).toHaveLength(1);
  });
  it("stop when the caller aborts", async () => {
    const ac = new AbortController();
    const { f, sent } = fakeFetch([apiError(503, "unavailable"), apiError(503, "unavailable")]);
    const c = new Notifex({ apiKey: KEY, baseUrl: "https://api.example.com", fetch: f, sleep: async () => { ac.abort(); return false; } });
    await expect(c.trigger(trig(), { signal: ac.signal })).rejects.toBeInstanceOf(NotifexNetworkError);
    expect(sent).toHaveLength(1);
    await expect(c.whoami({ signal: ac.signal })).rejects.toBeInstanceOf(NotifexNetworkError);
    expect(sent).toHaveLength(1);
  });
});

describe("reads", () => {
  it("map responses and encode queries", async () => {
    const run = { id: "run_1", workflow: "order", status: "completed", source: "sdk:node", created_at: "2026-12-14T00:00:00Z", schedule_at: null,
      terminal_at: "2026-12-14T00:01:00Z", counts: { total: 1, pending: 0, sent: 0, delivered: 1, failed: 0, canceled: 0, other: 0 },
      notifications: [{ id: "ntf_1", channel: "email", status: "delivered" }] };
    const list = { data: [{ ...run, environment: "prod", notifications: undefined }], next_cursor: "run_0" };
    const wf = { key: "order", name: "Order", status: "active", payload_schema: { type: "object" }, channels: ["email"], exposed_to_terraform: false };
    const who = { tenant_id: "ten_1", application_id: "app_1", environment_id: "env_1", environment: "prod", api_key_id: "key_1", api_key_prefix: "a".repeat(12), scopes: [] };
    const { c, sent } = client([json(200, run), json(200, list), json(200, wf), json(200, NOTIFICATION), json(200, who), json(200, run)]);
    const r = await c.getRun("run_1");
    expect(r.counts?.delivered).toBe(1);
    expect(r.terminalAt).toEqual(new Date("2026-12-14T00:01:00Z"));
    expect(r.scheduleAt).toBeUndefined();
    const page = await c.listRuns({ workflow: "order", status: "completed", from: new Date("2026-11-01T00:00:00Z"), limit: 10, after: "run_9" });
    expect(page.nextCursor).toBe("run_0");
    expect(page.runs[0]!.environment).toBe("prod");
    expect(new URL(sent[1]!.url).search).toBe("?workflow=order&status=completed&from=2026-11-01T00%3A00%3A00.000Z&limit=10&after=run_9");
    expect((await c.getWorkflow("order")).payloadSchema).toEqual({ type: "object" });
    const n = await c.getNotification("ntf_9");
    expect(n.events[0]!.detail).toEqual({ provider: "ses" });
    expect((await c.whoami()).environment).toBe("prod");
    await c.cancelRun("run_1");
    expect(sent.map((s) => `${s.method} ${new URL(s.url).pathname}`)).toEqual([
      "GET /v1/runs/run_1", "GET /v1/runs", "GET /v1/workflows/order", "GET /v1/notifications/ntf_9", "GET /v1/whoami", "POST /v1/runs/run_1/cancel"]);
  });
});

describe("against a real HTTP server", () => {
  it("escapes ids into one path segment and keeps a base path", async () => {
    const seen: string[] = [];
    const srv = createServer((req: IncomingMessage, res) => {
      seen.push(req.url ?? "");
      res.writeHead(404, { "content-type": "application/json" }).end(JSON.stringify({ error: { code: "not_found", message: "m" } }));
    });
    await new Promise<void>((r) => srv.listen(0, "127.0.0.1", r));
    try {
      const { port } = srv.address() as AddressInfo;
      const c = new Notifex({ apiKey: KEY, baseUrl: `http://127.0.0.1:${port}/notifex/` });
      await expect(c.getRun("../admin?x=1")).rejects.toMatchObject({ status: 404, code: "not_found" });
      expect(seen).toEqual(["/notifex/v1/runs/..%2Fadmin%3Fx%3D1"]);
    } finally {
      srv.close();
    }
  });
});

describe("uuidv7", () => {
  it("is well-formed, unique and time-ordered", () => {
    const ids = Array.from({ length: 1000 }, () => uuidv7());
    for (const u of ids) expect(u).toMatch(UUID_V7);
    expect(new Set(ids).size).toBe(ids.length);
    expect(uuidv7(1000) < uuidv7(2000)).toBe(true);
  });
});
