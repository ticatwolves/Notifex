import Link from "next/link";
import { ActionForm } from "@/components/action-form";
import { Field } from "@/components/form";
import { Empty, PageHeader, Section } from "@/components/page";
import { api, unwrap } from "@/server/api";
import { csrfToken } from "@/server/csrf";
import { atLeast, tenantView } from "@/server/tenant";
import { createApp } from "../actions";

export const metadata = { title: "Applications" };

export default async function Apps({ params }: { params: Promise<{ tenant: string }> }) {
  const { tenant: tid } = await params;
  const [{ tenant, role }, csrf] = await Promise.all([tenantView(tid), csrfToken()]);
  const apps = unwrap(await (await api()).GET("/v1/admin/tenants/{tenant_id}/applications", {
    params: { path: { tenant_id: tenant.id }, query: { limit: 200 } },
  }));
  return (
    <main>
      <PageHeader title="Applications" description="Each application has its environments, API keys and workflows." />
      {apps.data.length === 0 ? <Empty>No applications yet.</Empty> : (
        <ul className="max-w-3xl divide-y divide-border rounded-2xl border border-border bg-panel">
          {apps.data.map((a) => (
            <li key={a.id} className="flex items-center justify-between p-4">
              <div>
                <Link href={`/t/${tenant.id}/apps/${a.id}`} className="font-medium text-accent underline underline-offset-2">{a.name}</Link>
                <p className="font-mono text-xs text-muted">{a.key}</p>
              </div>
              {a.description ? <p className="max-w-sm truncate text-sm text-muted">{a.description}</p> : null}
            </li>
          ))}
        </ul>
      )}
      {atLeast(role, "developer") ? (
        <Section title="New application" id="new-app">
          <ActionForm action={createApp} csrf={csrf} submit="Create application">
            <input type="hidden" name="tenant" value={tenant.id} />
            <Field name="name" label="Name" required maxLength={200} />
            <Field name="key" label="Key" required maxLength={63} pattern="[a-z0-9](?:[a-z0-9\-]{0,61}[a-z0-9])?"
              hint="Lowercase letters, digits and hyphens; unique in this tenant." />
            <Field name="description" label="Description" maxLength={2000} />
          </ActionForm>
        </Section>
      ) : null}
    </main>
  );
}
