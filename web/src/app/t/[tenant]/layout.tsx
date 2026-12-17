import Link from "next/link";
import { AppHeader } from "@/components/app-header";
import { SideNav } from "@/components/side-nav";
import type { IconName } from "@/components/icons";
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
  const sections: { label: string; href: string; icon: IconName; exact?: boolean }[] = [
    { label: "Overview", href: base, icon: "home", exact: true },
    { label: "Applications", href: `${base}/apps`, icon: "apps" },
    { label: "Members", href: `${base}/members`, icon: "users" },
    { label: "Credentials", href: `${base}/credentials`, icon: "key" },
    { label: "Settings", href: `${base}/settings`, icon: "settings" },
    { label: "Audit log", href: `${base}/audit`, icon: "scroll" },
    ...(atLeast(role, "admin") ? [{ label: "Usage", href: `${base}/usage`, icon: "chart" as const }] : []),
  ];
  return (
    <>
      <AppHeader csrf={await csrfToken()}>
        <details className="relative">
          <summary className="cursor-pointer list-none rounded-full border border-border bg-panel px-3 py-1.5 text-sm font-semibold hover:bg-panel-2">
            {t.name} <span aria-hidden="true">▾</span>
            <span className="sr-only">: switch tenant</span>
          </summary>
          <ul className="absolute z-30 mt-2 min-w-56 overflow-hidden rounded-2xl border border-border bg-panel py-1 shadow-xl">
            {me.memberships.map((m) => (
              <li key={m.tenant_id}>
                <Link href={`/t/${m.tenant_id}`} aria-current={m.tenant_id === t.id ? "page" : undefined}
                  className="block px-4 py-2 text-sm hover:bg-panel-2 aria-[current=page]:font-semibold">{m.tenant_name}</Link>
              </li>
            ))}
            <li className="border-t border-border"><Link href="/tenants/new" className="block px-4 py-2 text-sm font-semibold text-accent hover:bg-panel-2">New tenant</Link></li>
          </ul>
        </details>
      </AppHeader>
      <div className="md:flex">
        <SideNav items={sections} role={role} />
        <div className="min-w-0 flex-1 p-5 sm:p-8">{children}</div>
      </div>
    </>
  );
}
