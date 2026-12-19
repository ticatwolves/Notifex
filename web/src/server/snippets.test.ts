import { execFileSync } from "node:child_process";
import { describe, expect, it } from "vitest";
import { API_PLACEHOLDER, payloadFrom, recipient, snippets } from "./snippets";

describe("recipient", () => {
  it("has an address for each channel and nothing else", () => {
    expect(Object.keys(recipient(["email", "sms"]))).toEqual(["id", "email", "phone"]);
    expect(Object.keys(recipient(["webhook"]))).toEqual(["id"]);
    expect(Object.keys(recipient(["push", "slack", "whatsapp", "outlook"])).sort()).toEqual(["email", "id", "push_tokens", "slack_user", "whatsapp"]);
  });
});

describe("payloadFrom", () => {
  it.each([
    ["plain", { subject: "Order {{payload.id}}", text: "{{ payload.id }}" }, { id: "example" }],
    ["nested", { text: "{{payload.order.id}} {{payload.order.total}}" }, { order: { id: "example", total: "example" } }],
    ["parent then child", { text: "{{#if payload.order}}{{payload.order.id}}{{/if}}" }, { order: { id: "example" } }],
    ["child then parent", { text: "{{payload.order.id}}{{#with payload.order}}{{/with}}" }, { order: { id: "example" } }],
    ["list", { text: "{{#each payload.items}}{{this}}{{/each}}" }, { items: ["example"] }],
    ["other values", { text: "{{brand.name}} payload.x {{recipient.locale}}" }, {}],
    ["prototype", { text: "{{payload.__proto__.x}}" }, {}],
  ])("%s", (_n, msg, want) => {
    expect(payloadFrom([msg])).toEqual(want);
    expect(({} as Record<string, unknown>).x).toBeUndefined();
  });
});

describe("snippets", () => {
  const payload = { name: "O'Brien `x` \"q\"", ok: true, none: null, n: 1, list: ["a"], deep: { a: {} } };
  const made = snippets({ url: "https://api.example.com", workflow: "order_shipped", channels: ["email"], payload });
  const code = (id: string) => made.find((s) => s.id === id)!.code;
  const want = { workflow: "order_shipped", recipients: [{ id: "user_42", email: "you@example.com" }], payload };

  it("calls the trigger endpoint and reads the key from the environment", () => {
    expect(made.map((s) => s.id)).toEqual(["curl", "node", "python", "go"]);
    for (const s of made) {
      expect(s.code).toContain("https://api.example.com/v1/trigger");
      expect(s.code).toContain("NOTIFEX_API_KEY");
      expect(s.code).toContain("Idempotency-Key");
    }
  });
  it("curl sends the exact body through a shell", () => {
    const out = execFileSync("sh", ["-c", `curl() { for a in "$@"; do last=$a; done; printf %s "$last"; }\n${code("curl")}`], { encoding: "utf8" });
    expect(JSON.parse(out)).toEqual(want);
  });
  it("node sends the exact body", async () => {
    let body = "";
    const fetch = async (_u: string, o: { body: string }) => { body = o.body; return { status: 202, json: async () => ({}) }; };
    const AsyncFunction = (async () => {}).constructor as new (...a: string[]) => (...a: unknown[]) => Promise<void>;
    await new AsyncFunction("fetch", "console", code("node"))(fetch, { log() {} });
    expect(JSON.parse(body)).toEqual(want);
  });
  it("python uses Python literals", () => {
    expect(code("python")).toContain('"ok": True,');
    expect(code("python")).toContain('"none": None,');
  });
  it("go keeps the body inside its raw string", () => {
    const raw = code("go").match(/body := `([^`]*)`/)![1]!;
    expect(JSON.parse(raw)).toEqual(want);
  });
  it("says so when the public address isn't configured", () => {
    expect(snippets({ url: null, workflow: "w", channels: [], payload: {} })[0]!.code).toContain(API_PLACEHOLDER);
  });
});
