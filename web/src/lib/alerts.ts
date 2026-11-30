// Alert rule thresholds: the form takes a failure rate in percent, the API a
// fraction (0.05 = 5%); latency is milliseconds; SMS left is messages.

export const METRICS = {
  failure_rate: { label: "Failure rate", unit: "%", fires: "at or above" },
  latency_p95: { label: "Dispatch latency p95", unit: "ms", fires: "at or above" },
  platform_sms_remaining: { label: "Platform SMS left today", unit: "messages", fires: "at or below" },
} as const;
export type Metric = keyof typeof METRICS;

export class ThresholdError extends Error {}

export function thresholdFromForm(metric: Metric, v: string): number {
  const n = Number(v);
  if (v.trim() === "" || !Number.isFinite(n)) throw new ThresholdError("The threshold must be a number.");
  if (metric === "failure_rate") {
    // The API's own message speaks of fractions; the form takes percent.
    if (n <= 0 || n > 100) throw new ThresholdError("A failure rate threshold is a percent above 0 and at most 100.");
    return Number((n / 100).toFixed(6));
  }
  return n;
}

export function thresholdToForm(metric: Metric, v: number): string {
  return metric === "failure_rate" ? String(Number((v * 100).toFixed(4))) : String(v);
}

// describeRule is the rule as a sentence: "Failure rate at or above 5% over 60 min".
export function describeRule(metric: Metric, threshold: number, windowMinutes: number): string {
  const m = METRICS[metric];
  const t = metric === "failure_rate" ? `${thresholdToForm(metric, threshold)}%` : `${threshold} ${m.unit}`;
  const over = metric === "platform_sms_remaining" ? "" : ` over ${windowMinutes} min`;
  return `${m.label} ${m.fires} ${t}${over}`;
}

export function formatValue(metric: Metric, v: number | null | undefined): string {
  if (v === null || v === undefined) return "—";
  if (metric === "failure_rate") return `${thresholdToForm(metric, v)}%`;
  return `${Math.round(v)} ${METRICS[metric].unit}`;
}
