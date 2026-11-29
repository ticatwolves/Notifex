import { ActionForm } from "@/components/action-form";
import { AlertFields, type RuleValue } from "@/components/alert-fields";
import { AppTabs } from "@/components/app-tabs";
import { Empty, PageHeader, Section, When } from "@/components/page";
import { Status } from "@/components/status";
import { unwrap } from "@/server/api";
import { csrfToken } from "@/server/csrf";
import { appView } from "@/server/observe";
import { atLeast } from "@/server/tenant";
import { describeRule, formatValue } from "@/lib/alerts";
import { createAlertRule, deleteAlertRule, updateAlertRule } from "./actions";

export const metadata = { title: "Alerts" };

export default async function Alerts({ params }: { params: Promise<{ tenant: string; app: string }> }) {
  const { tenant: tid, app: aid } = await params;
  const [{ tenant, role, app, workflows, client, path }, csrf] = await Promise.all([appView(tid, aid), csrfToken()]);
  const rules = unwrap(await client.GET("/v1/admin/tenants/{tenant_id}/applications/{application_id}/alert-rules", { params: { path } })).data;
  const admin = atLeast(role, "admin");
  const wfs = workflows.map((w) => ({ key: w.key, name: w.name }));
  const wfName = new Map(wfs.map((w) => [w.key, w.name]));
  const hidden = (rule?: string) => (<><input type="hidden" name="tenant" value={tenant.id} /><input type="hidden" name="app" value={app.id} />{rule ? <input type="hidden" name="rule" value={rule} /> : null}</>);
  return (
    <main>
      <PageHeader title={app.name} description={`Alert rules are checked every 5 minutes against the hourly rollups. A rule that fires triggers one of your workflows, and again when it resolves.${admin ? "" : " Only admins and owners can change them."}`} />
      <AppTabs tenant={tenant.id} app={app.id} current="alerts" />
      {rules.length === 0 ? <Empty>No alert rules yet.</Empty> : (
        <ul className="mb-8 max-w-5xl space-y-3" aria-label="Alert rules">
          {rules.map((r) => (
            <li key={r.id} className="rounded border border-border bg-panel p-4">
              <div className="flex flex-wrap items-baseline justify-between gap-2">
                <h2 className="font-medium">{r.name}</h2>
                <span className="flex items-center gap-3">{r.enabled ? <Status value={r.state} /> : <span className="text-xs uppercase tracking-wide text-muted">disabled</span>}</span>
              </div>
              <p className="mt-1 text-sm">{describeRule(r.metric, r.threshold, r.window_minutes)}{r.filter_workflow ? ` · workflow ${wfName.get(r.filter_workflow) ?? r.filter_workflow}` : ""}{r.filter_channel ? ` · ${r.filter_channel}` : ""}</p>
              <p className="mt-1 text-xs text-muted">
                Notifies with {wfName.get(r.workflow) ?? r.workflow} · cooldown {r.cooldown_minutes} min · last value {formatValue(r.metric, r.last_value)} · last fired {r.last_fired_at ? <When at={r.last_fired_at} /> : "never"}
              </p>
              {admin ? (
                <details className="mt-3">
                  <summary className="cursor-pointer text-sm text-accent">Edit or delete</summary>
                  <div className="mt-3 space-y-6">
                    <ActionForm action={updateAlertRule} csrf={csrf} submit="Save rule">
                      {hidden(r.id)}
                      <AlertFields value={r as RuleValue} workflows={wfs} />
                    </ActionForm>
                    <ActionForm action={deleteAlertRule} csrf={csrf} submit="Delete rule" tone="danger" confirm={{ label: `Type ${r.name} to delete this rule`, expect: r.name }}>
                      {hidden(r.id)}
                    </ActionForm>
                  </div>
                </details>
              ) : null}
            </li>
          ))}
        </ul>
      )}
      {admin ? (
        <Section title="New alert rule" id="new" description={wfs.length ? undefined : "Create a workflow first: a rule notifies by triggering one."}>
          {wfs.length ? (
            <ActionForm action={createAlertRule} csrf={csrf} submit="Create rule">
              {hidden()}
              <AlertFields workflows={wfs} />
            </ActionForm>
          ) : null}
        </Section>
      ) : null}
    </main>
  );
}
