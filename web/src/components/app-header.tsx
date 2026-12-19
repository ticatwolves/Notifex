import Link from "next/link";
import { logout } from "@/app/(auth)/actions";
import { Csrf } from "./form";
import { Logo } from "./logo";
import { ThemeSwitch } from "./theme";

// Header for signed-in pages: home, theme, account, sign out (a CSRF-checked POST).
export function AppHeader({ csrf, children }: { csrf: string; children?: React.ReactNode }) {
  return (
    <header className="sticky top-0 z-20 flex flex-wrap items-center justify-between gap-x-4 gap-y-2 border-b border-border bg-bg/90 px-4 py-2.5 backdrop-blur sm:px-6">
      <div className="flex items-center gap-4">
        <Link href="/" className="rounded-full"><Logo /></Link>
        {children}
      </div>
      <nav aria-label="Account" className="flex items-center gap-1 whitespace-nowrap text-sm sm:gap-3">
        <ThemeSwitch />
        <Link href="/account" className="rounded-full px-3 py-1.5 text-muted hover:bg-panel-2 hover:text-fg">Account</Link>
        <form action={logout}>
          <Csrf token={csrf} />
          <button type="submit" className="rounded-full px-3 py-1.5 text-muted hover:bg-panel-2 hover:text-fg">Sign out</button>
        </form>
      </nav>
    </header>
  );
}
