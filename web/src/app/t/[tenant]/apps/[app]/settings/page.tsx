import { ActionForm } from "@/components/action-form";
import { AppTabs } from "@/components/app-tabs";
import { BrandFields } from "@/components/brand-fields";
import { Field } from "@/components/form";
import { PageHeader, Section } from "@/components/page";
import { api, found, unwrap } from "@/server/api";
import { csrfToken } from "@/server/csrf";
import { atLeast, tenantView } from "@/server/tenant";
import { clearAppBrand, clearAppPolicy, saveAppBrand, saveAppPolicy } from "../../../actions";

export const metadata = { title: "Application settings" };

const CHANNELS = ["email", "sms", "push", "slack", "outlook", "whatsapp", "webhook"] as const;

export default async function AppSettings({ params }: { params: Promise<{ tenant: string; app: string }> }) {
  const { tenant: tid, app: aid } = await params;
  const [{ tenant, role }, csrf] = await Promise.all([tenantView(tid), csrfToken()]);
  const client = await api();
  const path = { tenant_id: tenant.id, application_id: aid };
  const [app, brand, policy] = await Promise.all([
    client.GET("/v1/admin/tenants/{tenant_id}/applications/{application_id}", { params: { path } }).then(found),
    client.GET("/v1/admin/tenants/{tenant_id}/applications/{application_id}/brand", { params: { path } }).then((r) => unwrap(r)),
    client.GET("/v1/admin/tenants/{tenant_id}/applications/{application_id}/policy", { params: { path } }).then((r) => unwrap(r)),
  ]);
  const admin = atLeast(role, "admin");
  const hidden = (<><input type="hidden" name="tenant" value={tenant.id} /><input type="hidden" name="app" value={app.id} /></>);
  const po = policy.override;
  const eff = policy.effective;
  return (
    <main>
      <PageHeader title={app.name} description={admin ? "Override the tenant's brand and policy for this application. Blank fields inherit." : "Only admins and owners can change these."} />
      <AppTabs tenant={tenant.id} app={app.id} current="settings" />

      <Section title="Brand override" id="brand" description={brand.override ? "This application has its own brand values." : "No override: the tenant brand applies."}>
        <fieldset disabled={!admin} className="contents">
          <ActionForm action={saveAppBrand} csrf={csrf} submit="Save brand override">
            {hidden}
            <BrandFields value={brand.override ?? {}} inherited={brand.effective} />
          </ActionForm>
          {brand.override ? (
            <ActionForm action={clearAppBrand} csrf={csrf} submit="Remove brand override" tone="plain" className="mt-3">{hidden}</ActionForm>
          ) : null}
        </fieldset>
      </Section>

      <Section title="Policy override" id="policy" description={`Effective now: ${eff.max_attempts} attempts; ${eff.allowed_channels.length ? eff.allowed_channels.join(", ") : "every channel"}; quiet hours ${eff.quiet_hours ? `${eff.quiet_hours.start}–${eff.quiet_hours.end} ${eff.quiet_hours.timezone}` : "off"}. Payload retention is set for the whole tenant (${eff.payload_retention_days} days).`}>
        <fieldset disabled={!admin} className="contents">
          <ActionForm action={saveAppPolicy} csrf={csrf} submit="Save policy override">
            {hidden}
            <Field name="max_attempts" label="Delivery attempts per notification" type="number" defaultValue={po?.max_attempts ? String(po.max_attempts) : undefined} hint="Blank inherits. 1–10." />
            <fieldset className="space-y-2">
              <legend className="text-sm font-medium">Allowed channels</legend>
              <label className="flex items-center gap-2 text-sm"><input type="radio" name="channels_mode" value="inherit" defaultChecked={!po?.allowed_channels} /> Inherit</label>
              <label className="flex items-center gap-2 text-sm"><input type="radio" name="channels_mode" value="custom" defaultChecked={Boolean(po?.allowed_channels)} /> Only these (none checked means every channel)</label>
              <div className="ml-6 flex flex-wrap gap-4">
                {CHANNELS.map((c) => (
                  <label key={c} className="flex items-center gap-2 text-sm"><input type="checkbox" name="allowed_channels" value={c} defaultChecked={po?.allowed_channels?.includes(c)} /> {c}</label>
                ))}
              </div>
            </fieldset>
            <fieldset className="space-y-2">
              <legend className="text-sm font-medium">Quiet hours</legend>
              <label className="flex items-center gap-2 text-sm"><input type="radio" name="quiet_mode" value="inherit" defaultChecked={!po?.quiet_hours} /> Inherit</label>
              <label className="flex items-center gap-2 text-sm"><input type="radio" name="quiet_mode" value="custom" defaultChecked={Boolean(po?.quiet_hours)} /> Use this window</label>
              <div className="ml-6 grid grid-cols-3 gap-4">
                <Field name="quiet_start" label="Start" pattern="([01][0-9]|2[0-3]):[0-5][0-9]" defaultValue={po?.quiet_hours?.start ?? "22:00"} hint="HH:MM" />
                <Field name="quiet_end" label="End" pattern="([01][0-9]|2[0-3]):[0-5][0-9]" defaultValue={po?.quiet_hours?.end ?? "08:00"} hint="HH:MM" />
                <Field name="quiet_timezone" label="Time zone" maxLength={64} defaultValue={po?.quiet_hours?.timezone ?? "Asia/Kolkata"} hint="IANA name" />
              </div>
              <label className="ml-6 flex items-center gap-2 text-sm"><input type="checkbox" name="quiet_recipient_tz" defaultChecked={po?.quiet_hours?.use_recipient_timezone} /> Use the recipient&apos;s time zone when the trigger gives one</label>
            </fieldset>
            <fieldset className="space-y-2">
              <legend className="text-sm font-medium">Sends per minute, per channel</legend>
              <p className="text-xs text-muted">Blank inherits.</p>
              <div className="grid grid-cols-2 gap-4 sm:grid-cols-4">
                {CHANNELS.map((c) => (
                  <Field key={c} name={`rate_${c}`} label={c} type="number" defaultValue={po?.rate_limits_per_minute?.[c] ? String(po.rate_limits_per_minute[c]) : undefined} />
                ))}
              </div>
            </fieldset>
          </ActionForm>
          {po ? <ActionForm action={clearAppPolicy} csrf={csrf} submit="Remove policy override" tone="plain" className="mt-3">{hidden}</ActionForm> : null}
        </fieldset>
      </Section>
    </main>
  );
}
