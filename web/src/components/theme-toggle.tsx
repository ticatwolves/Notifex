"use client";

import { useState } from "react";
import { THEME_COOKIE, type Theme } from "@/lib/theme";
import { Icon, type IconName } from "./icons";

// ThemeToggle switches light, dark or the OS setting. The choice lives in a
// plain cookie the root layout reads, so the next page renders in it with no
// flash and no inline script (the CSP stays as it is). It holds no secret.
const options: [Theme, string, IconName][] = [["light", "Light", "sun"], ["dark", "Dark", "moon"], ["system", "System", "monitor"]];

// applyTheme sets the attribute the CSS reads and stores the choice.
function applyTheme(t: Theme) {
  const root = document.documentElement;
  if (t === "system") delete root.dataset.theme;
  else root.dataset.theme = t;
  const secure = location.protocol === "https:" ? "; Secure" : "";
  document.cookie = `${THEME_COOKIE}=${t}; Path=/; Max-Age=31536000; SameSite=Lax${secure}`;
}

export function ThemeToggle({ initial }: { initial: Theme }) {
  const [theme, setTheme] = useState<Theme>(initial);
  function pick(t: Theme) {
    setTheme(t);
    applyTheme(t);
  }
  return (
    <div role="group" aria-label="Theme" className="flex items-center rounded-full border border-border bg-panel-2 p-0.5">
      {options.map(([t, label, icon]) => (
        <button key={t} type="button" aria-pressed={theme === t} title={label} onClick={() => pick(t)}
          className={`flex h-7 w-7 items-center justify-center rounded-full ${theme === t ? "bg-accent text-on-accent" : "text-muted hover:text-fg"}`}>
          <Icon name={icon} className="h-3.5 w-3.5" />
          <span className="sr-only">{label}</span>
        </button>
      ))}
    </div>
  );
}
