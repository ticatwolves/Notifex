import "server-only";
import { api, found, unwrap } from "./api";
import { tenantView } from "./tenant";

export const ENVS = ["dev", "staging", "prod"] as const;
export const CHANNELS = ["email", "sms", "push", "slack", "outlook", "whatsapp", "webhook"] as const;
export type Env = (typeof ENVS)[number];
export type Channel = (typeof CHANNELS)[number];

const oneOf = <T extends string>(list: readonly T[], v: string | undefined): T | undefined =>
  v && (list as readonly string[]).includes(v) ? (v as T) : undefined;

export type ObsQuery = { range?: string; environment?: string; workflow?: string; channel?: string };

// obsFilters keeps only valid filter values; the API validates again.
export function obsFilters(q: ObsQuery) {
  return {
    environment: oneOf(ENVS, q.environment),
    workflow: q.workflow && q.workflow.length <= 63 ? q.workflow : undefined,
    channel: oneOf(CHANNELS, q.channel),
  };
}
export { oneOf };

// appView loads what every application dashboard needs.
export async function appView(tid: string, aid: string) {
  const { tenant, role } = await tenantView(tid);
  const client = await api();
  const path = { tenant_id: tenant.id, application_id: aid };
  const [app, wfs] = await Promise.all([
    client.GET("/v1/admin/tenants/{tenant_id}/applications/{application_id}", { params: { path } }).then(found),
    client.GET("/v1/admin/tenants/{tenant_id}/applications/{application_id}/workflows", { params: { path, query: { limit: 200 } } }).then((r) => unwrap(r)),
  ]);
  return { tenant, role, app, workflows: wfs.data, client, path: { tenant_id: tenant.id, application_id: app.id } };
}
