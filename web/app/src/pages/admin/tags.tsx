import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { MoreHorizontal, Plus, Tag as TagIcon } from "lucide-react";

import { PageHeader } from "@/components/page-header";
import { TableCard } from "@/components/table-card";
import { EmptyState } from "@/components/empty-state";
import { QueryError } from "@/components/query-error";
import { FieldHelp } from "@/components/field-help";
import { ConfirmPhrase } from "@/components/confirm-phrase";
import { Button } from "@/components/ui/button";
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from "@/components/ui/dialog";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Skeleton } from "@/components/ui/skeleton";
import { Switch } from "@/components/ui/switch";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { api } from "@/lib/api";
import type { Tag } from "@/lib/types";

const KEY = /^[a-z0-9][a-z0-9_.-]{0,39}$/;

export function AdminTagsPage() {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["admin-tags"], queryFn: api.tags });
  const [creating, setCreating] = useState(0);
  const [editing, setEditing] = useState<Tag | null>(null);
  const [deleting, setDeleting] = useState<Tag | null>(null);
  const toggle = useMutation({
    mutationFn: ({ key, on }: { key: string; on: boolean }) => api.patchTag(key, { cost_allocation: on }),
    onSuccess: (ts, { key, on }) => { qc.setQueryData(["admin-tags"], ts); toast.success(on ? `Spend can now be split by ${key}` : `${key} no longer splits spend`); },
    onError: (e) => toast.error(`Couldn’t save: ${(e as Error).message}`),
  });

  return (
    <div>
      <PageHeader
        title="Tags"
        description="Labels you attach to people and groups, one value per tag, such as cost-center = 4410. A cost-allocation tag splits spend by its values under Costs."
        actions={<Button data-page-action="create" onClick={() => setCreating((n) => n + 1)}><Plus className="h-4 w-4" /> New tag…</Button>}
      />
      <TableCard>
        {q.isLoading ? (
          <div className="space-y-3 p-4">{[0, 1, 2].map((i) => <Skeleton key={i} className="h-10 w-full" />)}</div>
        ) : q.error || !q.data ? (
          <div className="p-4"><QueryError title="Tags could not be read" error={q.error} fallback="Administrators only." onRetry={() => q.refetch()} /></div>
        ) : q.data.length === 0 ? (
          <EmptyState icon={<TagIcon className="h-8 w-8" />} title="No tags yet" description="Add one, then set its value on a person’s page or a group’s." />
        ) : (
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead className="w-full">Tag</TableHead>
                <TableHead className="hidden @2xl:table-cell">Values</TableHead>
                <TableHead className="text-right">People</TableHead>
                <TableHead className="hidden text-right @md:table-cell">Groups</TableHead>
                <TableHead>Cost allocation</TableHead>
                <TableHead><span className="sr-only">Actions</span></TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {q.data.map((t) => (
                <TableRow key={t.key}>
                  <TableCell className="max-w-0">
                    <div className="truncate font-mono text-sm font-medium">{t.key}</div>
                    {t.description && <div className="truncate text-xs text-muted-foreground">{t.description}</div>}
                  </TableCell>
                  <TableCell className="hidden max-w-56 truncate text-muted-foreground @2xl:table-cell">{t.values.length ? t.values.join(", ") : "—"}</TableCell>
                  <TableCell className="text-right tabular-nums">{t.people}</TableCell>
                  <TableCell className="hidden text-right tabular-nums @md:table-cell">{t.groups}</TableCell>
                  <TableCell>
                    <Switch aria-label={`Split spend by ${t.key}`} checked={t.cost_allocation} disabled={toggle.isPending} onCheckedChange={(on) => toggle.mutate({ key: t.key, on })} />
                  </TableCell>
                  <TableCell>
                    <DropdownMenu>
                      <DropdownMenuTrigger render={<Button variant="ghost" size="icon-sm" aria-label={`Actions for ${t.key}`} />}><MoreHorizontal className="h-4 w-4" /></DropdownMenuTrigger>
                      <DropdownMenuContent align="end" className="w-48">
                        <DropdownMenuItem onClick={() => setEditing(t)}>Edit description…</DropdownMenuItem>
                        <DropdownMenuSeparator />
                        <DropdownMenuItem variant="destructive" onClick={() => setDeleting(t)}>Delete tag…</DropdownMenuItem>
                      </DropdownMenuContent>
                    </DropdownMenu>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </TableCard>
      {creating > 0 && <NewTagDialog key={creating} onClose={() => setCreating(0)} />}
      {editing && <DescriptionDialog t={editing} onClose={() => setEditing(null)} />}
      {deleting && <DeleteTagDialog t={deleting} onClose={() => setDeleting(null)} />}
    </div>
  );
}

function NewTagDialog({ onClose }: { onClose: () => void }) {
  const qc = useQueryClient();
  const [key, setKey] = useState("");
  const [desc, setDesc] = useState("");
  const [cost, setCost] = useState(false);
  const k = key.trim();
  const bad = k !== "" && !KEY.test(k);
  const create = useMutation({
    mutationFn: () => api.createTag({ key: k, description: desc.trim(), cost_allocation: cost }),
    onSuccess: (ts) => { qc.setQueryData(["admin-tags"], ts); toast.success(`Added ${k}`); onClose(); },
    onError: (e) => toast.error(`Couldn’t add the tag: ${(e as Error).message}`),
  });
  return (
    <Dialog open onOpenChange={(o) => !o && !create.isPending && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>New tag</DialogTitle>
          <DialogDescription>Each person and group then gets its own value of it.</DialogDescription>
        </DialogHeader>
        <form id="new-tag" className="space-y-4" onSubmit={(e) => { e.preventDefault(); if (k && !bad) create.mutate(); }}>
          <div className="space-y-1.5">
            <Label htmlFor="nt-key">Tag</Label>
            <Input id="nt-key" autoFocus className="font-mono" placeholder="cost-center" value={key} onChange={(e) => setKey(e.target.value.toLowerCase())} maxLength={40} aria-invalid={bad} />
            <FieldHelp>{bad ? "Lowercase letters, digits, - _ and . only, starting with a letter or digit." : "Lowercase, up to 40 characters. It can’t be renamed later."}</FieldHelp>
          </div>
          <div className="space-y-1.5">
            <Label htmlFor="nt-desc">What it’s for <span className="font-normal text-muted-foreground">(optional)</span></Label>
            <Input id="nt-desc" value={desc} onChange={(e) => setDesc(e.target.value)} maxLength={200} />
          </div>
          <div className="flex items-start justify-between gap-4">
            <div className="space-y-0.5">
              <Label htmlFor="nt-cost">Cost allocation</Label>
              <FieldHelp>Costs can split spend by this tag’s values.</FieldHelp>
            </div>
            <Switch id="nt-cost" checked={cost} onCheckedChange={setCost} />
          </div>
        </form>
        <DialogFooter>
          <Button variant="outline" onClick={onClose} disabled={create.isPending}>Cancel</Button>
          <Button type="submit" form="new-tag" disabled={!k || bad || create.isPending}>{create.isPending ? "Adding…" : "Add tag"}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function DescriptionDialog({ t, onClose }: { t: Tag; onClose: () => void }) {
  const qc = useQueryClient();
  const [desc, setDesc] = useState(t.description);
  const save = useMutation({
    mutationFn: () => api.patchTag(t.key, { description: desc.trim() }),
    onSuccess: (ts) => { qc.setQueryData(["admin-tags"], ts); toast.success("Saved"); onClose(); },
    onError: (e) => toast.error(`Couldn’t save: ${(e as Error).message}`),
  });
  return (
    <Dialog open onOpenChange={(o) => !o && !save.isPending && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>Describe <span className="font-mono">{t.key}</span></DialogTitle>
        </DialogHeader>
        <form id="tag-desc" onSubmit={(e) => { e.preventDefault(); save.mutate(); }}>
          <Label htmlFor="td-desc" className="sr-only">Description</Label>
          <Input id="td-desc" autoFocus value={desc} onChange={(e) => setDesc(e.target.value)} maxLength={200} />
        </form>
        <DialogFooter>
          <Button variant="outline" onClick={onClose} disabled={save.isPending}>Cancel</Button>
          <Button type="submit" form="tag-desc" disabled={save.isPending}>{save.isPending ? "Saving…" : "Save"}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function DeleteTagDialog({ t, onClose }: { t: Tag; onClose: () => void }) {
  const qc = useQueryClient();
  const [typed, setTyped] = useState("");
  const del = useMutation({
    mutationFn: () => api.deleteTag(t.key),
    onSuccess: () => { qc.invalidateQueries({ queryKey: ["admin-tags"] }); toast.success(`Deleted ${t.key}`); onClose(); },
    onError: (e) => toast.error(`Couldn’t delete the tag: ${(e as Error).message}`),
  });
  return (
    <Dialog open onOpenChange={(o) => !o && !del.isPending && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>Delete <span className="font-mono">{t.key}</span>?</DialogTitle>
          <DialogDescription>
            Its value goes from {t.people} {t.people === 1 ? "person" : "people"} and {t.groups} {t.groups === 1 ? "group" : "groups"}, and Costs can no longer split spend by it. The spend itself is kept.
          </DialogDescription>
        </DialogHeader>
        <div className="space-y-1.5">
          <p className="text-sm">Type <ConfirmPhrase text={t.key} /> to confirm.</p>
          <Input aria-label="Tag" value={typed} onChange={(e) => setTyped(e.target.value)} autoFocus />
        </div>
        <DialogFooter>
          <Button variant="outline" onClick={onClose} disabled={del.isPending}>Cancel</Button>
          <Button variant="destructive" disabled={typed !== t.key || del.isPending} onClick={() => del.mutate()}>{del.isPending ? "Deleting…" : "Delete tag"}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
