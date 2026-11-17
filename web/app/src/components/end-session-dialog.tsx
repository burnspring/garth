import { useMutation, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";

import { Button } from "@/components/ui/button";
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from "@/components/ui/dialog";
import { api } from "@/lib/api";

/**
 * Ends a session from outside it: the way out when its page won't open.
 * The server decides who may (its person, the project's owner, an administrator).
 */
export function EndSessionDialog({ session, projectId, mine, onClose }: {
  session: { id: string; branch: string; username: string } | null;
  projectId: string;
  mine: boolean;
  onClose: () => void;
}) {
  const qc = useQueryClient();
  const end = useMutation({
    mutationFn: (id: string) => api.stopSession(id),
    onSuccess: () => {
      toast.success(mine ? "Session ended" : `Ended ${session?.username}’s session`);
      qc.invalidateQueries({ queryKey: ["project", projectId] });
      if (session) qc.invalidateQueries({ queryKey: ["session", session.id] });
      onClose();
    },
    onError: (e) => toast.error(`Couldn’t end the session: ${(e as Error).message}`),
  });
  return (
    <Dialog open={!!session} onOpenChange={(o) => !o && !end.isPending && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{mine ? "End your session?" : `End ${session?.username}’s session?`}</DialogTitle>
          <DialogDescription>
            Its sandbox and workspace are deleted, including changes that were never pushed. What it pushed to <span className="font-mono text-xs">{session?.branch}</span> stays and can still be merged, and its transcript stays readable.{mine && " You can start a new session afterwards."}
          </DialogDescription>
        </DialogHeader>
        <DialogFooter>
          <Button variant="outline" onClick={onClose} disabled={end.isPending}>Cancel</Button>
          <Button variant="destructive" onClick={() => session && end.mutate(session.id)} disabled={end.isPending}>{end.isPending ? "Ending…" : "End session"}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
