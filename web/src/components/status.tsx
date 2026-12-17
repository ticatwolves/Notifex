import { Icon, type IconName } from "./icons";

// Status pills for runs, notifications and alerts. The state is always in
// the text, with an icon beside it, never colour alone; failures keep the
// danger colour (ADR-017 amendment 2026-12-17: failures never softened).
type Tone = "muted" | "accent" | "ok" | "warn" | "bad";
const tone: Record<string, Tone> = {
  accepted: "muted", processing: "accent", completed: "ok", partially_failed: "warn", failed: "bad", canceled: "muted",
  queued: "muted", deferred: "muted", sending: "accent", retrying: "warn", sent: "ok", delivered: "ok",
  sent_unconfirmed: "warn", suppressed: "muted", expired: "bad",
  firing: "bad", ok: "ok",
};
const style: Record<Tone, [string, IconName]> = {
  muted: ["border-border text-muted", "clock"],
  accent: ["border-accent/50 text-fg", "zap"],
  ok: ["border-ok/50 text-ok", "check"],
  warn: ["border-warn/60 text-warn", "alert"],
  bad: ["border-bad/60 text-bad", "x"],
};
export function Status({ value }: { value: string }) {
  const [cls, icon] = style[tone[value] ?? "muted"];
  return (
    <span className={`inline-flex items-center gap-1 rounded-full border bg-panel-2 px-2 py-0.5 text-xs font-semibold ${cls}`}>
      <Icon name={icon} className="h-3 w-3" />{value.replace("_", " ")}
    </span>
  );
}
