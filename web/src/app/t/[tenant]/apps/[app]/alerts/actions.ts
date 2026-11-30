"use server";

import { revalidatePath } from "next/cache";
import { api, unwrap } from "@/server/api";
import { verifyMutation } from "@/server/csrf";
import { failure, keep, str, type FormState } from "@/server/form";
import { METRICS, ThresholdError, thresholdFromForm, type Metric } from "@/lib/alerts";
import type { components } from "@/api/schema";

// Alert rules (Phase 6 slice 9). CSRF first; the API authorizes (admin,
// owner), validates and audits; ids come from hidden fields.

type Channel = components["schemas"]["Channel"];
const FIELDS = ["name", "metric", "threshold", "window_minutes", "cooldown_minutes", "filter_workflow", "filter_channel", "workflow"];
const ids = (form: FormData) => ({ tenant_id: str(form, "tenant"), application_id: str(form, "app") });
const page = (form: FormData) => `/t/${str(form, "tenant")}/apps/${str(form, "app")}/alerts`;

function minutes(form: FormData, name: string, label: string): number {
  const n = Number(str(form, name));
  if (!Number.isInteger(n)) throw new ThresholdError(`${label} must be a whole number of minutes.`);
  return n;
}

async function run(form: FormData, body: () => Promise<FormState>, fields: string[] = []): Promise<FormState> {
  try {
    await verifyMutation(form);
    const out = await body();
    revalidatePath(page(form));
    return out;
  } catch (e) {
    return keep(e instanceof ThresholdError ? { error: e.message } : failure(e), form, ...fields);
  }
}

export async function createAlertRule(_p: FormState, form: FormData): Promise<FormState> {
  return run(form, async () => {
    const metric = str(form, "metric") as Metric;
    if (!Object.hasOwn(METRICS, metric)) throw new ThresholdError("Choose a metric.");
    unwrap(await (await api()).POST("/v1/admin/tenants/{tenant_id}/applications/{application_id}/alert-rules", {
      params: { path: ids(form) },
      body: {
        name: str(form, "name"), metric, threshold: thresholdFromForm(metric, str(form, "threshold")),
        window_minutes: minutes(form, "window_minutes", "The window"), cooldown_minutes: minutes(form, "cooldown_minutes", "The cooldown"),
        filter_workflow: str(form, "filter_workflow") || undefined, filter_channel: (str(form, "filter_channel") || undefined) as Channel | undefined,
        workflow: str(form, "workflow"), enabled: form.get("enabled") === "on",
      },
    }));
    return { ok: true, message: "Alert rule created." };
  }, FIELDS);
}

export async function updateAlertRule(_p: FormState, form: FormData): Promise<FormState> {
  return run(form, async () => {
    const metric = str(form, "metric") as Metric; // fixed after creation; sent for the threshold's unit
    if (!Object.hasOwn(METRICS, metric)) throw new ThresholdError("Unknown metric.");
    unwrap(await (await api()).PATCH("/v1/admin/tenants/{tenant_id}/applications/{application_id}/alert-rules/{alert_rule_id}", {
      params: { path: { ...ids(form), alert_rule_id: str(form, "rule") } },
      body: {
        name: str(form, "name"), threshold: thresholdFromForm(metric, str(form, "threshold")),
        window_minutes: minutes(form, "window_minutes", "The window"), cooldown_minutes: minutes(form, "cooldown_minutes", "The cooldown"),
        filter_workflow: str(form, "filter_workflow") || null, filter_channel: (str(form, "filter_channel") || null) as Channel | null,
        workflow: str(form, "workflow"), enabled: form.get("enabled") === "on",
      },
    }));
    return { ok: true, message: "Saved." };
  });
}

export async function deleteAlertRule(_p: FormState, form: FormData): Promise<FormState> {
  return run(form, async () => {
    unwrap(await (await api()).DELETE("/v1/admin/tenants/{tenant_id}/applications/{application_id}/alert-rules/{alert_rule_id}", {
      params: { path: { ...ids(form), alert_rule_id: str(form, "rule") } },
    }));
    return { ok: true, message: "Deleted." };
  });
}
