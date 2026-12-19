import "server-only";
import type { components } from "@/api/schema";
import { api, ApiError, unwrap } from "./api";
import { samplePayload } from "./sample";
import { payloadFrom } from "./snippets";

type Workflow = components["schemas"]["Workflow"];
const APP = "/v1/admin/tenants/{tenant_id}/applications/{application_id}" as const;

// enabledChannels are the channels a request would use.
export const enabledChannels = (wf: Workflow) => wf.actions.filter((a) => a.enabled).map((a) => a.channel);

// examplePayload is a payload the notification accepts: from its schema when
// it has one, otherwise from the values its messages use.
export async function examplePayload(tenantID: string, appID: string, wf: Workflow): Promise<Record<string, unknown>> {
  if (wf.payload_schema) return JSON.parse(samplePayload(wf.payload_schema)) as Record<string, unknown>;
  const client = await api();
  const path = { tenant_id: tenantID, application_id: appID, workflow_id: wf.id };
  const messages = await Promise.all(wf.actions.filter((a) => a.enabled && a.locales.length).map(async (a) => {
    try {
      return unwrap(await client.GET(`${APP}/workflows/{workflow_id}/actions/{action_id}/templates/{locale}`, {
        params: { path: { ...path, action_id: a.id, locale: a.locales.includes("en") ? "en" : a.locales[0]! } },
      }));
    } catch (e) {
      if (e instanceof ApiError) return {}; // an example without its values still helps
      throw e;
    }
  }));
  return payloadFrom(messages);
}

// firstLanguage is the language a first message is written in: the one used
// for recipients who don't ask for another.
export async function firstLanguage(tenantID: string, appID: string): Promise<string> {
  try {
    const b = unwrap(await (await api()).GET(`${APP}/brand`, { params: { path: { tenant_id: tenantID, application_id: appID } } }));
    return b.effective.default_locale || "en";
  } catch (e) {
    if (e instanceof ApiError) return "en";
    throw e;
  }
}
