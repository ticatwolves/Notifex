"use client";

import { useEffect } from "react";
import { useRouter } from "next/navigation";

// AutoRefresh re-renders the page's server data every few seconds while
// something is still in flight (ADR-017 §6: polling, not streaming). It
// stops when the page is hidden or the work has settled.
export function AutoRefresh({ active, every = 5000 }: { active: boolean; every?: number }) {
  const router = useRouter();
  useEffect(() => {
    if (!active) return;
    const id = setInterval(() => {
      if (document.visibilityState === "visible") router.refresh();
    }, every);
    return () => clearInterval(id);
  }, [active, every, router]);
  return active ? <p className="text-xs text-muted" aria-live="off">Updating every {Math.round(every / 1000)} seconds…</p> : null;
}
