export const metadata = { title: "Sign in" };

// Placeholder until the auth slice (Phase 6 slice 4) wires the forms.
export default async function Login({ searchParams }: { searchParams: Promise<{ expired?: string }> }) {
  const { expired } = await searchParams;
  return (
    <main className="mx-auto flex min-h-screen max-w-sm flex-col justify-center p-8">
      <h1 className="text-2xl font-semibold">Sign in to Notifex</h1>
      {expired ? (
        <p role="status" className="mt-4 rounded border border-warn/40 bg-panel p-3 text-sm">
          Your session ended. Sign in again.
        </p>
      ) : null}
      <p className="mt-4 text-sm text-muted">Sign-in arrives with the auth slice.</p>
    </main>
  );
}
