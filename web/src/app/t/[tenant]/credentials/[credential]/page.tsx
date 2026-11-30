import Link from "next/link";
import { ActionForm } from "@/components/action-form";
import { Field } from "@/components/form";
import { PageHeader, Section, When } from "@/components/page";
import { humanize, ProviderFields } from "@/components/provider-fields";
import { api, found } from "@/server/api";
import { catalog } from "@/server/catalog";
import { csrfToken } from "@/server/csrf";
import { atLeast, tenantView } from "@/server/tenant";
import { deleteCredential, rotateCredential, setCredentialEnabled, updateCredential } from "../actions";

export const metadata = { title: "Credential" };

export default async function Credential({ params }: { params: Promise<{ tenant: string; credential: string }> }) {
  const { tenant: tid, credential: cid } = await params;
  const [{ tenant, role }, csrf, providers] = await Promise.all([tenantView(tid), csrfToken(), catalog()]);
  const c = await (await api()).GET("/v1/admin/tenants/{tenant_id}/channel-credentials/{credential_id}", {
    params: { path: { tenant_id: tenant.id, credential_id: cid } },
  }).then(found);
  const p = providers.find((x) => x.channel === c.channel && x.provider === c.provider);
  const admin = atLeast(role, "admin");
  const hidden = (<><input type="hidden" name="tenant" value={tenant.id} /><input type="hidden" name="credential" value={c.id} />
    <input type="hidden" name="channel" value={c.channel} /><input type="hidden" name="provider" value={c.provider} /></>);
  return (
    <main>
      <PageHeader title={c.name} description={`${c.channel} · ${c.mode === "platform" ? "Notifex platform account" : humanize(c.provider)}`}>
        <Link href={`/t/${tenant.id}/credentials`} className="text-sm text-accent underline underline-offset-2">All credentials</Link>
      </PageHeader>
      <dl className="grid max-w-xl grid-cols-[10rem_1fr] gap-y-2 text-sm">
        <dt className="text-muted">Status</dt><dd>{c.status} <span className="text-xs text-muted">(pending and verified both send)</span></dd>
        <dt className="text-muted">Secret</dt><dd className="font-mono">{c.has_secret ? `…${c.secret_hint ?? ""}` : "none"}</dd>
        <dt className="text-muted">Rotated</dt><dd><When at={c.rotated_at} /></dd>
        <dt className="text-muted">Verified</dt><dd><When at={c.verified_at} /></dd>
        <dt className="text-muted">Created</dt><dd><When at={c.created_at} /></dd>
      </dl>

      {admin && p ? (
        <>
          <Section title="Settings" id="settings">
            <ActionForm action={updateCredential} csrf={csrf} submit="Save">
              {hidden}
              <Field name="name" label="Name" required maxLength={200} defaultValue={c.name} />
              <ProviderFields fields={p.config_fields} prefix="config" values={c.config as Record<string, unknown>} />
            </ActionForm>
          </Section>
          <Section title={c.status === "disabled" ? "Enable" : "Disable"} id="enable"
            description={c.status === "disabled" ? "Enabling makes it usable again (status pending)." : "A disabled credential is skipped: sends fall back to the next scope or fail with credential_unavailable."}>
            <ActionForm action={setCredentialEnabled} csrf={csrf} submit={c.status === "disabled" ? "Enable" : "Disable"} tone="plain">
              {hidden}<input type="hidden" name="enabled" value={String(c.status === "disabled")} />
            </ActionForm>
          </Section>
          {p.secret_fields.length || p.secret_generated ? (
            <Section title="Rotate the secret" id="rotate" description={p.secret_generated ? "Generates a new signing secret, shown once. The old one stops working at once." : "Replaces the stored secret. Sends use the new one from now on."}>
              <ActionForm action={rotateCredential} csrf={csrf} submit="Replace secret">
                {hidden}
                <ProviderFields fields={p.secret_fields} prefix="secret" />
              </ActionForm>
            </Section>
          ) : null}
          <Section title="Delete credential" id="danger" description="New sends fall back to the next scope (application, tenant, platform) or fail with credential_unavailable. Notifications already accepted with this credential fail when they dispatch. Disable it instead if you might need it again.">
            <ActionForm action={deleteCredential} csrf={csrf} submit="Delete credential" tone="danger" confirm={{ label: `Type ${c.name} to confirm`, expect: c.name }}>
              {hidden}<input type="hidden" name="name_expected" value={c.name} />
            </ActionForm>
          </Section>
        </>
      ) : null}
    </main>
  );
}
