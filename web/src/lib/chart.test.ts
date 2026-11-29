import { describe, expect, it } from "vitest";
import { align, buckets, exact, fmt, foldOther, MAX_SERIES, measureOf, niceTicks, type Point } from "./chart";

describe("niceTicks", () => {
  it.each([
    [0, [0, 1]],
    [7, [0, 2, 4, 6, 8]],
    [100, [0, 25, 50, 75, 100]],
    [0.37, [0, 0.1, 0.2, 0.3, 0.4]],
    [1234, [0, 500, 1000, 1500]],
  ])("max %s", (max, want) => expect(niceTicks(max)).toEqual(want));
  it("always reaches the max", () => {
    for (const m of [1, 3, 9, 11, 99, 101, 999, 12345]) expect(niceTicks(m).at(-1)!).toBeGreaterThanOrEqual(m);
  });
});

describe("foldOther", () => {
  const s = (name: string, v: number) => ({ name, values: [v, v] });
  it("leaves up to 8 series alone", () => {
    const eight = Array.from({ length: MAX_SERIES }, (_, i) => s(`g${i}`, i));
    expect(foldOther(eight, true).series).toEqual(eight);
  });
  it("folds the smallest into Other, keeping order and colors with their entity", () => {
    const ten = Array.from({ length: 10 }, (_, i) => s(`g${i}`, i + 1)); // g0 smallest
    const { series } = foldOther(ten, true);
    expect(series).toHaveLength(MAX_SERIES);
    expect(series.at(-1)).toEqual({ name: "Other", values: [1 + 2 + 3, 1 + 2 + 3] });
    expect(series.slice(0, -1).map((x) => x.name)).toEqual(["g3", "g4", "g5", "g6", "g7", "g8", "g9"]);
  });
  it("drops (never sums) a measure that can't be added", () => {
    const ten = Array.from({ length: 10 }, (_, i) => s(`g${i}`, i + 1));
    const { series, dropped } = foldOther(ten, false);
    expect(series).toHaveLength(MAX_SERIES);
    expect(series.some((x) => x.name === "Other")).toBe(false);
    expect(dropped).toBe(2);
  });
});

describe("buckets", () => {
  it("starts at the bucket holding from and excludes to", () => {
    const b = buckets(new Date("2026-11-01T10:30:00Z"), new Date("2026-11-01T13:00:00Z"), "hour");
    expect(b).toEqual(["2026-11-01T10:00:00.000Z", "2026-11-01T11:00:00.000Z", "2026-11-01T12:00:00.000Z"]);
  });
  it("steps by day", () => {
    expect(buckets(new Date("2026-11-01T10:00:00Z"), new Date("2026-11-03T00:00:01Z"), "day")).toHaveLength(3);
  });
});

describe("align and measureOf", () => {
  const p = (at: string, accepted: number, failed: number, sent = 0, delivered = 0, p95?: number): Point =>
    ({ at, accepted, failed, sent, delivered, dispatch_latency_ms: p95 === undefined ? null : { p95 } });
  const at = ["2026-11-01T10:00:00.000Z", "2026-11-01T11:00:00.000Z"];
  it("fills missing count buckets with zero", () => {
    expect(align([p("2026-11-01T11:00:00Z", 4, 1, 2, 1)], at, "accepted")).toEqual([0, 4]);
    expect(align([p("2026-11-01T11:00:00Z", 4, 1, 2, 1)], at, "succeeded")).toEqual([0, 3]);
    expect(align([p("2026-11-01T11:00:00Z", 4, 1, 2, 1)], at, "failed")).toEqual([0, 1]);
  });
  it("leaves rate and latency gaps null", () => {
    expect(align([p("2026-11-01T11:00:00Z", 4, 1, 0, 0, 250)], at, "failure_rate")).toEqual([null, 0.25]);
    expect(align([p("2026-11-01T11:00:00Z", 4, 1, 0, 0, 250)], at, "dispatch_p95")).toEqual([null, 250]);
    expect(measureOf(p("x", 0, 0), "failure_rate")).toBeNull();
    expect(measureOf(p("x", 3, 0), "dispatch_p95")).toBeNull();
  });
});

describe("fmt and exact", () => {
  it.each([
    [0, "percent", "0%"], [0.05, "percent", "5%"], [0.07, "percent", "7%"], [0.0703, "percent", "7.0%"], [0.125, "percent", "13%"], [0.5, "percent", "50%"],
    [250, "ms", "250 ms"], [2500, "ms", "2.5 s"], [30000, "ms", "30 s"],
    [999, "count", "999"], [12000, "count", "12k"], [null, "count", "—"],
  ] as const)("%s %s → %s", (v, unit, want) => {
    expect(fmt(v, unit)).toBe(want);
  });
  it("exact never abbreviates counts", () => {
    expect(exact(12345, "count")).toBe("12,345");
    expect(exact(0.25, "percent")).toBe("25%");
  });
});
