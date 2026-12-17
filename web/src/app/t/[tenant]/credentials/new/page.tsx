import Link from "next/link";
import { notFound } from "next/navigation";
import { ActionForm } from "@/components/action-form";
import { Field } from "@/components/form";
import { Empty, PageHeader, Section } from "@/components/page";
import { humanize, ProviderFields } from "@/components/provider-fields";
import { appsWithEnvironments } from "@/server/apps";
import { catalog } from "@/server/catalog";
import { csrfToken } from "@/server/csrf";
import { atLeast, tenantView } from "@/server/tenant";
import { createCredential } from "../actions";

export const metadata = { title: "Add credential" };

const select = "block w-full rounded-xl border-2 border-border bg-panel-2 px-3 py-2 text-sm";

export default async function NewCredential({ params, searchParams }: {
  params: Promise<{ tenant: string }>;
  searchParams: Promise<{ channel?: string; provider?: string }>;
}) {
  const { tenant: tid } = await params;
  const sp = await searchParams;
  const [{ tenant, role }, csrf, providers] = await Promise.all([tenantView(tid), csrfToken(), catalog()]);
  if (!atLeast(role, "admin")) return (<main><PageHeader title="Add credential" /><Empty>Only admins and owners can add credentials.</Empty></main>);
  const base = `/t/${tenant.id}/credentials/new`;

  if (!sp.channel || !sp.provider) {
    const byChannel = Map.groupBy(providers, (p) => p.channel);
    return (
      <main>
        <PageHeader title="Add credential" description="Choose how a channel sends." />
        <div className="grid max-w-4xl gap-4 sm:grid-cols-2">
          {[...byChannel].map(([channel, ps]) => (
            <section key={channel} aria-labelledby={`ch-${channel}`} className="rounded-2xl border border-border bg-panel p-4">
              <h2 id={`ch-${channel}`} className="font-semibold">{channel}</h2>
              <ul className="mt-2 space-y-1 text-sm">
                {ps.map((p) => (
                  <li key={p.provider}>
                    <Link href={`${base}?channel=${p.channel}&provider=${p.provider}`} className="text-accent underline underline-offset-2">
                      {p.mode === "platform" ? "Notifex platform account" : humanize(p.provider)}
                    </Link>{" "}
                    <span className="text-xs text-muted">({p.mode === "platform" ? "platform-managed" : "your account"})</span>
                  </li>
                ))}
              </ul>
            </section>
          ))}
        </div>
      </main>
    );
  }

  const p = providers.find((x) => x.channel === sp.channel && x.provider === sp.provider);
  if (!p) notFound();
  const apps = await appsWithEnvironments(tenant.id);
  return (
    <main>
      <PageHeader title={`Add ${p.channel} credential`} description={`${p.mode === "platform" ? "Notifex platform account" : humanize(p.provider)} · ${p.mode === "platform" ? "platform-managed" : "your own account (BYO)"}`}>
        <Link href={base} className="text-sm text-accent underline underline-offset-2">Choose another provider</Link>
      </PageHeader>
      <Section title="Details" id="details">
        <ActionForm action={createCredential} csrf={csrf} submit="Add credential">
          <input type="hidden" name="tenant" value={tenant.id} />
          <input type="hidden" name="channel" value={p.channel} />
          <input type="hidden" name="provider" value={p.provider} />
          <Field name="name" label="Name" required maxLength={200} hint="For you, e.g. Production SendGrid." />
          <fieldset className="space-y-2">
            <legend className="text-sm font-semibold">Used by</legend>
            <label className="flex items-center gap-2 text-sm"><input type="radio" name="scope" value="tenant" defaultChecked /> The whole tenant</label>
            {apps.length ? (
              <>
                <label className="flex items-center gap-2 text-sm"><input type="radio" name="scope" value="application" /> One application</label>
                <div className="ml-6 space-y-1">
                  <label htmlFor="c-app" className="sr-only">Application</label>
                  <select id="c-app" name="application_id" className={select}>{apps.map((a) => <option key={a.id} value={a.id}>{a.name}</option>)}</select>
                </div>
                <label className="flex items-center gap-2 text-sm"><input type="radio" name="scope" value="environment" /> One environment</label>
                <div className="ml-6 space-y-1">
                  <label htmlFor="c-env" className="sr-only">Environment</label>
                  <select id="c-env" name="environment" className={select}>
                    {apps.flatMap((a) => a.environments.map((e) => <option key={e.id} value={`${a.id}|${e.id}`}>{a.name} / {e.name}</option>))}
                  </select>
                </div>
              </>
            ) : null}
          </fieldset>
          <ProviderFields fields={p.config_fields} prefix="config" />
          <ProviderFields fields={p.secret_fields} prefix="secret" />
          {p.secret_generated ? <p className="text-sm text-muted">Notifex generates the signing secret and shows it once after you add the credential.</p> : null}
        </ActionForm>
      </Section>
    </main>
  );
}
