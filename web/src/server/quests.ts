import "server-only";
import { combine, quests, streak, type Check, type Day, type Facts } from "@/lib/quests";
import { isoDate, windowOf } from "@/lib/range";
import { api, ApiError, unwrap } from "./api";
import { atLeast, type Role } from "./tenant";

// How many applications the overview inspects. Each costs four API reads;
// a fact not found in these, when more exist, reads as "partial".
export const APPS_CHECKED = 10;

// check runs one read and turns an API refusal into an unknown, never into
// "not done". Anything else (a redirect on 401, a crash) propagates.
async function check(run: () => Promise<boolean>): Promise<Check> {
  try {
    return await run();
  } catch (e) {
    if (e instanceof ApiError) return e.status === 403 ? "role" : "error";
    throw e;
  }
}

export type Progress = {
  facts: Facts;
  firstApp?: { id: string; name: string };
  days: Day[] | null; // null: the metrics couldn't be read
  totals: { succeeded: number; failed: number } | null;
  streak: number;
  appsChecked: number;
  appsMore: boolean;
};

// progress derives the tenant's setup quests and 30-day delivery numbers
// from the API (ADR-017 amendment 2026-12-17).
export async function progress(tenantID: string, role: Role, now = new Date()): Promise<Progress> {
  const client = await api();
  const tp = { tenant_id: tenantID };
  const apps = unwrap(await client.GET("/v1/admin/tenants/{tenant_id}/applications", { params: { path: tp, query: { limit: APPS_CHECKED } } }));
  const list = apps.data;
  const more = Boolean(apps.next_cursor);
  const { from, to } = windowOf("30d", now);

  const perApp = await Promise.all(list.map(async (a) => {
    const path = { tenant_id: tenantID, application_id: a.id };
    const [environment, apiKey, activeWorkflow, metrics] = await Promise.all([
      check(async () => unwrap(await client.GET("/v1/admin/tenants/{tenant_id}/applications/{application_id}/environments", { params: { path } })).data.length > 0),
      atLeast(role, "developer")
        ? check(async () => unwrap(await client.GET("/v1/admin/tenants/{tenant_id}/applications/{application_id}/api-keys", { params: { path, query: { limit: 200 } } })).data.some((k) => !k.revoked_at))
        : Promise.resolve<Check>("role"),
      check(async () => unwrap(await client.GET("/v1/admin/tenants/{tenant_id}/applications/{application_id}/workflows", { params: { path, query: { limit: 200 } } })).data.some((w) => w.status === "active")),
      client.GET("/v1/admin/tenants/{tenant_id}/applications/{application_id}/metrics", {
        params: { path, query: { from: from.toISOString(), to: to.toISOString(), granularity: "day" } },
      }).then((r) => unwrap(r)).catch((e) => { if (e instanceof ApiError) return null; throw e; }),
    ]);
    return { environment, apiKey, activeWorkflow, metrics };
  }));

  const teammate = await check(async () =>
    unwrap(await client.GET("/v1/admin/tenants/{tenant_id}/members", { params: { path: tp, query: { limit: 2 } } })).data.length > 1);

  // Daily totals across the checked applications. One unreadable report
  // makes the numbers unknown rather than quietly low.
  let days: Day[] | null = null;
  if (perApp.every((p) => p.metrics)) {
    const byDay = new Map<string, Day>();
    for (const p of perApp)
      for (const s of p.metrics!.series)
        for (const pt of s.points) {
          const day = pt.at.slice(0, 10);
          const d = byDay.get(day) ?? { day, succeeded: 0, failed: 0 };
          d.succeeded += pt.sent + pt.delivered;
          d.failed += pt.failed;
          byDay.set(day, d);
        }
    days = [...byDay.values()].sort((a, b) => a.day.localeCompare(b.day));
  }
  const totals = days ? days.reduce((t, d) => ({ succeeded: t.succeeded + d.succeeded, failed: t.failed + d.failed }), { succeeded: 0, failed: 0 }) : null;

  const delivered: Check = totals === null ? "error" : totals.succeeded > 0 ? true : more ? "partial" : false;
  const facts: Facts = {
    app: list.length > 0,
    environment: combine(perApp.map((p) => p.environment), more),
    apiKey: combine(perApp.map((p) => p.apiKey), more),
    activeWorkflow: combine(perApp.map((p) => p.activeWorkflow), more),
    delivered,
    teammate,
  };
  return {
    facts,
    firstApp: list[0] ? { id: list[0].id, name: list[0].name } : undefined,
    days,
    totals,
    streak: days ? streak(days, isoDate(now)) : 0,
    appsChecked: list.length,
    appsMore: more,
  };
}

export { quests };
