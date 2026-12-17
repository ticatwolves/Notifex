// Loading state for every tenant view while its server reads run.
export default function Loading() {
  return (
    <div aria-busy="true" className="max-w-5xl animate-pulse motion-reduce:animate-none">
      <p aria-live="polite" className="sr-only">Loading…</p>
      <div className="h-9 w-64 rounded-full bg-panel-2" />
      <div className="mt-3 h-4 w-96 max-w-full rounded-full bg-panel-2" />
      <div className="mt-8 grid gap-4 sm:grid-cols-3">
        <div className="h-28 rounded-3xl bg-panel-2" />
        <div className="h-28 rounded-3xl bg-panel-2" />
        <div className="h-28 rounded-3xl bg-panel-2" />
      </div>
      <div className="mt-6 h-64 rounded-3xl bg-panel-2" />
    </div>
  );
}
