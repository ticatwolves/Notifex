import { AppTabs } from "@/components/app-tabs";
import { LineChart } from "@/components/charts";
import { TableView, Stat } from "@/components/data-table";
import { Choice, FilterBar, pairs } from "@/components/filters";
import { Empty, PageHeader } from "@/components/page";
import { ApiError, unwrap } from "@/server/api";
import { CHANNELS, ENVS, appView, obsFilters, oneOf, type ObsQuery } from "@/server/observe";
import { MEASURES, align, buckets, exact, foldOther, measureOf, type Measure, type Point, type Series } from "@/lib/chart";
import { RANGES, bucketLabel, rangeOf, windowOf } from "@/lib/range";

export const metadata = { title: "Metrics" };

type Q = ObsQuery & { measure?: string; group_by?: string };
const GROUPS = ["workflow", "channel", "environment"] as const;

export default async function Metrics({ params, searchParams }: { params: Promise<{ tenant: string; app: string }>; searchParams: Promise<Q> }) {
  const { tenant: tid, app: aid } = await params;
  const q = await searchParams;
  const { tenant, app, workflows, client, path } = await appView(tid, aid);
  const range = rangeOf(q.range);
  const measure: Measure = oneOf(Object.keys(MEASURES) as Measure[], q.measure) ?? "accepted";
  const groupBy = oneOf(GROUPS, q.group_by);
  const f = obsFilters(q);
  const { from, to, granularity } = windowOf(range, new Date());

  let report: Awaited<ReturnType<typeof load>> | null = null;
  let problem: string | null = null;
  async function load() {
    return unwrap(await client.GET("/v1/admin/tenants/{tenant_id}/applications/{application_id}/metrics", {
      params: { path, query: { from: from.toISOString(), to: to.toISOString(), granularity, group_by: groupBy, ...f } },
    }));
  }
  try {
    report = await load();
  } catch (e) {
    if (e instanceof ApiError && e.status === 400) problem = e.message;
    else throw e;
  }

  const at = buckets(from, to, granularity);
  const labels = at.map((b) => bucketLabel(b, range));
  const spec = MEASURES[measure];
  const raw: Series[] = (report?.series ?? []).map((s) => ({ name: s.group || spec.label, values: align(s.points as Point[], at, measure) }));
  const { series, dropped } = foldOther(raw, spec.summable);

  // Window totals across every group (groups partition the traffic).
  const all = (report?.series ?? []).flatMap((s) => s.points);
  const sum = (k: "accepted" | "sent" | "delivered" | "failed") => all.reduce((a, p) => a + p[k], 0);
  const accepted = sum("accepted"), failed = sum("failed"), succeeded = sum("sent") + sum("delivered");
  const worstP95 = all.reduce<number | null>((m, p) => {
    const v = measureOf(p as Point, "dispatch_p95");
    return v === null ? m : Math.max(m ?? 0, v);
  }, null);

  const base = `/t/${tenant.id}/apps/${app.id}/metrics`;
  const active = Object.values(q).some(Boolean);
  const wfName = new Map(workflows.map((w) => [w.key, w.name]));
  return (
    <main>
      <PageHeader title={app.name} description="Delivery outcomes and dispatch latency over time, from rollups recomputed every 5 minutes (the latest hour can lag). Times are UTC." />
      <AppTabs tenant={tenant.id} app={app.id} current="metrics" />
      <FilterBar label="Filter metrics" clear={base} active={active}>
        <Choice id="m-range" name="range" label="Window" value={range} options={Object.entries(RANGES).map(([k, v]) => [k, v.label] as const)} />
        <Choice id="m-measure" name="measure" label="Measure" value={measure} options={Object.entries(MEASURES).map(([k, v]) => [k, v.label] as const)} />
        <Choice id="m-group" name="group_by" label="Split by" value={groupBy} all="Nothing" options={GROUPS.map((g) => [g, g === "workflow" ? "notification" : g] as const)} />
        <Choice id="m-env" name="environment" label="Environment" value={f.environment} all="All" options={pairs(ENVS)} />
        <Choice id="m-wf" name="workflow" label="Notification" value={f.workflow} all="All" options={workflows.map((w) => [w.key, w.name] as const)} />
        <Choice id="m-ch" name="channel" label="Channel" value={f.channel} all="All" options={pairs(CHANNELS)} />
      </FilterBar>
      {problem ? <p role="alert" className="mb-4 rounded-2xl border border-bad/50 bg-panel p-3 text-sm">{problem}</p> : null}
      <section aria-label="Totals for the window" className="mb-6 grid max-w-6xl grid-cols-2 gap-3 md:grid-cols-5">
        <Stat label="Accepted" value={exact(accepted, "count")} />
        <Stat label="Sent or delivered" value={exact(succeeded, "count")} />
        <Stat label="Failed" value={exact(failed, "count")} />
        <Stat label="Failure rate" value={exact(accepted ? failed / accepted : null, "percent")} note="failed ÷ accepted, as alert rules compute it; accept-time rejections count in both" />
        <Stat label="Worst dispatch p95" value={exact(worstP95, "ms")} note={`highest ${granularity === "hour" ? "hourly" : "daily"} bucket; estimated`} />
      </section>
      {series.length === 0 ? <Empty>No traffic in this window.</Empty> : (
        <div className="max-w-6xl rounded-2xl border border-border bg-panel p-4">
          <LineChart title={`${spec.label}${groupBy ? ` by ${groupBy}` : ""}, per ${granularity}`} labels={labels} series={series.map((s) => ({ ...s, name: groupBy === "workflow" ? wfName.get(s.name) ?? s.name : s.name }))} unit={spec.unit} />
          {dropped ? <p className="mt-2 text-xs text-muted">{dropped} smaller {dropped === 1 ? "group is" : "groups are"} not shown: a {spec.unit === "percent" ? "rate" : "latency"} can&apos;t be added into &ldquo;Other&rdquo;. Filter to see {dropped === 1 ? "it" : "them"}.</p> : null}
          {measure === "dispatch_p95" ? <p className="mt-2 text-xs text-muted">Dispatch latency runs from accept to the vendor taking the message, so scheduled and quiet-hours delays count. Percentiles are estimated from fixed latency buckets: each value is a bucket&apos;s upper bound.</p> : null}
          <TableView caption={`${spec.label} per ${granularity}`} head={["Bucket (UTC)", ...series.map((s) => (groupBy === "workflow" ? wfName.get(s.name) ?? s.name : s.name))]}
            rows={at.map((b, i) => [bucketLabel(b, range), ...series.map((s) => exact(s.values[i], spec.unit))])} />
        </div>
      )}
    </main>
  );
}
