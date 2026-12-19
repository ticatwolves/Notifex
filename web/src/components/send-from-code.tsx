import { publicAPIURL } from "@/server/config";
import { API_PLACEHOLDER, snippets } from "@/server/snippets";
import type { Channel } from "@/server/template";
import { CodeTabs } from "./code-tabs";

// SendFromCode shows how a backend sends one notification: a request it can
// run, and what each part means.
export function SendFromCode({ workflow, channels, payload }: { workflow: string; channels: Channel[]; payload: Record<string, unknown> }) {
  const url = publicAPIURL();
  return (
    <div className="space-y-4">
      <CodeTabs snippets={snippets({ url, workflow, channels, payload })} />
      <dl className="grid gap-x-4 gap-y-2 text-sm sm:grid-cols-[8rem_1fr]">
        <dt className="font-mono text-xs font-semibold leading-5">workflow</dt><dd className="text-muted">What to send: this notification.</dd>
        <dt className="font-mono text-xs font-semibold leading-5">recipients</dt><dd className="text-muted">Who gets it. Change this to your own address to try it.</dd>
        <dt className="font-mono text-xs font-semibold leading-5">payload</dt><dd className="text-muted">The values your message fills in.</dd>
      </dl>
      <p className="text-xs text-muted">Put your API key in the <code className="font-mono">NOTIFEX_API_KEY</code> environment variable. Keep it on your server, never in a browser or mobile app.</p>
      {url ? null : <p role="note" className="text-xs text-warn">Replace {API_PLACEHOLDER} with your Notifex API address. This console isn&apos;t configured to show it.</p>}
    </div>
  );
}
