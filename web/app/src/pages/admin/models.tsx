import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { MoreHorizontal, Plus } from "lucide-react";
import { useState } from "react";
import { AddModelDialog } from "@/components/add-model-dialog";
import { OpenRouterKeySection } from "@/components/openrouter-key";
import {
  Dialog, DialogBody, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from "@/components/ui/dialog";

import { PageHeader } from "@/components/page-header";
import { TableCard } from "@/components/table-card";
import { QueryError } from "@/components/query-error";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Switch } from "@/components/ui/switch";
import { Skeleton } from "@/components/ui/skeleton";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { api } from "@/lib/api";
import { money, plural } from "@/lib/format";
import type { Group, ModelPolicy } from "@/lib/types";
import { Checkbox } from "@/components/ui/checkbox";
import { Label } from "@/components/ui/label";

export function AdminModelsPage() {
  const q = useQuery({ queryKey: ["admin-models"], queryFn: api.adminModels });
  const qc = useQueryClient();
  const [adding, setAdding] = useState(0);
  const [removing, setRemoving] = useState<ModelPolicy | null>(null);
  const [limiting, setLimiting] = useState<ModelPolicy | null>(null);
  const groups = useQuery({ queryKey: ["groups"], queryFn: api.groups });
  const groupName = (id: string) => groups.data?.find((g) => g.id === id)?.name ?? "a removed group";
  const remove = useMutation({
    mutationFn: (id: string) => api.adminRemoveModel(id),
    onSuccess: (data) => { qc.setQueryData(["admin-models"], data); qc.invalidateQueries({ queryKey: ["model-catalog"] }); toast.success(`Removed “${removing?.label}”`); setRemoving(null); },
    onError: (e) => toast.error(`Couldn’t remove the model: ${(e as Error).message}`),
  });
  const patch = useMutation({
    mutationFn: ({ id, p }: { id: string; p: Partial<ModelPolicy> }) => api.adminPatchModel(id, p),
    onSuccess: (data, { id, p }) => {
      qc.setQueryData(["admin-models"], data);
      const m = data.find((x) => x.id === id);
      if (p.is_default) toast.success(`${m?.label} is now the default for new sessions`);
      else if (p.groups) { toast.success(p.groups.length ? `${m?.label} is limited to ${plural(p.groups.length, "group")}` : `${m?.label} is offered to everyone`); setLimiting(null); }
      else if (p.enabled !== undefined) toast.success(p.enabled ? `${m?.label} is offered` : `${m?.label} is no longer offered`);
    },
    onError: (e) => toast.error(`Couldn’t save: ${(e as Error).message}`),
  });

  return (
    <div>
      <PageHeader title="Models" description="Which models sessions may use, from Amazon Bedrock or OpenRouter, and the prices the gateway meters them at. A switch saves the moment it is thrown."
        actions={<Button data-page-action="create" onClick={() => setAdding((n) => n + 1)}><Plus className="h-4 w-4" /> Add model…</Button>}
      />
      <TableCard>
        {q.isLoading ? (
          <div className="space-y-3 p-4">{[0, 1, 2].map((i) => <Skeleton key={i} className="h-10 w-full" />)}</div>
        ) : q.error ? (
          <div className="p-4"><QueryError title="Models could not be read" error={q.error} fallback="Administrators only." onRetry={() => q.refetch()} /></div>
        ) : (
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead className="w-full">Model</TableHead>
                <TableHead className="hidden text-right @xl:table-cell">Input</TableHead>
                <TableHead className="hidden text-right @xl:table-cell">Output</TableHead>
                <TableHead className="hidden text-right @3xl:table-cell">Cache read</TableHead>
                <TableHead className="hidden text-right @md:table-cell">This month</TableHead>
                <TableHead className="hidden @2xl:table-cell">Who</TableHead>
                <TableHead>Offered</TableHead>
                <TableHead><span className="sr-only">Actions</span></TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {(q.data ?? []).map((m) => (
                <TableRow key={m.id}>
                  <TableCell className="max-w-0">
                    <div className="flex items-center gap-2"><span className="font-medium">{m.label}</span>{m.is_default && <Badge variant="secondary">Default</Badge>}</div>
                    <div className="truncate font-mono text-xs text-muted-foreground">{m.id}</div>
                  </TableCell>
                  <TableCell className="hidden text-right tabular-nums @xl:table-cell">${m.input_per_mtok}</TableCell>
                  <TableCell className="hidden text-right tabular-nums @xl:table-cell">${m.output_per_mtok}</TableCell>
                  <TableCell className="hidden text-right tabular-nums text-muted-foreground @3xl:table-cell">${m.cache_read_per_mtok}</TableCell>
                  <TableCell className="hidden text-right font-medium tabular-nums @md:table-cell">{money(m.month_cost)}</TableCell>
                  <TableCell className="hidden max-w-48 truncate text-muted-foreground @2xl:table-cell">{m.groups.length ? m.groups.map(groupName).join(", ") : "Everyone"}</TableCell>
                  <TableCell>
                    <Switch
                      checked={m.enabled}
                      disabled={m.is_default}
                      aria-label={`Offer ${m.label}`}
                      onCheckedChange={(v) => patch.mutate({ id: m.id, p: { enabled: v } })}
                    />
                  </TableCell>
                  <TableCell>
                    <DropdownMenu>
                      <DropdownMenuTrigger render={<Button variant="ghost" size="icon-sm" aria-label={`Actions for ${m.label}`} />}><MoreHorizontal className="h-4 w-4" /></DropdownMenuTrigger>
                      <DropdownMenuContent align="end" className="w-52">
                        <DropdownMenuItem disabled={m.is_default || !m.enabled} onClick={() => patch.mutate({ id: m.id, p: { is_default: true } })}>Make the default</DropdownMenuItem>
                        <DropdownMenuItem disabled={m.is_default} onClick={() => setLimiting(m)}>Choose who can use it…</DropdownMenuItem>
                        <DropdownMenuItem variant="destructive" disabled={m.is_default} onClick={() => setRemoving(m)}>Remove…</DropdownMenuItem>
                      </DropdownMenuContent>
                    </DropdownMenu>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </TableCard>
      <p className="mt-3 max-w-prose text-xs text-muted-foreground">Prices are USD per million tokens. The default model is always on, for everyone.</p>
      <div className="mt-6"><OpenRouterKeySection /></div>
      {limiting && (
        <ModelGroupsDialog
          key={limiting.id}
          model={limiting}
          groups={groups.data ?? []}
          pending={patch.isPending}
          onCancel={() => setLimiting(null)}
          onSave={(ids) => patch.mutate({ id: limiting.id, p: { groups: ids } })}
        />
      )}
      {adding > 0 && <AddModelDialog key={adding} open onOpenChange={(o) => !o && setAdding(0)} />}
      <Dialog open={!!removing} onOpenChange={(o) => !o && !remove.isPending && setRemoving(null)}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>Remove {removing?.label}?</DialogTitle>
            <DialogDescription>New sessions can’t use it, and sessions running on it switch to the default model on their next message. Its usage history stays. To stop offering it for a while, switch it off instead.</DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button variant="outline" onClick={() => setRemoving(null)} disabled={remove.isPending}>Cancel</Button>
            <Button variant="destructive" onClick={() => removing && remove.mutate(removing.id)} disabled={remove.isPending}>{remove.isPending ? "Removing…" : "Remove model"}</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}

/** Who may use a model: everyone, or the members of the groups ticked. Administrators always may. */
function ModelGroupsDialog({ model, groups, pending, onCancel, onSave }: {
  model: ModelPolicy; groups: Group[]; pending: boolean; onCancel: () => void; onSave: (ids: string[]) => void;
}) {
  const [picked, setPicked] = useState<string[]>(model.groups);
  const toggle = (id: string, on: boolean) => setPicked((p) => (on ? [...p, id] : p.filter((x) => x !== id)));
  return (
    <Dialog open onOpenChange={(o) => !o && !pending && onCancel()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Who can use {model.label}?</DialogTitle>
          <DialogDescription>With no group ticked, everyone can. With some ticked, only their members and administrators can; others see it as one to ask for, and a session of theirs already on it is refused until they pick another model.</DialogDescription>
        </DialogHeader>
        <DialogBody>
          {groups.length === 0 ? (
            <p className="text-sm text-muted-foreground">There are no groups yet. Create them on Admin → Groups.</p>
          ) : (
            <ul className="max-h-72 space-y-2 overflow-y-auto">
              {groups.map((g) => (
                <li key={g.id} className="flex items-center gap-2">
                  <Checkbox id={`mg-${g.id}`} checked={picked.includes(g.id)} onCheckedChange={(on) => toggle(g.id, !!on)} />
                  <Label htmlFor={`mg-${g.id}`} className="font-normal">{g.name} <span className="text-muted-foreground">· {plural(g.members.length, "member")}</span></Label>
                </li>
              ))}
            </ul>
          )}
        </DialogBody>
        <DialogFooter>
          <Button variant="outline" onClick={onCancel} disabled={pending}>Cancel</Button>
          <Button onClick={() => onSave(picked)} disabled={pending}>{pending ? "Saving…" : picked.length ? `Limit to ${plural(picked.length, "group")}` : "Offer to everyone"}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
