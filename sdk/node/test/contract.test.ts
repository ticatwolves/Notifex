import { readFileSync } from "node:fs";
import { Ajv2020 } from "ajv/dist/2020.js";
import addFormats from "ajv-formats";
import { parse } from "yaml";
import { describe, expect, it } from "vitest";
import { Notifex } from "../src/index.js";

// The contract test (ADR-018 §4): every request the SDK sends, and every
// fixture it parses, must conform to api/openapi.yaml. OpenAPI 3.1 schemas
// are JSON Schema 2020-12, so Ajv validates them against the spec itself.

interface Param { name: string; in: string; required?: boolean; schema: object }
interface Op { parameters?: (Param | { $ref: string })[]; requestBody?: { content: { "application/json": { schema: object } } }; responses: Record<string, { content?: { "application/json": { schema: object } } } | { $ref: string }> }
type PathItem = Record<string, Op> & { parameters?: (Param | { $ref: string })[] };
interface Spec { paths: Record<string, PathItem>; components: { parameters: Record<string, Param>; responses: Record<string, { content?: { "application/json": { schema: object } } }> } }

const spec = parse(readFileSync(new URL("../../../api/openapi.yaml", import.meta.url), "utf8")) as Spec;
const ajv = new Ajv2020({ strict: false, allErrors: true });
(addFormats as unknown as (a: Ajv2020) => void)(ajv);
ajv.addSchema({ $id: "spec", ...spec } as object);

const deref = <T>(x: T | { $ref: string }): T => {
  if (x && typeof x === "object" && "$ref" in x) {
    const [, kind, name] = (x as { $ref: string }).$ref.match(/#\/components\/(\w+)\/(.+)$/)!;
    return (spec.components as unknown as Record<string, Record<string, T>>)[kind!]![name!]!;
  }
  return x as T;
};

/** Rewrites local refs so a schema compiles against the "spec" document. */
const rooted = (schema: object): object => JSON.parse(JSON.stringify(schema).replaceAll('"#/components/', '"spec#/components/'));

function check(schema: object, value: unknown, what: string): void {
  const validate = ajv.compile(rooted(schema));
  if (!validate(value)) throw new Error(`${what}: ${ajv.errorsText(validate.errors)} in ${JSON.stringify(value)}`);
}

/** The spec operation for a concrete method and path. */
function operation(method: string, path: string): { op: Op; item: PathItem; params: Record<string, string> } {
  for (const [tmpl, item] of Object.entries(spec.paths)) {
    const names: string[] = [];
    const re = new RegExp(`^${tmpl.replace(/\{(\w+)\}/g, (_, n: string) => { names.push(n); return "([^/]+)"; })}$`);
    const m = path.match(re);
    const op = item[method.toLowerCase()];
    if (m && op) return { op, item, params: Object.fromEntries(names.map((n, i) => [n, decodeURIComponent(m[i + 1]!)])) };
  }
  throw new Error(`no spec operation for ${method} ${path}`);
}

const fixtures: Record<string, [number, unknown]> = {
  "GET /v1/whoami": [200, { tenant_id: "ten_0000000000000000000001", application_id: "app_0000000000000000000001", environment_id: "env_0000000000000000000001", environment: "prod", api_key_id: "key_0000000000000000000001", api_key_prefix: "a".repeat(12), scopes: [] }],
  "POST /v1/trigger": [202, { run_id: "run_0000000000000000000001", status: "accepted", notifications: [
    { id: "ntf_0000000000000000000001", channel: "email", recipient_ref: "u1", status: "queued" },
    { id: "ntf_0000000000000000000002", channel: "sms", recipient_ref: "u1", status: "failed", error: { code: "platform_sms_daily_limit", message: "limit", retry_after: "2026-12-15T00:00:00Z" } }] }],
  "GET /v1/workflows/order": [200, { key: "order", name: "Order", status: "active", payload_schema: { type: "object" }, channels: ["email", "sms"], exposed_to_terraform: false }],
  "GET /v1/runs": [200, { data: [{ id: "run_0000000000000000000001", workflow: "order", status: "completed", source: "sdk:node", environment: "prod", created_at: "2026-12-14T00:00:00Z",
    schedule_at: null, terminal_at: "2026-12-14T00:01:00Z", counts: { total: 1, pending: 0, sent: 0, delivered: 1, failed: 0, canceled: 0, other: 0 } }], next_cursor: null }],
};
const RUN = { id: "run_0000000000000000000001", workflow: "order", status: "completed", source: "sdk:node", created_at: "2026-12-14T00:00:00Z", schedule_at: null, terminal_at: "2026-12-14T00:01:00Z",
  counts: { total: 1, pending: 0, sent: 0, delivered: 1, failed: 0, canceled: 0, other: 0 }, notifications: [{ id: "ntf_0000000000000000000001", channel: "email", recipient_ref: "u1", status: "delivered" }] };
const NOTIFICATION = { id: "ntf_0000000000000000000001", run_id: "run_0000000000000000000001", channel: "email", status: "delivered", recipient_masked: "a***@e***.com", recipient_ref: "u1",
  attempt: 1, payload_expired: false, replay_of: null, terminal_at: "2026-12-14T00:01:00Z", created_at: "2026-12-14T00:00:00Z", events: [{ type: "accepted", at: "2026-12-14T00:00:00Z" }] };
fixtures["GET /v1/runs/run_0000000000000000000001"] = [200, RUN];
fixtures["POST /v1/runs/run_0000000000000000000001/cancel"] = [200, RUN];
fixtures["GET /v1/notifications/ntf_0000000000000000000001"] = [200, NOTIFICATION];
fixtures["POST /v1/notifications/ntf_0000000000000000000001/replay"] = [202, NOTIFICATION];

describe("contract", () => {
  it("every request and fixture conforms to the spec", async () => {
    const seen = new Set<string>();
    const problems: string[] = [];
    const f = (async (input: string | URL | Request, init?: RequestInit) => {
      const url = new URL(String(input));
      const method = init?.method ?? "GET";
      const route = `${method} ${url.pathname}`;
      seen.add(route);
      try {
        const { op, item, params } = operation(method, url.pathname);
        const headers = new Headers(init?.headers);
        for (const raw of [...(item.parameters ?? []), ...(op.parameters ?? [])]) {
          const p = deref<Param>(raw);
          const value = p.in === "path" ? params[p.name] : p.in === "query" ? url.searchParams.get(p.name) : p.in === "header" ? headers.get(p.name) : null;
          if (value === null || value === undefined) {
            if (p.required) problems.push(`${route}: missing ${p.in} ${p.name}`);
            continue;
          }
          const s = p.schema as { type?: string };
          const v = (deref(s) as { type?: string }).type === "integer" ? Number(value) : value;
          check(p.schema, v, `${route} ${p.in} ${p.name}`);
        }
        if (op.requestBody) check(op.requestBody.content["application/json"].schema, JSON.parse(String(init?.body)), `${route} body`);
        const [status, body] = fixtures[route] ?? [500, null];
        const resp = deref(op.responses[String(status)]!) as { content?: { "application/json": { schema: object } } };
        if (resp.content) check(resp.content["application/json"].schema, body, `${route} fixture ${status}`);
        return new Response(JSON.stringify(body), { status, headers: { "content-type": "application/json" } });
      } catch (e) {
        problems.push((e as Error).message);
        return new Response("{}", { status: 500 });
      }
    }) as typeof fetch;

    const c = new Notifex({ apiKey: `nfx_dev_${"a".repeat(12)}_${"b".repeat(49)}`, baseUrl: "https://api.example.com", fetch: f, retry: { maxAttempts: 1 } });
    await c.whoami();
    await c.trigger({ workflow: "order", payload: { id: "A1" }, context: { k: "v" }, channels: ["email", "sms"], scheduleAt: new Date(Date.now() + 3_600_000),
      recipients: [{ id: "u1", email: "a@example.com", phone: "+919876543210", whatsapp: "+919876543210", pushTokens: ["tok"], slackUser: "U123", locale: "en-IN", timezone: "Asia/Kolkata" }] });
    await c.getWorkflow("order");
    await c.listRuns({ workflow: "order", status: "completed", from: new Date(Date.now() - 86_400_000), limit: 10, after: "run_0000000000000000000009" });
    await c.getRun("run_0000000000000000000001");
    await c.cancelRun("run_0000000000000000000001");
    await c.getNotification("ntf_0000000000000000000001");
    await c.replayNotification("ntf_0000000000000000000001");

    expect(problems).toEqual([]);
    expect([...seen].sort()).toEqual(Object.keys(fixtures).sort());
  });
});
