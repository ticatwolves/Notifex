"use server";

import { revalidatePath } from "next/cache";
import { redirect } from "next/navigation";
import { api, unwrap } from "@/server/api";
import { verifyMutation } from "@/server/csrf";
import { failure, keep, str, type FormState } from "@/server/form";
import { contentFromForm, InputError, sample, type Channel } from "@/server/template";
import { slug } from "@/lib/slug";
import type { components } from "@/api/schema";

// Workflows, actions and templates (Phase 6 slice 6). CSRF first; the API
// authorizes; ids come from hidden fields.

const ids = (form: FormData) => ({ tenant_id: str(form, "tenant"), application_id: str(form, "app") });
const base = (form: FormData) => `/t/${str(form, "tenant")}/apps/${str(form, "app")}/workflows`;

function fail(e: unknown, form: FormData, ...fields: string[]): FormState {
  if (e instanceof InputError) return keep({ error: e.message }, form, ...fields);
  return keep(failure(e), form, ...fields);
}

async function run(form: FormData, body: () => Promise<FormState | void>, fields: string[] = []): Promise<FormState> {
  try {
    await verifyMutation(form);
    const out = (await body()) ?? { ok: true, message: "Saved." };
    revalidatePath(base(form), "layout");
    return out;
  } catch (e) {
    return fail(e, form, ...fields);
  }
}

export async function createWorkflow(_p: FormState, form: FormData): Promise<FormState> {
  let id = "";
  try {
    await verifyMutation(form);
    const wf = unwrap(await (await api()).POST("/v1/admin/tenants/{tenant_id}/applications/{application_id}/workflows", {
      params: { path: ids(form) },
      body: { key: str(form, "key") || slug(str(form, "name"), "_", "notification"), name: str(form, "name"), description: str(form, "description") || undefined },
    }));
    id = wf.id;
  } catch (e) {
    return fail(e, form, "key", "name", "description");
  }
  redirect(`${base(form)}/${id}`);
}

const wfPath = (form: FormData) => ({ ...ids(form), workflow_id: str(form, "workflow") });

export async function updateWorkflow(_p: FormState, form: FormData): Promise<FormState> {
  return run(form, async () => {
    unwrap(await (await api()).PATCH("/v1/admin/tenants/{tenant_id}/applications/{application_id}/workflows/{workflow_id}", {
      params: { path: wfPath(form) }, body: { name: str(form, "name"), description: str(form, "description") },
    }));
  }, ["name", "description"]);
}

export async function setWorkflowStatus(_p: FormState, form: FormData): Promise<FormState> {
  return run(form, async () => {
    const status = str(form, "status") as components["schemas"]["WorkflowStatus"];
    unwrap(await (await api()).PATCH("/v1/admin/tenants/{tenant_id}/applications/{application_id}/workflows/{workflow_id}", {
      params: { path: wfPath(form) }, body: { status },
    }));
    return { ok: true, message: `Now ${status}.` };
  });
}

export async function setTerraformExposure(_p: FormState, form: FormData): Promise<FormState> {
  return run(form, async () => {
    const exposed = str(form, "exposed") === "true";
    unwrap(await (await api()).PATCH("/v1/admin/tenants/{tenant_id}/applications/{application_id}/workflows/{workflow_id}", {
      params: { path: wfPath(form) }, body: { exposed_to_terraform: exposed },
    }));
    return { ok: true, message: exposed ? "Exposed to Terraform." : "No longer exposed to Terraform." };
  });
}

export async function saveSchema(_p: FormState, form: FormData): Promise<FormState> {
  return run(form, async () => {
    const raw = str(form, "payload_schema");
    let schema: Record<string, unknown> | null = null;
    if (raw) {
      try {
        schema = JSON.parse(raw);
      } catch {
        throw new InputError("The schema isn't valid JSON.");
      }
      if (typeof schema !== "object" || schema === null || Array.isArray(schema)) throw new InputError("The schema must be a JSON object.");
    }
    unwrap(await (await api()).PATCH("/v1/admin/tenants/{tenant_id}/applications/{application_id}/workflows/{workflow_id}", {
      params: { path: wfPath(form) }, body: { payload_schema: schema as never }, // free-form JSON Schema
    }));
    return { ok: true, message: schema ? "Schema saved." : "Schema removed." };
  }, ["payload_schema"]);
}

export async function deleteWorkflow(_p: FormState, form: FormData): Promise<FormState> {
  try {
    await verifyMutation(form);
    if (str(form, "confirm") !== str(form, "key")) return { error: "Type the confirmation exactly to continue." };
    unwrap(await (await api()).DELETE("/v1/admin/tenants/{tenant_id}/applications/{application_id}/workflows/{workflow_id}", { params: { path: wfPath(form) } }));
  } catch (e) {
    return fail(e, form);
  }
  revalidatePath(base(form), "layout");
  redirect(base(form));
}

export async function addAction(_p: FormState, form: FormData): Promise<FormState> {
  return run(form, async () => {
    unwrap(await (await api()).POST("/v1/admin/tenants/{tenant_id}/applications/{application_id}/workflows/{workflow_id}/actions", {
      params: { path: wfPath(form) }, body: { channel: str(form, "channel") as Channel, enabled: true },
    }));
    return { ok: true, message: "Channel added." };
  });
}

const actPath = (form: FormData) => ({ ...wfPath(form), action_id: str(form, "action") });

export async function setActionEnabled(_p: FormState, form: FormData): Promise<FormState> {
  return run(form, async () => {
    const enabled = str(form, "enabled") === "true";
    unwrap(await (await api()).PATCH("/v1/admin/tenants/{tenant_id}/applications/{application_id}/workflows/{workflow_id}/actions/{action_id}", {
      params: { path: actPath(form) }, body: { enabled },
    }));
    return { ok: true, message: enabled ? "Enabled." : "Disabled." };
  });
}

export async function deleteAction(_p: FormState, form: FormData): Promise<FormState> {
  return run(form, async () => {
    unwrap(await (await api()).DELETE("/v1/admin/tenants/{tenant_id}/applications/{application_id}/workflows/{workflow_id}/actions/{action_id}", {
      params: { path: actPath(form) },
    }));
    return { ok: true, message: "Channel removed." };
  });
}

const TEMPLATE_FIELDS = ["subject", "html", "text", "layout", "blocks", "body", "title", "data", "template_name", "language", "parameters", "sample"];

export async function saveTemplate(_p: FormState, form: FormData): Promise<FormState> {
  return run(form, async () => {
    const channel = str(form, "channel") as Channel;
    unwrap(await (await api()).PUT("/v1/admin/tenants/{tenant_id}/applications/{application_id}/workflows/{workflow_id}/actions/{action_id}/templates/{locale}", {
      params: { path: { ...actPath(form), locale: str(form, "locale") } }, body: contentFromForm(channel, form),
    }));
    return { ok: true, message: "Message saved." };
  }, TEMPLATE_FIELDS);
}

export async function deleteTemplate(_p: FormState, form: FormData): Promise<FormState> {
  try {
    await verifyMutation(form);
    unwrap(await (await api()).DELETE("/v1/admin/tenants/{tenant_id}/applications/{application_id}/workflows/{workflow_id}/actions/{action_id}/templates/{locale}", {
      params: { path: { ...actPath(form), locale: str(form, "locale") } },
    }));
  } catch (e) {
    return fail(e, form);
  }
  revalidatePath(base(form), "layout");
  redirect(`${base(form)}/${str(form, "workflow")}`);
}

export type PreviewState = { result?: components["schemas"]["PreviewResult"]; error?: string };

// preview renders the editor's unsaved template with the sample payload.
// The email HTML is not returned here: it's shown by the sandboxed frame
// route (/preview/email), never inserted into the console's own document.
export async function preview(form: FormData): Promise<PreviewState> {
  try {
    await verifyMutation(form);
    const channel = str(form, "channel") as Channel;
    const res = unwrap(await (await api()).POST("/v1/admin/tenants/{tenant_id}/applications/{application_id}/templates/preview", {
      params: { path: ids(form) },
      body: { channel, template: contentFromForm(channel, form), payload: sample(form) as never, workflow_id: str(form, "workflow") || undefined },
    }));
    return { result: { ...res, html: undefined } };
  } catch (e) {
    if (e instanceof InputError) return { error: e.message };
    return { error: failure(e).error };
  }
}
