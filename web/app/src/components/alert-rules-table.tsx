import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { BellRing, MoreHorizontal } from "lucide-react";

import { AlertRuleDialog } from "@/components/alert-rule-dialog";
import { EmptyState } from "@/components/empty-state";
import { RelativeTime } from "@/components/relative-time";
import { StatusBadge } from "@/components/status-badge";
import { Button } from "@/components/ui/button";
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from "@/components/ui/dialog";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { Switch } from "@/components/ui/switch";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { api } from "@/lib/api";
import { deliverySentence, METRIC, ruleSentence } from "@/lib/alerts";
import { money } from "@/lib/format";
import type { AlertRule } from "@/lib/types";
import { cn } from "@/lib/utils";

/** The rules, each as its sentence, with where the watched figure stands now. */
export function AlertRulesTable({ rules, mode }: { rules: AlertRule[]; mode: "admin" | "self" }) {
  const qc = useQueryClient();
  const key = [mode === "self" ? "my-alerts" : "admin-alerts"];
  const [editing, setEditing] = useState<AlertRule | null>(null);
  const [deleting, setDeleting] = useState<AlertRule | null>(null);

  const toggle = useMutation({
    // The whole rule: the server validates what it's sent as the rule to keep.
    mutationFn: (r: AlertRule) => api.saveAlert({
      id: r.id, scope: r.scope, subject: r.subject, metric: r.metric, threshold: r.threshold, unit: r.unit,
      channels: r.channels, audience: r.audience, slack_channel: r.slack_channel, enabled: !r.enabled,
    }),
    onSuccess: (r) => { toast.success(r.enabled ? "Alert is on" : "Alert is off — nobody is told"); qc.invalidateQueries({ queryKey: key }); },
    onError: (e) => toast.error(`Couldn’t change the alert: ${(e as Error).message}`),
  });
  const del = useMutation({
    mutationFn: (id: string) => api.deleteAlert(id),
    onSuccess: () => { toast.success("Alert deleted"); setDeleting(null); qc.invalidateQueries({ queryKey: key }); },
    onError: (e) => toast.error(`Couldn’t delete the alert: ${(e as Error).message}`),
  });

  if (rules.length === 0) {
    return (
      <EmptyState
        icon={<BellRing className="h-8 w-8" />}
        title="No alerts yet"
        description={mode === "self" ? "Get told when your spending passes a line you choose." : "Get told when spending passes a line — for the whole organization, for anyone, or for one person or project."}
      />
    );
  }

  return (
    <>
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead className="w-full">Alert</TableHead>
            <TableHead className="hidden w-56 @2xl:table-cell">Now</TableHead>
            <TableHead>State</TableHead>
            <TableHead className="hidden @3xl:table-cell">Last fired</TableHead>
            <TableHead>On</TableHead>
            <TableHead><span className="sr-only">Actions</span></TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {rules.map((r) => {
            const pct = r.limit_usd > 0 ? Math.min(100, Math.round((r.current / r.limit_usd) * 100)) : 0;
            const sentence = ruleSentence(r);
            return (
              <TableRow key={r.id} className={cn(!r.enabled && "text-muted-foreground")}>
                <TableCell className="max-w-0">
                  <div className="truncate font-medium" title={sentence}>{sentence}</div>
                  <div className="truncate text-xs text-muted-foreground">
                    {deliverySentence(r).replace(/^tell/, "Tells")}{mode === "admin" && <> · set by {r.created_by}</>}
                  </div>
                </TableCell>
                <TableCell className="hidden @2xl:table-cell">
                  <div className="flex items-center gap-2">
                    <div className="h-1.5 flex-1 rounded-full bg-muted">
                      <div className={cn("h-1.5 rounded-full", !r.enabled ? "bg-muted-foreground/40" : r.firing ? "bg-tone-attention-solid" : pct >= 80 ? "bg-tone-attention-solid/60" : "bg-primary")} style={{ width: `${Math.max(2, pct)}%` }} />
                    </div>
                    <span className="w-32 text-right text-xs tabular-nums text-muted-foreground">
                      {money(r.current)}{METRIC[r.metric].unit} of {money(r.limit_usd)}{METRIC[r.metric].unit}
                    </span>
                  </div>
                  {r.scope === "each_user" && <div className="mt-0.5 text-2xs text-muted-foreground">Highest person shown</div>}
                </TableCell>
                <TableCell>
                  {!r.enabled ? <StatusBadge status="paused" label="Off" /> : r.firing ? <StatusBadge status="firing" label="Over the line" tone="attention" /> : <StatusBadge status="watching" label="Watching" tone="neutral" />}
                </TableCell>
                <TableCell className="hidden text-muted-foreground @3xl:table-cell">{r.last_fired ? <RelativeTime iso={r.last_fired} /> : "Never"}</TableCell>
                <TableCell>
                  <Switch checked={r.enabled} aria-label={`Turn ${r.enabled ? "off" : "on"}: ${sentence}`} onCheckedChange={() => toggle.mutate(r)} />
                </TableCell>
                <TableCell>
                  <DropdownMenu>
                    <DropdownMenuTrigger render={<Button variant="ghost" size="icon-sm" aria-label={`Actions for alert: ${sentence}`} />}><MoreHorizontal className="h-4 w-4" /></DropdownMenuTrigger>
                    <DropdownMenuContent align="end" className="w-44">
                      <DropdownMenuItem onClick={() => setEditing(r)}>Edit…</DropdownMenuItem>
                      <DropdownMenuItem variant="destructive" onClick={() => setDeleting(r)}>Delete…</DropdownMenuItem>
                    </DropdownMenuContent>
                  </DropdownMenu>
                </TableCell>
              </TableRow>
            );
          })}
        </TableBody>
      </Table>

      {editing && <AlertRuleDialog key={editing.id} open onOpenChange={(o) => !o && setEditing(null)} mode={mode} rule={editing} />}

      <Dialog open={!!deleting} onOpenChange={(o) => !o && !del.isPending && setDeleting(null)}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>Delete this alert?</DialogTitle>
            <DialogDescription>{deleting && ruleSentence(deleting)}. Nobody is told any more; what it already sent stays in the history. To pause it instead, switch it off.</DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button variant="outline" onClick={() => setDeleting(null)} disabled={del.isPending}>Cancel</Button>
            <Button variant="destructive" onClick={() => deleting && del.mutate(deleting.id)} disabled={del.isPending}>{del.isPending ? "Deleting…" : "Delete alert"}</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}
