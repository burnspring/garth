import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";

import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from "@/components/ui/dialog";
import { api } from "@/lib/api";

/**
 * Deletes an ended session: its record and transcript. Its spend stays in the
 * usage figures. Its branch goes only when asked, since unmerged work on it
 * would go too.
 */
export function DeleteSessionDialog({ session, projectId, onClose }: {
  session: { id: string; branch: string } | null;
  projectId: string;
  onClose: () => void;
}) {
  const qc = useQueryClient();
  const [withBranch, setWithBranch] = useState(false);
  const close = () => { setWithBranch(false); onClose(); };
  const del = useMutation({
    mutationFn: ({ id, branch }: { id: string; branch: boolean }) => api.deleteSession(id, branch),
    onSuccess: () => {
      toast.success(withBranch ? "Session and its branch deleted" : "Session deleted");
      qc.invalidateQueries({ queryKey: ["project", projectId] });
      qc.invalidateQueries({ queryKey: ["my-sessions"] });
      qc.invalidateQueries({ queryKey: ["branches", projectId] });
      close();
    },
    onError: (e) => toast.error(`Couldn’t delete the session: ${(e as Error).message}`),
  });
  return (
    <Dialog open={!!session} onOpenChange={(o) => !o && !del.isPending && close()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Delete this session?</DialogTitle>
          <DialogDescription>
            Its transcript is deleted and it leaves the session lists. What it spent stays in the usage figures. This can’t be undone.
          </DialogDescription>
        </DialogHeader>
        <label className="flex items-start gap-2 text-sm">
          <Checkbox className="mt-0.5" checked={withBranch} onCheckedChange={(on) => setWithBranch(!!on)} />
          <span>
            Delete its branch <span className="font-mono text-xs">{session?.branch}</span> too
            <span className="block text-xs text-muted-foreground">Anything on it that wasn’t merged is lost. Leave this off to keep the branch in Files.</span>
          </span>
        </label>
        <DialogFooter>
          <Button variant="outline" onClick={close} disabled={del.isPending}>Cancel</Button>
          <Button variant="destructive" onClick={() => session && del.mutate({ id: session.id, branch: withBranch })} disabled={del.isPending}>{del.isPending ? "Deleting…" : "Delete session"}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
