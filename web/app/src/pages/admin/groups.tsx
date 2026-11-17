import { useState } from "react";
import { useNavigate } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";

import { PageHeader } from "@/components/page-header";
import { TableCard } from "@/components/table-card";
import { FilterBar } from "@/components/filter-bar";
import { SearchInput } from "@/components/search-input";
import { EmptyState } from "@/components/empty-state";
import { QueryError } from "@/components/query-error";
import { RelativeTime } from "@/components/relative-time";
import { StatusBadge } from "@/components/status-badge";
import { Badge } from "@/components/ui/badge";
import { Skeleton } from "@/components/ui/skeleton";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { api } from "@/lib/api";
import { rowActivation } from "@/lib/row-activation";
import type { Group } from "@/lib/types";

export function AdminGroupsPage() {
  const navigate = useNavigate();
  const q = useQuery({ queryKey: ["groups"], queryFn: api.groups });
  const users = useQuery({ queryKey: ["admin-users"], queryFn: api.adminUsers });
  const [kind, setKind] = useState("all");
  const [filter, setFilter] = useState("");
  const active = new Set((users.data ?? []).filter((u) => u.status === "active").map((u) => u.username));
  // Everyone is kept by Garth, not managed by a person, so it never lacks one.
  const orphaned = (g: Group) => g.source === "local" && !g.org_wide && g.id !== "everyone" && !g.members.some((m) => m.role === "manager" && active.has(m.username));
  const searched = (q.data ?? []).filter((g) => !filter || `${g.name} ${g.created_by} ${g.members.map((m) => m.username).join(" ")}`.toLowerCase().includes(filter.toLowerCase()));
  const pick: Record<string, (g: Group) => boolean> = { all: () => true, local: (g) => g.source === "local", oidc: (g) => g.source === "oidc", orphaned };
  const rows = searched.filter(pick[kind]);

  return (
    <div>
      <PageHeader title="Groups" description="Every group — the ones people created and the ones that come from sign-in. Open one to change it as an administrator." />
      <div className="mb-4 flex flex-wrap items-end justify-between gap-3">
        <FilterBar
          label="Kind"
          value={kind}
          onChange={setKind}
          options={[
            { label: "All", value: "all", count: searched.length },
            { label: "Created here", value: "local", count: searched.filter(pick.local).length },
            { label: "From sign-in", value: "oidc", count: searched.filter(pick.oidc).length },
            { label: "No active manager", value: "orphaned", count: searched.filter(orphaned).length },
          ]}
        />
        <SearchInput placeholder="Filter by name or person…" value={filter} onChange={setFilter} className="w-full sm:w-72" aria-label="Filter groups" />
      </div>
      <TableCard>
        {q.isLoading ? (
          <div className="space-y-3 p-4">{[0, 1, 2].map((i) => <Skeleton key={i} className="h-10 w-full" />)}</div>
        ) : q.error ? (
          <div className="p-4"><QueryError title="Groups could not be read" error={q.error} fallback="Administrators only." onRetry={() => q.refetch()} /></div>
        ) : rows.length === 0 ? (
          <EmptyState size="inline" title={kind === "orphaned" ? "Every group has an active manager" : "No groups match"} />
        ) : (
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead className="w-full">Group</TableHead>
                <TableHead className="hidden @2xl:table-cell">Managers</TableHead>
                <TableHead className="text-right">People</TableHead>
                <TableHead className="hidden text-right @md:table-cell">Owns</TableHead>
                <TableHead className="hidden text-right @xl:table-cell">Access to</TableHead>
                <TableHead className="hidden @3xl:table-cell">Created</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {rows.map((g) => {
                const managers = g.members.filter((m) => m.role === "manager");
                return (
                  <TableRow key={g.id} {...rowActivation(`Open ${g.name}`, () => navigate(`/groups/${g.id}`))}>
                    <TableCell className="max-w-0">
                      <div className="flex items-center gap-2">
                        <span className="truncate font-medium">{g.name}</span>
                        {g.source === "oidc" && <Badge variant="outline">From sign-in</Badge>}
                        {g.org_wide && <Badge variant="secondary">Org-wide</Badge>}
                        {orphaned(g) && <StatusBadge status="orphaned" label="No active manager" tone="attention" />}
                      </div>
                      <div className="truncate text-xs text-muted-foreground">{g.description}</div>
                    </TableCell>
                    <TableCell className="hidden max-w-48 truncate text-muted-foreground @2xl:table-cell">{g.source === "oidc" ? "Identity provider" : [...(g.org_wide ? ["Administrators"] : []), ...managers.map((m) => m.username)].join(", ") || "—"}</TableCell>
                    <TableCell className="text-right tabular-nums">{g.members.length}</TableCell>
                    <TableCell className="hidden text-right tabular-nums @md:table-cell">{g.projects.filter((p) => p.access === "owner").length}</TableCell>
                    <TableCell className="hidden text-right tabular-nums @xl:table-cell">{g.projects.filter((p) => p.access !== "owner").length}</TableCell>
                    <TableCell className="hidden text-muted-foreground @3xl:table-cell">{g.created_by === "sign-in" ? "From sign-in" : <>{g.created_by}, <RelativeTime iso={g.created_at} /></>}</TableCell>
                  </TableRow>
                );
              })}
            </TableBody>
          </Table>
        )}
      </TableCard>
    </div>
  );
}
