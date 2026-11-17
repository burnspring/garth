import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { Link } from "react-router-dom";

import { Section } from "@/components/section";
import { ChoiceButtons } from "@/components/choice-buttons";
import { Skeleton } from "@/components/ui/skeleton";
import { api } from "@/lib/api";
import type { JoinMode } from "@/lib/types";

const SAID: Record<JoinMode, string> = {
  open: "Anyone who signs in can use Garth",
  approval: "New accounts wait for an administrator’s approval",
  invite: "Only invited people can join",
};

/** Who may join, saved on the throw — the account gate Toft has. */
export function JoinModeSection() {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["join-mode"], queryFn: api.joinMode });
  const set = useMutation({
    mutationFn: (m: JoinMode) => api.setJoinMode(m),
    onSuccess: (m) => { qc.setQueryData(["join-mode"], m); toast.success(SAID[m]); },
    onError: (e) => toast.error(`Couldn’t save: ${(e as Error).message}`),
  });
  return (
    <Section id="join" title="Who can join" description="Applies to people signing in for the first time. Accounts that already exist are unaffected.">
      <div className="space-y-3 p-4">
        {!q.data ? <Skeleton className="h-16 w-full" /> : (
          <ChoiceButtons
            label="Who can join"
            value={q.data}
            onChange={(v) => set.mutate(v as JoinMode)}
            options={[
              { value: "open", label: "Anyone who signs in", hint: "Everyone your identity provider lets through gets an account at once." },
              { value: "approval", label: "Approval", hint: "New accounts can sign in, see a message, and wait in People → Waiting for approval." },
              { value: "invite", label: "Invite only", hint: "Only people invited on People can join; anyone else is turned away with a message." },
            ]}
          />
        )}
        <p className="text-xs text-muted-foreground">The words people see are on <Link to="/admin/messages" className="text-primary hover:underline">Messages</Link>; invitations and approvals on <Link to="/admin/people" className="text-primary hover:underline">People</Link>.</p>
      </div>
    </Section>
  );
}
