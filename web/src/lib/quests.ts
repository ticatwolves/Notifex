// Setup quests, level and delivery streak (ADR-017 amendment 2026-12-17).
// Everything here is derived from API state the page passes in: nothing is
// stored, granted or invented. A fact the caller can't see stays unknown.

// Check is what the console could find out about one fact:
// true/false when it checked; "role" when the caller's role can't read it;
// "partial" when it wasn't found in the applications checked but more exist;
// "error" when the API didn't answer.
export type Check = boolean | "role" | "partial" | "error";

export type Facts = {
  app: Check;
  environment: Check;
  apiKey: Check;
  activeWorkflow: Check;
  delivered: Check;
  teammate: Check;
};

export type QuestID = keyof Facts;
export type Quest = { id: QuestID; title: string; hint: string; state: Check };

const QUESTS: { id: QuestID; title: string; hint: string }[] = [
  { id: "app", title: "Create an application", hint: "An app groups the workflows one of your products sends." },
  { id: "environment", title: "Add an environment", hint: "dev, staging or prod: API keys live in one." },
  { id: "apiKey", title: "Create an API key", hint: "Your backend uses it to trigger workflows." },
  { id: "activeWorkflow", title: "Activate a workflow", hint: "A workflow is one notification, with a template per channel." },
  { id: "delivered", title: "Deliver a notification", hint: "Trigger a workflow and watch it land (last 30 days)." },
  { id: "teammate", title: "Invite a teammate", hint: "Ops is a team sport: add a second member." },
];

export function quests(f: Facts): Quest[] {
  return QUESTS.map((q) => ({ ...q, state: f[q.id] }));
}

const TITLES = ["Rookie", "Builder", "Builder", "Shipper", "Shipper", "Operator", "Legend"];

// level is the number of quests done; its title names the stage. Unknown
// quests never count as done.
export function level(qs: Quest[]): { level: number; total: number; title: string; percent: number } {
  const done = qs.filter((q) => q.state === true).length;
  const total = qs.length;
  return { level: done, total, title: TITLES[Math.min(done, TITLES.length - 1)]!, percent: total ? Math.round((done / total) * 100) : 0 };
}

export type Day = { day: string; succeeded: number; failed: number };

// streak counts consecutive UTC days with at least one sent or delivered
// notification, ending today, or yesterday while today has none yet (today
// isn't over). Days missing from the input count as zero.
export function streak(days: Day[], today: string): number {
  const ok = new Set(days.filter((d) => d.succeeded > 0).map((d) => d.day));
  let cursor = new Date(`${today}T00:00:00Z`);
  const iso = (d: Date) => d.toISOString().slice(0, 10);
  const back = (d: Date) => new Date(d.getTime() - 86_400_000);
  if (!ok.has(iso(cursor))) cursor = back(cursor);
  let n = 0;
  while (ok.has(iso(cursor))) {
    n++;
    cursor = back(cursor);
  }
  return n;
}

// combine folds one fact across applications: any true wins; otherwise an
// unknown is reported before false, so a gap never reads as "not done".
export function combine(checks: Check[], more: boolean): Check {
  if (checks.includes(true)) return true;
  for (const u of ["error", "role"] as const) if (checks.includes(u)) return u;
  return more ? "partial" : false;
}
