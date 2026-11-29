import Link from "next/link";
import { api, unwrap } from "@/server/api";

export const metadata = { title: "Tenants" };

// The console home: the signed-in user's tenants (GET /v1/me).
export default async function Home() {
  const me = unwrap(await (await api()).GET("/v1/me"));
  return (
    <main className="mx-auto max-w-3xl p-8">
      <h1 className="text-xl font-semibold">Your tenants</h1>
      <p className="mt-1 text-sm text-muted">Signed in as {me.user.email}</p>
      {me.memberships.length === 0 ? (
        <p className="mt-6 rounded border border-border bg-panel p-4 text-sm">You don&apos;t belong to a tenant yet.</p>
      ) : (
        <ul className="mt-6 divide-y divide-border rounded border border-border bg-panel">
          {me.memberships.map((m) => (
            <li key={m.tenant_id} className="flex items-center justify-between p-4">
              <Link href={`/t/${m.tenant_id}`} className="font-medium text-accent hover:underline">
                {m.tenant_name}
              </Link>
              <span className="text-xs uppercase tracking-wide text-muted">{m.role}</span>
            </li>
          ))}
        </ul>
      )}
    </main>
  );
}
