import Link from "next/link";

// Dashboard filters: one GET form in one row above the charts.
export const control = "rounded-xl border-2 border-border bg-panel-2 px-3 py-2 text-sm";

export function Choice({ id, name, label, value, options, all }: {
  id: string; name: string; label: string; value?: string; options: readonly (readonly [string, string])[]; all?: string;
}) {
  return (
    <div className="space-y-1">
      <label htmlFor={id} className="block text-xs text-muted">{label}</label>
      <select id={id} name={name} defaultValue={value ?? ""} className={control}>
        {all ? <option value="">{all}</option> : null}
        {options.map(([v, l]) => <option key={v} value={v}>{l}</option>)}
      </select>
    </div>
  );
}

export function FilterBar({ label, clear, active, children }: { label: string; clear: string; active: boolean; children: React.ReactNode }) {
  return (
    <form method="get" className="mb-6 flex flex-wrap items-end gap-3 rounded-2xl border border-border bg-panel p-4" aria-label={label}>
      {children}
      <button type="submit" className="rounded-full bg-accent px-5 py-2 text-sm font-bold text-on-accent hover:brightness-110">Apply</button>
      {active ? <Link href={clear} className="text-sm text-accent underline underline-offset-2">Reset</Link> : null}
    </form>
  );
}

export const pairs = (xs: readonly string[]) => xs.map((x) => [x, x] as const);
