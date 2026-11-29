import { api, unwrap } from "@/server/api";
import { verifyMutation } from "@/server/csrf";
import { failure, str } from "@/server/form";
import { contentFromForm, InputError, sample, type Channel } from "@/server/template";

// The email preview frame (ADR-017 §7, slice 6 amendment). The editor POSTs
// its unsaved template into a sandboxed iframe (no scripts, opaque origin);
// this route asks the API to render it (sanitized, in the brand layout) and
// returns the HTML under its own policy: no scripts at all, inline styles and
// https images allowed so the email looks like the real thing. The console's
// own CSP stays strict because the HTML never enters its document.

const PREVIEW_CSP = [
  "default-src 'none'",
  "style-src 'unsafe-inline'",
  "img-src https: data:",
  "font-src https: data:",
  "base-uri 'none'",
  "form-action 'none'",
  "frame-ancestors 'self'",
  "sandbox",
].join("; ");

function page(body: string, status = 200): Response {
  return new Response(body, {
    status,
    headers: {
      "Content-Type": "text/html; charset=utf-8",
      "Content-Security-Policy": PREVIEW_CSP,
      "Cache-Control": "no-store",
      "X-Content-Type-Options": "nosniff",
      "Referrer-Policy": "no-referrer",
    },
  });
}

const escape = (s: string) => s.replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[c]!);

export async function POST(request: Request) {
  const form = await request.formData();
  try {
    await verifyMutation(form);
    const channel = str(form, "channel") as Channel;
    if (channel !== "email" && channel !== "outlook") return page("<p>Only email previews render here.</p>", 400);
    const res = unwrap(await (await api()).POST("/v1/admin/tenants/{tenant_id}/applications/{application_id}/templates/preview", {
      params: { path: { tenant_id: str(form, "tenant"), application_id: str(form, "app") } },
      body: { channel, template: contentFromForm(channel, form), payload: sample(form) as never, workflow_id: str(form, "workflow") || undefined },
    }));
    if (res.html) return page(res.html);
    return page(`<pre style="font:14px/1.5 ui-monospace,monospace;white-space:pre-wrap;padding:16px">${escape(res.text ?? "")}</pre>`);
  } catch (e) {
    const msg = e instanceof InputError ? e.message : failure(e).error ?? "Preview failed.";
    return page(`<p style="font:14px system-ui;color:#b42318;padding:16px">${escape(msg)}</p>`, 400);
  }
}
