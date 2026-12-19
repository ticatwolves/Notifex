import { AuthCard } from "@/components/auth-card";
import { csrfToken } from "@/server/csrf";
import { hasSession } from "@/server/session";
import { Accept } from "./accept";

export const metadata = { title: "Accept invitation" };

export default async function AcceptInvitation() {
  return (
    <AuthCard title="Join a workspace">
      <Accept csrf={await csrfToken()} signedIn={await hasSession()} />
    </AuthCard>
  );
}
