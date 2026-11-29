import Link from "next/link";
import { AuthCard } from "@/components/auth-card";
import { csrfToken } from "@/server/csrf";
import { SignupForm } from "../forms";

export const metadata = { title: "Create an account" };

export default async function Signup() {
  return (
    <AuthCard title="Create your account" footer={<p>Have an account? <Link href="/login" className="text-accent underline underline-offset-2">Sign in</Link></p>}>
      <SignupForm csrf={await csrfToken()} />
    </AuthCard>
  );
}
