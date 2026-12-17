import { describe, expect, it } from "vitest";
import { combine, level, quests, streak, type Facts } from "./quests";

const none: Facts = { app: false, environment: false, apiKey: false, activeWorkflow: false, delivered: false, teammate: false };

describe("level", () => {
  it.each([
    ["nothing done", none, 0, "Rookie", 0],
    ["three done", { ...none, app: true, environment: true, apiKey: true }, 3, "Shipper", 50],
    ["all done", { app: true, environment: true, apiKey: true, activeWorkflow: true, delivered: true, teammate: true }, 6, "Legend", 100],
    ["unknowns never count", { ...none, app: true, apiKey: "role", delivered: "error", environment: "partial" }, 1, "Builder", 17],
  ] as const)("%s", (_, facts, lvl, title, pct) => {
    const l = level(quests(facts as Facts));
    expect(l).toEqual({ level: lvl, total: 6, title, percent: pct });
  });
});

describe("streak", () => {
  const d = (day: string, succeeded: number, failed = 0) => ({ day, succeeded, failed });
  it.each([
    ["no traffic", [], 0],
    ["today only", [d("2026-12-17", 3)], 1],
    ["today empty, counts from yesterday", [d("2026-12-16", 1), d("2026-12-15", 2), d("2026-12-17", 0)], 2],
    ["a gap ends it", [d("2026-12-17", 1), d("2026-12-16", 1), d("2026-12-14", 1)], 2],
    ["failures alone don't count", [d("2026-12-17", 0, 9), d("2026-12-16", 0, 4)], 0],
    ["yesterday missing ends it", [d("2026-12-15", 1)], 0],
  ] as const)("%s", (_, days, want) => {
    expect(streak([...days], "2026-12-17")).toBe(want);
  });
});

describe("combine", () => {
  it.each([
    [[true, false], false, true],
    [[false, "error"], false, "error"],
    [[false, "role"], false, "role"],
    [[false, false], true, "partial"],
    [[false, false], false, false],
    [[], false, false],
  ] as const)("%j more=%s", (checks, more, want) => {
    expect(combine([...checks], more)).toBe(want);
  });
});
