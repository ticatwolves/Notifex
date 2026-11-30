// Time windows for the dashboards. Everything is UTC, like the rollups.

export const RANGES = {
  "24h": { label: "Last 24 hours", hours: 24, granularity: "hour" },
  "7d": { label: "Last 7 days", hours: 168, granularity: "hour" },
  "30d": { label: "Last 30 days", hours: 720, granularity: "day" },
  "90d": { label: "Last 90 days", hours: 2160, granularity: "day" },
} as const;
export type Range = keyof typeof RANGES;

export function rangeOf(v: string | undefined): Range {
  return v && Object.hasOwn(RANGES, v) ? (v as Range) : "24h";
}

// windowOf returns [from, to) for a range ending now. Daily ranges start at
// a UTC midnight so the first bar is a whole day.
export function windowOf(r: Range, now: Date): { from: Date; to: Date; granularity: "hour" | "day" } {
  const { hours, granularity } = RANGES[r];
  if (granularity === "day") {
    const days = hours / 24;
    const midnight = Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), now.getUTCDate());
    return { from: new Date(midnight - (days - 1) * 86_400_000), to: now, granularity };
  }
  return { from: new Date(now.getTime() - hours * 3_600_000), to: now, granularity };
}

const day = new Intl.DateTimeFormat("en-US", { timeZone: "UTC", month: "short", day: "numeric" });
const hour = new Intl.DateTimeFormat("en-GB", { timeZone: "UTC", hour: "2-digit", minute: "2-digit", hourCycle: "h23" });

// bucketLabel names a bucket on an axis: "14:00" within a day, "Nov 3 14:00"
// across days, "Nov 3" for daily buckets.
export function bucketLabel(iso: string, r: Range): string {
  const d = new Date(iso);
  if (RANGES[r].granularity === "day") return day.format(d);
  return r === "24h" ? hour.format(d) : `${day.format(d)} ${hour.format(d)}`;
}

// isoDate is a UTC calendar date (YYYY-MM-DD).
export const isoDate = (d: Date) => d.toISOString().slice(0, 10);
