import { AuthCard } from "@/components/auth-card";
import { csrfToken } from "@/server/csrf";
import { ResetPassword } from "../forms";

export const metadata = { title: "Choose a new password" };

export default async function Reset() {
  return (
    <AuthCard title="Choose a new password">
      <ResetPassword csrf={await csrfToken()} />
    </AuthCard>
  );
}
