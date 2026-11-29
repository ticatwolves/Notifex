import { BarChart } from "@/components/charts";
import { Stat, TableView } from "@/components/data-table";
import { Choice, FilterBar } from "@/components/filters";
import { Empty, PageHeader } from "@/components/page";
import { ApiError, api, unwrap } from "@/server/api";
import { tenantView } from "@/server/tenant";
import { buckets, exact } from "@/lib/chart";
import { bucketLabel, isoDate, windowOf } from "@/lib/range";

export const metadata = { title: "Usage" };

const WINDOWS = [["30d", "Last 30 days"], ["90d", "Last 90 days"]] as const;

export default async function Usage({ params, searchParams }: { params: Promise<{ tenant: string }>; searchParams: Promise<{ range?: string }> }) {
  const { tenant: tid } = await params;
  const q = await searchParams;
  const { tenant } = await tenantView(tid);
  const range = q.range === "90d" ? "90d" : "30d";
  const { from, to } = windowOf(range, new Date());
  const client = await api();
  let report: Awaited<ReturnType<typeof load>> | null = null;
  let forbidden = false;
  async function load() {
    return unwrap(await client.GET("/v1/admin/tenants/{tenant_id}/usage", {
      params: { path: { tenant_id: tenant.id }, query: { from: isoDate(from), to: isoDate(to) } },
    }));
  }
  try {
    report = await load();
  } catch (e) {
    if (e instanceof ApiError && e.status === 403) forbidden = true;
    else throw e;
  }
  const header = <PageHeader title="Usage" description="Billable notifications per UTC day, recomputed every 5 minutes. Notifex bills each delivered notification; platform SMS bills when sent (no delivery receipt is needed)." />;
  if (forbidden || !report) {
    return <main>{header}<Empty>Only admins and owners can see usage.</Empty></main>;
  }

  const days = buckets(from, to, "day");
  const perDay = new Map<string, number>();
  const perKind = new Map<string, number>();
  for (const r of report.data) {
    const d = new Date(`${r.day}T00:00:00Z`).toISOString();
    perDay.set(d, (perDay.get(d) ?? 0) + r.count);
    const k = `${r.channel}\u0000${r.credential_mode}\u0000${r.billing_basis}`;
    perKind.set(k, (perKind.get(k) ?? 0) + r.count);
  }
  const values = days.map((d) => perDay.get(d) ?? 0);
  const total = values.reduce((a, b) => a + b, 0);
  const sms = report.platform_sms;
  return (
    <main>
      {header}
      <FilterBar label="Usage window" clear={`/t/${tenant.id}/usage`} active={Boolean(q.range)}>
        <Choice id="u-range" name="range" label="Window" value={range} options={WINDOWS} />
      </FilterBar>
      <section aria-label="Summary" className="mb-6 grid max-w-6xl grid-cols-1 gap-3 md:grid-cols-3">
        <Stat label="Billable in window" value={exact(total, "count")} />
        {sms ? (
          <>
            <Stat label="Platform SMS left today" value={exact(sms.remaining, "count")} note={sms.limit === 0 ? "Your plan has no platform SMS. SMS through your own credentials (BYO) isn't limited here." : `${exact(sms.used_today, "count")} of ${exact(sms.limit, "count")} used (UTC day)`} />
            <Stat label="Daily platform SMS limit" value={exact(sms.limit, "count")} note="Set by Notifex for your plan. Past it, platform SMS notifications are refused at trigger time with platform_sms_daily_limit; other channels still go." />
          </>
        ) : null}
      </section>
      {total === 0 ? <Empty>No billable notifications in this window.</Empty> : (
        <>
          <div className="mb-6 max-w-6xl rounded border border-border bg-panel p-4">
            <BarChart title="Billable notifications per day" labels={days.map((d) => bucketLabel(d, range))} values={values} unit="count" />
            <TableView caption="Billable notifications per day" head={["Day (UTC)", "Billable"]} rows={days.map((d, i) => [isoDate(new Date(d)), exact(values[i], "count")])} />
          </div>
          <section aria-labelledby="kinds-h" className="max-w-4xl">
            <h2 id="kinds-h" className="mb-3 text-lg font-semibold">By channel</h2>
            <div className="overflow-x-auto rounded border border-border">
              <table className="w-full text-left text-sm">
                <caption className="sr-only">Billable notifications in the window by channel, credentials and billing basis</caption>
                <thead className="bg-panel-2 text-xs uppercase tracking-wide text-muted">
                  <tr><th scope="col" className="p-3">Channel</th><th scope="col" className="p-3">Credentials</th><th scope="col" className="p-3">Billed when</th><th scope="col" className="p-3 text-right">Count</th></tr>
                </thead>
                <tbody className="divide-y divide-border bg-panel">
                  {[...perKind].sort((a, b) => b[1] - a[1]).map(([k, n]) => {
                    const [channel, mode, basis] = k.split("\u0000");
                    return (
                      <tr key={k}>
                        <th scope="row" className="p-3 font-normal">{channel}</th>
                        <td className="p-3">{mode === "platform" ? "Notifex (platform)" : "Your own (BYO)"}</td>
                        <td className="p-3">{basis}</td>
                        <td className="p-3 text-right tabular-nums">{exact(n, "count")}</td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          </section>
        </>
      )}
    </main>
  );
}
