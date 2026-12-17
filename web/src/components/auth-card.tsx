import { Logo } from "./logo";
import { ThemeSwitch } from "./theme";

// The frame for signed-out pages.
export function AuthCard({ title, children, footer }: { title: string; children: React.ReactNode; footer?: React.ReactNode }) {
  return (
    <main className="mx-auto flex min-h-screen max-w-md flex-col justify-center p-6">
      <div className="mb-8 flex items-center justify-between">
        <Logo />
        <ThemeSwitch />
      </div>
      <div className="rounded-3xl border border-border bg-panel p-7 shadow-[0_0_0_4px_var(--nfx-panel-2)]">
        <h1 className="text-2xl font-bold">{title}</h1>
        <div className="mt-6 space-y-4">{children}</div>
      </div>
      {footer ? <div className="mt-6 space-y-1 px-2 text-sm text-muted">{footer}</div> : null}
    </main>
  );
}
