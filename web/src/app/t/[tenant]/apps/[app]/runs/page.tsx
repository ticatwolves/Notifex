import Link from "next/link";
import { AppTabs } from "@/components/app-tabs";
import { Empty, PageHeader, When } from "@/components/page";
import { Status } from "@/components/status";
import { ApiError, api, found, unwrap } from "@/server/api";
import { tenantView } from "@/server/tenant";
import type { components } from "@/api/schema";

export const metadata = { title: "Activity" };

type Q = { environment?: string; workflow?: string; status?: string; from?: string; to?: string; after?: string };
const ENVS = ["dev", "staging", "prod"] as const;
const STATUSES = ["accepted", "processing", "completed", "partially_failed", "failed", "canceled"] as const;
const box = "rounded-xl border-2 border-border bg-panel-2 px-3 py-2 text-sm";

// <input type="datetime-local"> has no zone; the explorer works in UTC.
const toRFC3339 = (v?: string) => (v ? `${v.length === 16 ? `${v}:00` : v}Z` : undefined);

export default async function Runs({ params, searchParams }: { params: Promise<{ tenant: string; app: string }>; searchParams: Promise<Q> }) {
  const { tenant: tid, app: aid } = await params;
  const q = await searchParams;
  const { tenant } = await tenantView(tid);
  const client = await api();
  const path = { tenant_id: tenant.id, application_id: aid };
  const [app, wfs] = await Promise.all([
    client.GET("/v1/admin/tenants/{tenant_id}/applications/{application_id}", { params: { path } }).then(found),
    client.GET("/v1/admin/tenants/{tenant_id}/applications/{application_id}/workflows", { params: { path, query: { limit: 200 } } }).then((r) => unwrap(r)),
  ]);
  let page: components["schemas"]["RunList"] | null = null;
  let problem: string | null = null;
  try {
    page = unwrap(await client.GET("/v1/admin/tenants/{tenant_id}/applications/{application_id}/runs", {
      params: { path, query: {
        environment: (ENVS as readonly string[]).includes(q.environment ?? "") ? (q.environment as (typeof ENVS)[number]) : undefined,
        workflow: q.workflow || undefined,
        status: (STATUSES as readonly string[]).includes(q.status ?? "") ? (q.status as (typeof STATUSES)[number]) : undefined,
        from: toRFC3339(q.from), to: toRFC3339(q.to), after: q.after || undefined, limit: 50,
      } },
    }));
  } catch (e) {
    if (e instanceof ApiError && e.status === 400) problem = e.message;
    else throw e;
  }
  const base = `/t/${tenant.id}/apps/${app.id}`;
  const keep = new URLSearchParams(Object.entries(q).filter(([k, v]) => k !== "after" && v) as [string, string][]);
  return (
    <main>
      <PageHeader title={app.name} description="Every request your code sends shows up here, with one message per channel and recipient." />
      <AppTabs tenant={tenant.id} app={app.id} current="runs" />
      <form method="get" className="mb-6 flex flex-wrap items-end gap-3" aria-label="Filter activity">
        <div className="space-y-1">
          <label htmlFor="q-env" className="block text-xs text-muted">Environment</label>
          <select id="q-env" name="environment" defaultValue={q.environment ?? ""} className={box}><option value="">All</option>{ENVS.map((e) => <option key={e}>{e}</option>)}</select>
        </div>
        <div className="space-y-1">
          <label htmlFor="q-wf" className="block text-xs text-muted">Notification</label>
          <select id="q-wf" name="workflow" defaultValue={q.workflow ?? ""} className={box}><option value="">All</option>{wfs.data.map((w) => <option key={w.id} value={w.key}>{w.name}</option>)}</select>
        </div>
        <div className="space-y-1">
          <label htmlFor="q-status" className="block text-xs text-muted">Status</label>
          <select id="q-status" name="status" defaultValue={q.status ?? ""} className={box}><option value="">All</option>{STATUSES.map((s) => <option key={s} value={s}>{s.replace("_", " ")}</option>)}</select>
        </div>
        <div className="space-y-1">
          <label htmlFor="q-from" className="block text-xs text-muted">From (UTC)</label>
          <input id="q-from" name="from" type="datetime-local" defaultValue={q.from} className={box} />
        </div>
        <div className="space-y-1">
          <label htmlFor="q-to" className="block text-xs text-muted">To (UTC)</label>
          <input id="q-to" name="to" type="datetime-local" defaultValue={q.to} className={box} />
        </div>
        <button type="submit" className="rounded-2xl border border-border bg-panel-2 px-4 py-2 text-sm hover:bg-panel">Filter</button>
        {keep.size ? <Link href={`${base}/runs`} className="text-sm text-accent underline underline-offset-2">Clear</Link> : null}
      </form>
      {problem ? <p role="alert" className="mb-4 rounded-2xl border border-bad/50 bg-panel p-3 text-sm">{problem}</p> : null}
      {!page || page.data.length === 0 ? <Empty>No requests match.</Empty> : (
        <div className="max-w-6xl overflow-x-auto rounded-2xl border border-border">
          <table className="w-full text-left text-sm">
            <caption className="sr-only">Requests, newest first</caption>
            <thead className="bg-panel-2 text-xs font-semibold text-muted">
              <tr><th scope="col" className="p-3">Request</th><th scope="col" className="p-3">Notification</th><th scope="col" className="p-3">Env</th><th scope="col" className="p-3">Status</th><th scope="col" className="p-3">Messages</th><th scope="col" className="p-3">Source</th><th scope="col" className="p-3">Accepted</th></tr>
            </thead>
            <tbody className="divide-y divide-border bg-panel">
              {page.data.map((r) => (
                <tr key={r.id}>
                  <td className="p-3"><Link href={`${base}/runs/${r.id}`} className="font-mono text-xs text-accent underline underline-offset-2">{r.id}</Link></td>
                  <td className="p-3">{r.workflow}</td>
                  <td className="p-3">{r.environment ?? "—"}</td>
                  <td className="p-3"><Status value={r.status} /></td>
                  <td className="p-3 text-xs">{r.counts.total} · {r.counts.delivered + r.counts.sent} sent{r.counts.failed ? ` · ${r.counts.failed} failed` : ""}{r.counts.pending ? ` · ${r.counts.pending} pending` : ""}</td>
                  <td className="p-3 text-xs">{r.source}</td>
                  <td className="whitespace-nowrap p-3"><When at={r.created_at} /></td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      <div className="mt-4 flex gap-4 text-sm">
        {q.after ? <Link href={`${base}/runs${keep.size ? `?${keep}` : ""}`} className="text-accent underline underline-offset-2">Newest</Link> : null}
        {page?.next_cursor ? <Link href={`${base}/runs?${new URLSearchParams([...keep, ["after", page.next_cursor]])}`} className="text-accent underline underline-offset-2">Older</Link> : null}
      </div>
    </main>
  );
}
