import { Icon } from "./icons";

// Page and section frames for the tenant console.
export function PageHeader({ title, description, children }: { title: string; description?: string; children?: React.ReactNode }) {
  return (
    <div className="mb-6 flex flex-wrap items-end justify-between gap-4">
      <div className="max-w-3xl">
        <h1 className="text-3xl font-extrabold">{title}</h1>
        {description ? <p className="mt-1.5 text-sm text-muted">{description}</p> : null}
      </div>
      {children}
    </div>
  );
}

export function Section({ title, id, children, description }: { title: string; id: string; children: React.ReactNode; description?: string }) {
  return (
    <section aria-labelledby={id} className="mt-6 max-w-3xl rounded-3xl border border-border bg-panel p-5 sm:p-6">
      <h2 id={id} className="text-lg font-bold">{title}</h2>
      {description ? <p className="mt-1 text-sm text-muted">{description}</p> : null}
      <div className="mt-4">{children}</div>
    </section>
  );
}

export function When({ at }: { at: string | null | undefined }) {
  if (!at) return <span className="text-muted">—</span>;
  return <time dateTime={at} title={at}>{at.replace("T", " ").slice(0, 16)} UTC</time>;
}

export function Empty({ children }: { children: React.ReactNode }) {
  return (
    <div className="flex items-center gap-3 rounded-2xl border border-dashed border-border bg-panel-2 p-4 text-sm text-muted">
      <Icon name="target" className="h-5 w-5 text-pink" />
      <p>{children}</p>
    </div>
  );
}
