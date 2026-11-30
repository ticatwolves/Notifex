import Link from "next/link";
import { notFound } from "next/navigation";
import { ActionForm } from "@/components/action-form";
import { PageHeader, Section } from "@/components/page";
import { TemplateEditor } from "@/components/template-editor";
import { api, found } from "@/server/api";
import { csrfToken } from "@/server/csrf";
import { samplePayload } from "@/server/sample";
import { atLeast, tenantView } from "@/server/tenant";
import { deleteTemplate } from "../../../../actions";

export const metadata = { title: "Template" };

export default async function TemplatePage({ params }: { params: Promise<{ tenant: string; app: string; wf: string; action: string; locale: string }> }) {
  const { tenant: tid, app: aid, wf: wid, action: actID, locale } = await params;
  const [{ tenant, role }, csrf] = await Promise.all([tenantView(tid), csrfToken()]);
  const client = await api();
  const path = { tenant_id: tenant.id, application_id: aid, workflow_id: wid };
  const wf = await client.GET("/v1/admin/tenants/{tenant_id}/applications/{application_id}/workflows/{workflow_id}", { params: { path } }).then(found);
  const action = wf.actions.find((a) => a.id === actID);
  if (!action) notFound();
  const exists = action.locales.includes(locale);
  const tpl = exists
    ? await client.GET("/v1/admin/tenants/{tenant_id}/applications/{application_id}/workflows/{workflow_id}/actions/{action_id}/templates/{locale}", {
        params: { path: { ...path, action_id: action.id, locale } },
      }).then(found)
    : {};
  const edit = atLeast(role, "developer");
  const back = `/t/${tenant.id}/apps/${aid}/workflows/${wf.id}`;
  return (
    <main>
      <PageHeader title={`${wf.name} · ${action.channel} · ${locale}`} description={exists ? "Edit the template; the preview renders as you type." : "New template for this locale."}>
        <Link href={back} className="text-sm text-accent underline underline-offset-2">Back to workflow</Link>
      </PageHeader>
      <TemplateEditor csrf={csrf} tenant={tenant.id} app={aid} workflow={wf.id} action={action.id} locale={locale}
        channel={action.channel} template={tpl} canEdit={edit} samplePayload={samplePayload(wf.payload_schema)} />
      {edit && exists ? (
        <Section title="Delete this template" id="danger" description="Recipients asking for this locale then get its base language (en-IN falls back to en) or the brand's default locale; with neither, their notification fails with template_missing.">
          <ActionForm action={deleteTemplate} csrf={csrf} submit="Delete template" tone="danger">
            <input type="hidden" name="tenant" value={tenant.id} /><input type="hidden" name="app" value={aid} />
            <input type="hidden" name="workflow" value={wf.id} /><input type="hidden" name="action" value={action.id} />
            <input type="hidden" name="locale" value={locale} />
          </ActionForm>
        </Section>
      ) : null}
    </main>
  );
}
