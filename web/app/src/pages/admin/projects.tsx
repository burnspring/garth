import { useState } from "react";
import { Badge } from "@/components/ui/badge";
import { useNavigate } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { Activity, FolderGit2, Trash2, UsersRound, Wallet } from "lucide-react";
import { Button } from "@/components/ui/button";
import { DeleteConfirmDialog } from "@/components/delete-confirm-dialog";

import { PageHeader } from "@/components/page-header";
import { TableCard } from "@/components/table-card";
import { StatCard } from "@/components/stat-card";
import { FilterBar } from "@/components/filter-bar";
import { SearchInput } from "@/components/search-input";
import { EmptyState } from "@/components/empty-state";
import { QueryError } from "@/components/query-error";
import { RelativeTime } from "@/components/relative-time";
import { UserAvatar } from "@/components/user-avatar";
import { Skeleton } from "@/components/ui/skeleton";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { api } from "@/lib/api";
import { money, facts, plural } from "@/lib/format";
import { statColumns } from "@/lib/fact-grid";
import { rowActivation } from "@/lib/row-activation";
import type { AdminProject } from "@/lib/types";

type Sort = "cost" | "activity" | "sessions";

export function AdminProjectsPage() {
  const navigate = useNavigate();
  const q = useQuery({ queryKey: ["admin-projects"], queryFn: api.adminProjects, refetchInterval: 15_000 });
  const qc = useQueryClient();
  const [deleting, setDeleting] = useState<AdminProject | null>(null);
  const del = useMutation({
    mutationFn: (p: AdminProject) => api.adminDeleteProject(p.id),
    onSuccess: (_, p) => { toast.success(`Deleted “${p.name}”`); setDeleting(null); qc.invalidateQueries({ queryKey: ["admin-projects"] }); qc.invalidateQueries({ queryKey: ["projects"] }); },
    onError: (e, p) => toast.error(`Couldn’t delete “${p.name}”: ${(e as Error).message}`),
  });
  const [owner, setOwner] = useState("all");
  const [filter, setFilter] = useState("");
  const [sort, setSort] = useState<Sort>("cost");
  const all = q.data ?? [];
  const searched = all.filter((p) => !filter || `${p.name} ${p.owner} ${p.source}`.toLowerCase().includes(filter.toLowerCase()));
  const pick: Record<string, (p: AdminProject) => boolean> = { all: () => true, user: (p) => p.owner_kind === "user", group: (p) => p.owner_kind === "group", idle: (p) => p.idle, archived: (p) => !!p.archived_at };
  const rows = searched.filter(pick[owner]).sort((a, b) =>
    sort === "cost" ? b.month_cost - a.month_cost : sort === "sessions" ? b.sessions_30d - a.sessions_30d : (b.last_activity ?? "").localeCompare(a.last_activity ?? ""));
  const total = all.reduce((s, p) => s + p.month_cost, 0);

  return (
    <div>
      <PageHeader title="Projects" description="Every project, whoever owns it — what it costs, how much it is used, and who has it." />
      {q.data && (
        <div className={`mb-6 grid gap-4 ${statColumns(4)}`}>
          <StatCard label="Projects" value={all.length} icon={<FolderGit2 className="h-4 w-4" />} description={`${all.filter((p) => p.shared).length} shared · ${all.filter((p) => !p.shared).length} private`} />
          <StatCard label="Owned by groups" value={all.filter((p) => p.owner_kind === "group").length} icon={<UsersRound className="h-4 w-4" />} description="Outlive any one person" />
          <StatCard label="Live sessions" value={all.reduce((s, p) => s + p.live, 0)} icon={<Activity className="h-4 w-4" />} description={`${plural(all.reduce((s, p) => s + p.sessions_30d, 0), "session")} in 30 days`} to="/admin/sessions" />
          <StatCard label="This month" value={money(total)} icon={<Wallet className="h-4 w-4" />} description="Model spend across projects" to="/admin/costs" />
        </div>
      )}
      <div className="mb-4 flex flex-wrap items-end justify-between gap-3">
        <FilterBar
          label="Owner"
          value={owner}
          onChange={setOwner}
          options={[
            { label: "All", value: "all", count: searched.length },
            { label: "Owned by a person", value: "user", count: searched.filter(pick.user).length },
            { label: "Owned by a group", value: "group", count: searched.filter(pick.group).length },
            { label: "Idle 90 days", value: "idle", count: searched.filter(pick.idle).length },
            { label: "Archived", value: "archived", count: searched.filter(pick.archived).length },
          ]}
        />
        <div className="flex w-full items-center gap-2 sm:w-auto">
          <SearchInput placeholder="Filter projects…" value={filter} onChange={setFilter} className="w-full sm:w-64" aria-label="Filter projects" />
        </div>
      </div>
      <TableCard>
        {q.isLoading ? (
          <div className="space-y-3 p-4">{[0, 1, 2, 3].map((i) => <Skeleton key={i} className="h-10 w-full" />)}</div>
        ) : q.error ? (
          <div className="p-4"><QueryError title="Projects could not be read" error={q.error} fallback="Administrators only." onRetry={() => q.refetch()} /></div>
        ) : rows.length === 0 ? (
          <EmptyState size="inline" title="No projects match" />
        ) : (
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead className="w-full">Project</TableHead>
                <TableHead className="hidden @xl:table-cell">Owner</TableHead>
                <TableHead className="hidden text-right @3xl:table-cell">Access</TableHead>
                <TableHead className="hidden text-right @2xl:table-cell"><button type="button" onClick={() => setSort("sessions")} className={sort === "sessions" ? "text-foreground" : "hover:text-foreground"}>Sessions 30d</button></TableHead>
                <TableHead className="hidden @md:table-cell"><button type="button" onClick={() => setSort("activity")} className={sort === "activity" ? "text-foreground" : "hover:text-foreground"}>Last activity</button></TableHead>
                <TableHead className="text-right"><button type="button" onClick={() => setSort("cost")} className={sort === "cost" ? "text-foreground" : "hover:text-foreground"}>Month</button></TableHead>
                <TableHead className="w-10"><span className="sr-only">Actions</span></TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {rows.map((p) => (
                <TableRow key={p.id} {...rowActivation(`Open ${p.name}`, () => navigate(`/projects/${p.id}`))}>
                  <TableCell className="max-w-0">
                    <div className="flex items-center gap-2"><span className="truncate font-medium">{p.name}</span>{p.live > 0 && <span className="text-xs text-muted-foreground">{p.live} live</span>}{p.archived_at && <Badge variant="outline">Archived</Badge>}{p.idle && <Badge variant="outline">Idle</Badge>}</div>
                    <div className="truncate text-xs text-muted-foreground">{p.source.includes("/") ? <span className="font-mono">{p.source}</span> : "Hosted here"} · {p.template}</div>
                  </TableCell>
                  <TableCell className="hidden @xl:table-cell">
                    <span className="flex items-center gap-2">{p.owner_kind === "group" ? <UsersRound className="h-4 w-4 text-muted-foreground" aria-hidden /> : <UserAvatar login={p.owner} size="xs" />}{p.owner}</span>
                  </TableCell>
                  <TableCell className="hidden text-right text-muted-foreground tabular-nums @3xl:table-cell">{facts(plural(p.people, "person", "people"), p.groups && plural(p.groups, "group"))}</TableCell>
                  <TableCell className="hidden text-right tabular-nums @2xl:table-cell">{p.sessions_30d}</TableCell>
                  <TableCell className="hidden text-muted-foreground @md:table-cell">{p.last_activity ? <RelativeTime iso={p.last_activity} /> : "Never"}</TableCell>
                  <TableCell className="text-right font-medium tabular-nums">{money(p.month_cost)}</TableCell>
                  <TableCell className="w-10 text-right">
                    <Button variant="ghost" size="icon-sm" aria-label={`Delete ${p.name}…`} onClick={(e) => { e.stopPropagation(); setDeleting(p); }} onKeyDown={(e) => e.stopPropagation()}>
                      <Trash2 className="h-4 w-4 text-muted-foreground" />
                    </Button>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </TableCard>
      {deleting && (
        <DeleteConfirmDialog open onClose={() => setDeleting(null)} title={`Delete “${deleting.name}”?`}
          description={<>This can’t be undone. {deleting.owner_kind === "group" ? "The group" : deleting.owner} loses the repository, every branch and every session, as does everyone it is shared with. Live sandboxes stop, and linked Toft apps are unlinked here; the apps stay on Toft.</>}
          phrase={deleting.name} action="Delete project" pending={del.isPending} onConfirm={() => del.mutate(deleting)} />
      )}
    </div>
  );
}
