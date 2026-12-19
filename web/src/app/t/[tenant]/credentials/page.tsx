import Link from "next/link";
import { Empty, PageHeader, Section, When } from "@/components/page";
import { ApiError, api, unwrap } from "@/server/api";
import { appsWithEnvironments } from "@/server/apps";
import { atLeast, tenantView } from "@/server/tenant";

export const metadata = { title: "Providers" };

const CHANNELS = ["email", "sms", "push", "slack", "outlook", "whatsapp", "webhook"] as const;
const select = "rounded-xl border-2 border-border bg-panel-2 px-3 py-2 text-sm";
const SCOPE: Record<string, string> = { environment: "environment", application: "app", tenant: "workspace", platform_default: "platform" };
const statusTone = { pending: "text-warn", verified: "text-ok", disabled: "text-muted" } as const;

export default async function Credentials({ params, searchParams }: {
  params: Promise<{ tenant: string }>;
  searchParams: Promise<{ channel?: string; environment_id?: string }>;
}) {
  const { tenant: tid } = await params;
  const sp = await searchParams;
  const { tenant, role } = await tenantView(tid);
  if (!atLeast(role, "developer")) {
    return (<main><PageHeader title="Providers" /><Empty>Developers, admins and owners can see providers.</Empty></main>);
  }
  const client = await api();
  const [creds, apps] = await Promise.all([
    client.GET("/v1/admin/tenants/{tenant_id}/channel-credentials", { params: { path: { tenant_id: tenant.id }, query: { limit: 200 } } }).then((r) => unwrap(r)),
    appsWithEnvironments(tenant.id),
  ]);
  const appName = new Map(apps.map((a) => [a.id, a.name]));
  const envName = new Map(apps.flatMap((a) => a.environments.map((e) => [e.id, `${a.name} / ${e.name}`] as const)));
  const scope = (c: (typeof creds.data)[number]) =>
    c.environment_id ? envName.get(c.environment_id) ?? "environment" : c.application_id ? appName.get(c.application_id) ?? "app" : "whole workspace";

  // Which credential would a send use? (resolution order: environment, application, tenant, platform)
  let resolved: Awaited<ReturnType<typeof resolve>> | null = null;
  async function resolve() {
    try {
      return { r: unwrap(await client.GET("/v1/admin/tenants/{tenant_id}/channel-credentials/resolve", {
        params: { path: { tenant_id: tenant.id }, query: { channel: sp.channel as (typeof CHANNELS)[number], application_id: appOfEnv!, environment_id: sp.environment_id! } },
      })) };
    } catch (e) {
      if (e instanceof ApiError && e.status < 500) return { error: e.message };
      throw e;
    }
  }
  // The application follows from the environment the user picked.
  const appOfEnv = apps.find((a) => a.environments.some((e) => e.id === sp.environment_id))?.id;
  if (sp.channel && appOfEnv && sp.environment_id) resolved = await resolve();
  const credName = new Map(creds.data.map((c) => [c.id, c.name]));

  return (
    <main>
      <PageHeader title="Providers" description="The accounts that send your messages: Notifex's own (platform) or yours, such as SendGrid or Twilio. Secrets can't be read back.">
        {atLeast(role, "admin") ? <Link href={`/t/${tenant.id}/credentials/new`} className="nfx-rise inline-flex rounded-full bg-accent px-5 py-2.5 text-sm font-bold text-on-accent hover:brightness-110">Add provider</Link> : null}
      </PageHeader>
      {creds.data.length === 0 ? <Empty>No providers yet. Email and SMS can still use the platform accounts where enabled.</Empty> : (
        <div className="max-w-5xl overflow-x-auto rounded-2xl border border-border">
          <table className="w-full text-left text-sm">
            <caption className="sr-only">Providers</caption>
            <thead className="bg-panel-2 text-xs font-semibold text-muted">
              <tr><th scope="col" className="p-3">Name</th><th scope="col" className="p-3">Channel</th><th scope="col" className="p-3">Provider</th><th scope="col" className="p-3">Scope</th><th scope="col" className="p-3">Secret</th><th scope="col" className="p-3">Status</th></tr>
            </thead>
            <tbody className="divide-y divide-border bg-panel">
              {creds.data.map((c) => (
                <tr key={c.id}>
                  <td className="p-3"><Link href={`/t/${tenant.id}/credentials/${c.id}`} className="text-accent underline underline-offset-2">{c.name}</Link></td>
                  <td className="p-3">{c.channel}</td>
                  <td className="p-3">{c.provider} <span className="text-xs text-muted">({c.mode})</span></td>
                  <td className="p-3">{scope(c)}</td>
                  <td className="p-3 font-mono text-xs">{c.has_secret ? `…${c.secret_hint ?? ""}` : "—"}</td>
                  <td className={`p-3 text-xs uppercase ${statusTone[c.status]}`}>{c.status} {c.rotated_at ? <span className="normal-case text-muted">· rotated <When at={c.rotated_at} /></span> : null}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      <Section title="Which provider is used?" id="resolve" description="The most specific usable provider wins: environment, then app, then workspace, then the platform account.">
        {apps.length === 0 ? <Empty>Create an app first.</Empty> : (
          <form method="get" className="flex flex-wrap items-end gap-3">
            <div className="space-y-1">
              <label htmlFor="r-channel" className="block text-sm font-medium">Channel</label>
              <select id="r-channel" name="channel" defaultValue={sp.channel ?? "email"} className={select}>{CHANNELS.map((c) => <option key={c}>{c}</option>)}</select>
            </div>
            <div className="space-y-1">
              <label htmlFor="r-env" className="block text-sm font-medium">App / environment</label>
              <select id="r-env" name="environment_id" defaultValue={sp.environment_id} className={select}>
                {apps.flatMap((a) => a.environments.map((e) => <option key={e.id} value={e.id}>{a.name} / {e.name}</option>))}
              </select>
            </div>
            <button type="submit" className="rounded-2xl border border-border bg-panel-2 px-4 py-2 text-sm hover:bg-panel">Check</button>
          </form>
        )}
        {resolved ? (
          <div role="status" className="mt-4 rounded-2xl border border-border bg-panel p-4 text-sm">
            {"error" in resolved && resolved.error ? <p>{resolved.error}</p> : resolved.r?.available ? (
              <p>
                <span className="font-medium">{resolved.r.channel}</span> sends with{" "}
                {resolved.r.credential_id ? <Link href={`/t/${tenant.id}/credentials/${resolved.r.credential_id}`} className="text-accent underline underline-offset-2">{credName.get(resolved.r.credential_id) ?? resolved.r.credential_id}</Link> : "the platform account"}
                {" "}({resolved.r.provider}, {resolved.r.mode}; matched at {SCOPE[resolved.r.scope ?? ""] ?? resolved.r.scope} level).
              </p>
            ) : (
              <p>No usable provider: {resolved.r?.channel} notifications fail with credential_unavailable.</p>
            )}
          </div>
        ) : null}
      </Section>
    </main>
  );
}
