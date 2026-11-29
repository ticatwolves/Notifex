import "server-only";
import { api, unwrap } from "./api";

// appsWithEnvironments lists a tenant's applications and their environments
// (for scope pickers and labels).
export async function appsWithEnvironments(tenantID: string) {
  const client = await api();
  const apps = unwrap(await client.GET("/v1/admin/tenants/{tenant_id}/applications", { params: { path: { tenant_id: tenantID }, query: { limit: 200 } } })).data;
  return Promise.all(apps.map(async (a) => ({
    ...a,
    environments: unwrap(await client.GET("/v1/admin/tenants/{tenant_id}/applications/{application_id}/environments", {
      params: { path: { tenant_id: tenantID, application_id: a.id } },
    })).data,
  })));
}
