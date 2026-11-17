import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Plus } from "lucide-react";

import { PageHeader } from "@/components/page-header";
import { TableCard } from "@/components/table-card";
import { Section } from "@/components/section";
import { QueryError } from "@/components/query-error";
import { FilterBar } from "@/components/filter-bar";
import { AlertRulesTable } from "@/components/alert-rules-table";
import { AlertRuleDialog } from "@/components/alert-rule-dialog";
import { AlertEventList } from "@/components/alert-event-list";
import { Notice } from "@/components/notice";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { api } from "@/lib/api";
import type { AlertRule } from "@/lib/types";

const GROUP: Record<string, (r: AlertRule) => boolean> = {
  all: () => true,
  org: (r) => r.scope === "org",
  people: (r) => r.scope === "each_user" || r.scope === "user",
  project: (r) => r.scope === "project",
};

export function AdminAlertsPage() {
  const q = useQuery({ queryKey: ["admin-alerts"], queryFn: api.adminAlerts, refetchInterval: 5_000 });
  const events = useQuery({ queryKey: ["alert-events"], queryFn: api.alertEvents });
  const [group, setGroup] = useState("all");
  const [creating, setCreating] = useState(0);
  const rules = q.data ?? [];
  const firing = rules.filter((r) => r.firing);
  const count = (g: string) => rules.filter(GROUP[g]).length;

  return (
    <div>
      <PageHeader
        title="Spending alerts"
        description="Lines on spending, for the whole organization, for everyone, or for one person or project. People set alerts on their own spending on Your usage."
        actions={<Button data-page-action="create" onClick={() => setCreating((n) => n + 1)}><Plus className="h-4 w-4" /> New alert…</Button>}
      />
      {firing.length > 0 && (
        <Notice className="mb-6" title={`${firing.length} alert${firing.length === 1 ? " is" : "s are"} over the line`}>
          Each was told once when its figure crossed the line. It is told again only after the figure drops back below it.
        </Notice>
      )}
      <div className="mb-4">
        <FilterBar
          label="Watching"
          value={group}
          onChange={setGroup}
          options={[
            { label: "All", value: "all", count: count("all") },
            { label: "Organization", value: "org", count: count("org") },
            { label: "People", value: "people", count: count("people") },
            { label: "Projects", value: "project", count: count("project") },
          ]}
        />
      </div>
      <TableCard>
        {q.isLoading ? (
          <div className="space-y-3 p-4">{[0, 1, 2].map((i) => <Skeleton key={i} className="h-10 w-full" />)}</div>
        ) : q.error ? (
          <div className="p-4"><QueryError title="Alerts could not be read" error={q.error} fallback="Administrators only." onRetry={() => q.refetch()} /></div>
        ) : (
          <AlertRulesTable rules={rules.filter(GROUP[group])} mode="admin" />
        )}
      </TableCard>

      <Section title="Recently fired" className="mt-6" description="Every time an alert crossed its line, and who it told.">
        <AlertEventList events={events.data} loading={events.isLoading} />
      </Section>

      {creating > 0 && <AlertRuleDialog key={creating} open onOpenChange={(o) => !o && setCreating(0)} mode="admin" />}
    </div>
  );
}
