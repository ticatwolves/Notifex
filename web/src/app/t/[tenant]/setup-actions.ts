"use server";

import { revalidatePath } from "next/cache";
import { api, unwrap } from "@/server/api";
import { verifyMutation } from "@/server/csrf";
import { failure, keep, str, type FormState } from "@/server/form";
import { slug } from "@/lib/slug";
import type { components } from "@/api/schema";

// The guided setup's own actions: the same API calls the detailed pages
// make, in one go. Each is authorized and audited by the API as usual.

const APP = "/v1/admin/tenants/{tenant_id}/applications/{application_id}" as const;

// createNotification makes whatever is missing: an app with a dev
// environment, then a notification with its first channel. A failure part way
// keeps what was made; the guide then continues from there.
export async function createNotification(_p: FormState, form: FormData): Promise<FormState> {
  const tenant_id = str(form, "tenant");
  try {
    await verifyMutation(form);
    const client = await api();
    let application_id = str(form, "app");
    if (!application_id) {
      const name = str(form, "app_name");
      application_id = unwrap(await client.POST("/v1/admin/tenants/{tenant_id}/applications", {
        params: { path: { tenant_id } }, body: { name, key: slug(name, "-", "app") },
      })).id;
    }
    const path = { tenant_id, application_id };
    if (str(form, "has_env") !== "1") unwrap(await client.POST(`${APP}/environments`, { params: { path }, body: { name: "dev" } }));
    const name = str(form, "name");
    const wf = unwrap(await client.POST(`${APP}/workflows`, { params: { path }, body: { name, key: slug(name, "_", "notification") } }));
    unwrap(await client.POST(`${APP}/workflows/{workflow_id}/actions`, {
      params: { path: { ...path, workflow_id: wf.id } }, body: { channel: str(form, "channel") as components["schemas"]["Channel"], enabled: true },
    }));
    return { ok: true };
  } catch (e) {
    return keep(failure(e), form, "app_name", "name");
  } finally {
    revalidatePath(`/t/${tenant_id}`, "layout");
  }
}

export async function turnOn(_p: FormState, form: FormData): Promise<FormState> {
  const tenant_id = str(form, "tenant");
  try {
    await verifyMutation(form);
    unwrap(await (await api()).PATCH(`${APP}/workflows/{workflow_id}`, {
      params: { path: { tenant_id, application_id: str(form, "app"), workflow_id: str(form, "workflow") } }, body: { status: "active" },
    }));
  } catch (e) {
    return failure(e);
  }
  revalidatePath(`/t/${tenant_id}`, "layout");
  return { ok: true };
}
