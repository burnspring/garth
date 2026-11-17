import { useMemo, useState } from "react";
import { Link, useSearchParams } from "react-router-dom";
import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { Download } from "lucide-react";
import { PeriodPicker } from "@/components/filter-bar";

import { Button } from "@/components/ui/button";
import {
  Select, SelectContent, SelectItem, SelectTrigger, SelectValue,
} from "@/components/ui/select";
import { Skeleton } from "@/components/ui/skeleton";
import { Table, TableBody, TableCell, TableHeader, TableRow, TableHead } from "@/components/ui/table";
import { Section } from "@/components/section";
import { QueryError } from "@/components/query-error";
import { EmptyState } from "@/components/empty-state";
import { SortableHead } from "@/components/sortable-head";
import { StackedCostChart, type StackSeries } from "@/components/cost-chart";
import { useAuth } from "@/hooks/use-auth";
import { api } from "@/lib/api";
import { money, percent, tokens } from "@/lib/format";
import { nextSort, type SortState } from "@/lib/sort";
import { formatUTCDay, formatUTCMonthLong } from "@/lib/time";
import { toneSolid, toneText } from "@/lib/tone";
import { cn } from "@/lib/utils";
import { budgetTone } from "@/lib/budget";
import type { SpendReport, SpendScope, SpendSeries, SpendSplit } from "@/lib/types";

/**
 * Spend across time and across what it was spent on — one person's, one
 * project's, or (for an administrator) anybody's. The range, the split and
 * the filters live in the address, so a view can be sent to somebody.
 *
 * One component for the three places that ask the question, so they cannot
 * disagree about what a range or a week means.
 */

type RangeKey = "7d" | "30d" | "90d" | "12m" | "month" | "last-month";
const RANGES: { value: RangeKey; label: string }[] = [
  { value: "month", label: "This month" },
  { value: "last-month", label: "Last month" },
  { value: "7d", label: "7 days" },
  { value: "30d", label: "30 days" },
  { value: "90d", label: "90 days" },
  { value: "12m", label: "12 months" },
];

const SPLIT_LABEL: Record<string, string> = { project: "Project", person: "Person", model: "Model", group: "Group" };
const SPLIT_PLURAL: Record<string, string> = { project: "projects", person: "people", model: "models", group: "groups" };
/** A tag split is named by its key, as administrators wrote it. */
const tagOf = (s: SpendSplit) => (s.startsWith("tag:") ? s.slice(4) : undefined);
const splitLabel = (s: SpendSplit) => tagOf(s) ?? SPLIT_LABEL[s];
const splitPlural = (s: SpendSplit) => (tagOf(s) ? `values of ${tagOf(s)}` : SPLIT_PLURAL[s]);
/** "By group", but "By cost-center": a key keeps its case. */
const byLabel = (s: SpendSplit) => `By ${tagOf(s) ?? SPLIT_LABEL[s].toLowerCase()}`;

/** The chart's categorical colours; past five, the rest share one grey. */
const PALETTE = ["var(--chart-1)", "var(--chart-2)", "var(--chart-3)", "var(--chart-4)", "var(--chart-5)"];
const OTHER = "var(--muted-foreground)";

const day = (d: Date) => d.toISOString().slice(0, 10);
function rangeDates(r: RangeKey, now = new Date()): { from: string; to: string } {
  const today = new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), now.getUTCDate()));
  const back = (n: number) => day(new Date(today.getTime() - (n - 1) * 86_400_000));
  switch (r) {
    case "7d": return { from: back(7), to: day(today) };
    case "30d": return { from: back(30), to: day(today) };
    case "90d": return { from: back(90), to: day(today) };
    case "12m": return { from: back(365), to: day(today) };
    case "month": return { from: day(new Date(Date.UTC(today.getUTCFullYear(), today.getUTCMonth(), 1))), to: day(today) };
    case "last-month": {
      const first = new Date(Date.UTC(today.getUTCFullYear(), today.getUTCMonth() - 1, 1));
      const last = new Date(Date.UTC(today.getUTCFullYear(), today.getUTCMonth(), 0));
      return { from: day(first), to: day(last) };
    }
  }
}

/** Days over three months become weeks (Monday-first), or a year is 365 hairlines. */
function bucket(report: SpendReport, keys: string[]): { weekly: boolean; points: { key: string; by: Record<string, number> }[] } {
  const fold = (by: Record<string, number>) => {
    const out: Record<string, number> = {};
    for (const [k, v] of Object.entries(by)) {
      const target = keys.includes(k) ? k : "__other";
      out[target] = (out[target] ?? 0) + v;
    }
    return out;
  };
  if (report.daily.length <= 92) return { weekly: false, points: report.daily.map((d) => ({ key: d.day, by: fold(d.by) })) };
  const weeks = new Map<string, Record<string, number>>();
  for (const d of report.daily) {
    const dt = new Date(d.day + "T00:00:00Z");
    const monday = day(new Date(dt.getTime() - ((dt.getUTCDay() + 6) % 7) * 86_400_000));
    const acc = weeks.get(monday) ?? {};
    for (const [k, v] of Object.entries(fold(d.by))) acc[k] = (acc[k] ?? 0) + v;
    weeks.set(monday, acc);
  }
  return { weekly: true, points: [...weeks.entries()].map(([key, by]) => ({ key, by })) };
}

function csv(report: SpendReport, split: SpendSplit): string {
  const label = new Map(report.series.map((s) => [s.key, s.label]));
  const q = (s: string) => (/[",\n]/.test(s) ? `"${s.replace(/"/g, '""')}"` : s);
  const name = tagOf(split) ?? split;
  const rows = [`day,${name},${name}_id,cost_usd`];
  for (const d of report.daily) {
    for (const [k, v] of Object.entries(d.by)) rows.push([d.day, q(label.get(k) ?? k), q(k), v.toFixed(4)].join(","));
  }
  return rows.join("\n") + "\n";
}

function download(name: string, text: string) {
  const url = URL.createObjectURL(new Blob([text], { type: "text/csv" }));
  const a = document.createElement("a");
  a.href = url;
  a.download = name;
  a.click();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

function change(now: number, before: number): { text: string; tone?: "attention" | "ok" } {
  if (before <= 0) return { text: now > 0 ? "Nothing in the period before" : "No spend in either period" };
  const pct = Math.round(((now - before) / before) * 100);
  if (pct === 0) return { text: "The same as the period before" };
  return { text: `${pct > 0 ? "▲" : "▼"} ${Math.abs(pct)}% on the period before (${money(before)})`, tone: pct > 15 ? "attention" : undefined };
}

type SortKey = "label" | "cost" | "requests" | "tokens" | "sessions" | "last_day";

export function SpendExplorer({
  scope,
  splits,
  noun = "your",
}: {
  scope: SpendScope;
  /** The splits this scope offers, the first being the default. */
  splits: SpendSplit[];
  /** Whose spend, for the chart's accessible name: "your", "this project’s", "dana’s". */
  noun?: string;
}) {
  const [params, setParams] = useSearchParams();
  // A person's page is an administrator's (Admin → People); others see the name only.
  const { me } = useAuth();
  const range = (RANGES.some((r) => r.value === params.get("range")) ? params.get("range") : "30d") as RangeKey;
  const split = (splits.includes(params.get("split") as SpendSplit) ? params.get("split") : splits[0]) as SpendSplit;
  const project = params.get("project") ?? undefined;
  const model = params.get("model") ?? undefined;
  const set = (k: string, v: string | undefined) => {
    const next = new URLSearchParams(params);
    if (v) next.set(k, v); else next.delete(k);
    setParams(next, { replace: true });
  };
  const { from, to } = rangeDates(range);
  const showProjectFilter = scope.kind !== "project";

  const q = useQuery({
    queryKey: ["spend", scope, from, to, split, project, model],
    queryFn: () => api.spend(scope, { from, to, split, project, model }),
    placeholderData: keepPreviousData,
  });
  const [sort, setSort] = useState<SortState<SortKey>>({ key: "cost", dir: "desc" });

  const r = q.data;
  const colored: StackSeries[] = useMemo(() => {
    if (!r) return [];
    const top = r.series.slice(0, PALETTE.length).map((s, i) => ({ key: s.key, label: s.label, color: PALETTE[i] }));
    return r.series.length > PALETTE.length ? [...top, { key: "__other", label: `${r.series.length - PALETTE.length} more`, color: OTHER }] : top;
  }, [r]);
  const colorOf = (k: string) => colored.find((c) => c.key === k)?.color ?? OTHER;

  const rows = useMemo(() => {
    if (!r) return [];
    const val = (s: SpendSeries): string | number =>
      sort.key === "tokens" ? s.input_tokens + s.output_tokens : sort.key === "label" ? s.label.toLowerCase() : (s[sort.key] ?? "");
    return [...r.series].sort((a, b) => {
      const x = val(a), y = val(b);
      const c = x < y ? -1 : x > y ? 1 : 0;
      return sort.dir === "asc" ? c : -c;
    });
  }, [r, sort]);

  const toolbar = (
    <div className="mb-4 flex flex-wrap items-center gap-2">
      <PeriodPicker options={RANGES} value={range} onChange={(v) => set("range", v === "30d" ? undefined : v)} />
      <div className="flex flex-wrap items-center gap-2 lg:ml-auto">
        {splits.length > 1 && (
          <Select value={split} onValueChange={(v) => set("split", v === splits[0] ? undefined : (v as string))}>
            <SelectTrigger size="sm" className="w-40" aria-label="Split by"><SelectValue>{(v) => byLabel((v as SpendSplit) ?? split)}</SelectValue></SelectTrigger>
            <SelectContent>{splits.map((s) => <SelectItem key={s} value={s}>{byLabel(s)}</SelectItem>)}</SelectContent>
          </Select>
        )}
        {showProjectFilter && r && (
          <Select value={project ?? "all"} onValueChange={(v) => set("project", v === "all" ? undefined : (v as string))}>
            <SelectTrigger size="sm" className="w-48" aria-label="Project"><SelectValue>{(v) => (v === "all" || !v ? "Every project" : r.options.projects.find((p) => p.key === v)?.label ?? v)}</SelectValue></SelectTrigger>
            <SelectContent>
              <SelectItem value="all">Every project</SelectItem>
              {r.options.projects.map((p) => <SelectItem key={p.key} value={p.key}>{p.label}</SelectItem>)}
            </SelectContent>
          </Select>
        )}
        {r && (
          <Select value={model ?? "all"} onValueChange={(v) => set("model", v === "all" ? undefined : (v as string))}>
            <SelectTrigger size="sm" className="w-44" aria-label="Model"><SelectValue>{(v) => (v === "all" || !v ? "Every model" : r.options.models.find((m) => m.key === v)?.label ?? v)}</SelectValue></SelectTrigger>
            <SelectContent>
              <SelectItem value="all">Every model</SelectItem>
              {r.options.models.map((m) => <SelectItem key={m.key} value={m.key}>{m.label}</SelectItem>)}
            </SelectContent>
          </Select>
        )}
        <Button variant="outline" size="sm" disabled={!r} onClick={() => r && download(`spend-${scope.kind === "me" ? "mine" : scope.kind === "org" ? "organization" : scope.kind === "project" ? scope.id : scope.name}-${from}-to-${to}.csv`, csv(r, split))}>
          <Download className="h-3.5 w-3.5" /> Export CSV
        </Button>
      </div>
    </div>
  );

  if (q.isLoading) return <div>{toolbar}<Skeleton className="h-72 w-full" /></div>;
  if (q.error || !r) return <div>{toolbar}<QueryError title="Spend could not be read" error={q.error} fallback="" onRetry={() => q.refetch()} /></div>;

  const { weekly, points } = bucket(r, colored.map((c) => c.key));
  const days = r.daily.length;
  const busiest = r.daily.reduce((b, d) => (d.cost > b.cost ? d : b), r.daily[0]);
  const ch = change(r.total, r.previous_total);
  const budgetLine = weekly ? (r.daily_budget ? r.daily_budget * 7 : undefined) : r.daily_budget;
  const filtered = !!(project || model);

  return (
    <div className={cn("space-y-6 transition-opacity", q.isFetching && q.isPlaceholderData && "opacity-60")}>
      <div>
        {toolbar}
        <Section
          title={`${formatUTCDay(r.from)} – ${formatUTCDay(r.to)}`}
          description={weekly ? "By week, Monday first, in UTC. Hover a bar for its parts." : "By day, in UTC. Hover a bar for its parts."}
        >
          <div className="grid gap-4 border-b border-border/60 p-4 sm:grid-cols-3">
            <Figure label={filtered ? "Spent (filtered)" : "Spent"} value={money(r.total)} sub={ch.text} tone={ch.tone} />
            <Figure label="Average a day" value={money(r.total / Math.max(1, days))} sub={r.daily_budget ? `Daily budget ${money(r.daily_budget)}` : `${days} days`} />
            <Figure label="Busiest day" value={busiest && busiest.cost > 0 ? money(busiest.cost) : "—"} sub={busiest && busiest.cost > 0 ? formatUTCDay(busiest.day) : "No spend"} />
          </div>
          <div className="p-4">
            {r.total === 0 ? (
              <EmptyState size="inline" title="Nothing spent in this period" description={filtered ? "Try every project and every model." : undefined} />
            ) : (
              <>
                <StackedCostChart
                  points={points}
                  series={colored}
                  label={`${noun[0].toUpperCase()}${noun.slice(1)} model spend ${weekly ? "by week" : "by day"}, ${byLabel(split).toLowerCase()}`}
                  formatX={weekly ? (k) => formatUTCDay(k) : undefined}
                  budgetLine={budgetLine}
                  budgetLabel={weekly ? "Daily budget × 7" : "Daily budget"}
                />
                <ul className="mt-3 flex flex-wrap gap-x-4 gap-y-1 text-xs text-muted-foreground" aria-label="Legend">
                  {colored.map((c) => (
                    <li key={c.key} className="flex items-center gap-1.5"><span className="h-2.5 w-2.5 rounded-sm" style={{ background: c.color }} aria-hidden />{c.label}</li>
                  ))}
                  {budgetLine && <li className="flex items-center gap-1.5"><span className="h-0 w-3 border-t border-dashed border-tone-attention-solid" aria-hidden />{weekly ? "Daily budget × 7" : "Daily budget"}</li>}
                </ul>
              </>
            )}
          </div>
        </Section>
      </div>

      <Section title={byLabel(split)} description={`Every one of the ${splitPlural(split)} with spend in this period.${split === "group" ? " A person in several groups has their spend divided equally between them." : tagOf(split) ? " A person’s own value counts first, then their groups’ (split equally between different values), then Everyone’s. Tags as they are now apply to the whole period." : ""} Click a heading to sort.`}>
        {rows.length === 0 ? <EmptyState size="inline" title="Nothing to break down" /> : (
          <Table>
            <TableHeader>
              <TableRow>
                <SortableHead label={splitLabel(split)} sortKey="label" sort={sort} onSort={(k) => setSort(nextSort(sort, k))} className="w-full" />
                <SortableHead label="Spent" sortKey="cost" sort={sort} onSort={(k) => setSort(nextSort(sort, k))} align="right" />
                <TableHead className="hidden text-right @lg:table-cell">Share</TableHead>
                <SortableHead label="Calls" sortKey="requests" sort={sort} onSort={(k) => setSort(nextSort(sort, k))} align="right" className="hidden @xl:table-cell" />
                <SortableHead label="Tokens" sortKey="tokens" sort={sort} onSort={(k) => setSort(nextSort(sort, k))} align="right" className="hidden @2xl:table-cell" />
                <SortableHead label="Sessions" sortKey="sessions" sort={sort} onSort={(k) => setSort(nextSort(sort, k))} align="right" className="hidden @2xl:table-cell" />
                <SortableHead label="Last spend" sortKey="last_day" sort={sort} onSort={(k) => setSort(nextSort(sort, k))} align="right" className="hidden @3xl:table-cell" />
              </TableRow>
            </TableHeader>
            <TableBody>
              {rows.map((s) => {
                const share = r.total > 0 ? Math.round((s.cost / r.total) * 100) : 0;
                // A deleted project has no page to open; it keeps its name and owner here.
                const href = split === "project" ? (s.deleted ? undefined : `/projects/${s.key}`) : split === "person" && scope.kind !== "me" && me?.admin ? `/admin/people/${s.key}` : undefined;
                return (
                  <TableRow key={s.key}>
                    <TableCell className="max-w-0">
                      <span className="flex items-center gap-2">
                        <span className="h-2.5 w-2.5 shrink-0 rounded-sm" style={{ background: colorOf(s.key) }} aria-hidden />
                        <span className="min-w-0">
                          <span className="flex items-center gap-1.5">
                            {href ? <Link to={href} className="truncate font-medium hover:underline">{s.label}</Link> : <span className="truncate font-medium">{s.label}</span>}
                            {s.deleted && <span className="shrink-0 text-xs text-muted-foreground">deleted</span>}
                          </span>
                          {split === "project" && s.owner && <span className="block truncate text-xs text-muted-foreground">{s.owner_is_group ? `Group ${s.owner}` : s.owner}</span>}
                        </span>
                      </span>
                    </TableCell>
                    <TableCell className="text-right font-medium tabular-nums">{money(s.cost)}</TableCell>
                    <TableCell className="hidden text-right @lg:table-cell">
                      <span className="flex items-center justify-end gap-2">
                        <span className="h-1.5 w-16 rounded-full bg-muted"><span className="block h-1.5 rounded-full bg-primary" style={{ width: `${Math.max(2, share)}%` }} /></span>
                        <span className="w-9 text-right text-muted-foreground tabular-nums">{share}%</span>
                      </span>
                    </TableCell>
                    <TableCell className="hidden text-right text-muted-foreground tabular-nums @xl:table-cell">{s.requests.toLocaleString("en-US")}</TableCell>
                    <TableCell className="hidden text-right text-muted-foreground tabular-nums @2xl:table-cell">{tokens(s.input_tokens + s.output_tokens)}</TableCell>
                    <TableCell className="hidden text-right text-muted-foreground tabular-nums @2xl:table-cell">{s.sessions}</TableCell>
                    <TableCell className="hidden text-right text-muted-foreground @3xl:table-cell">{s.last_day ? formatUTCDay(s.last_day) : "—"}</TableCell>
                  </TableRow>
                );
              })}
            </TableBody>
          </Table>
        )}
      </Section>

      <MonthlyTable r={r} filtered={filtered} />
    </div>
  );
}

function Figure({ label, value, sub, tone }: { label: string; value: string; sub?: string; tone?: "attention" | "ok" }) {
  return (
    <div className="min-w-0">
      <p className="text-xs text-muted-foreground">{label}</p>
      <p className="mt-1 text-2xl font-semibold tracking-tight tabular-nums">{value}</p>
      {sub && <p className={cn("mt-0.5 truncate text-xs", tone ? toneText[tone] : "text-muted-foreground")}>{sub}</p>}
    </div>
  );
}

/** The last twelve months, whatever the range above: the question "is this month unusual" needs the others. */
function MonthlyTable({ r, filtered }: { r: SpendReport; filtered: boolean }) {
  // From the first month with spend: a year of $0.00 rows says nothing.
  const first = r.monthly.findIndex((m) => m.cost > 0 || m.requests > 0);
  const months = r.monthly.slice(first < 0 ? r.monthly.length - 1 : first).reverse();
  const hasBudget = !filtered && months.some((m) => m.budget);
  return (
    <Section
      title="Month by month"
      description={`Up to the last twelve months, with the same filters${hasBudget ? ", against the monthly budget" : ""}. This month is so far.`}
    >
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead className="w-full">Month</TableHead>
            <TableHead className="text-right">Spent</TableHead>
            {hasBudget && <TableHead className="hidden @lg:table-cell">Of budget</TableHead>}
            <TableHead className="hidden text-right @xl:table-cell">Change</TableHead>
            <TableHead className="hidden text-right @2xl:table-cell">Calls</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {months.map((m, i) => {
            const prev = months[i + 1];
            const pct = hasBudget ? percent(m.cost, m.budget) : undefined;
            const tone = budgetTone(pct);
            const delta = prev && prev.cost > 0 ? Math.round(((m.cost - prev.cost) / prev.cost) * 100) : undefined;
            return (
              <TableRow key={m.month}>
                <TableCell className="font-medium">{formatUTCMonthLong(m.month + "-01")}{i === 0 && <span className="ml-2 text-xs font-normal text-muted-foreground">so far</span>}</TableCell>
                <TableCell className="text-right font-medium tabular-nums">{money(m.cost)}</TableCell>
                {hasBudget && (
                  <TableCell className="hidden @lg:table-cell">
                    {pct === undefined ? <span className="text-muted-foreground">—</span> : (
                      <span className="flex items-center gap-2">
                        <span className="h-1.5 w-24 rounded-full bg-muted"><span className={cn("block h-1.5 rounded-full", tone ? toneSolid[tone] : "bg-primary")} style={{ width: `${Math.max(2, pct)}%` }} /></span>
                        <span className={cn("text-xs tabular-nums", tone ? toneText[tone] : "text-muted-foreground")}>{pct}%</span>
                      </span>
                    )}
                  </TableCell>
                )}
                <TableCell className="hidden text-right text-muted-foreground tabular-nums @xl:table-cell">{i === 0 || delta === undefined ? "—" : `${delta > 0 ? "+" : ""}${delta}%`}</TableCell>
                <TableCell className="hidden text-right text-muted-foreground tabular-nums @2xl:table-cell">{m.requests.toLocaleString("en-US")}</TableCell>
              </TableRow>
            );
          })}
        </TableBody>
      </Table>
    </Section>
  );
}
