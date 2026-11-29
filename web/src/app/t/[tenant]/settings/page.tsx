import { ActionForm } from "@/components/action-form";
import { Field } from "@/components/form";
import { PageHeader, Section, When } from "@/components/page";
import { api, unwrap } from "@/server/api";
import { csrfToken } from "@/server/csrf";
import { atLeast, tenantView } from "@/server/tenant";
import { deleteTenant, renameTenant, saveBrand, savePolicy } from "../actions";
import { RetentionSlider } from "./retention";

export const metadata = { title: "Settings" };

const CHANNELS = ["email", "sms", "push", "slack", "outlook", "whatsapp", "webhook"] as const;
const box = "block w-full rounded border border-border bg-panel-2 px-3 py-2 text-sm";

export default async function Settings({ params }: { params: Promise<{ tenant: string }> }) {
  const { tenant: tid } = await params;
  const [{ tenant, role }, csrf] = await Promise.all([tenantView(tid), csrfToken()]);
  const client = await api();
  const [brand, policy] = await Promise.all([
    client.GET("/v1/admin/tenants/{tenant_id}/brand", { params: { path: { tenant_id: tenant.id } } }).then((r) => unwrap(r)),
    client.GET("/v1/admin/tenants/{tenant_id}/policy", { params: { path: { tenant_id: tenant.id } } }).then((r) => unwrap(r)),
  ]);
  const admin = atLeast(role, "admin");
  const t = <input type="hidden" name="tenant" value={tenant.id} />;
  const allowed = new Set(policy.allowed_channels);
  const qh = policy.quiet_hours;
  return (
    <main>
      <PageHeader title="Settings" description={admin ? undefined : "Only admins and owners can change these."} />

      {admin ? (
        <Section title="Name" id="name">
          <ActionForm action={renameTenant} csrf={csrf} submit="Rename" inline>
            {t}<Field name="name" label="Tenant name" required maxLength={200} defaultValue={tenant.name} />
          </ActionForm>
        </Section>
      ) : null}

      <Section title="Brand" id="brand" description={`Used in every template. Last saved: ${brand.updated_at ? brand.updated_at.slice(0, 10) : "never"}.`}>
        <fieldset disabled={!admin} className="contents">
          <ActionForm action={saveBrand} csrf={csrf} submit="Save brand">
            {t}
            <Field name="display_name" label="Display name" maxLength={100} defaultValue={brand.display_name} />
            <Field name="logo_url" label="Logo URL" type="url" pattern="https://.*" maxLength={2048} defaultValue={brand.logo_url} hint="https only." />
            <div className="grid grid-cols-2 gap-4 sm:grid-cols-4">
              {(["primary", "secondary", "background", "text"] as const).map((c) => (
                <Field key={c} name={`color_${c}`} label={`${c[0]!.toUpperCase()}${c.slice(1)} color`} pattern="#[0-9a-fA-F]{6}" maxLength={7}
                  defaultValue={brand.colors?.[c]} hint="#RRGGBB" />
              ))}
            </div>
            <Field name="from_name" label="Email sender name" maxLength={100} defaultValue={brand.email?.from_name} hint="The address comes from the email credential." />
            <Field name="reply_to" label="Reply-to address" type="email" maxLength={254} defaultValue={brand.email?.reply_to} />
            <Field name="support_url" label="Support URL" type="url" pattern="https://.*" maxLength={2048} defaultValue={brand.support_url} />
            <div className="space-y-1">
              <label htmlFor="f-footer" className="block text-sm font-medium">Footer text</label>
              <textarea id="f-footer" name="footer_text" maxLength={2000} defaultValue={brand.footer_text} rows={3} className={box} />
            </div>
            <div className="space-y-1">
              <label htmlFor="f-legal" className="block text-sm font-medium">Legal text</label>
              <textarea id="f-legal" name="legal_text" maxLength={4000} defaultValue={brand.legal_text} rows={3} className={box} />
            </div>
            <Field name="default_locale" label="Default locale" maxLength={16} defaultValue={brand.default_locale} hint="e.g. en, en-IN, hi" />
          </ActionForm>
        </fieldset>
      </Section>

      <Section title="Policy" id="policy" description={`Applies to every application unless it overrides it. Last saved: ${policy.updated_at ? policy.updated_at.slice(0, 10) : "never"}.`}>
        <fieldset disabled={!admin} className="contents">
          <ActionForm action={savePolicy} csrf={csrf} submit="Save policy">
            {t}
            <RetentionSlider initial={policy.payload_retention_days} />
            <Field name="max_attempts" label="Delivery attempts per notification" type="number" defaultValue={String(policy.max_attempts)} hint="1–10." />
            <fieldset className="space-y-2">
              <legend className="text-sm font-medium">Allowed channels</legend>
              <p className="text-xs text-muted">None checked means every channel.</p>
              <div className="flex flex-wrap gap-4">
                {CHANNELS.map((c) => (
                  <label key={c} className="flex items-center gap-2 text-sm">
                    <input type="checkbox" name="allowed_channels" value={c} defaultChecked={allowed.has(c)} /> {c}
                  </label>
                ))}
              </div>
            </fieldset>
            <fieldset className="space-y-2">
              <legend className="text-sm font-medium">Quiet hours</legend>
              <label className="flex items-center gap-2 text-sm"><input type="checkbox" name="quiet_enabled" defaultChecked={Boolean(qh)} /> Defer sends in this window to its end</label>
              <div className="grid grid-cols-3 gap-4">
                <Field name="quiet_start" label="Start" pattern="([01][0-9]|2[0-3]):[0-5][0-9]" defaultValue={qh?.start ?? "22:00"} hint="HH:MM" />
                <Field name="quiet_end" label="End" pattern="([01][0-9]|2[0-3]):[0-5][0-9]" defaultValue={qh?.end ?? "08:00"} hint="HH:MM" />
                <Field name="quiet_timezone" label="Time zone" maxLength={64} defaultValue={qh?.timezone ?? "Asia/Kolkata"} hint="IANA name" />
              </div>
              <label className="flex items-center gap-2 text-sm"><input type="checkbox" name="quiet_recipient_tz" defaultChecked={qh?.use_recipient_timezone} /> Use the recipient&apos;s time zone when the trigger gives one</label>
            </fieldset>
            <fieldset className="space-y-2">
              <legend className="text-sm font-medium">Sends per minute, per channel</legend>
              <p className="text-xs text-muted">Blank means no tenant limit.</p>
              <div className="grid grid-cols-2 gap-4 sm:grid-cols-4">
                {CHANNELS.map((c) => (
                  <Field key={c} name={`rate_${c}`} label={c} type="number" defaultValue={policy.rate_limits_per_minute[c] ? String(policy.rate_limits_per_minute[c]) : undefined} />
                ))}
              </div>
            </fieldset>
          </ActionForm>
        </fieldset>
      </Section>

      {role === "owner" ? (
        <Section title="Delete tenant" id="danger" description="Deletes the tenant and destroys its encryption key, so its stored data can't be read again. Every API key stops working. This can't be undone. You'll be asked for your password.">
          <ActionForm action={deleteTenant} csrf={csrf} submit="Delete tenant" tone="danger" confirm={{ label: `Type ${tenant.slug} to confirm`, expect: tenant.slug }}>
            {t}<input type="hidden" name="slug" value={tenant.slug} />
          </ActionForm>
        </Section>
      ) : null}
      <p className="mt-10 text-xs text-muted">Tenant created <When at={tenant.created_at} />.</p>
    </main>
  );
}
