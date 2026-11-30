import { notFound, redirect } from "next/navigation";

const LOCALE = /^[a-z]{2,3}(-[A-Z]{2}|-[A-Za-z]{4}|-[0-9]{3})?$/;

// The "edit template" box submits ?locale=…; send it to that locale's editor.
export default async function PickLocale({ params, searchParams }: {
  params: Promise<{ tenant: string; app: string; wf: string; action: string }>;
  searchParams: Promise<{ locale?: string }>;
}) {
  const p = await params;
  const { locale } = await searchParams;
  if (!locale || !LOCALE.test(locale)) notFound();
  redirect(`/t/${p.tenant}/apps/${p.app}/workflows/${p.wf}/actions/${p.action}/${locale}`);
}
