import Link from "next/link";

// Sub-navigation for one application.
export function AppTabs({ tenant, app, current }: { tenant: string; app: string; current: "overview" | "workflows" | "runs" | "metrics" | "failures" | "alerts" | "settings" }) {
  const base = `/t/${tenant}/apps/${app}`;
  const tabs = [["overview", "Overview", base], ["workflows", "Notifications", `${base}/workflows`], ["runs", "Activity", `${base}/runs`], ["failures", "Failures", `${base}/failures`], ["metrics", "Metrics", `${base}/metrics`], ["alerts", "Alerts", `${base}/alerts`], ["settings", "Settings", `${base}/settings`]] as const;
  return (
    <nav aria-label="App" className="mb-6 flex gap-1 overflow-x-auto rounded-full border border-border bg-panel p-1">
      {tabs.map(([id, label, href]) => (
        <Link key={id} href={href} aria-current={id === current ? "page" : undefined}
          className={`whitespace-nowrap rounded-full px-4 py-1.5 text-sm font-semibold ${id === current ? "bg-accent text-on-accent" : "text-muted hover:bg-panel-2 hover:text-fg"}`}>
          {label}
        </Link>
      ))}
    </nav>
  );
}
