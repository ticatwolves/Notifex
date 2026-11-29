import { describe, expect, it } from "vitest";
import { safeNext, sameState } from "./safe";

describe("safeNext", () => {
  it.each([
    ["/t/ten_1/runs?status=failed", "/t/ten_1/runs?status=failed"],
    ["/", "/"],
    ["//evil.test/x", "/"],
    ["/\\evil.test", "/"],
    ["https://evil.test", "/"],
    ["javascript:alert(1)", "/"],
    ["", "/"],
    ["t/relative", "/"],
  ])("%s -> %s", (input, want) => expect(safeNext(input)).toBe(want));
});

describe("sameState", () => {
  it("matches only the identical state", () => {
    expect(sameState("abc123", "abc123")).toBe(true);
    expect(sameState("abc123", "abc124")).toBe(false);
    expect(sameState("abc123", "abc12")).toBe(false);
    expect(sameState(undefined, "abc123")).toBe(false);
    expect(sameState("abc123", null)).toBe(false);
    expect(sameState("", "")).toBe(false);
  });
});
