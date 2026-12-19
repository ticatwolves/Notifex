import Link from "next/link";
import { createKey } from "@/app/t/[tenant]/actions";
import { createNotification, turnOn } from "@/app/t/[tenant]/setup-actions";
import { CHANNEL_NAMES, channelName } from "@/lib/channels";
import { enabledChannels } from "@/server/messages";
import type { Setup } from "@/server/setup";
import { ActionForm } from "./action-form";
import { AutoRefresh } from "./auto-refresh";
import { Field } from "./form";
import { Icon } from "./icons";
import { SendFromCode } from "./send-from-code";
import { Status } from "./status";

const WIDTH = ["w-0", "w-1/3", "w-2/3", "w-full"];
const link = "nfx-rise inline-flex items-center gap-2 rounded-full bg-accent px-5 py-2.5 text-sm font-bold text-on-accent hover:brightness-110";

// SetupGuide walks a new customer to their first delivered message in three
// steps. Each step's state comes from the API (server/setup.ts).
export function SetupGuide({ tenant, csrf, s, admin }: { tenant: string; csrf: string; s: Setup; admin: boolean }) {
  const done = [s.ready, s.ready && s.written, s.sent].filter(Boolean).length;
  const base = `/t/${tenant}`;
  const app = s.app ? `${base}/apps/${s.app.id}` : "";
  const wf = s.workflow;
  const ch = s.action ? channelName(s.action.channel) : "";
  const hidden = (<><input type="hidden" name="tenant" value={tenant} /><input type="hidden" name="app" value={s.app?.id ?? ""} /></>);
  const message = wf && s.action ? `${app}/workflows/${wf.id}/actions/${s.action.id}/${s.action.locales[0] ?? s.language}?setup=1` : "";

  return (
    <section aria-labelledby="guide" className="rounded-3xl border border-border bg-panel p-5 sm:p-8">
      <h2 id="guide" className="text-2xl font-extrabold">{s.sent ? "Your first notification went out" : "Send your first notification"}</h2>
      <p className="mt-1 text-sm text-muted">{s.sent ? "You're set up. Your delivery numbers appear here within a few minutes." : "You write the message here. Your code says who gets it and when."}</p>
      <div className="mt-5 flex items-center gap-3 text-sm">
        <div role="progressbar" aria-label="Setup progress" aria-valuemin={0} aria-valuemax={3} aria-valuenow={done} aria-valuetext={`${done} of 3 steps done`}
          className="h-3 flex-1 overflow-hidden rounded-full bg-panel-2"><div className={`h-3 rounded-full bg-pop ${WIDTH[done]}`} /></div>
        <p className="text-muted">{done} of 3 done</p>
      </div>

      <ol className="mt-4 divide-y divide-border">
        <Step n={1} title="Choose what to send" done={s.ready} open={!s.ready}
          summary={wf ? `${wf.name}, by ${enabledChannels(wf).map(channelName).join(" and ")}` : ""}
          more={wf ? { href: `${app}/workflows/${wf.id}`, label: "Change" } : undefined}>
          {!wf ? (
            <ActionForm action={createNotification} csrf={csrf} submit="Continue">
              {hidden}<input type="hidden" name="has_env" value={s.env ? "1" : ""} />
              {s.app ? null : <Field name="app_name" label="Your app's name" required maxLength={200} hint="The product your notifications come from, like Online store." />}
              <Field name="name" label="What is this notification?" required maxLength={200} hint="Like Order shipped, Password reset or Payment received." />
              <fieldset>
                <legend className="text-sm font-medium">How should it reach people?</legend>
                <div className="mt-2 flex flex-wrap gap-2">
                  {Object.entries(CHANNEL_NAMES).map(([id, name]) => (
                    <label key={id} className="flex cursor-pointer items-center gap-2 rounded-full border-2 border-border bg-panel-2 px-4 py-2 text-sm font-semibold hover:border-accent has-checked:border-accent">
                      <input type="radio" name="channel" value={id} defaultChecked={id === "email"} className="accent-accent" />{name}
                    </label>
                  ))}
                </div>
                <p className="mt-2 text-xs text-muted">Start with one. You can add more later.</p>
              </fieldset>
            </ActionForm>
          ) : !s.action ? (
            <><p className="mb-3 text-sm">{wf.name} has no channel turned on yet.</p><Link href={`${app}/workflows/${wf.id}`} className={link}>Choose a channel</Link></>
          ) : !s.env ? (
            <><p className="mb-3 text-sm">{s.app?.name} needs an environment, such as dev, before it can send.</p><Link href={app} className={link}>Add an environment</Link></>
          ) : s.provider === "missing" ? (
            <>
              <p className="mb-3 text-sm">{ch} needs a provider: the account that actually sends your messages, such as your own {ch} service.</p>
              {admin ? <Link href={`${base}/credentials/new`} className={link}>Connect a provider</Link> : <p className="text-sm text-muted">Ask an admin of this workspace to connect one under Providers.</p>}
            </>
          ) : <p className="text-sm text-warn">Couldn&apos;t check whether {ch} is ready to send. Reload to try again.</p>}
        </Step>

        <Step n={2} title="Write the message" done={s.written} open={s.ready && !s.written}
          summary={s.written ? "Written and turned on" : ""} more={s.written ? { href: message, label: "Edit" } : undefined}>
          {s.action?.locales.length ? (
            <div className="flex flex-wrap items-start gap-3">
              <ActionForm action={turnOn} csrf={csrf} submit="Turn it on" inline>
                {hidden}<input type="hidden" name="workflow" value={wf!.id} />
              </ActionForm>
              <Link href={message} className="rounded-full border-2 border-border bg-panel-2 px-5 py-2.5 text-sm font-bold hover:border-accent">Edit the message</Link>
              <p className="w-full text-xs text-muted">Your message is saved. Turn the notification on so your code can send it.</p>
            </div>
          ) : (
            <><p className="mb-3 text-sm text-muted">Use placeholders like <code className="font-mono text-xs">{"{{payload.name}}"}</code> for values your code fills in.</p>
              <Link href={message} className={link}>Write the message</Link></>
          )}
        </Step>

        <Step n={3} title="Send it from your code" done={s.sent} open={s.ready && s.written} summary="">
          <div className="space-y-5">
            {s.env ? (
              <div>
                <p className="mb-3 text-sm">{s.keys ? `You have ${s.keys} API ${s.keys === 1 ? "key" : "keys"}. Create another if you don't have one at hand.` : "First, create an API key. It tells Notifex the request is yours."}</p>
                <ActionForm action={createKey} csrf={csrf} submit="Create API key" tone={s.keys ? "plain" : "primary"} inline>
                  {hidden}<input type="hidden" name="environment" value={s.env.id} /><input type="hidden" name="name" value={`${s.env.name} key`} />
                </ActionForm>
              </div>
            ) : null}
            {wf ? <><p className="text-sm">Then run this, or add it to your backend:</p><SendFromCode workflow={wf.key} channels={enabledChannels(wf)} payload={s.payload} /></> : null}
            <Latest s={s} app={app} />
          </div>
        </Step>
      </ol>
    </section>
  );
}

// Latest reports the newest request as it is. A failed one says so.
function Latest({ s, app }: { s: Setup; app: string }) {
  const r = s.latest;
  if (!r) {
    return (
      <div role="status" className="flex flex-wrap items-center gap-3 rounded-2xl border-2 border-dashed border-border p-4 text-sm">
        <Icon name="clock" className="h-5 w-5 text-pink" /><p>Waiting for your first request. It will show up here.</p>
        <AutoRefresh active />
      </div>
    );
  }
  const failed = r.counts.failed > 0;
  return (
    <div role="status" className={`space-y-2 rounded-2xl border-2 p-4 text-sm ${failed ? "border-bad/60" : s.sent ? "border-ok/60" : "border-border"}`}>
      <p className="flex flex-wrap items-center gap-2 font-semibold">Latest request <Status value={r.status} /></p>
      <p className="text-muted">{r.counts.delivered + r.counts.sent} sent, {r.counts.failed} failed, {r.counts.pending} on the way.</p>
      <Link href={`${app}/runs/${r.id}`} className={`underline underline-offset-2 ${failed ? "text-bad" : "text-accent"}`}>{failed ? "See what went wrong" : "See the details"}</Link>
      <AutoRefresh active={!s.sent} />
    </div>
  );
}

function Step({ n, title, done, open, summary, more, children }: {
  n: number; title: string; done: boolean; open: boolean; summary: string; more?: { href: string; label: string }; children: React.ReactNode;
}) {
  return (
    <li className="flex gap-4 py-5" aria-current={open && !done ? "step" : undefined}>
      <span className={`flex h-8 w-8 shrink-0 items-center justify-center rounded-full text-sm font-black ${done ? "bg-ok text-bg" : open ? "bg-accent text-on-accent" : "bg-panel-2 text-muted"}`}>
        {done ? <Icon name="check" /> : n}
      </span>
      <div className="min-w-0 flex-1">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h3 className={`text-lg font-bold ${open || done ? "" : "text-muted"}`}>{title}{done ? <span className="sr-only"> (done)</span> : null}</h3>
          {done && more ? <Link href={more.href} className="text-sm font-semibold text-accent underline underline-offset-2">{more.label}<span className="sr-only">: {title.toLowerCase()}</span></Link> : null}
        </div>
        {done && summary ? <p className="text-sm text-muted">{summary}</p> : null}
        {open ? <div className="mt-3">{children}</div> : null}
      </div>
    </li>
  );
}
