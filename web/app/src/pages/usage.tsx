import { Link } from "react-router-dom";
import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Plus } from "lucide-react";
import { AlertRulesTable } from "@/components/alert-rules-table";
import { AlertRuleDialog } from "@/components/alert-rule-dialog";
import { Button } from "@/components/ui/button";
import { Activity, CalendarDays, Gauge, Wallet } from "lucide-react";

import { PageHeader } from "@/components/page-header";
import { Section } from "@/components/section";
import { StatCard } from "@/components/stat-card";
import { StatusBadge } from "@/components/status-badge";
import { RelativeTime } from "@/components/relative-time";
import { QueryError } from "@/components/query-error";
import { Skeleton } from "@/components/ui/skeleton";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { api } from "@/lib/api";
import { money, modelLabel, percent, tokens, plural } from "@/lib/format";
import { statColumns } from "@/lib/fact-grid";
import { budgetTone } from "@/lib/budget";
import { SpendExplorer } from "@/components/spend-explorer";

export function UsagePage() {
  const q = useQuery({ queryKey: ["my-usage"], queryFn: api.myUsage, refetchInterval: 10_000 });
  const alerts = useQuery({ queryKey: ["my-alerts"], queryFn: api.myAlerts, refetchInterval: 10_000 });
  const [creating, setCreating] = useState(0);
  if (q.isLoading) return <div className="space-y-4"><Skeleton className="h-8 w-56" /><Skeleton className="h-28 w-full" /><Skeleton className="h-64 w-full" /></div>;
  if (q.error || !q.data) return <QueryError title="Your usage could not be read" error={q.error} fallback="" onRetry={() => q.refetch()} />;
  const u = q.data;
  const pct = percent(u.month, u.budget);
  const dayPct = percent(u.today, u.daily_budget);

  return (
    <div>
      <PageHeader
        title="Your usage"
        description="What your sessions have spent on models, metered at the gateway as each call finishes. Budgets are set by an administrator, per day and per month."
      />
      <div className={`mb-6 grid gap-4 ${statColumns(4)}`}>
        <StatCard label="Today" value={money(u.today)} icon={<CalendarDays className="h-4 w-4" />} meter={dayPct} tone={budgetTone(dayPct)} description={u.daily_budget ? `${dayPct}% of your ${money(u.daily_budget)} daily budget` : "No daily budget"} />
        <StatCard label="Right now" value={`${money(u.rate_per_hour)}/h`} icon={<Activity className="h-4 w-4" />} description={`${plural(u.live_sessions, "live session")}`} />
        <StatCard label="This month" value={money(u.month)} icon={<Wallet className="h-4 w-4" />} meter={pct} tone={budgetTone(pct)} description={u.budget ? `${pct}% of your ${money(u.budget)} budget` : "No budget set"} />
        <StatCard label="Calls this month" value={(u.by_model.reduce((s, m) => s + m.requests, 0)).toLocaleString("en-US")} icon={<Gauge className="h-4 w-4" />} description={`${tokens(u.by_model.reduce((s, m) => s + m.input_tokens + m.output_tokens, 0))} tokens`} />
      </div>

      <SpendExplorer scope={{ kind: "me" }} splits={["project", "model"]} />

      <Section
        id="alerts"
        title="Your alerts"
        className="mt-6"
        description="Get told when your own spending passes a line. Administrators may also watch it."
        actions={<Button data-page-action="create" variant="outline" size="sm" onClick={() => setCreating((n) => n + 1)}><Plus className="h-3.5 w-3.5" /> New alert…</Button>}
      >
        {alerts.isLoading ? <Skeleton className="m-4 h-16" /> : alerts.error ? (
          <div className="p-4"><QueryError title="Your alerts could not be read" error={alerts.error} fallback="" onRetry={() => alerts.refetch()} /></div>
        ) : (
          <AlertRulesTable rules={alerts.data ?? []} mode="self" />
        )}
      </Section>
      {creating > 0 && <AlertRuleDialog key={creating} open onOpenChange={(o) => !o && setCreating(0)} mode="self" />}

      <Section title="Recent sessions" className="mt-6">
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead className="w-full">Project</TableHead>
              <TableHead className="hidden @xl:table-cell">Model</TableHead>
              <TableHead>State</TableHead>
              <TableHead className="hidden @2xl:table-cell">Started</TableHead>
              <TableHead className="hidden text-right @md:table-cell">Tokens</TableHead>
              <TableHead className="text-right">Cost</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {u.recent.map((r) => (
              <TableRow key={r.session_id}>
                <TableCell className="max-w-0"><Link to={r.state === "stopped" || r.state === "failed" ? `/sessions/${r.session_id}/transcript` : `/sessions/${r.session_id}`} className="truncate font-medium hover:underline">{r.project}</Link></TableCell>
                <TableCell className="hidden text-muted-foreground @xl:table-cell">{modelLabel(r.model)}</TableCell>
                <TableCell><StatusBadge status={r.state} /></TableCell>
                <TableCell className="hidden text-muted-foreground @2xl:table-cell"><RelativeTime iso={r.started} /></TableCell>
                <TableCell className="hidden text-right tabular-nums text-muted-foreground @md:table-cell">{tokens(r.input_tokens + r.output_tokens)}</TableCell>
                <TableCell className="text-right font-medium tabular-nums">{money(r.cost)}</TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      </Section>
    </div>
  );
}
