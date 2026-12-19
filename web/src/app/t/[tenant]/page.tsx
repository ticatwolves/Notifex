import Link from "next/link";
import { Icon } from "@/components/icons";
import { SetupGuide } from "@/components/setup-guide";
import { level, type Check, type QuestID } from "@/lib/quests";
import { progress, quests } from "@/server/quests";
import { csrfToken } from "@/server/csrf";
import { setup } from "@/server/setup";
import { atLeast, tenantView } from "@/server/tenant";

export const metadata = { title: "Home" };

const fmt = new Intl.NumberFormat("en-US");

// The workspace home. Until a first message is delivered it is the
// three-step guide (ADR-017 amendment 2026-12-19). After that: setup
// checklist, level and 30-day delivery numbers, all derived from API state
// (amendment 2026-12-17). Failures sit next to successes, in the danger
// colour, never hidden.
export default async function TenantOverview({ params }: { params: Promise<{ tenant: string }> }) {
  const { tenant: tid } = await params;
  const { tenant: t, role } = await tenantView(tid);
  const p = await progress(t.id, role);
  const guide = p.facts.delivered === false && atLeast(role, "developer") ? await setup(t.id, p.firstApp) : null;
  const qs = quests(p.facts);
  const lvl = level(qs);
  const base = `/t/${t.id}`;
  const app = p.firstApp ? `${base}/apps/${p.firstApp.id}` : `${base}/apps`;
  const href: Record<QuestID, string> = {
    app: `${base}/apps`,
    environment: app,
    apiKey: app,
    activeWorkflow: p.firstApp ? `${app}/workflows` : app,
    delivered: p.firstApp ? `${app}/runs` : app,
    teammate: `${base}/members`,
  };
  const tiles = (
      <section aria-labelledby="pulse" className="mt-6">
        <h2 id="pulse" className="sr-only">Last 30 days</h2>
        <div className="grid gap-4 sm:grid-cols-3">
          <Tile icon="send" label="Delivered, last 30 days" tone="text-ok" value={p.totals ? fmt.format(p.totals.succeeded) : "Unavailable"} />
          <Tile icon="x" label="Failed, last 30 days" tone="text-bad" value={p.totals ? fmt.format(p.totals.failed) : "Unavailable"}
            note={p.totals && p.totals.failed > 0 && p.firstApp ? <Link href={`${app}/failures`} className="text-bad underline underline-offset-2">See failures</Link> : undefined} />
          <Tile icon="flame" label="Delivery streak" tone="text-pink" value={p.days ? `${p.streak} ${p.streak === 1 ? "day" : "days"}` : "Unavailable"}
            note="Days in a row with a sent or delivered notification (UTC)." />
        </div>
        {p.appsMore ? (
          <p className="mt-2 text-xs text-muted">Counts and the checklist cover your first {p.appsChecked} apps.</p>
        ) : null}
      </section>
  );
  const details = (
      <section aria-labelledby="details" className="mt-6 rounded-3xl border border-border bg-panel p-6">
        <h2 id="details" className="text-lg font-bold">Workspace details</h2>
        <dl className="mt-4 grid max-w-lg grid-cols-[10rem_1fr] gap-y-2 text-sm">
          <dt className="text-muted">Slug</dt><dd className="font-mono">{t.slug}</dd>
          <dt className="text-muted">Plan</dt><dd>{t.plan}</dd>
          <dt className="text-muted">Status</dt><dd>{t.status}</dd>
          <dt className="text-muted">Created</dt><dd><time dateTime={t.created_at} title={t.created_at}>{t.created_at.slice(0, 10)}</time></dd>
        </dl>
        {t.sandbox ? (
          <p role="status" className="mt-6 max-w-lg rounded-2xl border-2 border-warn/60 bg-panel-2 p-4 text-sm">
            This workspace is in sandbox mode until Notifex lifts it.
          </p>
        ) : null}
      </section>
  );
  const next = qs.find((q) => q.state === false);

  if (guide) {
    return (
      <main className="max-w-4xl">
        <h1 className="mb-5 text-3xl font-black">{t.name}</h1>
        <SetupGuide tenant={t.id} csrf={await csrfToken()} s={guide} admin={atLeast(role, "admin")} />
        {p.totals && p.totals.failed > 0 ? tiles : null}
        {details}
      </main>
    );
  }

  return (
    <main className="max-w-5xl">
      <section aria-labelledby="hero" className="rounded-3xl border border-border bg-panel p-6 sm:p-8">
        <div className="flex flex-wrap items-start justify-between gap-4">
          <div>
            <p className="text-sm font-semibold text-pink">Welcome back</p>
            <h1 id="hero" className="mt-1 text-4xl font-black">{t.name}</h1>
          </div>
          <p className="inline-flex items-center gap-2 rounded-full border-2 border-accent px-4 py-1.5 text-sm font-bold">
            <Icon name="trophy" className="h-4 w-4 text-accent" />Level {lvl.level} · {lvl.title}
          </p>
        </div>
        <div className="mt-6">
          <div className="flex items-baseline justify-between text-sm">
            <p id="xp-label" className="font-semibold">Getting set up</p>
            <p className="text-muted">{lvl.level} of {lvl.total} done</p>
          </div>
          <div role="progressbar" aria-labelledby="xp-label" aria-valuemin={0} aria-valuemax={lvl.total} aria-valuenow={lvl.level}
            aria-valuetext={`${lvl.level} of ${lvl.total} quests done`} className="mt-2 h-3 overflow-hidden rounded-full bg-panel-2">
            <div className={`h-3 rounded-full bg-pop ${WIDTH[lvl.level] ?? "w-0"}`} />
          </div>
        </div>
        {next ? (
          <Link href={href[next.id]} className="nfx-rise mt-6 inline-flex items-center gap-2 rounded-full bg-accent px-5 py-2.5 text-sm font-bold text-on-accent hover:brightness-110">
            Next up: {next.title.toLowerCase()} <Icon name="arrow" />
          </Link>
        ) : null}
      </section>

      {tiles}

      <section aria-labelledby="quests" className="mt-6 rounded-3xl border border-border bg-panel p-6">
        <h2 id="quests" className="text-lg font-bold">Setup checklist</h2>
        {lvl.level === lvl.total ? (
          <p role="status" className="mt-2 text-sm text-muted">Everything is set up. You&apos;re live.</p>
        ) : (
          <p className="mt-1 text-sm text-muted">Each one is checked against what&apos;s really set up.</p>
        )}
        <ol className="mt-4 grid gap-3 md:grid-cols-2">
          {qs.map((q) => (
            <li key={q.id} className={`flex items-start gap-3 rounded-2xl border-2 p-4 ${q.state === true ? "border-ok/50 bg-panel-2" : q.state === false ? "border-dashed border-pink/60" : "border-border"}`}>
              <QuestIcon state={q.state} />
              <div className="min-w-0 flex-1">
                <p className="font-semibold">{q.title}</p>
                <p className="mt-0.5 text-sm text-muted">{q.hint}</p>
                <p className="mt-1 text-xs font-semibold">{STATE[stateKey(q.state)]}</p>
              </div>
              {q.state === false ? (
                <Link href={href[q.id]} className="shrink-0 rounded-full border-2 border-border px-3 py-1 text-xs font-bold hover:border-accent">
                  Go<span className="sr-only">: {q.title.toLowerCase()}</span>
                </Link>
              ) : null}
            </li>
          ))}
        </ol>
      </section>

      {details}
    </main>
  );
}

// Literal width classes (the CSP blocks inline style attributes).
const WIDTH = ["w-0", "w-1/6", "w-2/6", "w-3/6", "w-4/6", "w-5/6", "w-full"];

type StateKey = "done" | "todo" | "role" | "partial" | "error";
const stateKey = (c: Check): StateKey => (c === true ? "done" : c === false ? "todo" : c);
const STATE: Record<StateKey, string> = {
  done: "Done",
  todo: "Not done yet",
  role: "Can't check with your role",
  partial: "Not found in the apps checked",
  error: "Couldn't check right now",
};

function QuestIcon({ state }: { state: Check }) {
  if (state === true) return <span className="flex h-8 w-8 shrink-0 items-center justify-center rounded-full bg-ok text-bg"><Icon name="check" /></span>;
  if (state === false) return <span className="flex h-8 w-8 shrink-0 items-center justify-center rounded-full bg-panel-2 text-pink"><Icon name="target" /></span>;
  if (state === "error") return <span className="flex h-8 w-8 shrink-0 items-center justify-center rounded-full bg-panel-2 text-warn"><Icon name="alert" /></span>;
  return <span className="flex h-8 w-8 shrink-0 items-center justify-center rounded-full bg-panel-2 text-muted"><Icon name="lock" /></span>;
}

function Tile({ icon, label, value, tone, note }: { icon: "send" | "x" | "flame"; label: string; value: string; tone: string; note?: React.ReactNode }) {
  return (
    <div className="rounded-3xl border border-border bg-panel p-5">
      <p className="flex items-center gap-2 text-sm font-semibold text-muted"><Icon name={icon} className={`h-4 w-4 ${tone}`} />{label}</p>
      <p className={`mt-2 font-display text-4xl font-black tabular-nums ${tone}`}>{value}</p>
      {note ? <p className="mt-1 text-xs text-muted">{note}</p> : null}
    </div>
  );
}
