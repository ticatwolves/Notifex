"use server";

import { revalidatePath } from "next/cache";
import { redirect } from "next/navigation";
import { api, unwrap } from "@/server/api";
import { catalog, FieldInputError, fieldsFromForm } from "@/server/catalog";
import { verifyMutation } from "@/server/csrf";
import { failure, keep, str, type FormState } from "@/server/form";
import type { components } from "@/api/schema";

// Channel credentials (Phase 6 slice 7, ADR-013). Secrets are write-only:
// they go from the form to the API and are never rendered, logged or echoed
// back in form state (only names and non-secret fields are kept on error).

type Channel = components["schemas"]["Channel"];
const T = (form: FormData) => str(form, "tenant");
const nonSecret = (form: FormData) => [...form.keys()].filter((k) => k === "name" || k.startsWith("config."));

function fail(e: unknown, form: FormData): FormState {
  if (e instanceof FieldInputError) return keep({ error: e.message }, form, ...nonSecret(form));
  return keep(failure(e), form, ...nonSecret(form));
}

async function providerOf(form: FormData) {
  const channel = str(form, "channel") as Channel;
  const provider = str(form, "provider");
  const p = (await catalog()).find((x) => x.channel === channel && x.provider === provider);
  if (!p) throw new FieldInputError("Unknown provider.");
  return p;
}

export async function createCredential(_p: FormState, form: FormData): Promise<FormState> {
  let id = "";
  let generated: string | undefined;
  try {
    await verifyMutation(form);
    const p = await providerOf(form);
    const scope = str(form, "scope");
    // The environment option carries its application: "app_…|env_…".
    const [envApp, envID] = str(form, "environment").split("|");
    const res = unwrap(await (await api()).POST("/v1/admin/tenants/{tenant_id}/channel-credentials", {
      params: { path: { tenant_id: T(form) } },
      body: {
        channel: p.channel, provider: p.provider, name: str(form, "name"),
        application_id: scope === "application" ? str(form, "application_id") || undefined : scope === "environment" ? envApp || undefined : undefined,
        environment_id: scope === "environment" ? envID || undefined : undefined,
        config: fieldsFromForm(p.config_fields, form, "config") as never,
        secret: p.secret_fields.length ? (fieldsFromForm(p.secret_fields, form, "secret") as never) : undefined,
      },
    }));
    id = res.credential.id;
    generated = res.generated_secret;
  } catch (e) {
    return fail(e, form);
  }
  revalidatePath(`/t/${T(form)}/credentials`, "layout");
  // A generated signing secret is shown once, here; everything else goes to the detail page.
  if (generated) return { ok: true, oneTime: { label: "Webhook signing secret: verify each delivery's webhook-signature header (HMAC-SHA256 over webhook-id, webhook-timestamp and the body) with it", value: generated } };
  redirect(`/t/${T(form)}/credentials/${id}`);
}

const credPath = (form: FormData) => ({ tenant_id: T(form), credential_id: str(form, "credential") });

export async function updateCredential(_p: FormState, form: FormData): Promise<FormState> {
  try {
    await verifyMutation(form);
    const p = await providerOf(form);
    unwrap(await (await api()).PATCH("/v1/admin/tenants/{tenant_id}/channel-credentials/{credential_id}", {
      params: { path: credPath(form) },
      body: { name: str(form, "name"), config: fieldsFromForm(p.config_fields, form, "config") as never },
    }));
    revalidatePath(`/t/${T(form)}/credentials`, "layout");
    return { ok: true, message: "Saved." };
  } catch (e) {
    return fail(e, form);
  }
}

export async function setCredentialEnabled(_p: FormState, form: FormData): Promise<FormState> {
  try {
    await verifyMutation(form);
    const enabled = str(form, "enabled") === "true";
    unwrap(await (await api()).PATCH("/v1/admin/tenants/{tenant_id}/channel-credentials/{credential_id}", {
      params: { path: credPath(form) }, body: { enabled },
    }));
    revalidatePath(`/t/${T(form)}/credentials`, "layout");
    return { ok: true, message: enabled ? "Enabled." : "Disabled." };
  } catch (e) {
    return fail(e, form);
  }
}

export async function rotateCredential(_p: FormState, form: FormData): Promise<FormState> {
  try {
    await verifyMutation(form);
    const p = await providerOf(form);
    const res = unwrap(await (await api()).POST("/v1/admin/tenants/{tenant_id}/channel-credentials/{credential_id}/rotate", {
      params: { path: credPath(form) },
      body: { secret: fieldsFromForm(p.secret_fields, form, "secret") as never },
    }));
    revalidatePath(`/t/${T(form)}/credentials`, "layout");
    if (res.generated_secret) return { ok: true, oneTime: { label: "New webhook signing secret", value: res.generated_secret } };
    return { ok: true, message: `Secret replaced${res.credential.secret_hint ? ` (now …${res.credential.secret_hint})` : ""}.` };
  } catch (e) {
    return fail(e, form);
  }
}

export async function deleteCredential(_p: FormState, form: FormData): Promise<FormState> {
  try {
    await verifyMutation(form);
    if (str(form, "confirm") !== str(form, "name_expected")) return { error: "Type the confirmation exactly to continue." };
    unwrap(await (await api()).DELETE("/v1/admin/tenants/{tenant_id}/channel-credentials/{credential_id}", { params: { path: credPath(form) } }));
  } catch (e) {
    return fail(e, form);
  }
  revalidatePath(`/t/${T(form)}/credentials`, "layout");
  redirect(`/t/${T(form)}/credentials`);
}
