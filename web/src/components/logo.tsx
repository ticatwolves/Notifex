// The Notifex wordmark: a bell-ish blob and the name.
export function Logo() {
  return (
    <span className="flex items-center gap-2">
      <span aria-hidden="true" className="flex h-7 w-7 items-center justify-center rounded-lg bg-accent font-display text-sm font-black text-on-accent">N</span>
      <span className="font-display text-sm font-extrabold tracking-[0.18em] text-fg">NOTIFEX</span>
    </span>
  );
}
