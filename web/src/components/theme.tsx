import { cookies } from "next/headers";
import { THEME_COOKIE, themeOf } from "@/lib/theme";
import { ThemeToggle } from "./theme-toggle";

// ThemeSwitch renders the toggle with the stored preference.
export async function ThemeSwitch() {
  return <ThemeToggle initial={themeOf((await cookies()).get(THEME_COOKIE)?.value)} />;
}
