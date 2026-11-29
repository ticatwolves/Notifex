import "server-only";
import type { components } from "@/api/schema";
import { api, unwrap } from "./api";

export type Provider = components["schemas"]["ChannelProvider"];
export type ProviderField = components["schemas"]["ProviderField"];

export async function catalog(): Promise<Provider[]> {
  return unwrap(await (await api()).GET("/v1/admin/channel-providers")).data;
}

export class FieldInputError extends Error {}

// fieldsFromForm reads a provider's config or secret fields ("config.x",
// "secret.x") and types them from the catalog, not from the form. Blank
// optional fields are omitted; blank required ones are left to the API's
// validation (its messages are field-specific).
export function fieldsFromForm(defs: ProviderField[], form: FormData, prefix: "config" | "secret"): Record<string, string | number> {
  const out: Record<string, string | number> = {};
  for (const f of defs) {
    const raw = form.get(`${prefix}.${f.name}`);
    const v = typeof raw === "string" ? (prefix === "secret" ? raw : raw.trim()) : "";
    if (v === "") continue;
    if (f.type === "integer") {
      const n = Number(v);
      if (!Number.isInteger(n)) throw new FieldInputError(`${f.name} must be a whole number.`);
      out[f.name] = n;
    } else if (f.type === "enum" && f.values && !f.values.includes(v)) {
      throw new FieldInputError(`${f.name} must be one of ${f.values.join(", ")}.`);
    } else {
      out[f.name] = v;
    }
  }
  return out;
}
