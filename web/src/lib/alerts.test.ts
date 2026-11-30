import { describe, expect, it } from "vitest";
import { describeRule, formatValue, thresholdFromForm, thresholdToForm, ThresholdError } from "./alerts";

describe("thresholds", () => {
  it.each([
    ["failure_rate", "5", 0.05],
    ["failure_rate", "12.5", 0.125],
    ["latency_p95", "2500", 2500],
    ["platform_sms_remaining", "0", 0],
  ] as const)("%s %s → %s", (m, v, want) => {
    expect(thresholdFromForm(m, v)).toBe(want);
    expect(thresholdToForm(m, want)).toBe(v);
  });
  it.each(["0", "-1", "100.5"])("rejects failure rate %s%%", (v) => {
    expect(() => thresholdFromForm("failure_rate", v)).toThrow(/percent above 0/);
  });
  it("accepts 100%", () => expect(thresholdFromForm("failure_rate", "100")).toBe(1));
  it.each(["", " ", "abc", "Infinity"])("rejects %j", (v) => {
    expect(() => thresholdFromForm("latency_p95", v)).toThrow(ThresholdError);
  });
});

describe("describeRule", () => {
  it("says when it fires", () => {
    expect(describeRule("failure_rate", 0.05, 60)).toBe("Failure rate at or above 5% over 60 min");
    expect(describeRule("latency_p95", 2500, 15)).toBe("Dispatch latency p95 at or above 2500 ms over 15 min");
    expect(describeRule("platform_sms_remaining", 100, 60)).toBe("Platform SMS left today at or below 100 messages");
  });
  it("formats values", () => {
    expect(formatValue("failure_rate", 0.125)).toBe("12.5%");
    expect(formatValue("latency_p95", 250)).toBe("250 ms");
    expect(formatValue("latency_p95", null)).toBe("—");
  });
});
