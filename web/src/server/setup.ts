import "server-only";
import type { components } from "@/api/schema";
import { api, ApiError, unwrap } from "./api";
import { enabledChannels, examplePayload, firstLanguage } from "./messages";

type S = components["schemas"];
const APP = "/v1/admin/tenants/{tenant_id}/applications/{application_id}" as const;

export type Setup = {
  app?: { id: string; name: string };
  env?: S["Environment"];
  workflow?: S["Workflow"];
  action?: S["Action"];
  provider: "ready" | "missing" | "unknown";
  language: string;
  payload: Record<string, unknown>;
  keys: number;
  latest?: S["RunSummary"];
  ready: boolean; // step 1: a notification with a channel that can send
  written: boolean; // step 2: its message is written and it's turned on
  sent: boolean; // step 3: one of its messages went out
};

// furthest picks the notification closest to sending: turned on, then
// written, then one with a channel.
export function furthest(list: S["Workflow"][]): S["Workflow"] | undefined {
  const score = (w: S["Workflow"]) => {
    const on = w.actions.filter((a) => a.enabled);
    return (on.length ? 1 : 0) + (on.some((a) => a.locales.length) ? 2 : 0) + (w.status === "active" ? 4 : 0);
  };
  return list.filter((w) => w.status !== "archived").reduce<S["Workflow"] | undefined>((best, w) => (!best || score(w) > score(best) ? w : best), undefined);
}

// setup reads how far the first app is from its first delivered message.
// Like the quests, it's derived from the API: nothing is stored.
export async function setup(tenantID: string, app?: { id: string; name: string }): Promise<Setup> {
  const none: Setup = { app, provider: "unknown", language: "en", payload: {}, keys: 0, ready: false, written: false, sent: false };
  if (!app) return none;
  const client = await api();
  const path = { tenant_id: tenantID, application_id: app.id };
  const [envs, wfs, keys] = await Promise.all([
    client.GET(`${APP}/environments`, { params: { path } }).then((r) => unwrap(r).data),
    client.GET(`${APP}/workflows`, { params: { path, query: { limit: 200 } } }).then((r) => unwrap(r).data),
    client.GET(`${APP}/api-keys`, { params: { path, query: { limit: 200 } } }).then((r) => unwrap(r).data),
  ]);
  const env = envs.find((e) => e.name === "dev") ?? envs[0];
  const workflow = furthest(wfs);
  const live = keys.filter((k) => !k.revoked_at && k.kind !== "terraform").length;
  if (!workflow) return { ...none, env, keys: live };

  const action = workflow.actions.find((a) => a.enabled && a.locales.length) ?? workflow.actions.find((a) => a.enabled);
  const [provider, language, payload, runs] = await Promise.all([
    env && action ? client.GET("/v1/admin/tenants/{tenant_id}/channel-credentials/resolve", {
      params: { path: { tenant_id: tenantID }, query: { channel: action.channel, application_id: app.id, environment_id: env.id } },
    }).then((r) => (unwrap(r).available ? "ready" as const : "missing" as const), ).catch((e) => { if (e instanceof ApiError) return "unknown" as const; throw e; }) : "unknown" as const,
    firstLanguage(tenantID, app.id),
    examplePayload(tenantID, app.id, workflow),
    client.GET(`${APP}/runs`, { params: { path, query: { workflow: workflow.key, limit: 20 } } }).then((r) => unwrap(r).data),
  ]);
  const sent = runs.some((r) => r.counts.sent + r.counts.delivered > 0);
  return {
    app, env, workflow, action, provider, language, payload, keys: live, latest: runs[0],
    ready: enabledChannels(workflow).length > 0 && (provider === "ready" || sent),
    written: workflow.status === "active" && Boolean(action?.locales.length),
    sent,
  };
}
