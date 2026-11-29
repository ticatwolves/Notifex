import Link from "next/link";
import { AppTabs } from "@/components/app-tabs";
import { TableView } from "@/components/data-table";
import { Choice, FilterBar, pairs } from "@/components/filters";
import { Empty, PageHeader } from "@/components/page";
import { Status } from "@/components/status";
import { ApiError, unwrap } from "@/server/api";
import { CHANNELS, ENVS, appView, obsFilters, type ObsQuery } from "@/server/observe";
import { exact } from "@/lib/chart";
import { RANGES, rangeOf, windowOf } from "@/lib/range";

export const metadata = { title: "Failures" };

type Q = ObsQuery & { code?: string; after?: string };

export default async function Failures({ params, searchParams }: { params: Promise<{ tenant: string; app: string }>; searchParams: Promise<Q> }) {
  const { tenant: tid, app: aid } = await params;
  const q = await searchParams;
  const { tenant, app, workflows, client, path } = await appView(tid, aid);
  const range = rangeOf(q.range);
  const f = obsFilters(q);
  const code = q.code && q.code.length <= 64 ? q.code : undefined;
  const { from, to } = windowOf(range, new Date());

  let report: Awaited<ReturnType<typeof load>> | null = null;
  let problem: string | null = null;
  async function load() {
    return unwrap(await client.GET("/v1/admin/tenants/{tenant_id}/applications/{application_id}/failures", {
      params: { path, query: { from: from.toISOString(), to: to.toISOString(), code, after: q.after || undefined, limit: 50, ...f } },
    }));
  }
  try {
    report = await load();
  } catch (e) {
    if (e instanceof ApiError && e.status === 400) problem = e.message;
    else throw e;
  }

  const base = `/t/${tenant.id}/apps/${app.id}`;
  // Links keep the window and filters; a code link drops paging.
  const filters = new URLSearchParams(Object.entries({ range: q.range, ...f }).filter(([, v]) => v) as [string, string][]);
  const withCode = (c: string, after?: string) => `${base}/failures?${new URLSearchParams([...filters, ["code", c], ...(after ? [["after", after]] : [])])}`;
  const codes = report?.codes ?? [];
  const max = Math.max(1, ...codes.map((c) => c.count));
  return (
    <main>
      <PageHeader title={app.name} description="Error codes of failed notifications, most frequent first. Pick a code to see the notifications that failed with it." />
      <AppTabs tenant={tenant.id} app={app.id} current="failures" />
      <FilterBar label="Filter failures" clear={`${base}/failures`} active={Object.values(q).some(Boolean)}>
        <Choice id="f-range" name="range" label="Window" value={range} options={Object.entries(RANGES).map(([k, v]) => [k, v.label] as const)} />
        <Choice id="f-env" name="environment" label="Environment" value={f.environment} all="All" options={pairs(ENVS)} />
        <Choice id="f-wf" name="workflow" label="Workflow" value={f.workflow} all="All" options={workflows.map((w) => [w.key, w.name] as const)} />
        <Choice id="f-ch" name="channel" label="Channel" value={f.channel} all="All" options={pairs(CHANNELS)} />
        {code ? <input type="hidden" name="code" value={code} /> : null}
      </FilterBar>
      {problem ? <p role="alert" className="mb-4 rounded border border-bad/50 bg-panel p-3 text-sm">{problem}</p> : null}
      {codes.length === 0 ? <Empty>No failures in this window.</Empty> : (
        <section aria-labelledby="codes-h" className="mb-8 max-w-4xl rounded border border-border bg-panel p-4">
          <h2 id="codes-h" className="mb-1 text-sm font-medium">Failed notifications by error code</h2>
          <p className="mb-3 text-xs text-muted">Counted over whole UTC days from the daily error rollup (top 50).</p>
          <ul className="space-y-1.5">
            {codes.map((c) => (
              <li key={c.code}>
                <Link href={withCode(c.code)} aria-current={c.code === code ? "true" : undefined}
                  className={`group grid grid-cols-[minmax(8rem,14rem)_1fr_4rem] items-center gap-3 rounded px-2 py-1 text-sm hover:bg-panel-2 ${c.code === code ? "bg-panel-2" : ""}`}>
                  <span className="truncate font-mono text-xs text-accent underline-offset-2 group-hover:underline">{c.code}</span>
                  <span className="h-3 rounded-r bg-[var(--chart-grid)]/40" aria-hidden="true">
                    <span className={`block h-3 rounded-r bg-[var(--series-1)] ${barWidth(c.count / max)}`} />
                  </span>
                  <span className="text-right tabular-nums">{exact(c.count, "count")}</span>
                </Link>
              </li>
            ))}
          </ul>
          <TableView caption="Failed notifications by error code" head={["Error code", "Failed"]} rows={codes.map((c) => [c.code, exact(c.count, "count")])} />
        </section>
      )}
      {code ? (
        <section aria-labelledby="fail-h" className="max-w-6xl">
          <h2 id="fail-h" className="mb-3 text-lg font-semibold">Failed with <span className="font-mono text-base">{code}</span></h2>
          {!report?.notifications?.length ? <Empty>No notifications in this window failed with this code.</Empty> : (
            <div className="overflow-x-auto rounded border border-border">
              <table className="w-full text-left text-sm">
                <caption className="sr-only">Failed notifications, newest first</caption>
                <thead className="bg-panel-2 text-xs uppercase tracking-wide text-muted">
                  <tr><th scope="col" className="p-3">Notification</th><th scope="col" className="p-3">Channel</th><th scope="col" className="p-3">Recipient</th><th scope="col" className="p-3">Status</th><th scope="col" className="p-3">Error</th></tr>
                </thead>
                <tbody className="divide-y divide-border bg-panel">
                  {report.notifications.map((n) => (
                    <tr key={n.id}>
                      <td className="p-3"><Link href={`${base}/notifications/${n.id}`} className="font-mono text-xs text-accent underline underline-offset-2">{n.id}</Link></td>
                      <td className="p-3">{n.channel}</td>
                      <td className="p-3 text-xs">{n.recipient_ref ?? "—"}</td>
                      <td className="p-3"><Status value={n.status} /></td>
                      <td className="p-3 text-xs">{n.error?.message ?? "—"}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
          <div className="mt-4 flex gap-4 text-sm">
            {q.after ? <Link href={withCode(code)} className="text-accent underline underline-offset-2">Newest</Link> : null}
            {report?.next_cursor ? <Link href={withCode(code, report.next_cursor)} className="text-accent underline underline-offset-2">Older</Link> : null}
          </div>
        </section>
      ) : null}
    </main>
  );
}

// barWidth picks a literal width class (the CSP blocks inline styles).
const WIDTHS = ["w-[2%]", "w-[10%]", "w-[20%]", "w-[30%]", "w-[40%]", "w-[50%]", "w-[60%]", "w-[70%]", "w-[80%]", "w-[90%]", "w-full"];
function barWidth(f: number) {
  return WIDTHS[Math.max(0, Math.min(10, Math.round(f * 10)))]!;
}
