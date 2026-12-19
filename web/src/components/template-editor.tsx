"use client";

import Link from "next/link";
import { useActionState, useCallback, useEffect, useRef, useState, useTransition } from "react";
import { empty } from "@/lib/form-state";
import { smsSegments } from "@/lib/sms";
import { preview, saveTemplate, type PreviewState } from "@/app/t/[tenant]/apps/[app]/workflows/actions";
import type { components } from "@/api/schema";
import { Csrf, Notice, Submit } from "./form";

type Template = Partial<components["schemas"]["Template"]>;
type Channel = components["schemas"]["Channel"];

const box = "block w-full rounded-xl border-2 border-border bg-panel-2 px-3 py-2 font-mono text-sm";

function Area({ name, label, rows = 4, value, hint, onInput }: { name: string; label: string; rows?: number; value?: string; hint?: string; onInput?: (v: string) => void }) {
  return (
    <div className="space-y-1">
      <label htmlFor={`t-${name}`} className="block text-sm font-medium">{label}</label>
      <textarea id={`t-${name}`} name={name} rows={rows} defaultValue={value} spellCheck={false} className={box}
        aria-describedby={hint ? `t-${name}-hint` : undefined} onInput={(e) => onInput?.((e.target as HTMLTextAreaElement).value)} />
      {hint ? <p id={`t-${name}-hint`} className="text-xs text-muted">{hint}</p> : null}
    </div>
  );
}

function Line({ name, label, value, hint }: { name: string; label: string; value?: string; hint?: string }) {
  return (
    <div className="space-y-1">
      <label htmlFor={`t-${name}`} className="block text-sm font-medium">{label}</label>
      <input id={`t-${name}`} name={name} defaultValue={value} spellCheck={false} className={box} aria-describedby={hint ? `t-${name}-hint` : undefined} />
      {hint ? <p id={`t-${name}-hint`} className="text-xs text-muted">{hint}</p> : null}
    </div>
  );
}

const pretty = (v: unknown) => (v === undefined ? "" : JSON.stringify(v, null, 2));

// TemplateEditor edits one locale's template for one channel, with a live
// preview rendered by the API (ADR-012, ADR-017 §6–7).
export function TemplateEditor(props: {
  csrf: string; tenant: string; app: string; workflow: string; action: string; locale: string;
  channel: Channel; template: Template; canEdit: boolean; samplePayload: string; done?: { href: string; label: string };
}) {
  const { channel, template: t } = props;
  const form = useRef<HTMLFormElement>(null);
  const frameForm = useRef<HTMLFormElement>(null);
  const [saved, save] = useActionState(saveTemplate, empty);
  const [saving, startSave] = useTransition();
  const [pv, setPv] = useState<PreviewState>({});
  const [smsText, setSmsText] = useState(t.text ?? "");
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const seq = useRef(0); // previews can finish out of order: only the latest counts
  const isEmail = channel === "email" || channel === "outlook";

  const refresh = useCallback(() => {
    if (!form.current) return;
    const fd = new FormData(form.current);
    const n = ++seq.current;
    preview(fd).then(
      (r) => { if (n === seq.current) setPv(r); },
      () => { if (n === seq.current) setPv({ error: "Preview failed." }); },
    );
    if (isEmail && frameForm.current) {
      // Copy the fields into the frame form and post it into the sandbox.
      const ff = frameForm.current;
      ff.replaceChildren();
      for (const [k, v] of fd.entries()) {
        const input = document.createElement("input");
        input.type = "hidden";
        input.name = k;
        input.value = typeof v === "string" ? v : "";
        ff.appendChild(input);
      }
      ff.submit();
    }
  }, [isEmail]);

  const schedule = useCallback(() => {
    if (timer.current) clearTimeout(timer.current);
    timer.current = setTimeout(refresh, 400);
  }, [refresh]);

  useEffect(() => {
    refresh();
    return () => { if (timer.current) clearTimeout(timer.current); };
  }, [refresh]);

  const live = channel === "sms" ? smsSegments(smsText) : null;
  const r = pv.result;
  return (
    <div className="grid gap-8 xl:grid-cols-2">
      <form ref={form} onInput={schedule} onSubmit={(e) => { e.preventDefault(); const fd = new FormData(e.currentTarget); startSave(() => save(fd)); }} className="space-y-4">
        <Csrf token={props.csrf} />
        {(["tenant", "app", "workflow", "action", "locale", "channel"] as const).map((k) => (
          <input key={k} type="hidden" name={k} value={k === "channel" ? channel : (props as unknown as Record<string, string>)[k]} />
        ))}
        <fieldset disabled={!props.canEdit} className="space-y-4">
          {isEmail ? (
            <>
              <Line name="subject" label="Subject" value={t.subject} />
              <Area name="html" label="HTML body" rows={10} value={t.html} hint="Sanitized when rendered; email clients see the brand layout around it." />
              <Area name="text" label="Plain-text body" rows={6} value={t.text} />
              {channel === "email" ? (
                <label className="flex items-center gap-2 text-sm"><input type="checkbox" name="layout" value="none" defaultChecked={t.layout === "none"} /> Send without the brand layout</label>
              ) : null}
            </>
          ) : null}
          {channel === "sms" ? (
            <div>
              <Area name="text" label="Message" rows={5} value={t.text} onInput={setSmsText} />
              {live ? (
                <p className="mt-1 text-xs text-muted" aria-live="polite">
                  As typed: {live.encoding === "gsm7" ? "GSM-7" : "UCS-2"}, {live.units} {live.encoding === "gsm7" ? "characters" : "units"}, {live.segments} segment{live.segments === 1 ? "" : "s"}
                  {live.ucs2.length ? ` (UCS-2 because of ${live.ucs2.join(" ")})` : ""}. At most 3 segments after rendering.
                </p>
              ) : null}
            </div>
          ) : null}
          {channel === "slack" ? (<><Area name="text" label="Text" rows={4} value={t.text} /><Area name="blocks" label="Blocks (JSON array, optional)" rows={8} value={pretty(t.blocks)} /></>) : null}
          {channel === "webhook" ? <Area name="body" label="Body (JSON)" rows={10} value={pretty(t.body)} hint="String values are templates." /> : null}
          {channel === "push" ? (<><Line name="title" label="Title" value={t.title} /><Area name="text" label="Body" rows={3} value={t.text} /><Area name="data" label="Data (JSON object, optional)" rows={5} value={pretty(t.data)} /></>) : null}
          {channel === "whatsapp" ? (
            <>
              <Line name="template_name" label="Approved template name" value={t.template_name} hint="As approved in Meta Business Manager." />
              <Line name="language" label="Language code" value={t.language} hint="e.g. en_US" />
              <Area name="parameters" label="Body parameters, one per line" rows={4} value={(t.parameters ?? []).join("\n")} hint="Each line is a template." />
            </>
          ) : null}
        </fieldset>
        <Area name="sample" label="Sample payload for the preview (JSON)" hint="Example values for your placeholders. Only used for the preview." rows={6} value={props.samplePayload} />
        {props.canEdit ? <Submit pending={saving}>Save message</Submit> : null}
        <Notice state={saved} />
        {saved.ok && props.done ? <Link href={props.done.href} className="inline-flex rounded-full bg-accent px-5 py-2.5 text-sm font-bold text-on-accent hover:brightness-110">{props.done.label}</Link> : null}
      </form>

      <section aria-labelledby="preview-h" className="space-y-3">
        <h2 id="preview-h" className="text-sm font-semibold font-semibold text-muted">Preview</h2>
        <div aria-live="polite">
          {pv.error ? <Notice state={{ error: pv.error }} /> : null}
          {r?.warnings?.length ? (
            <ul className="space-y-1 rounded-2xl border border-warn/40 bg-panel p-3 text-sm">
              {r.warnings.map((w, i) => <li key={i}><span className="font-mono text-xs">{w.field}{w.line ? `:${w.line}` : ""}</span> {w.message}</li>)}
            </ul>
          ) : null}
        </div>
        {r?.subject !== undefined ? <p className="text-sm"><span className="text-muted">Subject: </span>{r.subject}</p> : null}
        {r?.title !== undefined ? <p className="text-sm"><span className="text-muted">Title: </span>{r.title}</p> : null}
        {isEmail ? (
          <iframe name={`preview-${props.action}`} title="Email preview" sandbox="" className="h-[520px] w-full rounded-2xl border border-border bg-white" />
        ) : null}
        {!isEmail && r?.text !== undefined ? <pre className="whitespace-pre-wrap rounded-2xl border border-border bg-panel p-3 text-sm">{r.text}</pre> : null}
        {r?.sms ? (
          <p className="text-sm">Rendered: {r.sms.encoding === "gsm7" ? "GSM-7" : "UCS-2"}, {r.sms.units} units, {r.sms.segments} segment{r.sms.segments === 1 ? "" : "s"}.</p>
        ) : null}
        {r?.blocks || r?.body !== undefined || r?.data || r?.parameters ? (
          <pre className="max-h-96 overflow-auto rounded-2xl border border-border bg-panel p-3 text-xs">{pretty(r.blocks ?? r.body ?? r.data ?? r.parameters)}</pre>
        ) : null}
        {r?.template_name ? <p className="text-sm"><span className="text-muted">Template: </span>{r.template_name}</p> : null}
      </section>
      {isEmail ? <form ref={frameForm} method="post" action="/preview/email" target={`preview-${props.action}`} hidden /> : null}
    </div>
  );
}
