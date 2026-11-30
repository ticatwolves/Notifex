"use server";

import { revalidatePath } from "next/cache";
import { redirect } from "next/navigation";
import { api, unwrap } from "@/server/api";
import { verifyMutation } from "@/server/csrf";
import { failure, str, type FormState } from "@/server/form";

// Console cancel and replay (ADR-017 §8): developer and up; the API applies
// the data-plane rules and audits the user.

const path = (form: FormData) => ({ tenant_id: str(form, "tenant"), application_id: str(form, "app") });
const base = (form: FormData) => `/t/${str(form, "tenant")}/apps/${str(form, "app")}`;

export async function cancelRun(_p: FormState, form: FormData): Promise<FormState> {
  try {
    await verifyMutation(form);
    const run = unwrap(await (await api()).POST("/v1/admin/tenants/{tenant_id}/applications/{application_id}/runs/{run_id}/cancel", {
      params: { path: { ...path(form), run_id: str(form, "run") } },
    }));
    revalidatePath(base(form), "layout");
    const n = run.counts?.canceled ?? 0;
    return { ok: true, message: run.status === "canceled" ? `Run canceled (${n} notification${n === 1 ? "" : "s"}).` : `Canceled ${n}; notifications already being sent will finish.` };
  } catch (e) {
    return failure(e);
  }
}

export async function replayNotification(_p: FormState, form: FormData): Promise<FormState> {
  let id = "";
  try {
    await verifyMutation(form);
    const n = unwrap(await (await api()).POST("/v1/admin/tenants/{tenant_id}/applications/{application_id}/notifications/{notification_id}/replay", {
      params: { path: { ...path(form), notification_id: str(form, "notification") } },
    }));
    id = n.id;
  } catch (e) {
    return failure(e);
  }
  revalidatePath(base(form), "layout");
  redirect(`${base(form)}/notifications/${id}`);
}
