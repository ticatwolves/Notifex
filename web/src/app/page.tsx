import Link from "next/link";
import { AppHeader } from "@/components/app-header";
import { api, unwrap } from "@/server/api";
import { csrfToken } from "@/server/csrf";

export const metadata = { title: "Tenants" };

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
            <h1 className="text-xl font-semibold">Your tenants</h1>
            <p className="mt-1 text-sm text-muted">Signed in as {me.user.email}</p>
          </div>
          {me.user.email_verified ? (
            <Link href="/tenants/new" className="rounded bg-accent px-3 py-2 text-sm font-medium text-bg hover:bg-accent/90">New tenant</Link>
          ) : null}
        </div>
        {deleted ? (
          <p role="status" className="mt-6 rounded border border-ok/50 bg-panel p-4 text-sm">The tenant was deleted.</p>
        ) : null}
        {!me.user.email_verified ? (
          <p role="status" className="mt-6 rounded border border-warn/40 bg-panel p-4 text-sm">
            Verify your email to create a tenant or accept an invitation. Check your inbox for the link.
          </p>
        ) : null}
        {me.memberships.length === 0 ? (
          <p className="mt-6 rounded border border-border bg-panel p-4 text-sm">You don&apos;t belong to a tenant yet.</p>
        ) : (
          <ul className="mt-6 divide-y divide-border rounded border border-border bg-panel">
            {me.memberships.map((m) => (
              <li key={m.tenant_id} className="flex items-center justify-between p-4">
                <Link href={`/t/${m.tenant_id}`} className="font-medium text-accent hover:underline">{m.tenant_name}</Link>
                <span className="text-xs uppercase tracking-wide text-muted">{m.role}</span>
              </li>
            ))}
          </ul>
        )}
      </main>
    </>
  );
}
