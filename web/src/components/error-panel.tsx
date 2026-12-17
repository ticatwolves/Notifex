"use client";

import Link from "next/link";
import { Icon } from "./icons";

// ErrorPanel says what happened and what to do. It never shows the raw
// error: in production Next replaces server errors with a digest, which is
// what support needs to find the log line.
export function ErrorPanel({ digest, reset }: { digest?: string; reset: () => void }) {
  return (
    <div role="alert" className="max-w-xl rounded-3xl border-2 border-bad/60 bg-panel p-6">
      <p className="flex items-center gap-2 text-lg font-bold"><Icon name="alert" className="h-5 w-5 text-bad" />This page didn&apos;t load</p>
      <p className="mt-2 text-sm text-muted">Something went wrong reading it from Notifex. Try again, and if it keeps happening, share the reference below with support.</p>
      {digest ? <p className="mt-3 font-mono text-xs text-muted">Reference: {digest}</p> : null}
      <div className="mt-5 flex flex-wrap gap-3">
        <button type="button" onClick={reset} className="rounded-full bg-accent px-5 py-2 text-sm font-bold text-on-accent hover:brightness-110">Try again</button>
        <Link href="/" className="rounded-full border-2 border-border px-5 py-2 text-sm font-bold hover:border-accent">Go home</Link>
      </div>
    </div>
  );
}
