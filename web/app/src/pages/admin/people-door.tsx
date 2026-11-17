import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { Check, X } from "lucide-react";

import { Section } from "@/components/section";
import { RelativeTime } from "@/components/relative-time";
import { UserAvatar } from "@/components/user-avatar";
import { FieldHelp } from "@/components/field-help";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Dialog, DialogBody, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from "@/components/ui/dialog";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { api } from "@/lib/api";
import type { PendingUser } from "@/lib/types";
import { plural } from "@/lib/format";

/** The approval queue: shown only while someone is waiting. */
export function ApprovalQueue() {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["pending-users"], queryFn: api.pendingUsers, refetchInterval: 30_000 });
  const [declining, setDeclining] = useState<PendingUser | null>(null);
  const decide = useMutation({
    mutationFn: ({ u, ok }: { u: PendingUser; ok: boolean }) => api.decide(u.username, ok),
    onSuccess: (list, { u, ok }) => {
      qc.setQueryData(["pending-users"], list);
      qc.invalidateQueries({ queryKey: ["admin-users"] });
      toast.success(ok ? `${u.display_name || u.username} can use Garth now` : `Declined ${u.username}`);
      setDeclining(null);
    },
    onError: (e) => toast.error(`Couldn’t record the decision: ${(e as Error).message}`),
  });
  if (!q.data?.length) return null;
  return (
    <Section title="Waiting for approval" className="mb-6" description="They signed in and see your waiting message until you decide. Approving sends them an email.">
      <Table>
        <TableHeader><TableRow><TableHead className="w-full">Person</TableHead><TableHead className="hidden @xl:table-cell">Signed in</TableHead><TableHead><span className="sr-only">Decision</span></TableHead></TableRow></TableHeader>
        <TableBody>
          {q.data.map((u) => (
            <TableRow key={u.username}>
              <TableCell className="max-w-0">
                <span className="flex items-center gap-2"><UserAvatar login={u.username} name={u.display_name} size="sm" /><span className="min-w-0"><span className="block truncate font-medium">{u.display_name}</span><span className="block truncate text-xs text-muted-foreground">{u.email} · via {u.via}</span></span></span>
              </TableCell>
              <TableCell className="hidden text-muted-foreground @xl:table-cell"><RelativeTime iso={u.signed_in_at} /></TableCell>
              <TableCell>
                <div className="flex gap-2">
                  <Button size="sm" onClick={() => decide.mutate({ u, ok: true })} disabled={decide.isPending}><Check className="h-3.5 w-3.5" /> Approve</Button>
                  <Button size="sm" variant="outline" onClick={() => setDeclining(u)} disabled={decide.isPending}><X className="h-3.5 w-3.5" /> Decline…</Button>
                </div>
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
      <Dialog open={!!declining} onOpenChange={(o) => !o && !decide.isPending && setDeclining(null)}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>Decline {declining?.display_name}?</DialogTitle>
            <DialogDescription>Their account is removed. If they sign in again they join the queue again — or, while Garth is invite only, are turned away.</DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button variant="outline" onClick={() => setDeclining(null)} disabled={decide.isPending}>Cancel</Button>
            <Button variant="destructive" onClick={() => declining && decide.mutate({ u: declining, ok: false })} disabled={decide.isPending}>{decide.isPending ? "Declining…" : "Decline"}</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </Section>
  );
}

/** Invitations not yet used. */
export function Invitations() {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["invites"], queryFn: api.invites });
  const revoke = useMutation({
    mutationFn: (email: string) => api.revokeInvite(email),
    onSuccess: (list, email) => { qc.setQueryData(["invites"], list); toast.success(`Withdrew the invitation to ${email}`); },
    onError: (e) => toast.error(`Couldn’t withdraw it: ${(e as Error).message}`),
  });
  if (!q.data?.length) return null;
  return (
    <Section title="Invitations" className="mt-6" description="Each works once, the first time that address signs in.">
      <ul className="divide-y divide-border/60">
        {q.data.map((i) => (
          <li key={i.email} className="flex flex-wrap items-center gap-3 px-4 py-2.5 text-sm">
            <span className="min-w-0 flex-1 truncate font-mono text-xs">{i.email}</span>
            <span className="text-xs text-muted-foreground">by {i.invited_by}, <RelativeTime iso={i.at} />{i.groups.length ? ` · into ${i.groups.join(", ")}` : ""}</span>
            <Button variant="ghost" size="sm" onClick={() => revoke.mutate(i.email)} disabled={revoke.isPending}>Withdraw</Button>
          </li>
        ))}
      </ul>
    </Section>
  );
}

export function InviteDialog({ onClose }: { onClose: () => void }) {
  const qc = useQueryClient();
  const groups = useQuery({ queryKey: ["groups"], queryFn: api.groups });
  const [text, setText] = useState("");
  const [into, setInto] = useState<string[]>([]);
  const emails = [...new Set(text.split(/[\s,;]+/).map((e) => e.trim().toLowerCase()).filter(Boolean))];
  const bad = emails.filter((e) => !/^[^@\s]+@[^@\s]+\.[^@\s]+$/.test(e));
  const send = useMutation({
    mutationFn: () => api.invite(emails, into),
    onSuccess: (list) => { qc.setQueryData(["invites"], list); toast.success(emails.length === 1 ? `Invited ${emails[0]}` : `Invited ${emails.length} people`); onClose(); },
    onError: (e) => toast.error(`Couldn’t send the invitations: ${(e as Error).message}`),
  });
  return (
    <Dialog open onOpenChange={(o) => !o && !send.isPending && onClose()}>
      <DialogContent scrollable className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>Invite people</DialogTitle>
          <DialogDescription>They join the first time they sign in with this address — no approval needed, whatever Who can join says.</DialogDescription>
        </DialogHeader>
        <DialogBody className="space-y-4">
          <div className="space-y-1.5">
            <Label htmlFor="inv-emails">Email addresses</Label>
            <Textarea id="inv-emails" rows={3} autoFocus value={text} onChange={(e) => setText(e.target.value)} placeholder="sofia@example.com, omar@example.com" aria-invalid={bad.length > 0} />
            <FieldHelp>{bad.length ? `Not an address: ${bad.join(", ")}` : emails.length ? `${emails.length} address${emails.length === 1 ? "" : "es"}. They get an email if email is set up on Notifications.` : "Separate them with commas, spaces or new lines."}</FieldHelp>
          </div>
          {!!groups.data?.length && (
            <fieldset className="space-y-2">
              <legend className="text-sm font-medium">Add them to groups <span className="font-normal text-muted-foreground">(optional)</span></legend>
              {groups.data.filter((g) => g.source === "local").map((g) => (
                <label key={g.id} className="flex items-center gap-2 text-sm">
                  <Checkbox checked={into.includes(g.name)} onCheckedChange={(on) => setInto(on ? [...into, g.name] : into.filter((x) => x !== g.name))} />
                  {g.name} <span className="text-muted-foreground">· {plural(g.members.length, "person", "people")}</span>
                </label>
              ))}
            </fieldset>
          )}
        </DialogBody>
        <DialogFooter>
          <Button variant="outline" onClick={onClose} disabled={send.isPending}>Cancel</Button>
          <Button onClick={() => send.mutate()} disabled={!emails.length || bad.length > 0 || send.isPending}>{send.isPending ? "Inviting…" : emails.length > 1 ? `Invite ${emails.length} people` : "Invite"}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
