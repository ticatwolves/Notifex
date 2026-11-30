// The frame for signed-out pages.
export function AuthCard({ title, children, footer }: { title: string; children: React.ReactNode; footer?: React.ReactNode }) {
  return (
    <main className="mx-auto flex min-h-screen max-w-sm flex-col justify-center p-6">
      <p className="mb-6 font-mono text-sm tracking-widest text-accent">NOTIFEX</p>
      <h1 className="text-2xl font-semibold">{title}</h1>
      <div className="mt-6 space-y-4">{children}</div>
      {footer ? <div className="mt-6 space-y-1 text-sm text-muted">{footer}</div> : null}
    </main>
  );
}
