"use server";

import { revalidatePath } from "next/cache";
import { redirect } from "next/navigation";
import { api, unwrap } from "@/server/api";
import { verifyMutation } from "@/server/csrf";
import { failure, keep, str, type FormState } from "@/server/form";
import { slug } from "@/lib/slug";
import type { components } from "@/api/schema";

// Tenant administration (Phase 6 slice 5). Every action runs the CSRF checks
// first; the API decides authorization. Ids come from hidden fields: a caller
// can only ever act with their own session's authority.

type Role = components["schemas"]["Role"];
type Channel = components["schemas"]["Channel"];
type Env = components["schemas"]["EnvironmentName"];

const T = (form: FormData) => str(form, "tenant");
const refresh = (tid: string) => revalidatePath(`/t/${tid}`, "layout");

// run wraps an action body with the CSRF check, error mapping and refresh.
async function run(form: FormData, body: () => Promise<FormState | void>, keepFields: string[] = []): Promise<FormState> {
  try {
    await verifyMutation(form);
    const out = (await body()) ?? { ok: true, message: "Saved." };
    refresh(T(form));
    return out;
  } catch (e) {
    return keep(failure(e), form, ...keepFields);
  }
}

// confirmed checks a destructive action's typed confirmation server-side too.
function confirmed(form: FormData, expect: string): void {
  if (str(form, "confirm") !== expect) throw new ConfirmError();
}
class ConfirmError extends Error {}
function confirmFailure(e: unknown): FormState | null {
  return e instanceof ConfirmError ? { error: "Type the confirmation exactly to continue." } : null;
}

// ---- tenant

export async function renameTenant(_p: FormState, form: FormData): Promise<FormState> {
  return run(form, async () => {
    unwrap(await (await api()).PATCH("/v1/admin/tenants/{tenant_id}", { params: { path: { tenant_id: T(form) } }, body: { name: str(form, "name") } }));
    return { ok: true, message: "Renamed." };
  }, ["name"]);
}

export async function deleteTenant(_p: FormState, form: FormData): Promise<FormState> {
  try {
    await verifyMutation(form);
    confirmed(form, str(form, "slug"));
    unwrap(await (await api()).DELETE("/v1/admin/tenants/{tenant_id}", { params: { path: { tenant_id: T(form) } } }));
  } catch (e) {
    return confirmFailure(e) ?? failure(e);
  }
  redirect("/?deleted=1");
}

// ---- applications

export async function createApp(_p: FormState, form: FormData): Promise<FormState> {
  let id = "";
  try {
    await verifyMutation(form);
    const app = unwrap(await (await api()).POST("/v1/admin/tenants/{tenant_id}/applications", {
      params: { path: { tenant_id: T(form) } },
      body: { name: str(form, "name"), key: str(form, "key") || slug(str(form, "name"), "-", "app"), description: str(form, "description") || undefined },
    }));
    id = app.id;
    // Keys need an environment, so start with dev. If this fails the app
    // page offers to add one.
    const env = await (await api()).POST("/v1/admin/tenants/{tenant_id}/applications/{application_id}/environments", {
      params: { path: { tenant_id: T(form), application_id: id } }, body: { name: "dev" },
    });
    if (env.error) console.error("dev environment not created", env.response.status);
  } catch (e) {
    return keep(failure(e), form, "name", "key", "description");
  }
  redirect(`/t/${T(form)}/apps/${id}`);
}

export async function updateApp(_p: FormState, form: FormData): Promise<FormState> {
  return run(form, async () => {
    unwrap(await (await api()).PATCH("/v1/admin/tenants/{tenant_id}/applications/{application_id}", {
      params: { path: { tenant_id: T(form), application_id: str(form, "app") } },
      body: { name: str(form, "name"), description: str(form, "description") },
    }));
  }, ["name", "description"]);
}

export async function deleteApp(_p: FormState, form: FormData): Promise<FormState> {
  try {
    await verifyMutation(form);
    confirmed(form, str(form, "key"));
    unwrap(await (await api()).DELETE("/v1/admin/tenants/{tenant_id}/applications/{application_id}", {
      params: { path: { tenant_id: T(form), application_id: str(form, "app") } },
    }));
  } catch (e) {
    return confirmFailure(e) ?? failure(e);
  }
  refresh(T(form));
  redirect(`/t/${T(form)}/apps`);
}

export async function addEnvironment(_p: FormState, form: FormData): Promise<FormState> {
  return run(form, async () => {
    unwrap(await (await api()).POST("/v1/admin/tenants/{tenant_id}/applications/{application_id}/environments", {
      params: { path: { tenant_id: T(form), application_id: str(form, "app") } },
      body: { name: str(form, "name") as Env },
    }));
    return { ok: true, message: "Environment added." };
  });
}

export async function deleteEnvironment(_p: FormState, form: FormData): Promise<FormState> {
  return run(form, async () => {
    unwrap(await (await api()).DELETE("/v1/admin/tenants/{tenant_id}/applications/{application_id}/environments/{environment_id}", {
      params: { path: { tenant_id: T(form), application_id: str(form, "app"), environment_id: str(form, "environment") } },
    }));
    return { ok: true, message: "Environment deleted." };
  });
}

// ---- API keys (the plaintext is returned once, in this response only)

export async function createKey(_p: FormState, form: FormData): Promise<FormState> {
  return run(form, async () => {
    const scopes = form.getAll("scopes").filter((s): s is string => typeof s === "string");
    const res = unwrap(await (await api()).POST("/v1/admin/tenants/{tenant_id}/applications/{application_id}/api-keys", {
      params: { path: { tenant_id: T(form), application_id: str(form, "app") } },
      body: {
        environment_id: str(form, "environment"), name: str(form, "name"),
        kind: str(form, "kind") === "terraform" ? "terraform" : "backend",
        scopes: str(form, "access") === "limited" ? scopes : undefined,
      },
    }));
    return { ok: true, oneTime: { label: `New key "${res.api_key.name}"`, value: res.key } };
  }, ["name"]);
}

export async function revokeKey(_p: FormState, form: FormData): Promise<FormState> {
  return run(form, async () => {
    unwrap(await (await api()).POST("/v1/admin/tenants/{tenant_id}/applications/{application_id}/api-keys/{api_key_id}/revoke", {
      params: { path: { tenant_id: T(form), application_id: str(form, "app"), api_key_id: str(form, "key_id") } },
    }));
    return { ok: true, message: "Revoked." };
  });
}

export async function rotateKey(_p: FormState, form: FormData): Promise<FormState> {
  return run(form, async () => {
    const grace = Number(str(form, "grace") || "86400");
    const res = unwrap(await (await api()).POST("/v1/admin/tenants/{tenant_id}/applications/{application_id}/api-keys/{api_key_id}/rotate", {
      params: { path: { tenant_id: T(form), application_id: str(form, "app"), api_key_id: str(form, "key_id") } },
      body: { grace_period_seconds: grace },
    }));
    return { ok: true, oneTime: { label: `Replacement key (the old one stops working at ${res.old_key_revoked_at.replace("T", " ").slice(0, 16)} UTC)`, value: res.key } };
  });
}

// ---- members and invitations

export async function changeRole(_p: FormState, form: FormData): Promise<FormState> {
  return run(form, async () => {
    unwrap(await (await api()).PATCH("/v1/admin/tenants/{tenant_id}/members/{user_id}", {
      params: { path: { tenant_id: T(form), user_id: str(form, "user") } },
      body: { role: str(form, "role") as Role },
    }));
    return { ok: true, message: "Role changed." };
  });
}

export async function removeMember(_p: FormState, form: FormData): Promise<FormState> {
  const self = str(form, "self") === "1";
  try {
    await verifyMutation(form);
    unwrap(await (await api()).DELETE("/v1/admin/tenants/{tenant_id}/members/{user_id}", {
      params: { path: { tenant_id: T(form), user_id: str(form, "user") } },
    }));
  } catch (e) {
    return failure(e);
  }
  if (self) redirect("/"); // left the tenant
  refresh(T(form));
  return { ok: true, message: "Removed." };
}

export async function invite(_p: FormState, form: FormData): Promise<FormState> {
  return run(form, async () => {
    unwrap(await (await api()).POST("/v1/admin/tenants/{tenant_id}/invitations", {
      params: { path: { tenant_id: T(form) } },
      body: { email: str(form, "email"), role: str(form, "role") as Role },
    }));
    return { ok: true, message: "Invitation sent." };
  }, ["email"]);
}

export async function revokeInvitation(_p: FormState, form: FormData): Promise<FormState> {
  return run(form, async () => {
    unwrap(await (await api()).DELETE("/v1/admin/tenants/{tenant_id}/invitations/{invitation_id}", {
      params: { path: { tenant_id: T(form), invitation_id: str(form, "invitation") } },
    }));
    return { ok: true, message: "Invitation revoked." };
  });
}

// ---- brand and policy (PUT replaces the whole profile; blank fields are unset)

function opt(form: FormData, name: string): string | undefined {
  return str(form, name) || undefined;
}

function brandFromForm(form: FormData) {
  const colors = Object.fromEntries((["primary", "secondary", "background", "text"] as const)
    .map((c) => [c, opt(form, `color_${c}`)]).filter(([, v]) => v));
  const email = { from_name: opt(form, "from_name"), reply_to: opt(form, "reply_to") };
  return {
    display_name: opt(form, "display_name"), logo_url: opt(form, "logo_url"), support_url: opt(form, "support_url"),
    footer_text: opt(form, "footer_text"), legal_text: opt(form, "legal_text"), default_locale: opt(form, "default_locale"),
    colors: Object.keys(colors).length ? colors : undefined,
    email: email.from_name || email.reply_to ? email : undefined,
  };
}

export async function saveBrand(_p: FormState, form: FormData): Promise<FormState> {
  return run(form, async () => {
    unwrap(await (await api()).PUT("/v1/admin/tenants/{tenant_id}/brand", { params: { path: { tenant_id: T(form) } }, body: brandFromForm(form) }));
    return { ok: true, message: "Brand saved." };
  });
}

// ---- application overrides (blank inherits from the tenant)

const appPath = (form: FormData) => ({ tenant_id: T(form), application_id: str(form, "app") });

export async function saveAppBrand(_p: FormState, form: FormData): Promise<FormState> {
  return run(form, async () => {
    unwrap(await (await api()).PUT("/v1/admin/tenants/{tenant_id}/applications/{application_id}/brand", { params: { path: appPath(form) }, body: brandFromForm(form) }));
    return { ok: true, message: "Brand override saved." };
  });
}

export async function clearAppBrand(_p: FormState, form: FormData): Promise<FormState> {
  return run(form, async () => {
    unwrap(await (await api()).DELETE("/v1/admin/tenants/{tenant_id}/applications/{application_id}/brand", { params: { path: appPath(form) } }));
    return { ok: true, message: "Override removed; the workspace brand applies." };
  });
}

export async function saveAppPolicy(_p: FormState, form: FormData): Promise<FormState> {
  return run(form, async () => {
    const custom = str(form, "channels_mode") === "custom";
    const allowed = form.getAll("allowed_channels").filter((c): c is Channel => CHANNELS.includes(c as Channel));
    const limits: Partial<Record<Channel, number>> = {};
    for (const c of CHANNELS) {
      const v = str(form, `rate_${c}`);
      if (v) limits[c] = Number(v);
    }
    const quiet = str(form, "quiet_mode") === "custom"
      ? { start: str(form, "quiet_start"), end: str(form, "quiet_end"), timezone: str(form, "quiet_timezone"), use_recipient_timezone: str(form, "quiet_recipient_tz") === "on" }
      : undefined;
    const attempts = str(form, "max_attempts");
    unwrap(await (await api()).PUT("/v1/admin/tenants/{tenant_id}/applications/{application_id}/policy", {
      params: { path: appPath(form) },
      body: {
        allowed_channels: custom ? allowed : undefined,
        quiet_hours: quiet,
        rate_limits_per_minute: Object.keys(limits).length ? limits : undefined,
        max_attempts: attempts ? Number(attempts) : undefined,
      },
    }));
    return { ok: true, message: "Policy override saved." };
  });
}

export async function clearAppPolicy(_p: FormState, form: FormData): Promise<FormState> {
  return run(form, async () => {
    unwrap(await (await api()).DELETE("/v1/admin/tenants/{tenant_id}/applications/{application_id}/policy", { params: { path: appPath(form) } }));
    return { ok: true, message: "Override removed; the workspace policy applies." };
  });
}

const CHANNELS: Channel[] = ["email", "sms", "push", "slack", "outlook", "whatsapp", "webhook"];

export async function savePolicy(_p: FormState, form: FormData): Promise<FormState> {
  return run(form, async () => {
    const allowed = form.getAll("allowed_channels").filter((c): c is Channel => CHANNELS.includes(c as Channel));
    const limits: Partial<Record<Channel, number>> = {};
    for (const c of CHANNELS) {
      const v = str(form, `rate_${c}`);
      if (v) limits[c] = Number(v);
    }
    const quiet = str(form, "quiet_enabled") === "on"
      ? { start: str(form, "quiet_start"), end: str(form, "quiet_end"), timezone: str(form, "quiet_timezone"),
          use_recipient_timezone: str(form, "quiet_recipient_tz") === "on" }
      : null;
    unwrap(await (await api()).PUT("/v1/admin/tenants/{tenant_id}/policy", {
      params: { path: { tenant_id: T(form) } },
      body: {
        allowed_channels: allowed, quiet_hours: quiet, rate_limits_per_minute: limits,
        max_attempts: Number(str(form, "max_attempts") || "5"),
        payload_retention_days: Number(str(form, "payload_retention_days") || "7"),
      },
    }));
    return { ok: true, message: "Policy saved." };
  });
}
