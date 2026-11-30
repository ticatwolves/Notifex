import Link from "next/link";
import { ActionForm } from "@/components/action-form";
import { AppTabs } from "@/components/app-tabs";
import { AutoRefresh } from "@/components/auto-refresh";
import { PageHeader, Section, When } from "@/components/page";
import { Status } from "@/components/status";
import { api, found } from "@/server/api";
import { csrfToken } from "@/server/csrf";
import { atLeast, tenantView } from "@/server/tenant";
import { replayNotification } from "../../runs/actions";

export const metadata = { title: "Notification" };

const IN_FLIGHT = new Set(["queued", "deferred", "sending", "retrying", "sent"]);
const REPLAYABLE = new Set(["failed", "expired", "sent_unconfirmed"]);

// A notification's timeline: metadata only. Recipients appear masked; the
// payload and rendered content are never shown (ADR-016 §7).
export default async function Notification({ params }: { params: Promise<{ tenant: string; app: string; notification: string }> }) {
  const { tenant: tid, app: aid, notification: nid } = await params;
  const [{ tenant, role }, csrf] = await Promise.all([tenantView(tid), csrfToken()]);
  const n = await (await api()).GET("/v1/admin/tenants/{tenant_id}/applications/{application_id}/notifications/{notification_id}", {
    params: { path: { tenant_id: tenant.id, application_id: aid, notification_id: nid } },
  }).then(found);
  const base = `/t/${tenant.id}/apps/${aid}`;
  return (
    <main>
      <PageHeader title={`Notification ${n.id}`} description={`${n.channel} · to ${n.recipient_masked}`}>
        <Link href={`${base}/runs/${n.run_id}`} className="text-sm text-accent underline underline-offset-2">Back to run</Link>
      </PageHeader>
      <AppTabs tenant={tenant.id} app={aid} current="runs" />
      <AutoRefresh active={IN_FLIGHT.has(n.status)} />
      <dl className="grid max-w-2xl grid-cols-[10rem_1fr] gap-y-2 text-sm">
        <dt className="text-muted">Status</dt><dd><Status value={n.status} /></dd>
        <dt className="text-muted">Recipient</dt><dd className="font-mono">{n.recipient_masked}{n.recipient_ref ? ` (${n.recipient_ref})` : ""}</dd>
        <dt className="text-muted">Attempts</dt><dd>{n.attempt}</dd>
        <dt className="text-muted">Finished</dt><dd><When at={n.terminal_at} /></dd>
        {n.last_error ? (<><dt className="text-muted">Last error</dt><dd><span className="font-mono text-xs">{n.last_error.code}</span> {n.last_error.message}</dd></>) : null}
        {n.replay_of ? (<><dt className="text-muted">Replay of</dt><dd><Link href={`${base}/notifications/${n.replay_of}`} className="font-mono text-xs text-accent underline underline-offset-2">{n.replay_of}</Link></dd></>) : null}
        <dt className="text-muted">Payload</dt><dd>{n.payload_expired ? "Erased after the retention period" : "Retained (never shown here)"}</dd>
      </dl>

      <Section title="Timeline" id="timeline">
        <ol className="space-y-3 border-l border-border pl-4">
          {n.events.map((e, i) => (
            <li key={i} className="text-sm">
              <p><span className="font-medium">{e.type.replace("_", " ")}</span> <span className="text-muted">· <When at={e.at} /></span></p>
              {e.detail && Object.keys(e.detail).length ? (
                <p className="font-mono text-xs text-muted">{Object.entries(e.detail).map(([k, v]) => `${k}=${typeof v === "object" ? JSON.stringify(v) : String(v)}`).join(" · ")}</p>
              ) : null}
            </li>
          ))}
        </ol>
      </Section>

      {atLeast(role, "developer") && REPLAYABLE.has(n.status) ? (
        <Section title="Replay" id="replay" description={n.payload_expired
          ? "The payload was erased after the retention period, so this notification can't be replayed."
          : `Sends it again as a new notification in the same run, billed on its own.${n.status === "sent_unconfirmed" ? " The vendor accepted the first one, so the recipient may get it twice." : ""}`}>
          {n.payload_expired ? null : (
            <ActionForm action={replayNotification} csrf={csrf} submit="Replay">
              <input type="hidden" name="tenant" value={tenant.id} /><input type="hidden" name="app" value={aid} /><input type="hidden" name="notification" value={n.id} />
            </ActionForm>
          )}
        </Section>
      ) : null}
    </main>
  );
}
