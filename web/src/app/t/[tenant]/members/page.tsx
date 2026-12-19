import { ActionForm } from "@/components/action-form";
import { Field } from "@/components/form";
import { Empty, PageHeader, Section, When } from "@/components/page";
import { api, unwrap } from "@/server/api";
import { csrfToken } from "@/server/csrf";
import { atLeast, tenantView } from "@/server/tenant";
import { changeRole, invite, removeMember, revokeInvitation } from "../actions";

export const metadata = { title: "Members" };

const ROLES = ["viewer", "developer", "admin", "owner"] as const;
const select = "rounded-xl border-2 border-border bg-panel-2 px-3 py-2 text-sm";

export default async function Members({ params }: { params: Promise<{ tenant: string }> }) {
  const { tenant: tid } = await params;
  const [{ tenant, role, me }, csrf] = await Promise.all([tenantView(tid), csrfToken()]);
  const client = await api();
  const members = unwrap(await client.GET("/v1/admin/tenants/{tenant_id}/members", { params: { path: { tenant_id: tenant.id }, query: { limit: 200 } } }));
  const invitations = atLeast(role, "admin")
    ? unwrap(await client.GET("/v1/admin/tenants/{tenant_id}/invitations", { params: { path: { tenant_id: tenant.id } } })).data
    : [];
  const manage = atLeast(role, "admin");
  const t = <input type="hidden" name="tenant" value={tenant.id} />;
  return (
    <main>
      <PageHeader title="Members" description="Roles: viewers read; developers build notifications and non-prod keys; admins manage settings and members; owners also manage billing and the workspace." />
      <ul className="max-w-3xl divide-y divide-border rounded-2xl border border-border bg-panel">
        {members.data.map((m) => {
          const self = m.user.id === me.user.id;
          return (
            <li key={m.id} className="flex flex-wrap items-center justify-between gap-3 p-4 text-sm">
              <div>
                <p className="font-medium">{m.user.name || m.user.email}{self ? " (you)" : ""}</p>
                <p className="text-xs text-muted">{m.user.email}</p>
              </div>
              <div className="flex flex-wrap items-center gap-3">
                {manage && !self ? (
                  <ActionForm action={changeRole} csrf={csrf} submit="Change role" tone="plain" inline>
                    {t}<input type="hidden" name="user" value={m.user.id} />
                    <label htmlFor={`f-role-${m.id}`} className="sr-only">Role for {m.user.email}</label>
                    <select id={`f-role-${m.id}`} name="role" defaultValue={m.role} className={select}>
                      {ROLES.map((r) => <option key={r} value={r}>{r}</option>)}
                    </select>
                  </ActionForm>
                ) : (
                  <span className="text-xs font-semibold text-muted">{m.role}</span>
                )}
                {(manage && !self) || self ? (
                  <ActionForm action={removeMember} csrf={csrf} submit={self ? "Leave workspace" : "Remove"} tone="danger" inline>
                    {t}<input type="hidden" name="user" value={m.user.id} />{self ? <input type="hidden" name="self" value="1" /> : null}
                  </ActionForm>
                ) : null}
              </div>
            </li>
          );
        })}
      </ul>

      {manage ? (
        <>
          <Section title="Invitations" id="invitations" description="Invitations are bound to the email address and expire after 7 days. Inviting the same address again sends a new link.">
            {invitations.length === 0 ? <Empty>No pending invitations.</Empty> : (
              <ul className="divide-y divide-border rounded-2xl border border-border bg-panel">
                {invitations.map((i) => (
                  <li key={i.id} className="flex items-center justify-between gap-3 p-4 text-sm">
                    <div>
                      <p className="font-medium">{i.email}</p>
                      <p className="text-xs text-muted">{i.role} · expires <When at={i.expires_at} /></p>
                    </div>
                    <ActionForm action={revokeInvitation} csrf={csrf} submit="Revoke" tone="plain" inline>
                      {t}<input type="hidden" name="invitation" value={i.id} />
                    </ActionForm>
                  </li>
                ))}
              </ul>
            )}
          </Section>
          <Section title="Invite someone" id="invite">
            <ActionForm action={invite} csrf={csrf} submit="Send invitation">
              {t}
              <Field name="email" label="Email" type="email" required />
              <div className="space-y-1">
                <label htmlFor="f-invite-role" className="block text-sm font-medium">Role</label>
                <select id="f-invite-role" name="role" defaultValue="developer" className={`block w-full ${select}`}>
                  {ROLES.map((r) => <option key={r} value={r}>{r}</option>)}
                </select>
              </div>
            </ActionForm>
          </Section>
        </>
      ) : null}
    </main>
  );
}
