// Pure chart helpers (unit-tested): nice axis ticks, scales, and folding
// groups past the palette into "Other".

export const MAX_SERIES = 8;

// niceTicks returns 3–6 round tick values from 0 to at least max.
export function niceTicks(max: number, target = 4): number[] {
  if (!(max > 0)) return [0, 1];
  const raw = max / target;
  const mag = 10 ** Math.floor(Math.log10(raw));
  const step = [1, 2, 2.5, 5, 10].map((m) => m * mag).find((s) => s >= raw) ?? 10 * mag;
  const top = Math.ceil(max / step) * step;
  const out: number[] = [];
  for (let v = 0; v <= top + step / 2; v += step) out.push(Number(v.toFixed(10)));
  return out;
}

export type Series = { name: string; values: (number | null)[] };

// foldOther keeps the largest MAX_SERIES-1 series (by total) in their given
// order and sums the rest into "Other" when there are more than MAX_SERIES.
// summable is false for measures that can't be added (rates, latencies):
// then the rest is dropped and the caller says so.
export function foldOther(series: Series[], summable: boolean): { series: Series[]; dropped: number } {
  if (series.length <= MAX_SERIES) return { series, dropped: 0 };
  const total = (s: Series) => s.values.reduce<number>((a, v) => a + (v ?? 0), 0);
  const ranked = [...series].sort((a, b) => total(b) - total(a));
  const keepN = summable ? MAX_SERIES - 1 : MAX_SERIES;
  const keep = new Set(ranked.slice(0, keepN).map((s) => s.name));
  const kept = series.filter((s) => keep.has(s.name)); // original order: color follows the entity
  if (!summable) return { series: kept, dropped: series.length - kept.length };
  const rest = series.filter((s) => !keep.has(s.name));
  const len = series[0]?.values.length ?? 0;
  const other: Series = {
    name: "Other",
    values: Array.from({ length: len }, (_, i) => {
      const vs = rest.map((s) => s.values[i]).filter((v): v is number => v !== null && v !== undefined);
      return vs.length ? vs.reduce((a, b) => a + b, 0) : null;
    }),
  };
  return { series: [...kept, other], dropped: 0 };
}

// buckets lists the bucket starts (UTC, ISO) from from's bucket up to, not
// including, to. The API returns only buckets with data, so charts align to
// this list and fill the gaps (zero for counts, a gap for rates/latency).
export function buckets(from: Date, to: Date, granularity: "hour" | "day"): string[] {
  const step = granularity === "hour" ? 3_600_000 : 86_400_000;
  const start = Math.floor(from.getTime() / step) * step;
  const out: string[] = [];
  for (let t = start; t < to.getTime() && out.length < 10_000; t += step) out.push(new Date(t).toISOString());
  return out;
}

export type Point = {
  at: string; accepted: number; sent: number; delivered: number; failed: number;
  dispatch_latency_ms?: { p95?: number } | null;
};
export const MEASURES = {
  accepted: { label: "Accepted", unit: "count" as Unit, summable: true },
  succeeded: { label: "Sent or delivered", unit: "count" as Unit, summable: true },
  failed: { label: "Failed", unit: "count" as Unit, summable: true },
  failure_rate: { label: "Failure rate (failed ÷ accepted)", unit: "percent" as Unit, summable: false },
  dispatch_p95: { label: "Dispatch latency p95", unit: "ms" as Unit, summable: false },
} as const;
export type Measure = keyof typeof MEASURES;

// measureOf reads one measure from a bucket. A missing bucket is zero for
// counts and null (a gap) for the rate and latency, which have no samples.
// The failure rate matches the alert evaluator: failed ÷ accepted.
export function measureOf(p: Point | undefined, m: Measure): number | null {
  if (m === "failure_rate") return p && p.accepted > 0 ? p.failed / p.accepted : null;
  if (m === "dispatch_p95") return p?.dispatch_latency_ms?.p95 ?? null;
  if (!p) return 0;
  return m === "accepted" ? p.accepted : m === "failed" ? p.failed : p.sent + p.delivered;
}

// align maps sparse points onto the bucket list.
export function align(points: Point[], at: string[], m: Measure): (number | null)[] {
  const by = new Map(points.map((p) => [new Date(p.at).toISOString(), p]));
  return at.map((b) => measureOf(by.get(b), m));
}

export type Unit = "count" | "percent" | "ms";
// fmt renders a value for axes, tooltips and tables.
export function fmt(v: number | null | undefined, unit: Unit): string {
  if (v === null || v === undefined || Number.isNaN(v)) return "—";
  if (unit === "percent") {
    const pct = v * 100;
    return `${Number.isInteger(Number(pct.toFixed(6))) || pct >= 10 ? Math.round(pct) : pct.toFixed(1)}%`;
  }
  if (unit === "ms") return v >= 1000 ? `${(v / 1000).toFixed(v >= 10000 ? 0 : 1)} s` : `${Math.round(v)} ms`;
  return v >= 10000 ? `${(v / 1000).toFixed(0)}k` : String(Math.round(v));
}

// exact is fmt without abbreviation, for tables and stat tiles.
export function exact(v: number | null | undefined, unit: Unit): string {
  return unit === "count" && typeof v === "number" ? Math.round(v).toLocaleString("en-US") : fmt(v, unit);
}
