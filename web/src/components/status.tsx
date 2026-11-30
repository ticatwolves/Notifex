// Status badges for runs and notifications.
const tone: Record<string, string> = {
  accepted: "text-muted", processing: "text-accent", completed: "text-ok", partially_failed: "text-warn", failed: "text-bad", canceled: "text-muted",
  queued: "text-muted", deferred: "text-muted", sending: "text-accent", retrying: "text-warn", sent: "text-ok", delivered: "text-ok",
  sent_unconfirmed: "text-warn", suppressed: "text-muted", expired: "text-bad",
  firing: "text-bad", ok: "text-ok",
};
export function Status({ value }: { value: string }) {
  return <span className={`text-xs font-medium uppercase tracking-wide ${tone[value] ?? "text-muted"}`}>{value.replace("_", " ")}</span>;
}
