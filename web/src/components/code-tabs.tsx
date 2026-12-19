"use client";

import { useState } from "react";

// CodeTabs shows one example at a time, with a copy button. The examples
// arrive finished from the server.
export function CodeTabs({ snippets }: { snippets: { id: string; label: string; code: string }[] }) {
  const [id, setId] = useState(snippets[0]!.id);
  const [copied, setCopied] = useState("");
  const current = snippets.find((s) => s.id === id) ?? snippets[0]!;
  return (
    <div className="overflow-hidden rounded-2xl border border-border bg-panel-2">
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border p-2">
        <div role="group" aria-label="Language" className="flex flex-wrap gap-1">
          {snippets.map((s) => (
            <button key={s.id} type="button" aria-pressed={s.id === current.id} onClick={() => setId(s.id)}
              className={`rounded-full px-3 py-1 text-xs font-bold ${s.id === current.id ? "bg-accent text-on-accent" : "text-muted hover:text-fg"}`}>{s.label}</button>
          ))}
        </div>
        <button type="button" className="rounded-full border-2 border-border bg-panel px-3 py-1 text-xs font-bold hover:border-accent"
          onClick={() => navigator.clipboard.writeText(current.code).then(() => setCopied(current.id), () => setCopied(""))}>
          {copied === current.id ? "Copied" : "Copy code"}
        </button>
      </div>
      <pre tabIndex={0} aria-label={`${current.label} example`} className="max-h-[28rem] overflow-auto p-4 font-mono text-xs leading-relaxed">{current.code}</pre>
    </div>
  );
}
