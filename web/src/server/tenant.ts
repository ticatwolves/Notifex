import "server-only";
import { api, found, unwrap } from "./api";

export type Role = "owner" | "admin" | "developer" | "viewer";
const rank: Record<Role, number> = { viewer: 1, developer: 2, admin: 3, owner: 4 };

// atLeast hides controls a role can't use. It is cosmetic: the API decides
// every authorization (ADR-017 §1).
export function atLeast(role: Role, min: Role): boolean {
  return rank[role] >= rank[min];
}

// tenantView loads the tenant and the caller's role in it (404 if not a member).
export async function tenantView(tenantID: string) {
  const client = await api();
  const [tenant, me] = await Promise.all([
    client.GET("/v1/admin/tenants/{tenant_id}", { params: { path: { tenant_id: tenantID } } }).then(found),
    client.GET("/v1/me").then((r) => unwrap(r)),
  ]);
  const role = (me.memberships.find((m) => m.tenant_id === tenant.id)?.role ?? "viewer") as Role;
  return { tenant, me, role };
}
