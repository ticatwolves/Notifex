import Link from "next/link";
import { AppHeader } from "@/components/app-header";
import { Icon } from "@/components/icons";
import { api, unwrap } from "@/server/api";
import { csrfToken } from "@/server/csrf";

export const metadata = { title: "Workspaces" };

// The console home: the signed-in user's tenants (GET /v1/me).
export default async function Home({ searchParams }: { searchParams: Promise<{ deleted?: string }> }) {
  const { deleted } = await searchParams;
  const me = unwrap(await (await api()).GET("/v1/me"));
  return (
    <>
      <AppHeader csrf={await csrfToken()} />
      <main className="mx-auto max-w-3xl p-8">
        <div className="flex items-end justify-between">
          <div>
            <h1 className="text-4xl font-black">Your workspaces</h1>
            <p className="mt-1 text-sm text-muted">Signed in as {me.user.email}</p>
          </div>
          {me.user.email_verified ? (
            <Link href="/tenants/new" className="nfx-rise inline-flex rounded-full bg-accent px-5 py-2.5 text-sm font-bold text-on-accent hover:brightness-110">New workspace</Link>
          ) : null}
        </div>
        {deleted ? (
          <p role="status" className="mt-6 rounded-2xl border-2 border-ok/60 bg-panel p-4 text-sm">The workspace was deleted.</p>
        ) : null}
        {!me.user.email_verified ? (
          <p role="status" className="mt-6 rounded-2xl border-2 border-warn/60 bg-panel p-4 text-sm">
            Verify your email to create a workspace or accept an invitation. Check your inbox for the link.
          </p>
        ) : null}
        {me.memberships.length === 0 ? (
          <div className="mt-6 flex items-center gap-3 rounded-3xl border-2 border-dashed border-border bg-panel p-6 text-sm">
            <Icon name="target" className="h-6 w-6 text-pink" />
            <p>You don&apos;t have a workspace yet. Create one to send your first notification, or accept an invitation from a teammate.</p>
          </div>
        ) : (
          <ul className="mt-6 grid gap-4 sm:grid-cols-2">
            {me.memberships.map((m) => (
              <li key={m.tenant_id} className="nfx-rise flex items-center justify-between gap-3 rounded-3xl border-2 border-border bg-panel p-5 hover:border-accent">
                <span className="flex items-center gap-3">
                  <span aria-hidden="true" className="flex h-10 w-10 items-center justify-center rounded-2xl bg-panel-2 font-display text-lg font-black text-pink">{m.tenant_name.slice(0, 1).toUpperCase()}</span>
                  <Link href={`/t/${m.tenant_id}`} className="font-display text-lg font-bold hover:underline">{m.tenant_name}</Link>
                </span>
                <span className="rounded-full bg-panel-2 px-2.5 py-0.5 text-xs font-semibold text-muted">{m.role}</span>
              </li>
            ))}
          </ul>
        )}
      </main>
    </>
  );
}
