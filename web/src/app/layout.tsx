import type { Metadata } from "next";
import { cookies, headers } from "next/headers";
import { THEME_COOKIE, themeOf } from "@/lib/theme";
import "./globals.css";

export const metadata: Metadata = {
  title: { default: "Notifex", template: "%s · Notifex" },
  robots: { index: false, follow: false },
};

export default async function RootLayout({ children }: { children: React.ReactNode }) {
  // Reading the request's headers makes every page render per request: the
  // CSP nonce is per request, and nothing tenant-specific is ever prerendered
  // or cached (ADR-017 §3).
  await headers();
  // An explicit theme choice is rendered on <html>; "system" leaves it to
  // prefers-color-scheme (ADR-017 amendment 2026-12-17).
  const theme = themeOf((await cookies()).get(THEME_COOKIE)?.value);
  return (
    <html lang="en" data-theme={theme === "system" ? undefined : theme}>
      <body className="min-h-screen antialiased">{children}</body>
    </html>
  );
}
