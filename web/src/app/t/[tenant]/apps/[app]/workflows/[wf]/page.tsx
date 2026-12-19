import Link from "next/link";
import { ActionForm } from "@/components/action-form";
import { AppTabs } from "@/components/app-tabs";
import { Field } from "@/components/form";
import { SendFromCode } from "@/components/send-from-code";
import { channelName } from "@/lib/channels";
import { enabledChannels, examplePayload, firstLanguage } from "@/server/messages";
import { Advanced, Empty, PageHeader, Section } from "@/components/page";
import { api, found } from "@/server/api";
import { csrfToken } from "@/server/csrf";
import { atLeast, tenantView } from "@/server/tenant";
import { addAction, deleteAction, deleteWorkflow, saveSchema, setActionEnabled, setTerraformExposure, setWorkflowStatus, updateWorkflow } from "../actions";

export const metadata = { title: "Notification" };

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
  const channels = enabledChannels(wf);
  const [payload, language] = await Promise.all([examplePayload(tenant.id, app.id, wf), firstLanguage(tenant.id, app.id)]);
  const edit = atLeast(role, "developer");
  const hidden = (<><input type="hidden" name="tenant" value={tenant.id} /><input type="hidden" name="app" value={app.id} /><input type="hidden" name="workflow" value={wf.id} /></>);
  const base = `/t/${tenant.id}/apps/${app.id}/workflows/${wf.id}`;
  const missing = CHANNELS.filter((c) => !wf.actions.some((a) => a.channel === c));
  const nextStatus = wf.status === "draft" ? ["active"] : wf.status === "active" ? ["draft", "archived"] : ["draft"];
  return (
    <main>
      <PageHeader title={wf.name} description={`${wf.status === "active" ? "On" : wf.status === "draft" ? "Draft" : "Archived"} · your code calls it ${wf.key}`} />
      <AppTabs tenant={tenant.id} app={app.id} current="workflows" />

      {edit ? (
        <Section title="Status" id="status" description={wf.status === "active" ? "It's on: your code can send it." : "It's off: requests for it are refused until you turn it on."}>
          <div className="flex gap-3">
            {nextStatus.map((s) => (
              <ActionForm key={s} action={setWorkflowStatus} csrf={csrf} submit={s === "active" ? "Turn on" : s === "archived" ? "Archive" : wf.status === "active" ? "Turn off" : "Restore as draft"} tone={s === "active" ? "primary" : "plain"} inline>
                {hidden}<input type="hidden" name="status" value={s} />
              </ActionForm>
            ))}
          </div>
        </Section>
      ) : null}

      <Section title="Channels" id="channels" description="How it reaches people, and the message for each. Channels send on their own: one failing never blocks another.">
        {wf.actions.length === 0 ? <Empty>No channels yet.</Empty> : (
          <ul className="divide-y divide-border rounded-2xl border border-border bg-panel">
            {wf.actions.map((a) => (
              <li key={a.id} className="space-y-3 p-4 text-sm">
                <div className="flex flex-wrap items-center justify-between gap-3">
                  <p className="font-medium">{channelName(a.channel)} {a.enabled ? null : <span className="text-xs text-muted">(off)</span>}</p>
                  {edit ? (
                    <div className="flex gap-3">
                      <ActionForm action={setActionEnabled} csrf={csrf} submit={a.enabled ? "Turn off" : "Turn on"} tone="plain" inline>
                        {hidden}<input type="hidden" name="action" value={a.id} /><input type="hidden" name="enabled" value={String(!a.enabled)} />
                      </ActionForm>
                      <ActionForm action={deleteAction} csrf={csrf} submit="Remove" tone="danger" inline>
                        {hidden}<input type="hidden" name="action" value={a.id} />
                      </ActionForm>
                    </div>
                  ) : null}
                </div>
                <div className="flex flex-wrap items-center gap-2">
                  {a.locales.length === 0 && edit ? (
                    <Link href={`${base}/actions/${a.id}/${language}`} className="rounded-full bg-accent px-4 py-1.5 text-sm font-bold text-on-accent hover:brightness-110">Write the message<span className="sr-only"> for {channelName(a.channel)}</span></Link>
                  ) : <span className="text-xs text-muted">{a.locales.length ? "Message in:" : "No message yet."}</span>}
                  {a.locales.map((l) => (
                    <Link key={l} href={`${base}/actions/${a.id}/${l}`} className="rounded-2xl border border-border px-2 py-1 font-mono text-xs text-accent hover:bg-panel-2">{l}</Link>
                  ))}
                  {edit ? (
                    <details className="text-xs">
                      <summary className="cursor-pointer rounded px-2 py-1 text-muted hover:text-fg">Another language</summary>
                      <form action={`${base}/actions/${a.id}`} method="get" className="mt-2 flex items-center gap-2">
                        <label htmlFor={`f-new-locale-${a.id}`} className="sr-only">New language for {a.channel}</label>
                        <input id={`f-new-locale-${a.id}`} name="locale" placeholder="hi or en-IN" pattern="[a-z]{2,3}(-[A-Z]{2}|-[A-Za-z]{4}|-[0-9]{3})?" maxLength={16} required
                          className="w-32 rounded-2xl border border-border bg-panel-2 px-2 py-1 font-mono text-xs" />
                        <button type="submit" className="rounded-2xl border border-border px-2 py-1 hover:bg-panel-2">Write message</button>
                      </form>
                    </details>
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
            <select id="f-add-channel" name="channel" className={select}>{missing.map((c) => <option key={c} value={c}>{channelName(c)}</option>)}</select>
          </ActionForm>
        ) : null}
      </Section>

      <Section title="Send it from your code" id="code" description={!channels.length ? "Add a channel first." : wf.status === "active" ? "Run this from your backend. It uses an API key from the app's Overview tab." : "This works once the notification is turned on."}>
        {channels.length ? <SendFromCode workflow={wf.key} channels={channels} payload={payload} /> : null}
      </Section>

      <Advanced hint="Payload rules, Terraform, rename and delete">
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

      <Section title="Terraform access" id="terraform" description={wf.exposed_to_terraform
        ? "Exposed: Terraform keys of this app can read and trigger it."
        : "Not exposed: Terraform keys are refused (workflow_not_exposed). Backend keys aren't affected."}>
        {edit ? (
          <ActionForm action={setTerraformExposure} csrf={csrf} submit={wf.exposed_to_terraform ? "Stop exposing to Terraform" : "Expose to Terraform"} tone="plain" inline>
            {hidden}<input type="hidden" name="exposed" value={String(!wf.exposed_to_terraform)} />
          </ActionForm>
        ) : null}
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
          <Section title="Delete notification" id="danger" description="Deletes the notification with its channels and messages. Requests naming it fail with workflow_not_found.">
            <ActionForm action={deleteWorkflow} csrf={csrf} submit="Delete notification" tone="danger" confirm={{ label: `Type ${wf.key} to confirm`, expect: wf.key }}>
              {hidden}<input type="hidden" name="key" value={wf.key} />
            </ActionForm>
          </Section>
        </>
      ) : null}
      </Advanced>
    </main>
  );
}
