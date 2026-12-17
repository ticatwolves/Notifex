"use client";

import { ErrorPanel } from "@/components/error-panel";

// Error state for every tenant view: the header and nav stay usable.
export default function TenantError({ error, reset }: { error: Error & { digest?: string }; reset: () => void }) {
  return <ErrorPanel digest={error.digest} reset={reset} />;
}
