import Link from "next/link";
import { ActionForm } from "@/components/action-form";
import { AppTabs } from "@/components/app-tabs";
import { Field } from "@/components/form";
import { Empty, PageHeader, Section } from "@/components/page";
import { api, found } from "@/server/api";
import { csrfToken } from "@/server/csrf";
import { atLeast, tenantView } from "@/server/tenant";
import { addAction, deleteAction, deleteWorkflow, saveSchema, setActionEnabled, setTerraformExposure, setWorkflowStatus, updateWorkflow } from "../actions";

export const metadata = { title: "Workflow" };

const CHANNELS = ["email", "sms", "push", "slack", "outlook", "whatsapp", "webhook"] as const;
const select = "rounded-xl border-2 border-border bg-panel-2 px-3 py-2 text-sm";

export default async function Workflow({ params }: { params: Promise<{ tenant: string; app: string; wf: string }> }) {
  const { tenant: tid, app: aid, wf: wid } = await params;
  const [{ tenant, role }, csrf] = await Promise.all([tenantView(tid), csrfToken()]);
  const client = await api();
  const path = { tenant_id: tenant.id, application_id: aid };
  const [app, wf] = await Promise.all([
    client.GET("/v1/admin/tenants/{tenant_id}/applications/{application_id}", { params: { path } }).then(found),
    client.GET("/v1/admin/tenants/{tenant_id}/applications/{application_id}/workflows/{workflow_id}", { params: { path: { ...path, workflow_id: wid } } }).then(found),
  ]);
  const edit = atLeast(role, "developer");
  const hidden = (<><input type="hidden" name="tenant" value={tenant.id} /><input type="hidden" name="app" value={app.id} /><input type="hidden" name="workflow" value={wf.id} /></>);
  const base = `/t/${tenant.id}/apps/${app.id}/workflows/${wf.id}`;
  const missing = CHANNELS.filter((c) => !wf.actions.some((a) => a.channel === c));
  const nextStatus = wf.status === "draft" ? ["active"] : wf.status === "active" ? ["draft", "archived"] : ["draft"];
  return (
    <main>
      <PageHeader title={wf.name} description={`Key ${wf.key} · ${wf.status}`} />
      <AppTabs tenant={tenant.id} app={app.id} current="workflows" />

      {edit ? (
        <Section title="Status" id="status" description="Only active workflows accept triggers.">
          <div className="flex gap-3">
            {nextStatus.map((s) => (
              <ActionForm key={s} action={setWorkflowStatus} csrf={csrf} submit={s === "active" ? "Activate" : s === "archived" ? "Archive" : "Back to draft"} tone={s === "active" ? "primary" : "plain"} inline>
                {hidden}<input type="hidden" name="status" value={s} />
              </ActionForm>
            ))}
          </div>
        </Section>
      ) : null}

      <Section title="Terraform access" id="terraform" description={wf.exposed_to_terraform
        ? "Exposed: Terraform keys of this application can read and trigger it."
        : "Not exposed: Terraform keys are refused (workflow_not_exposed). Backend keys aren't affected."}>
        {edit ? (
          <ActionForm action={setTerraformExposure} csrf={csrf} submit={wf.exposed_to_terraform ? "Stop exposing to Terraform" : "Expose to Terraform"} tone="plain" inline>
            {hidden}<input type="hidden" name="exposed" value={String(!wf.exposed_to_terraform)} />
          </ActionForm>
        ) : null}
      </Section>

      <Section title="Channels" id="channels" description="Each channel sends independently; one failing never blocks another.">
        {wf.actions.length === 0 ? <Empty>No channels yet.</Empty> : (
          <ul className="divide-y divide-border rounded-2xl border border-border bg-panel">
            {wf.actions.map((a) => (
              <li key={a.id} className="space-y-3 p-4 text-sm">
                <div className="flex flex-wrap items-center justify-between gap-3">
                  <p className="font-medium">{a.channel} {a.enabled ? null : <span className="text-xs text-muted">(disabled)</span>}</p>
                  {edit ? (
                    <div className="flex gap-3">
                      <ActionForm action={setActionEnabled} csrf={csrf} submit={a.enabled ? "Disable" : "Enable"} tone="plain" inline>
                        {hidden}<input type="hidden" name="action" value={a.id} /><input type="hidden" name="enabled" value={String(!a.enabled)} />
                      </ActionForm>
                      <ActionForm action={deleteAction} csrf={csrf} submit="Remove" tone="danger" inline>
                        {hidden}<input type="hidden" name="action" value={a.id} />
                      </ActionForm>
                    </div>
                  ) : null}
                </div>
                <div className="flex flex-wrap items-center gap-2">
                  <span className="text-xs text-muted">Templates:</span>
                  {a.locales.map((l) => (
                    <Link key={l} href={`${base}/actions/${a.id}/${l}`} className="rounded-2xl border border-border px-2 py-1 font-mono text-xs text-accent hover:bg-panel-2">{l}</Link>
                  ))}
                  {edit ? (
                    <form action={`${base}/actions/${a.id}`} method="get" className="flex items-center gap-2">
                      <label htmlFor={`f-new-locale-${a.id}`} className="sr-only">New locale for {a.channel}</label>
                      <input id={`f-new-locale-${a.id}`} name="locale" placeholder={a.locales.length ? "add locale, e.g. hi" : "en"} pattern="[a-z]{2,3}(-[A-Z]{2}|-[A-Za-z]{4}|-[0-9]{3})?" maxLength={16} required
                        className="w-40 rounded-2xl border border-border bg-panel-2 px-2 py-1 font-mono text-xs" />
                      <button type="submit" className="rounded-2xl border border-border px-2 py-1 text-xs hover:bg-panel-2">Edit template</button>
                    </form>
                  ) : null}
                </div>
              </li>
            ))}
          </ul>
        )}
        {edit && missing.length > 0 ? (
          <ActionForm action={addAction} csrf={csrf} submit="Add channel" inline className="mt-4">
            {hidden}
            <label htmlFor="f-add-channel" className="sr-only">Channel</label>
            <select id="f-add-channel" name="channel" className={select}>{missing.map((c) => <option key={c}>{c}</option>)}</select>
          </ActionForm>
        ) : null}
      </Section>

      <Section title="Payload schema" id="schema" description="Optional JSON Schema (2020-12) that trigger payloads must match. The preview warns about template paths it doesn't define.">
        {edit ? (
          <ActionForm action={saveSchema} csrf={csrf} submit="Save schema">
            {hidden}
            <div className="space-y-1">
              <label htmlFor="f-schema" className="block text-sm font-medium">Schema (JSON; empty removes it)</label>
              <textarea id="f-schema" name="payload_schema" rows={10} spellCheck={false}
                defaultValue={wf.payload_schema ? JSON.stringify(wf.payload_schema, null, 2) : ""}
                className="block w-full rounded-xl border-2 border-border bg-panel-2 px-3 py-2 font-mono text-sm" />
            </div>
          </ActionForm>
        ) : wf.payload_schema ? (
          <pre className="overflow-x-auto rounded-2xl border border-border bg-panel p-3 text-xs">{JSON.stringify(wf.payload_schema, null, 2)}</pre>
        ) : <Empty>No schema.</Empty>}
      </Section>

      {edit ? (
        <>
          <Section title="Details" id="details">
            <ActionForm action={updateWorkflow} csrf={csrf} submit="Save">
              {hidden}
              <Field name="name" label="Name" required maxLength={200} defaultValue={wf.name} />
              <Field name="description" label="Description" maxLength={2000} defaultValue={wf.description} />
            </ActionForm>
          </Section>
          <Section title="Delete workflow" id="danger" description="Deletes the workflow with its channels and templates. Triggers naming it fail with workflow_not_found.">
            <ActionForm action={deleteWorkflow} csrf={csrf} submit="Delete workflow" tone="danger" confirm={{ label: `Type ${wf.key} to confirm`, expect: wf.key }}>
              {hidden}<input type="hidden" name="key" value={wf.key} />
            </ActionForm>
          </Section>
        </>
      ) : null}
    </main>
  );
}
