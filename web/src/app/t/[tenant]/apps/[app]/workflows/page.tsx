import Link from "next/link";
import { ActionForm } from "@/components/action-form";
import { AppTabs } from "@/components/app-tabs";
import { Field } from "@/components/form";
import { Empty, PageHeader, Section } from "@/components/page";
import { channelName } from "@/lib/channels";
import { api, found, unwrap } from "@/server/api";
import { csrfToken } from "@/server/csrf";
import { atLeast, tenantView } from "@/server/tenant";
import { createWorkflow } from "./actions";

export const metadata = { title: "Notifications" };

const tone = { draft: "text-warn", active: "text-ok", archived: "text-muted" } as const;

export default async function Workflows({ params }: { params: Promise<{ tenant: string; app: string }> }) {
  const { tenant: tid, app: aid } = await params;
  const [{ tenant, role }, csrf] = await Promise.all([tenantView(tid), csrfToken()]);
  const client = await api();
  const path = { tenant_id: tenant.id, application_id: aid };
  const app = await client.GET("/v1/admin/tenants/{tenant_id}/applications/{application_id}", { params: { path } }).then(found);
  const wfs = unwrap(await client.GET("/v1/admin/tenants/{tenant_id}/applications/{application_id}/workflows", { params: { path, query: { limit: 200 } } }));
  return (
    <main>
      <PageHeader title={app.name} description="Each one is a message your code can send, like Order shipped. Write it here, send it from your code." />
      <AppTabs tenant={tenant.id} app={app.id} current="workflows" />
      {wfs.data.length === 0 ? <Empty>No notifications yet.</Empty> : (
        <ul className="max-w-3xl divide-y divide-border rounded-2xl border border-border bg-panel">
          {wfs.data.map((w) => (
            <li key={w.id} className="flex items-center justify-between gap-4 p-4 text-sm">
              <div>
                <Link href={`/t/${tenant.id}/apps/${app.id}/workflows/${w.id}`} className="font-medium text-accent underline underline-offset-2">{w.name}</Link>
                <p className="font-mono text-xs text-muted">{w.key} · {w.actions.map((a) => channelName(a.channel)).join(", ") || "no channels"}</p>
              </div>
              <span className={`text-xs font-semibold ${tone[w.status]}`}>{w.status === "active" ? "on" : w.status}</span>
            </li>
          ))}
        </ul>
      )}
      {atLeast(role, "developer") ? (
        <Section title="New notification" id="new-wf">
          <ActionForm action={createWorkflow} csrf={csrf} submit="Create notification">
            <input type="hidden" name="tenant" value={tenant.id} /><input type="hidden" name="app" value={app.id} />
            <Field name="name" label="Name" required maxLength={200} hint="What it tells people, like Order shipped." />
            <Field name="key" label="Key" maxLength={63} pattern="[a-z0-9](?:[a-z0-9_\-]{0,61}[a-z0-9])?" hint="Optional: your code uses it, like order_shipped. Made from the name if blank. Can't be changed later." />
            <Field name="description" label="Description" maxLength={2000} />
          </ActionForm>
        </Section>
      ) : null}
    </main>
  );
}
