"use client";

import { ErrorPanel } from "@/components/error-panel";

// Error state for pages outside a tenant (home, account, sign-in).
export default function RootError({ error, reset }: { error: Error & { digest?: string }; reset: () => void }) {
  return (
    <main className="mx-auto max-w-xl p-6 pt-24">
      <ErrorPanel digest={error.digest} reset={reset} />
    </main>
  );
}
