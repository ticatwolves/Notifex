import type { components } from "@/api/schema";

type Field = components["schemas"]["ProviderField"];
const box = "block w-full rounded-xl border-2 border-border bg-panel-2 px-3 py-2 text-sm";

export function humanize(name: string): string {
  const words = name.split("_").map((w) => ({ url: "URL", id: "ID", sid: "SID", arn: "ARN", api: "API", tls: "TLS", json: "JSON", waba: "WABA", fcm: "FCM", apns: "APNs" })[w] ?? w);
  const s = words.join(" ");
  return s.charAt(0).toUpperCase() + s.slice(1);
}

// Multi-line secrets (a service-account JSON, a PEM private key).
const multiline = (name: string) => name.includes("json") || name.includes("private_key");

// ProviderFields renders a provider's config or secret fields from the
// catalog (ADR-013). Secret inputs are write-only: never given a value.
export function ProviderFields({ fields, prefix, values }: { fields: Field[]; prefix: "config" | "secret"; values?: Record<string, unknown> }) {
  if (fields.length === 0) return null;
  return (
    <fieldset className="space-y-4">
      <legend className="text-sm font-semibold">{prefix === "config" ? "Settings" : "Secret"}</legend>
      {prefix === "secret" ? <p className="text-xs text-muted">Stored encrypted and never shown again; only its last 4 characters are kept as a hint.</p> : null}
      {fields.map((f) => {
        const id = `${prefix}-${f.name}`;
        const name = `${prefix}.${f.name}`;
        const label = `${humanize(f.name)}${f.required ? "" : " (optional)"}`;
        const current = values?.[f.name];
        const hint = f.description ? <p id={`${id}-hint`} className="text-xs text-muted">{f.description}</p> : null;
        const described = f.description ? `${id}-hint` : undefined;
        return (
          <div key={f.name} className="space-y-1">
            <label htmlFor={id} className="block text-sm font-medium">{label}</label>
            {prefix === "secret" ? (
              multiline(f.name) ? (
                <textarea id={id} name={name} rows={6} required={f.required} autoComplete="off" spellCheck={false} aria-describedby={described} className={`${box} font-mono`} />
              ) : (
                <input id={id} name={name} type="password" required={f.required} autoComplete="new-password" spellCheck={false} aria-describedby={described} className={box} />
              )
            ) : f.type === "enum" ? (
              <select id={id} name={name} required={f.required} defaultValue={typeof current === "string" ? current : (f.values?.[0] ?? "")} aria-describedby={described} className={box}>
                {f.required ? null : <option value="">—</option>}
                {(f.values ?? []).map((v) => <option key={v} value={v}>{v}</option>)}
              </select>
            ) : (
              <input id={id} name={name} type={f.type === "integer" ? "number" : "text"} required={f.required}
                defaultValue={current === undefined || current === null ? undefined : String(current)} spellCheck={false} aria-describedby={described} className={box} />
            )}
            {hint}
          </div>
        );
      })}
    </fieldset>
  );
}
