import { SpendExplorer } from "@/components/spend-explorer";
import { useState } from "react";
import { useQuery } from "@tanstack/react-query";

import { PageHeader } from "@/components/page-header";
import { Section } from "@/components/section";
import { QueryError } from "@/components/query-error";
import { UserAvatar } from "@/components/user-avatar";
import { StatusBadge } from "@/components/status-badge";
import { FilterChips } from "@/components/filter-bar";
import { Skeleton } from "@/components/ui/skeleton";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { api } from "@/lib/api";
import { money, percent } from "@/lib/format";
import { cn } from "@/lib/utils";

type Sort = "rate" | "today" | "month";

export function AdminCostsPage() {
  const o = useQuery({ queryKey: ["admin-overview"], queryFn: api.adminOverview, refetchInterval: 5_000 });
  const users = useQuery({ queryKey: ["admin-users"], queryFn: api.adminUsers, refetchInterval: 5_000 });
  const tags = useQuery({ queryKey: ["admin-tags"], queryFn: api.tags });
  const tagSplits = (tags.data ?? []).filter((t) => t.cost_allocation).map((t) => `tag:${t.key}` as const);
  const [sort, setSort] = useState<Sort>("rate");
  if (o.isLoading || users.isLoading) return <div className="space-y-4"><Skeleton className="h-8 w-56" /><Skeleton className="h-64 w-full" /></div>;
  if (o.error || users.error) return <QueryError title="Costs could not be read" error={o.error ?? users.error} fallback="Administrators only." onRetry={() => { o.refetch(); users.refetch(); }} />;
  const rows = [...(users.data ?? [])].filter((u) => u.status !== "invited").sort((a, b) =>
    sort === "rate" ? b.rate_per_hour - a.rate_per_hour || b.today_cost - a.today_cost : sort === "today" ? b.today_cost - a.today_cost : b.month_cost - a.month_cost);

  return (
    <div>
      <PageHeader title="Costs" description="Model spend as the gateway meters it: tokens in and out, priced at each model’s rate." />
      <SpendExplorer scope={{ kind: "org" }} splits={["group", "person", "project", "model", ...tagSplits]} noun="the organization’s" />

      <Section
        title="Per person"
        className="mt-6"
        actions={
          <FilterChips
            label="Sort by"
            value={sort}
            onChange={(v) => setSort(v as Sort)}
            options={[{ label: "Spending now", value: "rate" }, { label: "Today", value: "today" }, { label: "This month", value: "month" }]}
          />
        }
      >
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead className="w-full">Person</TableHead>
              <TableHead className="hidden @xl:table-cell">Status</TableHead>
              <TableHead className="text-right">Now</TableHead>
              <TableHead className="hidden text-right @md:table-cell">Today</TableHead>
              <TableHead className="text-right">Month</TableHead>
              <TableHead className="hidden w-48 @3xl:table-cell">Budget</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {rows.map((u) => {
              const pct = percent(u.month_cost, u.budget);
              const dayPct = percent(u.today_cost, u.daily_budget);
              return (
                <TableRow key={u.username}>
                  <TableCell className="max-w-0">
                    <span className="flex items-center gap-2"><UserAvatar login={u.username} name={u.display_name} size="sm" /><span className="truncate">{u.display_name || u.username}</span>{u.live_sessions > 0 && <span className="text-xs text-muted-foreground">{u.live_sessions} live</span>}</span>
                  </TableCell>
                  <TableCell className="hidden @xl:table-cell">{u.status !== "active" && <StatusBadge status={u.status} />}</TableCell>
                  <TableCell className={cn("text-right tabular-nums", u.rate_per_hour ? "font-medium" : "text-muted-foreground")}>{u.rate_per_hour ? `${money(u.rate_per_hour)}/h` : "—"}</TableCell>
                  <TableCell className={cn("hidden text-right tabular-nums @md:table-cell", dayPct !== undefined && dayPct >= 100 && "text-tone-danger-fg", dayPct !== undefined && dayPct >= 80 && dayPct < 100 && "text-tone-attention-fg")}>
                    {money(u.today_cost)}{u.daily_budget && <span className="block text-2xs text-muted-foreground">of {money(u.daily_budget)}</span>}
                  </TableCell>
                  <TableCell className="text-right font-medium tabular-nums">{money(u.month_cost)}</TableCell>
                  <TableCell className="hidden @3xl:table-cell">
                    {u.budget ? (
                      <div className="flex items-center gap-2">
                        <div className="h-1.5 flex-1 rounded-full bg-muted"><div className={cn("h-1.5 rounded-full", pct! >= 100 ? "bg-tone-danger-solid" : pct! >= 80 ? "bg-tone-attention-solid" : "bg-primary")} style={{ width: `${pct}%` }} /></div>
                        <span className="w-20 text-right text-xs text-muted-foreground tabular-nums">of {money(u.budget)}</span>
                      </div>
                    ) : <span className="text-xs text-muted-foreground">No limit</span>}
                  </TableCell>
                </TableRow>
              );
            })}
          </TableBody>
        </Table>
      </Section>
    </div>
  );
}
