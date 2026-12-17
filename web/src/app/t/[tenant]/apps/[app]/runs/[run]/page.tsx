import Link from "next/link";
import { ActionForm } from "@/components/action-form";
import { AppTabs } from "@/components/app-tabs";
import { AutoRefresh } from "@/components/auto-refresh";
import { PageHeader, Section, When } from "@/components/page";
import { Status } from "@/components/status";
import { api, found } from "@/server/api";
import { csrfToken } from "@/server/csrf";
import { atLeast, tenantView } from "@/server/tenant";
import { cancelRun } from "../actions";

export const metadata = { title: "Run" };

const SETTLED = new Set(["completed", "partially_failed", "failed", "canceled"]);

export default async function Run({ params }: { params: Promise<{ tenant: string; app: string; run: string }> }) {
  const { tenant: tid, app: aid, run: rid } = await params;
  const [{ tenant, role }, csrf] = await Promise.all([tenantView(tid), csrfToken()]);
  const run = await (await api()).GET("/v1/admin/tenants/{tenant_id}/applications/{application_id}/runs/{run_id}", {
    params: { path: { tenant_id: tenant.id, application_id: aid, run_id: rid } },
  }).then(found);
  const base = `/t/${tenant.id}/apps/${aid}`;
  const c = run.counts;
  const unsettled = !SETTLED.has(run.status);
  return (
    <main>
      <PageHeader title={`Run ${run.id}`} description={`${run.workflow} · source ${run.source}`}>
        <Link href={`${base}/runs`} className="text-sm text-accent underline underline-offset-2">All runs</Link>
      </PageHeader>
      <AppTabs tenant={tenant.id} app={aid} current="runs" />
      <AutoRefresh active={unsettled} />
      <dl className="grid max-w-2xl grid-cols-[10rem_1fr] gap-y-2 text-sm">
        <dt className="text-muted">Status</dt><dd><Status value={run.status} /></dd>
        <dt className="text-muted">Accepted</dt><dd><When at={run.created_at} /></dd>
        {run.schedule_at ? (<><dt className="text-muted">Scheduled for</dt><dd><When at={run.schedule_at} /></dd></>) : null}
        <dt className="text-muted">Settled</dt><dd><When at={run.terminal_at} /></dd>
        {c ? (<><dt className="text-muted">Notifications</dt><dd>{c.total}: {c.delivered} delivered, {c.sent} sent, {c.failed} failed, {c.pending} pending, {c.canceled} canceled{c.other ? `, ${c.other} other` : ""}</dd></>) : null}
      </dl>

      <Section title="Notifications" id="notifications">
        <ul className="divide-y divide-border rounded-2xl border border-border bg-panel">
          {run.notifications.map((n) => (
            <li key={n.id} className="flex flex-wrap items-center justify-between gap-3 p-4 text-sm">
              <div>
                <Link href={`${base}/notifications/${n.id}`} className="font-mono text-xs text-accent underline underline-offset-2">{n.id}</Link>
                <p className="text-xs text-muted">{n.channel}{n.recipient_ref ? ` · recipient ${n.recipient_ref}` : ""}{n.error ? ` · ${n.error.code}` : ""}</p>
              </div>
              <Status value={n.status} />
            </li>
          ))}
        </ul>
      </Section>

      {atLeast(role, "developer") && unsettled ? (
        <Section title="Cancel" id="cancel" description="Cancels notifications that are queued, deferred or retrying. One being sent right now finishes normally.">
          <ActionForm action={cancelRun} csrf={csrf} submit="Cancel run" tone="danger">
            <input type="hidden" name="tenant" value={tenant.id} /><input type="hidden" name="app" value={aid} /><input type="hidden" name="run" value={run.id} />
          </ActionForm>
        </Section>
      ) : null}
    </main>
  );
}
