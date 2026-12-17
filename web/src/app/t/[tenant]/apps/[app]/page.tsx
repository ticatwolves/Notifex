import { ActionForm } from "@/components/action-form";
import { AppTabs } from "@/components/app-tabs";
import { Field } from "@/components/form";
import { Empty, PageHeader, Section, When } from "@/components/page";
import { api, found, unwrap } from "@/server/api";
import { csrfToken } from "@/server/csrf";
import { atLeast, tenantView } from "@/server/tenant";
import { addEnvironment, createKey, deleteApp, deleteEnvironment, revokeKey, rotateKey, updateApp } from "../../actions";

export const metadata = { title: "Application" };

const ENVS = ["dev", "staging", "prod"] as const;
const select = "block w-full rounded-xl border-2 border-border bg-panel-2 px-3 py-2 text-sm";

export default async function App({ params }: { params: Promise<{ tenant: string; app: string }> }) {
  const { tenant: tid, app: aid } = await params;
  const [{ tenant, role }, csrf] = await Promise.all([tenantView(tid), csrfToken()]);
  const client = await api();
  const path = { tenant_id: tenant.id, application_id: aid };
  const app = await client.GET("/v1/admin/tenants/{tenant_id}/applications/{application_id}", { params: { path } }).then(found);
  const envs = unwrap(await client.GET("/v1/admin/tenants/{tenant_id}/applications/{application_id}/environments", { params: { path } }));
  const keys = atLeast(role, "developer")
    ? unwrap(await client.GET("/v1/admin/tenants/{tenant_id}/applications/{application_id}/api-keys", { params: { path, query: { limit: 200 } } })).data
    : [];
  const envName = new Map(envs.data.map((e) => [e.id, e.name]));
  const missing = ENVS.filter((n) => !envs.data.some((e) => e.name === n));
  const hidden = (<><input type="hidden" name="tenant" value={tenant.id} /><input type="hidden" name="app" value={app.id} /></>);

  return (
    <main>
      <PageHeader title={app.name} description={`Key ${app.key}`} />
      <AppTabs tenant={tenant.id} app={app.id} current="overview" />

      {atLeast(role, "developer") ? (
        <Section title="Details" id="details">
          <ActionForm action={updateApp} csrf={csrf} submit="Save">
            {hidden}
            <Field name="name" label="Name" required maxLength={200} defaultValue={app.name} />
            <Field name="description" label="Description" maxLength={2000} defaultValue={app.description} />
          </ActionForm>
        </Section>
      ) : null}

      <Section title="Environments" id="envs" description="API keys belong to one environment. An environment can be deleted once its keys are revoked and no channel credential is scoped to it.">
        {envs.data.length === 0 ? <Empty>No environments yet.</Empty> : (
          <ul className="divide-y divide-border rounded-2xl border border-border bg-panel">
            {envs.data.map((e) => (
              <li key={e.id} className="flex items-center justify-between p-4 text-sm">
                <span className="font-mono">{e.name}</span>
                {atLeast(role, "admin") ? (
                  <ActionForm action={deleteEnvironment} csrf={csrf} submit="Delete" tone="plain" inline>
                    {hidden}<input type="hidden" name="environment" value={e.id} />
                  </ActionForm>
                ) : null}
              </li>
            ))}
          </ul>
        )}
        {atLeast(role, "developer") && missing.length > 0 ? (
          <ActionForm action={addEnvironment} csrf={csrf} submit="Add environment" inline className="mt-4">
            {hidden}
            <div className="space-y-1">
              <label htmlFor="f-env-name" className="block text-sm font-medium">Environment</label>
              <select id="f-env-name" name="name" className={select}>{missing.map((n) => <option key={n}>{n}</option>)}</select>
            </div>
          </ActionForm>
        ) : null}
      </Section>

      {atLeast(role, "developer") ? (
        <Section title="API keys" id="keys" description={role === "developer" ? "Developers manage keys for dev and staging; prod keys need an admin." : "Keys authenticate triggers and run reads. Secrets are shown once."}>
          {keys.length === 0 ? <Empty>No API keys yet.</Empty> : (
            <ul className="divide-y divide-border rounded-2xl border border-border bg-panel">
              {keys.map((k) => (
                <li key={k.id} className="space-y-3 p-4 text-sm">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div>
                      <p className="font-medium">{k.name} <span className="font-mono text-xs text-muted">{k.prefix}…</span></p>
                      <p className="text-xs text-muted">
                        {envName.get(k.environment_id) ?? "?"} · {k.kind === "terraform" ? "Terraform · " : ""}{k.scopes.length ? `scopes: ${k.scopes.join(", ")}` : "full access"} · last used <When at={k.last_used_at} />
                      </p>
                    </div>
                    {k.revoked_at ? <span className="text-xs text-bad">revoked <When at={k.revoked_at} /></span> : null}
                  </div>
                  {/* The rotate form stays mounted when the key is revoked: rotating with
                      no grace revokes it at once, and the replacement key must stay on screen. */}
                  <div className="flex flex-wrap gap-4">
                    <ActionForm action={rotateKey} csrf={csrf} submit="Rotate" tone="plain" inline resultOnly={Boolean(k.revoked_at)}>
                      {hidden}<input type="hidden" name="key_id" value={k.id} />
                      <div className="space-y-1">
                        <label htmlFor={`f-grace-${k.id}`} className="block text-xs text-muted">Old key keeps working for</label>
                        <select id={`f-grace-${k.id}`} name="grace" defaultValue="86400" className={select}>
                          <option value="0">0 (revoke now)</option><option value="3600">1 hour</option>
                          <option value="86400">24 hours</option><option value="604800">7 days</option>
                        </select>
                      </div>
                    </ActionForm>
                    {k.revoked_at ? null : (
                      <ActionForm action={revokeKey} csrf={csrf} submit="Revoke" tone="danger" inline>
                        {hidden}<input type="hidden" name="key_id" value={k.id} />
                      </ActionForm>
                    )}
                  </div>
                </li>
              ))}
            </ul>
          )}
          {envs.data.length > 0 ? (
            <div className="mt-6 rounded-2xl border border-border p-4">
              <h3 className="mb-3 text-sm font-semibold">New API key</h3>
              <ActionForm action={createKey} csrf={csrf} submit="Create key">
                {hidden}
                <Field name="name" label="Name" required maxLength={200} hint="What uses it, e.g. orders-service." />
                <div className="space-y-1">
                  <label htmlFor="f-key-env" className="block text-sm font-medium">Environment</label>
                  <select id="f-key-env" name="environment" className={select}>
                    {envs.data.map((e) => <option key={e.id} value={e.id}>{e.name}</option>)}
                  </select>
                </div>
                <fieldset className="space-y-2">
                  <legend className="text-sm font-medium">Used by</legend>
                  <label className="flex items-center gap-2 text-sm"><input type="radio" name="kind" value="backend" defaultChecked /> A backend service: any workflow of this application</label>
                  <label className="flex items-center gap-2 text-sm"><input type="radio" name="kind" value="terraform" /> Terraform: only workflows exposed to Terraform; can&apos;t cancel or replay</label>
                </fieldset>
                <fieldset className="space-y-2">
                  <legend className="text-sm font-medium">Access</legend>
                  <label className="flex items-center gap-2 text-sm"><input type="radio" name="access" value="full" defaultChecked /> Full access (trigger and read)</label>
                  <label className="flex items-center gap-2 text-sm"><input type="radio" name="access" value="limited" /> Only the scopes below</label>
                  <div className="ml-6 flex gap-4">
                    <label className="flex items-center gap-2 text-sm"><input type="checkbox" name="scopes" value="trigger" /> trigger</label>
                    <label className="flex items-center gap-2 text-sm"><input type="checkbox" name="scopes" value="read" /> read</label>
                  </div>
                </fieldset>
              </ActionForm>
            </div>
          ) : null}
        </Section>
      ) : null}

      {atLeast(role, "admin") ? (
        <Section title="Delete application" id="danger" description="An application can be deleted once it has no environments and no channel credentials scoped to it. Delete those first (an environment can be deleted once its keys are revoked and no credential is scoped to it).">
          <ActionForm action={deleteApp} csrf={csrf} submit="Delete application" tone="danger" confirm={{ label: `Type ${app.key} to confirm`, expect: app.key }}>
            {hidden}<input type="hidden" name="key" value={app.key} />
          </ActionForm>
        </Section>
      ) : null}
    </main>
  );
}
