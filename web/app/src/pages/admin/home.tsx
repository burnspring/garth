import { Link } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import { Activity, Boxes, CalendarDays, Wallet } from "lucide-react";

import { PageHeader } from "@/components/page-header";
import { Section } from "@/components/section";
import { StatCard } from "@/components/stat-card";
import { QueryError } from "@/components/query-error";
import { UserAvatar } from "@/components/user-avatar";
import { Notice } from "@/components/notice";
import { Skeleton } from "@/components/ui/skeleton";
import { api } from "@/lib/api";
import { ruleSentence } from "@/lib/alerts";
import { money, percent, plural } from "@/lib/format";
import { statColumns } from "@/lib/fact-grid";
import { formatHourMinute } from "@/lib/time";
import { budgetTone } from "@/lib/budget";
import { LiveSpendChart } from "./live-spend-chart";
import { EmptyState } from "@/components/empty-state";

export function AdminHomePage() {
  const o = useQuery({ queryKey: ["admin-overview"], queryFn: api.adminOverview, refetchInterval: 5_000 });
  const users = useQuery({ queryKey: ["admin-users"], queryFn: api.adminUsers, refetchInterval: 15_000 });
  const alerts = useQuery({ queryKey: ["admin-alerts"], queryFn: api.adminAlerts, refetchInterval: 15_000 });
  const firing = (alerts.data ?? []).filter((a) => a.firing);
  const pending = useQuery({ queryKey: ["pending-users"], queryFn: api.pendingUsers }).data ?? [];
  const store = useQuery({ queryKey: ["storage"], queryFn: api.storage }).data;
  const failing = (useQuery({ queryKey: ["system"], queryFn: api.systemInfo }).data?.checks ?? []).filter((c) => c.state === "fail");
  const fullDisks = (store?.disks ?? []).filter((d) => (d.used_gb / d.size_gb) * 100 >= (store?.warn_at ?? 80));
  if (o.isLoading) return <div className="space-y-4"><Skeleton className="h-8 w-56" /><Skeleton className="h-28 w-full" /><Skeleton className="h-64 w-full" /></div>;
  if (o.error || !o.data) return <QueryError title="The overview could not be read" error={o.error} fallback="Administrators only." onRetry={() => o.refetch()} />;
  const d = o.data;
  const pct = percent(d.month, d.org_budget);
  const nearBudget = (users.data ?? []).filter((u) => u.budget && u.month_cost / u.budget >= 0.8 && u.status === "active");

  return (
    <div>
      <PageHeader title="Admin" description="Who is working, what it costs right now, and the sandboxes it runs in." />

      {(pending.length > 0 || fullDisks.length > 0 || firing.length > 0 || nearBudget.length > 0 || failing.length > 0) && (
        <Notice size="md" tone={failing.length > 0 ? "danger" : "attention"} className="mb-6" title="Needs attention">
          <ul className="space-y-1">
            {failing.length > 0 && <li><Link to="/admin/system" className="font-medium text-primary hover:underline">{plural(failing.length, "system check")} failing</Link> — {failing.map((c) => c.name).join(", ")}</li>}
            {pending.length > 0 && <li><Link to="/admin/people" className="font-medium text-primary hover:underline">{pending.length} waiting for approval</Link> — {pending.map((p) => p.display_name).join(", ")}</li>}
            {firing.length > 0 && <li><Link to="/admin/alerts" className="font-medium text-primary hover:underline">{plural(firing.length, "spending alert")} over the line</Link> — {firing.map((a) => ruleSentence(a).replace(/^When /, "")).join("; ")}</li>}
            {nearBudget.length > 0 && <li><Link to="/admin/costs" className="font-medium text-primary hover:underline">Near their monthly budget</Link> — {nearBudget.map((u) => `${u.username} ${Math.round((u.month_cost / u.budget!) * 100)}% of ${money(u.budget)}`).join(", ")}</li>}
            {fullDisks.map((d) => <li key={d.mount}><Link to="/admin/storage" className="font-medium text-primary hover:underline">{d.label} {Math.round((d.used_gb / d.size_gb) * 100)}% full</Link> — {d.used_gb.toFixed(0)} of {d.size_gb} GB</li>)}
          </ul>
        </Notice>
      )}

      <div className={`mb-6 grid gap-4 ${statColumns(4)}`}>
        <StatCard label="Spending now" value={`${money(d.rate_per_hour)}/h`} icon={<Activity className="h-4 w-4" />} description={`across ${plural(d.live_sessions, "live session")}`} to="/admin/sessions" />
        <StatCard label="Today" value={money(d.today)} icon={<CalendarDays className="h-4 w-4" />} meter={percent(d.today, d.org_daily_budget)} tone={budgetTone(percent(d.today, d.org_daily_budget))} description={d.org_daily_budget ? `${percent(d.today, d.org_daily_budget)}% of ${money(d.org_daily_budget)} a day · ${plural(d.users_active_today, "person", "people")} active` : `${plural(d.users_active_today, "person", "people")} active`} to="/admin/costs" />
        <StatCard label="This month" value={money(d.month)} icon={<Wallet className="h-4 w-4" />} meter={pct} tone={budgetTone(pct)} description={d.org_budget ? `${pct}% of the ${money(d.org_budget)} organization budget` : "No organization budget"} />
        <StatCard label="Sandboxes" value={`${d.live_sessions} live`} icon={<Boxes className="h-4 w-4" />} description={`${d.warm_pods} warm and waiting`} to="/admin/sandbox" />
      </div>

      <div className="grid items-start gap-6 lg:grid-cols-[minmax(0,1fr)_22rem]">
        <Section title="Spend, last hour" description="Per minute, as the gateway sees each model call finish.">
          <div className="p-4"><LiveSpendChart points={d.per_minute} /></div>
        </Section>
        <Section title="Top spenders today" actions={<Link to="/admin/costs" className="text-sm text-primary hover:underline">All costs</Link>}>
          {d.top_users.length === 0 ? <EmptyState title="Nobody has spent anything today" /> : (
          <ul className="divide-y divide-border/60">
            {d.top_users.map((u) => (
              <li key={u.username} className="flex items-center gap-3 px-4 py-2.5">
                <UserAvatar login={u.username} size="sm" />
                <span className="min-w-0 flex-1 truncate text-sm">{u.username}</span>
                {u.rate_per_hour > 0 && <span className="text-xs text-muted-foreground tabular-nums">{money(u.rate_per_hour)}/h</span>}
                <span className="w-16 text-right text-sm font-medium tabular-nums">{money(u.today)}</span>
              </li>
            ))}
          </ul>
          )}
        </Section>
      </div>
      <p className="mt-4 text-xs text-muted-foreground">Updated {formatHourMinute(Date.now())} · refreshes every 5 seconds</p>
    </div>
  );
}
