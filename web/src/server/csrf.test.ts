import { describe, expect, it } from "vitest";
import { CSRFError, checkOrigin, checkToken } from "./csrf";

describe("checkOrigin", () => {
  const allowed = ["https://console.notifex.test", "http://localhost:3000"];
  it.each([
    ["missing", null],
    ["another site", "https://evil.test"],
    ["a lookalike suffix", "https://console.notifex.test.evil.test"],
    ["another scheme", "http://console.notifex.test"],
    ["another port", "http://localhost:3001"],
    ["null (sandboxed or file)", "null"],
  ])("rejects %s", (_name, origin) => {
    expect(() => checkOrigin(origin, allowed)).toThrow(CSRFError);
  });
  it("accepts an allowed origin, with or without a trailing slash", () => {
    expect(() => checkOrigin("https://console.notifex.test", allowed)).not.toThrow();
    expect(() => checkOrigin("http://localhost:3000/", allowed)).not.toThrow();
  });
  it("rejects everything when no origin is configured", () => {
    expect(() => checkOrigin("http://localhost:3000", [])).toThrow(CSRFError);
  });
});

describe("checkToken", () => {
  const token = "a".repeat(43);
  it.each([
    ["no cookie", undefined, token],
    ["no form field", token, null],
    ["empty field", token, ""],
    ["a different token", token, "b".repeat(43)],
    ["a prefix", token, token.slice(0, 20)],
  ])("rejects %s", (_name, cookie, field) => {
    expect(() => checkToken(cookie, field)).toThrow(CSRFError);
  });
  it("accepts the matching token", () => {
    expect(() => checkToken(token, token)).not.toThrow();
  });
});
