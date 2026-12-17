import { AppHeader } from "@/components/app-header";
import { Csrf, Notice } from "@/components/form";
import { api, unwrap } from "@/server/api";
import { csrfToken } from "@/server/csrf";
import { oauthProviders } from "@/server/config";
import { startOAuth } from "@/app/(auth)/actions";
import { RevokeSession, Unlink } from "./forms";

export const metadata = { title: "Account" };

const names = { google: "Google", microsoft: "Microsoft", github: "GitHub" } as const;

export default async function Account({ searchParams }: { searchParams: Promise<{ linked?: string; link_error?: string }> }) {
  const sp = await searchParams;
  const csrf = await csrfToken();
  const client = await api();
  const [me, sessions, identities] = await Promise.all([
    client.GET("/v1/me").then((r) => unwrap(r)),
    client.GET("/v1/me/sessions").then((r) => unwrap(r)),
    client.GET("/v1/me/identities").then((r) => unwrap(r)),
  ]);
  const linkable = oauthProviders().filter((p) => !identities.data.some((i) => i.provider === p));
  return (
    <>
      <AppHeader csrf={csrf} />
      <main className="mx-auto max-w-3xl space-y-10 p-8">
        <section aria-labelledby="profile">
          <h1 id="profile" className="text-3xl font-extrabold">Account</h1>
          <dl className="mt-4 grid grid-cols-[10rem_1fr] gap-y-2 text-sm">
            <dt className="text-muted">Name</dt><dd>{me.user.name || "—"}</dd>
            <dt className="text-muted">Email</dt><dd>{me.user.email} {me.user.email_verified ? "" : "(not verified)"}</dd>
          </dl>
        </section>

        <section aria-labelledby="sessions">
          <h2 id="sessions" className="text-lg font-bold">Sessions</h2>
          <p className="mt-1 text-sm text-muted">Where you&apos;re signed in. Sessions end after 12 hours idle or 7 days.</p>
          <ul className="mt-4 divide-y divide-border rounded-2xl border border-border bg-panel">
            {sessions.data.map((s) => (
              <li key={s.id} className="flex items-center justify-between gap-4 p-4 text-sm">
                <div>
                  <p className="font-medium">{s.user_agent || "Unknown device"}{s.current ? " (this browser)" : ""}</p>
                  <p className="text-muted">Last active <time dateTime={s.last_seen_at} title={s.last_seen_at}>{s.last_seen_at.replace("T", " ").slice(0, 16)} UTC</time></p>
                </div>
                {s.current ? null : <RevokeSession csrf={csrf} id={s.id} />}
              </li>
            ))}
          </ul>
        </section>

        <section aria-labelledby="identities">
          <h2 id="identities" className="text-lg font-bold">Sign-in providers</h2>
          {sp.linked ? <div className="mt-3"><Notice state={{ message: "Linked." }} /></div> : null}
          {sp.link_error ? <div className="mt-3"><Notice state={{ error: "Linking failed. Try again." }} /></div> : null}
          {identities.data.length === 0 ? <p className="mt-2 text-sm text-muted">None linked.</p> : (
            <ul className="mt-4 divide-y divide-border rounded-2xl border border-border bg-panel">
              {identities.data.map((i) => (
                <li key={i.provider} className="flex items-center justify-between p-4 text-sm">
                  <span>{names[i.provider]} · {i.email}</span>
                  <Unlink csrf={csrf} provider={i.provider} />
                </li>
              ))}
            </ul>
          )}
          {linkable.length > 0 ? (
            <div className="mt-4 flex gap-2">
              {linkable.map((p) => (
                <form key={p} action={startOAuth}>
                  <Csrf token={csrf} />
                  <input type="hidden" name="provider" value={p} />
                  <button type="submit" className="rounded-xl border-2 border-border bg-panel-2 px-3 py-2 text-sm hover:bg-panel">Link {names[p]}</button>
                </form>
              ))}
            </div>
          ) : null}
        </section>
      </main>
    </>
  );
}
