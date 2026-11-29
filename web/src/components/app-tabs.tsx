import Link from "next/link";

// Sub-navigation for one application.
export function AppTabs({ tenant, app, current }: { tenant: string; app: string; current: "overview" | "workflows" | "runs" | "metrics" | "failures" | "alerts" | "settings" }) {
  const base = `/t/${tenant}/apps/${app}`;
  const tabs = [["overview", "Overview", base], ["workflows", "Workflows", `${base}/workflows`], ["runs", "Runs", `${base}/runs`], ["metrics", "Metrics", `${base}/metrics`], ["failures", "Failures", `${base}/failures`], ["alerts", "Alerts", `${base}/alerts`], ["settings", "Settings", `${base}/settings`]] as const;
  return (
    <nav aria-label="Application" className="mb-6 flex gap-1 border-b border-border">
      {tabs.map(([id, label, href]) => (
        <Link key={id} href={href} aria-current={id === current ? "page" : undefined}
          className={`-mb-px border-b-2 px-3 py-2 text-sm ${id === current ? "border-accent text-fg" : "border-transparent text-muted hover:text-fg"}`}>
          {label}
        </Link>
      ))}
    </nav>
  );
}
