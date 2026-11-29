import Link from "next/link";
import { AuthCard } from "@/components/auth-card";
import { csrfToken } from "@/server/csrf";
import { ForgotForm } from "../forms";

export const metadata = { title: "Reset your password" };

export default async function Forgot() {
  return (
    <AuthCard title="Reset your password" footer={<p><Link href="/login" className="text-accent underline underline-offset-2">Back to sign in</Link></p>}>
      <ForgotForm csrf={await csrfToken()} />
    </AuthCard>
  );
}
