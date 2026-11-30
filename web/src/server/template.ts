import "server-only";
import type { components } from "@/api/schema";
import { str } from "./form";

export type Channel = components["schemas"]["Channel"];
export type Content = components["schemas"]["TemplateContent"];

export class InputError extends Error {}

// json parses an optional JSON field ("" means absent).
function json(form: FormData, name: string, label: string): unknown {
  const raw = form.get(name);
  if (typeof raw !== "string" || raw.trim() === "") return undefined;
  try {
    return JSON.parse(raw);
  } catch {
    throw new InputError(`${label} isn't valid JSON.`);
  }
}

const text = (form: FormData, name: string) => {
  const v = form.get(name);
  return typeof v === "string" && v !== "" ? v : undefined; // templates keep their whitespace
};

// contentFromForm builds a channel's template content from the editor's
// fields (ADR-012 §3: which fields apply depends on the channel).
export function contentFromForm(channel: Channel, form: FormData): Content {
  switch (channel) {
    case "email":
      return { subject: text(form, "subject"), html: text(form, "html"), text: text(form, "text"), layout: str(form, "layout") === "none" ? "none" : "default" };
    case "outlook":
      return { subject: text(form, "subject"), html: text(form, "html"), text: text(form, "text") };
    case "sms":
      return { text: text(form, "text") };
    case "slack": {
      const blocks = json(form, "blocks", "Blocks");
      if (blocks !== undefined && !Array.isArray(blocks)) throw new InputError("Blocks must be a JSON array.");
      return { text: text(form, "text"), blocks: blocks as never };
    }
    case "webhook":
      return { body: json(form, "body", "Body") as Content["body"] };
    case "push": {
      const data = json(form, "data", "Data");
      if (data !== undefined && (typeof data !== "object" || data === null || Array.isArray(data))) throw new InputError("Data must be a JSON object.");
      return { title: text(form, "title"), text: text(form, "text"), data: data as never };
    }
    case "whatsapp": {
      const params = (text(form, "parameters") ?? "").split("\n").map((l) => l.trim()).filter(Boolean);
      return { template_name: str(form, "template_name") || undefined, language: str(form, "language") || undefined, parameters: params.length ? params : undefined };
    }
  }
}

// sample parses the editor's sample payload (an object, or nothing).
export function sample(form: FormData): Record<string, unknown> | undefined {
  const v = json(form, "sample", "Sample payload");
  if (v === undefined) return undefined;
  if (typeof v !== "object" || v === null || Array.isArray(v)) throw new InputError("Sample payload must be a JSON object.");
  return v as Record<string, unknown>;
}
