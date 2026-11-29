import type { Metadata } from "next";
import { headers } from "next/headers";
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
  return (
    <html lang="en">
      <body className="min-h-screen antialiased">{children}</body>
    </html>
  );
}
