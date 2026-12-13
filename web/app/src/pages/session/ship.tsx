import { useEffect, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { Rocket, RotateCcw } from "lucide-react";

import { Notice } from "@/components/notice";
import { Button } from "@/components/ui/button";
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from "@/components/ui/dialog";
import { api, ApiError } from "@/lib/api";
import type { SessionFix, ShipState } from "@/lib/types";

const BUSY = new Set(["pushing", "deploying", "rerunning", "rolling_back"]);

const BUSY_WORDS: Record<string, string> = {
  pushing: "Pushing…",
  deploying: "Deploying…",
  rerunning: "Rerunning the failed run…",
  rolling_back: "Rolling back…",
};

function failureWords(f: SessionFix): string {
  if (f.kind === "deploy") return `a failed deployment (${f.id})`;
  if (f.kind === "run") return `a failed job run (${f.id})`;
  return `a failure Toft recorded (event ${f.id})`;
}

/**
 * Fix with Garth's Ship, for a session opened from a failure on Toft: push
 * what the session pushed onto the branch the app deploys from, and redeploy
 * the live app. No review — the click is the check — so it asks once, and
 * Roll back stays offered afterwards.
 *
 * Only the session's own person ships: it pushes and deploys as them.
 */
export function ShipBar({ sessionId, fix, on, unpushed }: {
  sessionId: string;
  fix: SessionFix;
  on: (l: (m: Record<string, unknown>) => void) => () => void;
  /** Commits or files the session has that Garth's copy doesn't: they don't ship. */
  unpushed: boolean;
}) {
  const qc = useQueryClient();
  const key = ["ship", sessionId];
  const q = useQuery({
    queryKey: key,
    queryFn: () => api.getShip(sessionId),
    refetchInterval: (query) => (BUSY.has(query.state.data?.state ?? "") ? 3000 : false),
  });
  // The control plane tells the session's browsers as a ship moves.
  useEffect(() => on((m) => {
    if (m.type === "ship" && m.ship) qc.setQueryData(["ship", sessionId], m.ship as ShipState);
  }), [on, qc, sessionId]);
  const [confirming, setConfirming] = useState(false);

  const ship = useMutation({
    mutationFn: () => api.ship(sessionId),
    onSuccess: (st) => {
      qc.setQueryData(key, st);
      setConfirming(false);
      toast.success(`Shipping to ${fix.app}`);
    },
    onError: (e) => {
      setConfirming(false);
      const changes = e instanceof ApiError ? (e.body.instruction_changes as unknown[] | undefined) : undefined;
      toast.error(changes ? "Ship doesn’t take changes to AGENTS.md, memory/ or .pi/" : `Couldn’t ship: ${(e as Error).message}`,
        changes ? { description: (e as Error).message } : undefined);
    },
  });
  const rollback = useMutation({
    mutationFn: () => api.rollbackShip(sessionId),
    onSuccess: (st) => { qc.setQueryData(key, st); toast.success(`Rolling ${fix.app} back`); },
    onError: (e) => toast.error(`Couldn’t roll back: ${(e as Error).message}`),
  });

  const st = q.data;
  const state = st?.state ?? "";
  const busy = BUSY.has(state);
  const shipButton = (
    <Button size="sm" onClick={() => setConfirming(true)} disabled={busy || ship.isPending}>
      <Rocket className="h-3.5 w-3.5" /> {state === "failed" ? "Ship again…" : "Ship…"}
    </Button>
  );

  return (
    <>
      {busy && (
        <Notice tone="info" title={BUSY_WORDS[state]}>
          {state === "rolling_back"
            ? <>Returning {fix.app} to deployment <span className="font-mono">{st?.prior}</span>.</>
            : <>Shipping <span className="font-mono">{st?.commit.slice(0, 8)}</span> onto <span className="font-mono">{fix.branch}</span> and redeploying {fix.app}{st?.deployment ? <> (deployment <span className="font-mono">{st.deployment}</span>)</> : null}.</>}
        </Notice>
      )}
      {state === "shipped" && (
        <Notice tone="ok" title={`Shipped to ${fix.app}`} action={st?.prior ? (
          <Button size="sm" variant="outline" onClick={() => rollback.mutate()} disabled={rollback.isPending}>
            <RotateCcw className="h-3.5 w-3.5" /> {rollback.isPending ? "Rolling back…" : "Roll back"}
          </Button>
        ) : undefined}>
          {st?.message} {st?.prior && <>Roll back returns the app to deployment <span className="font-mono">{st.prior}</span>; the fix stays on {fix.branch}.</>}
        </Notice>
      )}
      {state === "rolled_back" && <Notice tone="neutral" title="Rolled back" action={shipButton}>{st?.message}</Notice>}
      {state === "failed" && (
        <Notice tone="danger" title={st?.pushed ? "Pushed, but not deployed" : "Not shipped"} action={shipButton}>{st?.message}</Notice>
      )}
      {state === "" && (
        <Notice tone="attention" title={`Fixing ${failureWords(fix)} on ${fix.app}`} action={shipButton}>
          When the agent has pushed the fix, Ship puts it on <span className="font-mono">{fix.branch}</span> and redeploys {fix.app}{fix.install_name ? ` on ${fix.install_name}` : ""}: live, with no review.
          {unpushed && " This session has changes it hasn’t pushed; only what’s pushed ships."}
        </Notice>
      )}
      {confirming && (
        <Dialog open onOpenChange={(o) => !o && !ship.isPending && setConfirming(false)}>
          <DialogContent className="sm:max-w-lg">
            <DialogHeader>
              <DialogTitle>Ship to {fix.app}?</DialogTitle>
              <DialogDescription>
                This pushes the session’s branch onto <span className="font-mono">{fix.branch}</span> and redeploys the live app{fix.install_name ? ` on ${fix.install_name}` : ""}, with no review in between. Afterwards, Roll back returns the app to what is serving now; the commit stays on {fix.branch}.
                {unpushed && " Changes the session hasn’t pushed are left out."}
              </DialogDescription>
            </DialogHeader>
            <DialogFooter>
              <Button variant="outline" onClick={() => setConfirming(false)} disabled={ship.isPending}>Cancel</Button>
              <Button onClick={() => ship.mutate()} disabled={ship.isPending}>{ship.isPending ? "Shipping…" : `Ship to ${fix.app}`}</Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>
      )}
    </>
  );
}
