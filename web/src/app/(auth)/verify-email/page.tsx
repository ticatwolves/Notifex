import { AuthCard } from "@/components/auth-card";
import { csrfToken } from "@/server/csrf";
import { VerifyEmail } from "../forms";

export const metadata = { title: "Verify your email" };

export default async function Verify() {
  return (
    <AuthCard title="Verify your email">
      <VerifyEmail csrf={await csrfToken()} />
    </AuthCard>
  );
}
