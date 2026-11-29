import Link from "next/link";
import { AppHeader } from "@/components/app-header";
import { api, found, unwrap } from "@/server/api";
import { csrfToken } from "@/server/csrf";
import { atLeast, type Role } from "@/server/tenant";

// The tenant shell: switcher and section nav. Membership is checked by the
// API on every call; a tenant the user doesn't belong to is a 404.
export default async function TenantLayout({ children, params }: { children: React.ReactNode; params: Promise<{ tenant: string }> }) {
  const { tenant } = await params;
  const client = await api();
  const [t, me] = await Promise.all([
    client.GET("/v1/admin/tenants/{tenant_id}", { params: { path: { tenant_id: tenant } } }).then(found),
    client.GET("/v1/me").then((r) => unwrap(r)),
  ]);
  const base = `/t/${t.id}`;
  const role = (me.memberships.find((m) => m.tenant_id === t.id)?.role ?? "viewer") as Role;
  const sections = [
    ["Overview", base],
    ["Applications", `${base}/apps`],
    ["Members", `${base}/members`],
    ["Credentials", `${base}/credentials`],
    ["Settings", `${base}/settings`],
    ["Audit log", `${base}/audit`],
    ...(atLeast(role, "admin") ? [["Usage", `${base}/usage`] as const] : []),
  ] as const;
  return (
    <>
      <AppHeader csrf={await csrfToken()}>
        <details className="relative">
          <summary className="cursor-pointer list-none rounded px-2 py-1 text-sm font-medium hover:bg-panel-2">
            {t.name} <span aria-hidden="true">▾</span>
            <span className="sr-only">: switch tenant</span>
          </summary>
          <ul className="absolute z-10 mt-1 min-w-56 rounded border border-border bg-panel-2 py-1 shadow-lg">
            {me.memberships.map((m) => (
              <li key={m.tenant_id}>
                <Link href={`/t/${m.tenant_id}`} aria-current={m.tenant_id === t.id ? "page" : undefined}
                  className="block px-3 py-2 text-sm hover:bg-panel">{m.tenant_name}</Link>
              </li>
            ))}
            <li className="border-t border-border"><Link href="/tenants/new" className="block px-3 py-2 text-sm text-accent hover:bg-panel">New tenant</Link></li>
          </ul>
        </details>
      </AppHeader>
      <div className="flex">
        <nav aria-label="Tenant" className="min-h-[calc(100vh-49px)] w-52 border-r border-border p-3">
          <ul className="space-y-1">
            {sections.map(([label, href]) => (
              <li key={href}><Link href={href} className="block rounded px-3 py-2 text-sm text-muted hover:bg-panel hover:text-fg">{label}</Link></li>
            ))}
          </ul>
        </nav>
        <div className="flex-1 p-8">{children}</div>
      </div>
    </>
  );
}
