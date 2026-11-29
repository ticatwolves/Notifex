// Page and section frames for the tenant console.
export function PageHeader({ title, description, children }: { title: string; description?: string; children?: React.ReactNode }) {
  return (
    <div className="mb-6 flex items-end justify-between gap-4">
      <div>
        <h1 className="text-xl font-semibold">{title}</h1>
        {description ? <p className="mt-1 text-sm text-muted">{description}</p> : null}
      </div>
      {children}
    </div>
  );
}

export function Section({ title, id, children, description }: { title: string; id: string; children: React.ReactNode; description?: string }) {
  return (
    <section aria-labelledby={id} className="mt-8 max-w-3xl">
      <h2 id={id} className="text-lg font-semibold">{title}</h2>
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
  return <p className="rounded border border-border bg-panel p-4 text-sm text-muted">{children}</p>;
}
