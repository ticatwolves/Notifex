import Link from "next/link";

export default function NotFound() {
  return (
    <main className="mx-auto max-w-md p-8 pt-24">
      <p aria-hidden="true" className="font-display text-7xl font-black text-pink">404</p>
      <h1 className="mt-2 text-3xl font-extrabold">Not found</h1>
      <p className="mt-2 text-sm text-muted">This page doesn&apos;t exist, or you don&apos;t have access to it.</p>
      <Link href="/" className="mt-6 inline-flex rounded-full bg-accent px-5 py-2.5 text-sm font-bold text-on-accent hover:brightness-110">Back to your workspaces</Link>
    </main>
  );
}
