"use client";

import { useId, useState } from "react";
import { METRICS, thresholdToForm, type Metric } from "@/lib/alerts";

const CHANNELS = ["email", "sms", "push", "slack", "outlook", "whatsapp", "webhook"] as const;
const input = "block w-full rounded-xl border-2 border-border bg-panel-2 px-3 py-2 text-sm text-fg focus:border-accent";
const HINT: Record<Metric, string> = {
  failure_rate: "Failed as a percent of accepted (accept-time rejections count in both), e.g. 5. Fires at or above it.",
  latency_p95: "Milliseconds from accept to the vendor taking it (estimated p95; scheduled and quiet-hours delays count). Fires at or above it.",
  platform_sms_remaining: "Messages left of today's platform SMS limit (UTC day). Fires at or below it; the window doesn't apply.",
};

export type RuleValue = {
  name: string; metric: Metric; threshold: number; window_minutes: number; cooldown_minutes: number;
  filter_workflow?: string | null; filter_channel?: string | null; workflow: string; enabled: boolean;
};

// AlertFields is the rule form's body. The metric is fixed once created
// (the API has no way to change it), so editing shows it as text.
export function AlertFields({ value, workflows }: { value?: RuleValue; workflows: { key: string; name: string }[] }) {
  const id = useId().replace(/[^a-zA-Z0-9_-]/g, "");
  const [metric, setMetric] = useState<Metric>(value?.metric ?? "failure_rate");
  const f = (n: string) => `a-${n}-${id}`;
  return (
    <div className="grid max-w-3xl gap-4 md:grid-cols-2">
      <div className="space-y-1 md:col-span-2">
        <label htmlFor={f("name")} className="block text-sm font-medium">Name</label>
        <input id={f("name")} name="name" required maxLength={200} defaultValue={value?.name} className={input} />
      </div>
      <div className="space-y-1">
        <label htmlFor={f("metric")} className="block text-sm font-medium">Metric</label>
        {value ? (
          <>
            <input type="hidden" name="metric" value={value.metric} />
            <p id={f("metric")} className="py-2 text-sm">{METRICS[value.metric].label} <span className="text-xs text-muted">(can&apos;t be changed)</span></p>
          </>
        ) : (
          <select id={f("metric")} name="metric" value={metric} onChange={(e) => setMetric(e.target.value as Metric)} className={input}>
            {Object.entries(METRICS).map(([k, m]) => <option key={k} value={k}>{m.label}</option>)}
          </select>
        )}
      </div>
      <div className="space-y-1">
        <label htmlFor={f("threshold")} className="block text-sm font-medium">Threshold ({METRICS[metric].unit})</label>
        <input id={f("threshold")} name="threshold" required inputMode="decimal" defaultValue={value ? thresholdToForm(value.metric, value.threshold) : undefined}
          aria-describedby={`${f("threshold")}-hint`} className={input} />
        <p id={`${f("threshold")}-hint`} className="text-xs text-muted">{HINT[metric]}</p>
      </div>
      <div className="space-y-1">
        <label htmlFor={f("window")} className="block text-sm font-medium">Window (minutes)</label>
        <input id={f("window")} name="window_minutes" type="number" required min={15} max={1440} step={1} defaultValue={value?.window_minutes ?? 60}
          aria-describedby={`${f("window")}-hint`} className={input} />
        <p id={`${f("window")}-hint`} className="text-xs text-muted">15–1440. Widened to whole hours of the hourly rollups.</p>
      </div>
      <div className="space-y-1">
        <label htmlFor={f("cooldown")} className="block text-sm font-medium">Cooldown (minutes)</label>
        <input id={f("cooldown")} name="cooldown_minutes" type="number" required min={5} max={1440} step={1} defaultValue={value?.cooldown_minutes ?? 60}
          aria-describedby={`${f("cooldown")}-hint`} className={input} />
        <p id={`${f("cooldown")}-hint`} className="text-xs text-muted">5–1440. The least time between two firings.</p>
      </div>
      <div className="space-y-1">
        <label htmlFor={f("fwf")} className="block text-sm font-medium">Only notification</label>
        <select id={f("fwf")} name="filter_workflow" defaultValue={value?.filter_workflow ?? ""} className={input}>
          <option value="">All notifications</option>
          {workflows.map((w) => <option key={w.key} value={w.key}>{w.name}</option>)}
        </select>
      </div>
      <div className="space-y-1">
        <label htmlFor={f("fch")} className="block text-sm font-medium">Only channel</label>
        <select id={f("fch")} name="filter_channel" defaultValue={value?.filter_channel ?? ""} className={input}>
          <option value="">All channels</option>
          {CHANNELS.map((c) => <option key={c} value={c}>{c}</option>)}
        </select>
      </div>
      <div className="space-y-1 md:col-span-2">
        <label htmlFor={f("wf")} className="block text-sm font-medium">Send this notification</label>
        <select id={f("wf")} name="workflow" required defaultValue={value?.workflow ?? ""} aria-describedby={`${f("wf")}-hint`} className={input}>
          <option value="" disabled>Choose a notification</option>
          {workflows.map((w) => <option key={w.key} value={w.key}>{w.name}</option>)}
        </select>
        <p id={`${f("wf")}-hint`} className="text-xs text-muted">
          Triggered once when the rule fires and once when it resolves, in this application&apos;s prod environment (else staging, else dev), with the
          details under <code>alert</code> in the payload. The run has one recipient with no address, so use webhook or channel-style Slack/Teams actions:
          email and SMS actions fail as <code>recipient_missing</code>.
        </p>
      </div>
      <label className="flex items-center gap-2 text-sm md:col-span-2">
        <input type="checkbox" name="enabled" defaultChecked={value?.enabled ?? true} className="h-4 w-4 accent-[var(--color-accent)]" /> Enabled
      </label>
    </div>
  );
}
