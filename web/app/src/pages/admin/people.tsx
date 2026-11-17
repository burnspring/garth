import { useEffect, useState } from "react";
import { Link, useSearchParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { MoreHorizontal, UserPlus } from "lucide-react";
import { ApprovalQueue, InviteDialog, Invitations } from "./people-door";

import { PageHeader } from "@/components/page-header";
import { TableCard } from "@/components/table-card";
import { QueryError } from "@/components/query-error";
import { EmptyState } from "@/components/empty-state";
import { StatusBadge } from "@/components/status-badge";
import { RelativeTime } from "@/components/relative-time";
import { UserAvatar } from "@/components/user-avatar";
import { FilterBar } from "@/components/filter-bar";
import { SearchInput } from "@/components/search-input";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Skeleton } from "@/components/ui/skeleton";
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from "@/components/ui/dialog";
import {
  DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { FieldHelp } from "@/components/field-help";
import { api } from "@/lib/api";
import { AlertRuleDialog } from "@/components/alert-rule-dialog";
import { money } from "@/lib/format";
import { SortableHead } from "@/components/sortable-head";
import { TablePagination } from "@/components/table-pagination";
import { useTable } from "@/hooks/use-table";
import type { AdminUser } from "@/lib/types";

export function AdminPeoplePage() {
  const q = useQuery({ queryKey: ["admin-users"], queryFn: api.adminUsers, refetchInterval: 15_000 });
  const qc = useQueryClient();
  const [status, setStatus] = useState("all");
  const [filter, setFilter] = useState("");
  const [budgetFor, setBudgetFor] = useState<AdminUser | null>(null);
  const [promote, setPromote] = useState<AdminUser | null>(null);
  const [alertFor, setAlertFor] = useState<AdminUser | null>(null);
  const [inviting, setInviting] = useState(false);
  // ?invite=1 (the command palette's "Invite people…") opens the dialog once.
  const [params, setParams] = useSearchParams();
  useEffect(() => {
    if (params.get("invite") === "1") { setInviting(true); setParams({}, { replace: true }); }
  }, [params, setParams]);

  const patch = useMutation({
    mutationFn: ({ name, p }: { name: string; p: Partial<AdminUser> }) => api.adminPatchUser(name, p),
    onSuccess: (u, { p }) => {
      qc.invalidateQueries({ queryKey: ["admin-users"] });
      if (p.status === "suspended") toast.success(`${u.username} can no longer sign in, and their live sessions have ended`);
      else if (p.status === "active") toast.success(`${u.username} can sign in again`);
      else if (p.admin !== undefined) toast.success(p.admin ? `${u.username} is now an administrator` : `${u.username} is no longer an administrator`);
      else toast.success("Saved");
      setBudgetFor(null);
      setPromote(null);
    },
    onError: (e) => toast.error(`Couldn’t save: ${(e as Error).message}`),
  });

  const all = q.data ?? [];
  const searched = all.filter((u) => !filter || `${u.username} ${u.display_name}`.toLowerCase().includes(filter.toLowerCase()));
  const count = (s: string) => searched.filter((u) => s === "all" || (s === "admin" ? u.admin : u.status === s)).length;
  const t = useTable(
    searched.filter((u) => status === "all" || (status === "admin" ? u.admin : u.status === status)),
    { name: (u) => (u.display_name || u.username).toLowerCase(), projects: (u) => u.projects, month: (u) => u.month_cost, seen: (u) => u.last_seen ?? "" },
    { key: "name", dir: "asc" },
  );
  const rows = t.rows;

  return (
    <div>
      <PageHeader
        title="People"
        description="Everyone who has signed in or been invited. Budgets cap model spend per person, per day and per month."
        actions={<Button data-page-action="create" onClick={() => setInviting(true)}><UserPlus className="h-4 w-4" /> Invite people…</Button>}
      />
      <ApprovalQueue />
      <div className="mb-4 flex flex-wrap items-end justify-between gap-3">
        <FilterBar
          label="Status"
          value={status}
          onChange={setStatus}
          options={[
            { label: "All", value: "all", count: count("all") },
            { label: "Active", value: "active", count: count("active") },
            { label: "Administrators", value: "admin", count: count("admin") },
            { label: "Suspended", value: "suspended", count: count("suspended") },
            { label: "Invited", value: "invited", count: count("invited") },
          ]}
        />
        <SearchInput placeholder="Filter people…" value={filter} onChange={setFilter} className="w-full sm:w-64" aria-label="Filter people" />
      </div>
      <TableCard>
        {q.isLoading ? (
          <div className="space-y-3 p-4">{[0, 1, 2, 3].map((i) => <Skeleton key={i} className="h-10 w-full" />)}</div>
        ) : q.error ? (
          <div className="p-4"><QueryError title="People could not be read" error={q.error} fallback="Administrators only." onRetry={() => q.refetch()} /></div>
        ) : rows.length === 0 ? (
          <EmptyState size="inline" title="No people match" action={<Button variant="outline" size="sm" onClick={() => { setFilter(""); setStatus("all"); }}>Clear</Button>} />
        ) : (
          <Table>
            <TableHeader>
              <TableRow>
                <SortableHead label="Person" sortKey="name" sort={t.sort} onSort={t.onSort} className="w-full" />
                <TableHead>Status</TableHead>
                <SortableHead label="Projects" sortKey="projects" sort={t.sort} onSort={t.onSort} align="right" className="hidden @2xl:table-cell" />
                <SortableHead label="Month" sortKey="month" sort={t.sort} onSort={t.onSort} align="right" className="hidden @xl:table-cell" />
                <TableHead className="hidden text-right @3xl:table-cell">Budget</TableHead>
                <SortableHead label="Last seen" sortKey="seen" sort={t.sort} onSort={t.onSort} className="hidden @4xl:table-cell" />
                <TableHead><span className="sr-only">Actions</span></TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {rows.map((u) => (
                <TableRow key={u.username}>
                  <TableCell className="max-w-0">
                    <span className="flex items-center gap-2">
                      <UserAvatar login={u.username} name={u.display_name} size="sm" />
                      <span className="min-w-0">
                        <span className="flex items-center gap-2"><Link to={`/admin/people/${u.username}`} className="truncate font-medium hover:underline">{u.display_name || u.username}</Link>{u.admin && <Badge variant="secondary">Admin</Badge>}</span>
                        <span className="block truncate font-mono text-xs text-muted-foreground">{u.username}</span>
                      </span>
                    </span>
                  </TableCell>
                  <TableCell>{u.status !== "active" && <StatusBadge status={u.status} />}</TableCell>
                  <TableCell className="hidden text-right tabular-nums @2xl:table-cell">{u.projects}</TableCell>
                  <TableCell className="hidden text-right font-medium tabular-nums @xl:table-cell">{money(u.month_cost)}</TableCell>
                  <TableCell className="hidden text-right tabular-nums text-muted-foreground @3xl:table-cell">{u.daily_budget || u.budget ? <>{u.daily_budget ? `${money(u.daily_budget)}/day` : ""}{u.daily_budget && u.budget ? " · " : ""}{u.budget ? `${money(u.budget)}/mo` : ""}</> : "Default"}</TableCell>
                  <TableCell className="hidden text-muted-foreground @4xl:table-cell">{u.last_seen ? <RelativeTime iso={u.last_seen} /> : "Never"}</TableCell>
                  <TableCell>
                    <DropdownMenu>
                      <DropdownMenuTrigger render={<Button variant="ghost" size="icon-sm" aria-label={`Actions for ${u.username}`} />}><MoreHorizontal className="h-4 w-4" /></DropdownMenuTrigger>
                      <DropdownMenuContent align="end" className="w-52">
                        <DropdownMenuItem onClick={() => setBudgetFor(u)}>Set budget…</DropdownMenuItem>
                        <DropdownMenuItem disabled={u.status === "invited"} onClick={() => setAlertFor(u)}>New spending alert…</DropdownMenuItem>
                        {u.admin ? (
                          <DropdownMenuItem onClick={() => patch.mutate({ name: u.username, p: { admin: false } })}>Remove administrator</DropdownMenuItem>
                        ) : (
                          <DropdownMenuItem disabled={u.status !== "active"} onClick={() => setPromote(u)}>Make administrator…</DropdownMenuItem>
                        )}
                        <DropdownMenuSeparator />
                        {u.status === "suspended" ? (
                          <DropdownMenuItem onClick={() => patch.mutate({ name: u.username, p: { status: "active" } })}>Reactivate</DropdownMenuItem>
                        ) : (
                          <DropdownMenuItem variant="destructive" disabled={u.status === "invited"} onClick={() => patch.mutate({ name: u.username, p: { status: "suspended", live_sessions: 0 } })}>Suspend</DropdownMenuItem>
                        )}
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
      <Invitations />
      {inviting && <InviteDialog onClose={() => setInviting(false)} />}

      {alertFor && (
        <AlertRuleDialog
          key={alertFor.username}
          open
          onOpenChange={(o) => !o && setAlertFor(null)}
          mode="admin"
          preset={{ scope: "user", subject: alertFor.username, subject_label: alertFor.display_name || alertFor.username, metric: "day", unit: "usd", threshold: 5, audience: "admins" }}
        />
      )}

      <BudgetDialog key={budgetFor?.username ?? ""} user={budgetFor} onClose={() => setBudgetFor(null)} onSave={(b) => budgetFor && patch.mutate({ name: budgetFor.username, p: b })} pending={patch.isPending} />

      <Dialog open={!!promote} onOpenChange={(o) => !o && setPromote(null)}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>Make {promote?.username} an administrator?</DialogTitle>
            <DialogDescription>They will see every person’s costs and sessions, stop anyone’s sandbox, and change models, budgets and policies.</DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button variant="outline" onClick={() => setPromote(null)} disabled={patch.isPending}>Cancel</Button>
            <Button onClick={() => promote && patch.mutate({ name: promote.username, p: { admin: true } })} disabled={patch.isPending}>{patch.isPending ? "Saving…" : "Make administrator"}</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}

function BudgetDialog({ user, onClose, onSave, pending }: { user: AdminUser | null; onClose: () => void; onSave: (b: { budget?: number; daily_budget?: number }) => void; pending: boolean }) {
  const [month, setMonth] = useState(user?.budget ? String(user.budget) : "");
  const [day, setDay] = useState(user?.daily_budget ? String(user.daily_budget) : "");
  const bad = (v: string) => v !== "" && !(Number(v) > 0);
  const inverted = month !== "" && day !== "" && Number(day) > Number(month);
  return (
    <Dialog open={!!user} onOpenChange={(o) => !o && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Budget for {user?.username}</DialogTitle>
          <DialogDescription>{user ? `${money(user.today_cost)} today, ${money(user.month_cost)} this month.` : ""} Empty means the default from Policies.</DialogDescription>
        </DialogHeader>
        <div className="grid gap-4 sm:grid-cols-2">
          <div className="space-y-1.5">
            <Label htmlFor="budget-day">Per day (USD)</Label>
            <Input id="budget-day" inputMode="decimal" value={day} onChange={(e) => setDay(e.target.value)} placeholder="Default" aria-invalid={bad(day) || inverted} autoFocus />
          </div>
          <div className="space-y-1.5">
            <Label htmlFor="budget">Per month (USD)</Label>
            <Input id="budget" inputMode="decimal" value={month} onChange={(e) => setMonth(e.target.value)} placeholder="Default" aria-invalid={bad(month)} />
          </div>
        </div>
        <FieldHelp>{bad(day) || bad(month) ? "A budget is a positive number of dollars, or empty." : inverted ? "A day can’t allow more than the month." : "Days run midnight to midnight UTC. What happens at a limit is set on Policies."}</FieldHelp>
        <DialogFooter>
          <Button variant="outline" onClick={onClose} disabled={pending}>Cancel</Button>
          <Button onClick={() => onSave({ budget: month === "" ? undefined : Number(month), daily_budget: day === "" ? undefined : Number(day) })} disabled={pending || bad(day) || bad(month) || inverted}>{pending ? "Saving…" : "Save budget"}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
