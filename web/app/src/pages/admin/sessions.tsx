import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { MoreHorizontal } from "lucide-react";

import { PageHeader } from "@/components/page-header";
import { TableCard } from "@/components/table-card";
import { QueryError } from "@/components/query-error";
import { EmptyState } from "@/components/empty-state";
import { StatusBadge } from "@/components/status-badge";
import { RelativeTime } from "@/components/relative-time";
import { UserAvatar } from "@/components/user-avatar";
import { SearchInput } from "@/components/search-input";
import { FilterBar } from "@/components/filter-bar";
import { Button } from "@/components/ui/button";
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from "@/components/ui/dialog";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { Skeleton } from "@/components/ui/skeleton";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { api } from "@/lib/api";
import { SortableHead } from "@/components/sortable-head";
import { TablePagination } from "@/components/table-pagination";
import { useTable } from "@/hooks/use-table";
import { money, modelLabel, plural } from "@/lib/format";
import { formatElapsed, formatMillicores } from "@/lib/time";
import type { AdminLiveSession } from "@/lib/types";

export function AdminSessionsPage() {
  const q = useQuery({ queryKey: ["admin-sessions"], queryFn: api.adminSessions, refetchInterval: 5_000 });
  const qc = useQueryClient();
  const [filter, setFilter] = useState("");
  const [stopping, setStopping] = useState<AdminLiveSession | null>(null);
  const stop = useMutation({
    mutationFn: (id: string) => api.adminStopSession(id),
    onSuccess: () => {
      toast.success(`Ended ${stopping?.username}’s session on “${stopping?.project}”`);
      setStopping(null);
      qc.invalidateQueries({ queryKey: ["admin-sessions"] });
      qc.invalidateQueries({ queryKey: ["admin-overview"] });
    },
    onError: (e) => toast.error(`Couldn’t stop the session: ${(e as Error).message}`),
  });
  const [state, setState] = useState("running");
  const [pausing, setPausing] = useState<AdminLiveSession | null>(null);
  const searched = (q.data ?? []).filter((s) => !filter || `${s.username} ${s.project} ${s.pod}`.toLowerCase().includes(filter.toLowerCase()));
  const rows = searched.filter((s) => (state === "paused" ? s.state === "paused" : s.state !== "paused"));
  const t = useTable(rows, { person: (s) => s.username, project: (s) => s.project.toLowerCase(), started: (s) => s.started, now: (s) => s.rate_per_hour, cost: (s) => s.cost }, { key: "now", dir: "desc" });
  const pause = useMutation({
    mutationFn: (id: string) => api.pauseSession(id),
    onSuccess: () => { toast.success(`Paused ${pausing?.username}’s session on “${pausing?.project}”`); setPausing(null); qc.invalidateQueries({ queryKey: ["admin-sessions"] }); },
    onError: (e) => toast.error(`Couldn’t pause the session: ${(e as Error).message}`),
  });
  const resume = useMutation({
    mutationFn: (s: AdminLiveSession) => api.resumeSession(s.session_id),
    onSuccess: (_r, s) => { toast.success(`Resumed ${s.username}’s session on “${s.project}”`); qc.invalidateQueries({ queryKey: ["admin-sessions"] }); },
    onError: (e) => toast.error(`Couldn’t resume the session: ${(e as Error).message}`),
  });

  return (
    <div>
      <PageHeader title="Live sessions" description={q.data ? `Every sandbox running now: ${plural(q.data.length, "session")}, ${money(q.data.reduce((a, s) => a + s.rate_per_hour, 0))}/h together.` : "Every sandbox running now, what it is costing, and what it is using."} />
      <div className="mb-4 flex flex-wrap items-end justify-between gap-3">
        <FilterBar label="State" value={state} onChange={setState} options={[
          { label: "Running", value: "running", count: searched.filter((s) => s.state !== "paused").length },
          { label: "Paused", value: "paused", count: searched.filter((s) => s.state === "paused").length },
        ]} />
        <SearchInput placeholder="Filter by person, project or pod…" value={filter} onChange={setFilter} className="w-full sm:w-72" aria-label="Filter sessions" />
      </div>
      <TableCard>
        {q.isLoading ? (
          <div className="space-y-3 p-4">{[0, 1, 2].map((i) => <Skeleton key={i} className="h-10 w-full" />)}</div>
        ) : q.error ? (
          <div className="p-4"><QueryError title="Sessions could not be read" error={q.error} fallback="Administrators only." onRetry={() => q.refetch()} /></div>
        ) : rows.length === 0 ? (
          <EmptyState title={filter ? "No sessions match" : "Nobody is working right now"} />
        ) : (
          <Table>
            <TableHeader>
              <TableRow>
                <SortableHead label="Person" sortKey="person" sort={t.sort} onSort={t.onSort} />
                <SortableHead label="Project" sortKey="project" sort={t.sort} onSort={t.onSort} className="w-full" />
                <TableHead>State</TableHead>
                <SortableHead label="Running" sortKey="started" sort={t.sort} onSort={t.onSort} className="hidden @3xl:table-cell" />
                <TableHead className="hidden @4xl:table-cell">CPU · memory</TableHead>
                <SortableHead label="Now" sortKey="now" sort={t.sort} onSort={t.onSort} align="right" className="hidden @xl:table-cell" />
                <SortableHead label="Cost" sortKey="cost" sort={t.sort} onSort={t.onSort} align="right" />
                <TableHead><span className="sr-only">Actions</span></TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {t.rows.map((s) => (
                <TableRow key={s.session_id}>
                  <TableCell><span className="flex items-center gap-2"><UserAvatar login={s.username} size="sm" />{s.username}</span></TableCell>
                  <TableCell className="max-w-0">
                    <div className="truncate font-medium">{s.project}</div>
                    <div className="truncate text-xs text-muted-foreground">{s.model && <>{modelLabel(s.model)} · </>}{s.pod && <><span className="font-mono">{s.pod}</span> · </>}active <RelativeTime iso={s.last_activity} /></div>
                  </TableCell>
                  <TableCell><StatusBadge status={s.state} /></TableCell>
                  <TableCell className="hidden text-muted-foreground @3xl:table-cell">{formatElapsed(s.started)}</TableCell>
                  <TableCell className="hidden text-muted-foreground tabular-nums @4xl:table-cell">{s.state === "running" ? `${formatMillicores(s.cpu_m)} · ${s.mem_mi} MiB` : "—"}</TableCell>
                  <TableCell className="hidden text-right text-muted-foreground tabular-nums @xl:table-cell">{s.rate_per_hour ? `${money(s.rate_per_hour)}/h` : "—"}</TableCell>
                  <TableCell className="text-right font-medium tabular-nums">{money(s.cost)}</TableCell>
                  <TableCell>
                    <DropdownMenu>
                      <DropdownMenuTrigger render={<Button variant="ghost" size="icon-sm" aria-label={`Actions for ${s.username}’s session`} />}><MoreHorizontal className="h-4 w-4" /></DropdownMenuTrigger>
                      <DropdownMenuContent align="end">
                        {s.state === "paused" ? (
                          <DropdownMenuItem onClick={() => resume.mutate(s)} disabled={resume.isPending}>Resume</DropdownMenuItem>
                        ) : (
                          <DropdownMenuItem disabled={s.state !== "running"} onClick={() => setPausing(s)}>Pause…</DropdownMenuItem>
                        )}
                        <DropdownMenuItem variant="destructive" onClick={() => setStopping(s)}>End session…</DropdownMenuItem>
                      </DropdownMenuContent>
                    </DropdownMenu>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
        <TablePagination {...t.pager} />
      </TableCard>
      <Dialog open={!!pausing} onOpenChange={(o) => !o && !pause.isPending && setPausing(null)}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>Pause {pausing?.username}’s session?</DialogTitle>
            <DialogDescription>Its sandbox is given back and spending stops. Their workspace and conversation are kept and they can resume it; anything running in it — a dev server, a command — stops.</DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button variant="outline" onClick={() => setPausing(null)} disabled={pause.isPending}>Cancel</Button>
            <Button onClick={() => pausing && pause.mutate(pausing.session_id)} disabled={pause.isPending}>{pause.isPending ? "Pausing…" : "Pause session"}</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
      <Dialog open={!!stopping} onOpenChange={(o) => !o && !stop.isPending && setStopping(null)}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>End {stopping?.username}’s session?</DialogTitle>
            <DialogDescription>Their sandbox and workspace on “{stopping?.project}” are deleted, with anything not pushed — pausing keeps them. Their branch and what they pushed stay.</DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button variant="outline" onClick={() => setStopping(null)} disabled={stop.isPending}>Cancel</Button>
            <Button variant="destructive" onClick={() => stopping && stop.mutate(stopping.session_id)} disabled={stop.isPending}>{stop.isPending ? "Ending…" : "End session"}</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
