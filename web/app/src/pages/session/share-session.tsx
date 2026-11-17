import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { X } from "lucide-react";

import { Notice } from "@/components/notice";
import { UserAvatar } from "@/components/user-avatar";
import { CopyableText } from "@/components/copyable-text";
import { Button } from "@/components/ui/button";
import {
  Dialog, DialogBody, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from "@/components/ui/dialog";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { api } from "@/lib/api";
import type { SessionGuest } from "@/lib/types";

const ACCESS: Record<SessionGuest["access"], string> = { watch: "Watching", drive: "Can drive" };

/** Who is in the session with you, shown in its header. */
export function Presence({ sessionId, me }: { sessionId: string; me: string }) {
  const q = useQuery({ queryKey: ["session-guests", sessionId], queryFn: () => api.sessionGuests(sessionId), refetchInterval: 15_000 });
  const here = (q.data ?? []).filter((g) => g.online);
  if (!here.length) return null;
  return (
    <div className="flex items-center gap-2">
      <div className="flex -space-x-2">
        <span className="rounded-full ring-2 ring-background"><UserAvatar login={me} size="xs" /></span>
        {here.map((g) => <span key={g.username} className="rounded-full ring-2 ring-background" title={`${g.display_name} — ${ACCESS[g.access].toLowerCase()}`}><UserAvatar login={g.username} name={g.display_name} size="xs" /></span>)}
      </div>
      <span className="hidden text-xs text-muted-foreground sm:inline">{here.map((g) => `${g.username} ${g.access === "drive" ? "driving" : "watching"}`).join(", ")}</span>
    </div>
  );
}

/** Invite project members into this live session: to watch it, or to drive it too. */
export function ShareSessionDialog({ sessionId, projectId, owner, onClose }: { sessionId: string; projectId: string; owner: string; onClose: () => void }) {
  const qc = useQueryClient();
  const guests = useQuery({ queryKey: ["session-guests", sessionId], queryFn: () => api.sessionGuests(sessionId) });
  const project = useQuery({ queryKey: ["project", projectId], queryFn: () => api.getProject(projectId) });
  const [draft, setDraft] = useState<SessionGuest[] | null>(null);
  const rows = draft ?? guests.data ?? [];
  const people = [project.data?.project.owner, ...(project.data?.members ?? []).map((m) => m.username)].filter((u): u is string => !!u && u !== owner && !rows.some((g) => g.username === u));
  const save = useMutation({
    mutationFn: () => api.setSessionGuests(sessionId, rows),
    onSuccess: (g) => { qc.setQueryData(["session-guests", sessionId], g); toast.success(g.length ? `Shared with ${g.map((x) => x.username).join(", ")}` : "Only you are in this session now"); onClose(); },
    onError: (e) => toast.error(`Couldn’t share the session: ${(e as Error).message}`),
  });
  const drivers = rows.filter((g) => g.access === "drive");

  return (
    <Dialog open onOpenChange={(o) => !o && !save.isPending && onClose()}>
      <DialogContent scrollable className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>Share this session</DialogTitle>
          <DialogDescription>People who have this project can join you live — the conversation, the changes and the terminal, as they happen.</DialogDescription>
        </DialogHeader>
        <DialogBody className="space-y-4">
          <ul className="divide-y divide-border/60 rounded-md border border-border/60">
            <li className="flex items-center gap-2 px-3 py-2 text-sm"><UserAvatar login={owner} size="sm" /><span className="flex-1">{owner} <span className="text-muted-foreground">(you)</span></span><span className="text-muted-foreground">Owner</span></li>
            {rows.map((g, i) => (
              <li key={g.username} className="flex items-center gap-2 px-3 py-1.5 text-sm">
                <UserAvatar login={g.username} name={g.display_name} size="sm" />
                <span className="min-w-0 flex-1 truncate">{g.display_name || g.username}{g.online && <span className="ml-2 text-xs text-muted-foreground">here now</span>}</span>
                <Select value={g.access} onValueChange={(v) => setDraft(rows.map((x, j) => (j === i ? { ...x, access: v as SessionGuest["access"] } : x)))}>
                  <SelectTrigger className="w-32" aria-label={`Access for ${g.username}`}><SelectValue>{(v) => ACCESS[v as SessionGuest["access"]]}</SelectValue></SelectTrigger>
                  <SelectContent><SelectItem value="watch">Watching</SelectItem><SelectItem value="drive">Can drive</SelectItem></SelectContent>
                </Select>
                <Button variant="ghost" size="icon-sm" aria-label={`Remove ${g.username}`} onClick={() => setDraft(rows.filter((_, j) => j !== i))}><X className="h-4 w-4" /></Button>
              </li>
            ))}
          </ul>
          <div className="space-y-1.5">
            <Label htmlFor="ss-add">Add someone from the project</Label>
            <Select value={null} onValueChange={(v) => v && setDraft([...rows, { username: v as string, display_name: v as string, access: "watch", online: false }])}>
              <SelectTrigger id="ss-add" className="w-full"><SelectValue>{() => (people.length ? "Choose a person…" : "Everyone on the project is here")}</SelectValue></SelectTrigger>
              <SelectContent>{people.map((u) => <SelectItem key={u} value={u}>{u}</SelectItem>)}</SelectContent>
            </Select>
          </div>
          {drivers.length > 0 && (
            <Notice title="While someone drives, nothing leaves as you">
              {drivers.map((g) => g.username).join(", ")} can send messages to the agent, which works in your sandbox. While they drive, this session can’t fetch from your git hosts, push or deploy to Toft as you. Their messages are marked with their name.
            </Notice>
          )}
          <div className="space-y-1.5">
            <p className="text-sm font-medium">Link</p>
            <CopyableText text={`${location.origin}/sessions/${sessionId}`} subject="the session link" />
            <p className="text-xs text-muted-foreground">Works only for the people listed above.</p>
          </div>
        </DialogBody>
        <DialogFooter>
          <Button variant="outline" onClick={onClose} disabled={save.isPending}>Cancel</Button>
          <Button onClick={() => save.mutate()} disabled={save.isPending || draft === null}>{save.isPending ? "Saving…" : "Save"}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
