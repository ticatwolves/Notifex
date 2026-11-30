import Link from "next/link";
import { logout } from "@/app/(auth)/actions";
import { Csrf } from "./form";

// Header for signed-in pages: home, account, sign out (a CSRF-checked POST).
export function AppHeader({ csrf, children }: { csrf: string; children?: React.ReactNode }) {
  return (
    <header className="flex items-center justify-between border-b border-border bg-panel px-6 py-3">
      <div className="flex items-center gap-6">
        <Link href="/" className="font-mono text-sm tracking-widest text-accent">NOTIFEX</Link>
        {children}
      </div>
      <nav aria-label="Account" className="flex items-center gap-4 text-sm">
        <Link href="/account" className="text-muted hover:text-fg">Account</Link>
        <form action={logout}>
          <Csrf token={csrf} />
          <button type="submit" className="text-muted hover:text-fg">Sign out</button>
        </form>
      </nav>
    </header>
  );
}
