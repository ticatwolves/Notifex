// Runs the CloudFront Function's code under Node (make tf-test).
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { runInNewContext } from "node:vm";

const code = readFileSync(new URL("../client-ip.js", import.meta.url), "utf8");
const run = (event) => {
  const ctx = {};
  runInNewContext(code + "\nresult = handler(event);", Object.assign(ctx, { event }));
  return JSON.parse(JSON.stringify(ctx.result)); // plain objects, outside the VM's realm
};
const req = (headers) => ({ viewer: { ip: "203.0.113.7" }, request: { method: "POST", uri: "/v1/trigger", headers } });

test("sets the header from the viewer address", () => {
  assert.deepEqual(run(req({ host: { value: "api.x" } })).headers["x-notifex-client-ip"], { value: "203.0.113.7" });
});

test("replaces a spoofed value", () => {
  const out = run(req({ "x-notifex-client-ip": { value: "10.0.0.1" } }));
  assert.deepEqual(out.headers["x-notifex-client-ip"], { value: "203.0.113.7" });
});

test("replaces several spoofed values", () => {
  const out = run(req({ "x-notifex-client-ip": { value: "10.0.0.1", multiValue: [{ value: "10.0.0.1" }, { value: "10.0.0.2" }] } }));
  assert.deepEqual(out.headers["x-notifex-client-ip"], { value: "203.0.113.7" });
});

test("keeps other headers and the request", () => {
  const out = run(req({ authorization: { value: "Bearer k" }, host: { value: "api.x" } }));
  assert.equal(out.headers.authorization.value, "Bearer k");
  assert.equal(out.uri, "/v1/trigger");
});

test("IPv6 viewers", () => {
  const e = req({});
  e.viewer.ip = "2001:db8::1";
  assert.deepEqual(run(e).headers["x-notifex-client-ip"], { value: "2001:db8::1" });
});
