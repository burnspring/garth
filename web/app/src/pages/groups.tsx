import { useState } from "react";
import { useNavigate } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { Plus, UsersRound } from "lucide-react";

import { PageHeader } from "@/components/page-header";
import { TableCard } from "@/components/table-card";
import { FilterBar } from "@/components/filter-bar";
import { SearchInput } from "@/components/search-input";
import { EmptyState } from "@/components/empty-state";
import { QueryError } from "@/components/query-error";
import { FieldHelp } from "@/components/field-help";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Skeleton } from "@/components/ui/skeleton";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { useAuth } from "@/hooks/use-auth";
import { api } from "@/lib/api";
import { rowActivation } from "@/lib/row-activation";

export function GroupsPage() {
  const navigate = useNavigate();
  const q = useQuery({ queryKey: ["groups"], queryFn: api.groups });
  const [scope, setScope] = useState("mine");
  const [filter, setFilter] = useState("");
  const [creating, setCreating] = useState(0);
  const all = (q.data ?? []).filter((g) => !filter || `${g.name} ${g.description}`.toLowerCase().includes(filter.toLowerCase()));
  const mine = all.filter((g) => g.my_role);
  const rows = scope === "mine" ? mine : all;

  return (
    <div>
      <PageHeader
        title="Groups"
        description="People who work together. Share a project with a group, or let a group own it so it outlives any one person."
        actions={<Button data-page-action="create" onClick={() => setCreating((n) => n + 1)}><Plus className="h-4 w-4" /> New group…</Button>}
      />
      <div className="mb-4 flex flex-wrap items-end justify-between gap-3">
        <FilterBar label="Scope" value={scope} onChange={setScope} options={[{ label: "Yours", value: "mine", count: mine.length }, { label: "Everyone’s", value: "all", count: all.length }]} />
        <SearchInput placeholder="Filter groups…" value={filter} onChange={setFilter} className="w-full sm:w-64" aria-label="Filter groups" />
      </div>
      <TableCard>
        {q.isLoading ? (
          <div className="space-y-3 p-4">{[0, 1, 2].map((i) => <Skeleton key={i} className="h-10 w-full" />)}</div>
        ) : q.error ? (
          <div className="p-4"><QueryError title="Groups could not be read" error={q.error} fallback="" onRetry={() => q.refetch()} /></div>
        ) : rows.length === 0 ? (
          <EmptyState icon={<UsersRound className="h-8 w-8" />} title={filter ? "No groups match" : "You’re not in a group yet"} description={filter ? undefined : "Create one for your team, then share projects with it."} />
        ) : (
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead className="w-full">Group</TableHead>
                <TableHead className="text-right">People</TableHead>
                <TableHead className="hidden text-right @md:table-cell">Projects</TableHead>
                <TableHead className="hidden @xl:table-cell">You</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {rows.map((g) => (
                <TableRow key={g.id} {...rowActivation(`Open ${g.name}`, () => navigate(`/groups/${g.id}`))}>
                  <TableCell className="max-w-0">
                    <div className="flex items-center gap-2"><span className="truncate font-medium">{g.name}</span>{g.source === "oidc" && <Badge variant="outline">From sign-in</Badge>}{g.org_wide && <Badge variant="secondary">Org-wide</Badge>}</div>
                    <div className="truncate text-xs text-muted-foreground">{g.description}</div>
                  </TableCell>
                  <TableCell className="text-right tabular-nums">{g.members.length}</TableCell>
                  <TableCell className="hidden text-right tabular-nums @md:table-cell">{g.projects.length}</TableCell>
                  <TableCell className="hidden text-muted-foreground @xl:table-cell">{g.my_role === "manager" ? "Manager" : g.my_role === "member" ? "Member" : "—"}</TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </TableCard>
      {creating > 0 && <NewGroupDialog key={creating} onClose={() => setCreating(0)} />}
    </div>
  );
}

function NewGroupDialog({ onClose }: { onClose: () => void }) {
  const qc = useQueryClient();
  const navigate = useNavigate();
  const [name, setName] = useState("");
  const [desc, setDesc] = useState("");
  const [orgWide, setOrgWide] = useState(false);
  const { me } = useAuth();
  const create = useMutation({
    mutationFn: () => api.createGroup(name.trim(), desc.trim(), orgWide),
    onSuccess: (g) => { toast.success(`Created “${g.name}”`); qc.invalidateQueries({ queryKey: ["groups"] }); onClose(); navigate(`/groups/${g.id}`); },
    onError: (e) => toast.error(`Couldn’t create the group: ${(e as Error).message}`),
  });
  return (
    <Dialog open onOpenChange={(o) => !o && !create.isPending && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>New group</DialogTitle>
          <DialogDescription>You become its manager. Add people once it exists.</DialogDescription>
        </DialogHeader>
        <form id="new-group" className="space-y-4" onSubmit={(e) => { e.preventDefault(); create.mutate(); }}>
          <div className="space-y-1.5">
            <Label htmlFor="ng-name">Name</Label>
            <Input id="ng-name" autoFocus value={name} onChange={(e) => setName(e.target.value)} maxLength={60} />
          </div>
          <div className="space-y-1.5">
            <Label htmlFor="ng-desc">What it’s for <span className="font-normal text-muted-foreground">(optional)</span></Label>
            <Textarea id="ng-desc" rows={2} value={desc} onChange={(e) => setDesc(e.target.value)} />
            <FieldHelp>Shown to people choosing a group to share with.</FieldHelp>
          </div>
          {me?.admin && (
            <div className="flex items-start justify-between gap-4">
              <div className="space-y-0.5">
                <Label htmlFor="ng-org-wide">Org-wide</Label>
                <FieldHelp>Every administrator manages it and owns the projects it owns.</FieldHelp>
              </div>
              <Switch id="ng-org-wide" checked={orgWide} onCheckedChange={setOrgWide} />
            </div>
          )}
        </form>
        <DialogFooter>
          <Button variant="outline" onClick={onClose} disabled={create.isPending}>Cancel</Button>
          <Button type="submit" form="new-group" disabled={!name.trim() || create.isPending}>{create.isPending ? "Creating…" : "Create group"}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
