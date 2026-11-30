import { describe, expect, it } from "vitest";
import { bucketLabel, isoDate, rangeOf, windowOf } from "./range";

const now = new Date("2026-11-29T14:37:00Z");

describe("rangeOf", () => {
  it.each([["7d", "7d"], ["90d", "90d"], [undefined, "24h"], ["1y", "24h"], ["constructor", "24h"]])("%s → %s", (v, want) => {
    expect(rangeOf(v)).toBe(want);
  });
});

describe("windowOf", () => {
  it("hourly ranges end now", () => {
    const w = windowOf("24h", now);
    expect(w.granularity).toBe("hour");
    expect(w.from.toISOString()).toBe("2026-11-28T14:37:00.000Z");
    expect(w.to).toBe(now);
  });
  it("daily ranges start at a UTC midnight and include today", () => {
    const w = windowOf("30d", now);
    expect(w.granularity).toBe("day");
    expect(w.from.toISOString()).toBe("2026-10-31T00:00:00.000Z");
  });
});

describe("bucketLabel", () => {
  it.each([
    ["24h", "14:00"],
    ["7d", "Nov 29 14:00"],
    ["30d", "Nov 29"],
  ] as const)("%s", (r, want) => {
    expect(bucketLabel("2026-11-29T14:00:00Z", r)).toBe(want);
  });
  it("isoDate is the UTC date", () => {
    expect(isoDate(new Date("2026-11-29T23:59:59Z"))).toBe("2026-11-29");
  });
});
