// TableView is every chart's accessible alternative (ADR-017 §6): the same
// numbers as a table, collapsed under the chart.
export function TableView({ caption, head, rows, open }: { caption: string; head: string[]; rows: (string | number)[][]; open?: boolean }) {
  return (
    <details className="mt-3" open={open}>
      <summary className="cursor-pointer text-sm text-accent">Table view</summary>
      {/* Focusable so keyboard users can scroll it (WCAG 2.1.1). */}
      <div className="mt-2 max-h-96 overflow-auto rounded-2xl border border-border focus-visible:ring-2 focus-visible:ring-accent" tabIndex={0} role="region" aria-label={caption}>
        <table className="w-full text-left text-sm">
          <caption className="sr-only">{caption}</caption>
          <thead className="sticky top-0 bg-panel-2 text-xs font-semibold text-muted">
            <tr>{head.map((h, i) => <th key={i} scope="col" className={`p-2 ${i ? "text-right" : ""}`}>{h}</th>)}</tr>
          </thead>
          <tbody className="divide-y divide-border bg-panel">
            {rows.map((r, i) => (
              <tr key={i}>{r.map((c, j) => j === 0
                ? <th key={j} scope="row" className="whitespace-nowrap p-2 font-normal">{c}</th>
                : <td key={j} className="p-2 text-right tabular-nums">{c}</td>)}</tr>
            ))}
          </tbody>
        </table>
      </div>
    </details>
  );
}

// Stat is a headline number (no chart needed).
export function Stat({ label, value, note }: { label: string; value: string; note?: string }) {
  return (
    <div className="rounded-2xl border border-border bg-panel p-4">
      <p className="text-xs font-semibold text-muted">{label}</p>
      <p className="mt-1 font-display text-3xl font-extrabold tabular-nums">{value}</p>
      {note ? <p className="mt-1 text-xs text-muted">{note}</p> : null}
    </div>
  );
}
