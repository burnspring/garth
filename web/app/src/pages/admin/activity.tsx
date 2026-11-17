import { Fragment, useEffect, useState } from "react";
import { useSearchParams } from "react-router-dom";
import { toast } from "sonner";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { useInfiniteQuery, useQuery } from "@tanstack/react-query";

import { PageHeader } from "@/components/page-header";
import { TableCard } from "@/components/table-card";
import { QueryError } from "@/components/query-error";
import { EmptyState } from "@/components/empty-state";
import { RelativeTime } from "@/components/relative-time";
import { UserAvatar } from "@/components/user-avatar";
import { SearchInput } from "@/components/search-input";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { api } from "@/lib/api";
import { downloadCsv } from "@/hooks/use-table";
import { Switch } from "@/components/ui/switch";
import { Label } from "@/components/ui/label";
import { ChevronDown, ChevronRight, Download } from "lucide-react";
import { displayDayBounds, displayIsUTC, displayToday, formatExactTime, shiftDay } from "@/lib/time";
import type { AuditEvent } from "@/lib/types";
import { plural } from "@/lib/format";
import { PeriodPicker } from "@/components/filter-bar";

/** Each action as words, ahead of its target: "Started a session on" Garth Test. */
const PHRASE: Record<string, string> = {
  "alert.remove": "Removed the spending alert", "alert.save": "Saved the spending alert",
  "budget.warn": "Passed 80% of the budget —",
  "git.connect": "Connected a git host:", "git.disconnect": "Disconnected the git host",
  "git.push_refused": "Was refused a push to", "git.upstream_fetch": "Fetched from upstream into",
  "git.upstream_push": "Pushed upstream from", "git.upstream_refused": "Was refused upstream for",
  "group.create": "Created the group", "group.defaults": "Changed the defaults of the group",
  "group.delete": "Deleted the group", "group.members": "Changed the members of",
  "group.members_add": "Added people to", "group.org_wide": "Changed whether this group is org-wide:",
  "group.tags": "Changed the tags of",
  "model.add": "Added the model", "model.default": "Made the default model", "model.disable": "Switched off the model",
  "model.enable": "Offered the model", "model.groups": "Changed who may use", "model.price": "Changed the price of",
  "model.remove": "Removed the model", "model.request": "Asked for the model",
  "openrouter.key_remove": "Removed the OpenRouter key",
  "policy.change": "Changed the setting", "policy.egress": "Changed where sandboxes may connect",
  "policy.project": "Chose the policy project", "policy.sources": "Changed the trusted sources",
  "project.archive": "Archived", "project.create": "Created", "project.delete": "Deleted",
  "project.fetch_repo": "Changed the other repositories of", "project.merge": "Merged into the default branch of",
  "project.settings": "Changed the settings of", "project.share": "Changed who has access to",
  "project.share_groups": "Changed the groups with access to", "project.template": "Changed the sandbox template of",
  "project.toft_link": "Linked a Toft app to", "project.toft_unlink": "Unlinked a Toft app from",
  "project.transfer": "Transferred", "project.unarchive": "Unarchived",
  "project.var": "Set a variable on", "project.var_removed": "Removed a variable from",
  "sandbox.egress_refused": "A sandbox was refused a connection —", "sandbox.token_elsewhere": "A session token was used elsewhere —",
  "session.delete": "Deleted a session on", "session.guest_drove": "Drove a shared session on",
  "session.pause": "Paused a session on", "session.resume": "Resumed a session on",
  "session.share": "Shared a session on", "session.start": "Started a session on", "session.stop": "Ended the session",
  "settings.git_host": "Changed the git host", "settings.join": "Changed who may join",
  "settings.license": "Changed the license", "settings.messages": "Changed the sign-in messages",
  "settings.notifications": "Changed email and Slack", "settings.oidc": "Changed single sign-on",
  "settings.public_url": "Changed the public address",
  "tag.cost_allocation": "Changed cost allocation for the tag", "tag.create": "Created the tag",
  "tag.delete": "Deleted the tag", "tag.update": "Changed the tag",
  "template.change": "Changed the template",
  "toft.attach": "Added the Toft install", "toft.change": "Changed the Toft install", "toft.detach": "Removed the Toft install",
  "toft.key_exchanged": "Got a Toft key for", "toft.request": "Asked Toft for", "toft.request_refused": "Was refused by Toft for",
  "toft.sign_in": "Signed a session in to",
  "user.admin": "Changed whether this person is an administrator:", "user.approve": "Approved", "user.budget": "Changed the budget of",
  "user.email": "Changed the email of", "user.invite": "Invited", "user.invite_withdrawn": "Withdrew the invitation to",
  "user.refuse": "Refused", "user.reinstate": "Reinstated", "user.sign_in": "Signed in", "user.sign_in_failed": "Failed to sign in",
  "user.sign_out_others": "Signed out other browsers", "user.suspend": "Suspended", "user.tags": "Changed the tags of",
};

/** An action with no phrase yet still reads as words: "project.var_removed" → "Project var removed". */
function phrase(action: string): string {
  if (PHRASE[action]) return PHRASE[action];
  const w = action.replace(/[._]/g, " ");
  return w[0].toUpperCase() + w.slice(1);
}

/** Sign-ins and the like are about the person doing them, so the target only repeats the name. */
const SELF = new Set(["user.sign_in", "user.sign_in_failed", "user.sign_out_others"]);

/** Kinds of event; the server maps each to its actions (internal/server/admin.go, auditKinds). */
const KINDS: [string, string][] = [
  ["sessions", "Sessions"], ["projects", "Projects and git"], ["sign_ins", "Sign-ins"], ["toft", "Toft"],
  ["sandbox", "Sandbox and network"], ["settings", "Settings and models"], ["people", "People and groups"],
];
const PAGE = 200;
// Days are the reader's: midnight to midnight in the display zone.
const today = () => displayToday();
const daysAgo = (n: number) => shiftDay(displayToday(), -n);
/** The filters as the server takes them: the two days become instants. */
function query(f: { from: string; to: string } & Record<string, string>) {
  const { from, to, ...rest } = f;
  return { ...rest, since: from ? displayDayBounds(from).from.toISOString() : undefined, before: to ? displayDayBounds(to).to.toISOString() : undefined };
}

export function AdminActivityPage() {
  // The filters live in the address, so a view can be bookmarked or sent.
  const [params, setParams] = useSearchParams();
  const f = {
    actor: params.get("actor") ?? "", target: params.get("target") ?? "", from: params.get("from") ?? "", to: params.get("to") ?? "",
    kind: params.get("kind") ?? "", q: params.get("q") ?? "", automatic: params.get("automatic") ?? "",
  };
  const set = (patch: Partial<typeof f>) => {
    const next = new URLSearchParams(params);
    for (const [k, v] of Object.entries(patch)) v ? next.set(k, v) : next.delete(k);
    setParams(next, { replace: true });
  };
  const kinds = f.kind ? f.kind.split(",") : [];
  const toggleKind = (k: string) => set({ kind: (kinds.includes(k) ? kinds.filter((x) => x !== k) : [...kinds, k]).join(",") });
  // The search box asks the server, a moment after typing stops.
  const [typed, setTyped] = useState(f.q);
  useEffect(() => { const t = setTimeout(() => { if (typed !== f.q) set({ q: typed }); }, 300); return () => clearTimeout(t); }); // eslint-disable-line react-hooks/exhaustive-deps

  const q = useInfiniteQuery({
    queryKey: ["admin-audit", f],
    queryFn: ({ pageParam }) => api.adminAudit({ ...query(f), limit: PAGE, before_id: pageParam || undefined }),
    initialPageParam: 0,
    getNextPageParam: (last) => (last.length === PAGE ? last[last.length - 1].id : undefined),
  });
  const users = useQuery({ queryKey: ["admin-users"], queryFn: api.adminUsers });
  const projects = useQuery({ queryKey: ["admin-projects"], queryFn: api.adminProjects });
  const [exporting, setExporting] = useState(false);
  const rows = q.data?.pages.flat() ?? [];
  const narrowed = Object.values(f).some(Boolean);
  const clear = () => { setTyped(""); setParams(new URLSearchParams(), { replace: true }); };
  // The export asks the server again for up to 5,000 events with the same filters.
  const exportCsv = async () => {
    setExporting(true);
    try {
      const all = await api.adminAudit({ ...query(f), limit: 5000 });
      downloadCsv(`garth-activity-${f.from || "start"}-to-${f.to || today()}.csv`, ["at", "actor", "action", "target", "detail", "ip", "user_agent"], all.map((e) => [e.at, e.actor, e.action, e.target, e.detail, e.ip, e.user_agent]));
      if (all.length === 5000) toast.message("Exported the latest 5,000 events", { description: "Narrow the dates to export the rest." });
    } catch (e) {
      toast.error("Couldn’t export the activity", { description: (e as Error).message });
    } finally {
      setExporting(false);
    }
  };
  const none = "__all";
  const range = f.from === today() && !f.to ? "today" : f.from === daysAgo(7) && !f.to ? "7" : f.from === daysAgo(30) && !f.to ? "30" : "";
  return (
    <div>
      <PageHeader title="Activity" description="Who did what: sessions, merges, sharing, sign-ins, what the sandbox was refused, and every administrator’s change. Kept for 90 days." />
      <div className="mb-3 flex flex-wrap items-end gap-2">
        <SearchInput placeholder="Search all activity…" value={typed} onChange={setTyped} className="w-full sm:w-64" aria-label="Search activity" />
        <Select value={f.actor || none} onValueChange={(v) => set({ actor: v === none ? "" : (v as string) })}>
          <SelectTrigger size="sm" className="w-40" aria-label="Who"><SelectValue>{(v) => (!v || v === none ? "Everyone" : v === "garth" ? "Garth (automatic)" : (v as string))}</SelectValue></SelectTrigger>
          <SelectContent>
            <SelectItem value={none}>Everyone</SelectItem>
            <SelectItem value="garth">Garth (automatic)</SelectItem>
            {(users.data ?? []).map((u) => <SelectItem key={u.username} value={u.username}>{u.username}</SelectItem>)}
          </SelectContent>
        </Select>
        <Select value={f.target || none} onValueChange={(v) => set({ target: v === none ? "" : (v as string) })}>
          <SelectTrigger size="sm" className="w-48" aria-label="Project"><SelectValue>{(v) => (!v || v === none ? "Every project" : (v as string))}</SelectValue></SelectTrigger>
          <SelectContent>
            <SelectItem value={none}>Every project</SelectItem>
            {(projects.data ?? []).map((p) => <SelectItem key={p.id} value={p.name}>{p.name}</SelectItem>)}
          </SelectContent>
        </Select>
        <div className="flex flex-wrap items-center gap-2">
          <PeriodPicker
            options={[{ label: "Today", value: "today" }, { label: "7 days", value: "7" }, { label: "30 days", value: "30" }]}
            value={range ?? ""}
            onChange={(k) => {
              const from = k === "today" ? today() : daysAgo(Number(k));
              set(range === k ? { from: "", to: "" } : { from, to: "" });
            }}
          />
          <Input type="date" aria-label="From" value={f.from} onChange={(e) => set({ from: e.target.value })} className="h-8 w-36 md:text-xs" />
          <Input type="date" aria-label="To" value={f.to} onChange={(e) => set({ to: e.target.value })} className="h-8 w-36 md:text-xs" />
        </div>
        <div className="ml-auto flex flex-wrap gap-2">
          <Button variant="outline" onClick={exportCsv} disabled={!rows.length || exporting}><Download className="h-4 w-4" /> {exporting ? "Exporting…" : "Export CSV"}</Button>
        </div>
      </div>
      <div className="mb-4 flex flex-wrap items-center gap-1.5">
        <span className="mr-1 text-xs text-muted-foreground">What</span>
        {KINDS.map(([k, label]) => (
          <Button key={k} size="sm" variant={kinds.includes(k) ? "secondary" : "outline"} aria-pressed={kinds.includes(k)} onClick={() => toggleKind(k)} className="h-7 rounded-full px-3 text-xs">{label}</Button>
        ))}
        <span className="ml-auto flex items-center gap-2">
          <Switch id="hide-automatic" checked={f.automatic === "hide"} onCheckedChange={(on) => set({ automatic: on ? "hide" : "" })} disabled={f.actor === "garth"} />
          <Label htmlFor="hide-automatic" className="text-xs font-normal">Hide what Garth did on its own</Label>
        </span>
        {narrowed && <Button variant="ghost" size="sm" onClick={clear}>Clear filters</Button>}
      </div>
      <TableCard>
        {q.isLoading ? (
          <div className="space-y-3 p-4">{[0, 1, 2, 3].map((i) => <Skeleton key={i} className="h-8 w-full" />)}</div>
        ) : q.error ? (
          <div className="p-4"><QueryError title="The activity log could not be read" error={q.error} fallback="Administrators only." onRetry={() => q.refetch()} /></div>
        ) : rows.length === 0 ? (
          <EmptyState size="inline" title="No activity matches" description={narrowed ? "Nothing in the last 90 days fits these filters." : undefined} action={narrowed ? <Button variant="outline" size="sm" onClick={clear}>Clear filters</Button> : undefined} />
        ) : (
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead className="w-8"><span className="sr-only">Details</span></TableHead>
                <TableHead>When</TableHead>
                <TableHead>Who</TableHead>
                <TableHead className="hidden @2xl:table-cell">Action</TableHead>
                <TableHead className="w-full">Summary</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {rows.map((e) => <ActivityRow key={e.id} e={e} narrowed={f} narrow={(p) => { if (p.q !== undefined) setTyped(p.q); set(p); }} />)}
            </TableBody>
          </Table>
        )}
      </TableCard>
      <div className="mt-3 flex items-center justify-between gap-3">
        <p className="text-xs text-muted-foreground">{rows.length ? `${plural(rows.length, "event")}, newest first.` : ""} The export holds everything these filters match, up to 5,000.</p>
        {q.hasNextPage && <Button variant="outline" size="sm" onClick={() => q.fetchNextPage()} disabled={q.isFetchingNextPage}>{q.isFetchingNextPage ? "Loading…" : "Load older"}</Button>}
      </div>
    </div>
  );
}

/**
 * One event, opening to everything known about it: the exact time (with UTC
 * beside it, which is what exports and server logs use), where the request
 * came from, the whole detail, and the history of each thing it names.
 */
function ActivityRow({ e, narrowed, narrow }: { e: AuditEvent; narrowed: { actor: string; target: string; q: string }; narrow: (patch: { actor?: string; target?: string; q?: string }) => void }) {
  const [open, setOpen] = useState(false);
  const who = e.actor === "garth" ? "Garth" : e.actor;
  const facts: [string, React.ReactNode][] = [
    ["Time", <>{formatExactTime(e.at)}{!displayIsUTC() && <span className="block font-mono text-2xs text-muted-foreground">{formatExactTime(e.at, "UTC")}</span>}</>],
    ["Action", <span className="font-mono">{e.action}</span>],
  ];
  if (e.ip) facts.push(["IP address", <span className="font-mono">{e.ip}</span>]);
  if (e.user_agent) facts.push(["Client", <>{e.client || e.user_agent}{e.client && <span className="block font-mono text-2xs text-muted-foreground">{e.user_agent}</span>}</>]);
  if (!e.ip && !e.user_agent) facts.push(["By", e.actor === "garth" ? "Garth, on its own" : who]);
  const histories: [string, () => void][] = [];
  if (e.actor !== narrowed.actor) histories.push([`Everything by ${who}`, () => narrow({ actor: e.actor })]);
  if (e.target && e.target !== narrowed.target) histories.push([`Everything about ${e.target}`, () => narrow({ target: e.target })]);
  if (e.action !== narrowed.q) histories.push([`Every ${e.action}`, () => narrow({ q: e.action })]);
  const toggle = () => setOpen((o) => !o);
  return (
    <Fragment>
      <TableRow className="cursor-pointer" onClick={toggle}>
        <TableCell className="text-muted-foreground">
          <button type="button" aria-expanded={open} aria-label={`${open ? "Hide" : "Show"} details for ${e.action}`}
            onClick={(ev) => { ev.stopPropagation(); toggle(); }}
            className="rounded-sm focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none">
            {open ? <ChevronDown className="h-4 w-4" /> : <ChevronRight className="h-4 w-4" />}
          </button>
        </TableCell>
        <TableCell className="whitespace-nowrap text-muted-foreground"><RelativeTime iso={e.at} exact /></TableCell>
        <TableCell><span className="flex items-center gap-2 whitespace-nowrap"><UserAvatar login={e.actor} size="xs" />{who}</span></TableCell>
        <TableCell className="hidden @2xl:table-cell"><Badge variant="outline" className="font-mono">{e.action}</Badge></TableCell>
        <TableCell className="max-w-0">
          <span className="block truncate">{phrase(e.action)}{!(SELF.has(e.action) && e.target === e.actor) && e.target && <> <span className="font-medium">{e.target}</span></>}</span>
          {e.detail && !open && <span className="block truncate text-xs text-muted-foreground">{e.detail}</span>}
        </TableCell>
      </TableRow>
      {open && (
        <TableRow className="hover:bg-transparent">
          <TableCell colSpan={5} className="bg-muted/40 p-0">
            {/* whitespace-normal: TableCell's nowrap is inherited, and a user agent must wrap. */}
            <dl className="grid gap-x-8 gap-y-3 px-6 py-3 whitespace-normal sm:grid-cols-2 lg:grid-cols-4">
              {facts.map(([label, value]) => (
                <div key={label} className="min-w-0">
                  <dt className="text-xs text-muted-foreground">{label}</dt>
                  <dd className="mt-0.5 text-xs break-all">{value}</dd>
                </div>
              ))}
            </dl>
            {e.detail && (
              <pre tabIndex={0} role="region" aria-label="Event detail"
                className="max-h-64 overflow-auto border-t border-border/60 px-6 py-3 font-mono text-xs whitespace-pre-wrap text-muted-foreground focus-visible:ring-[3px] focus-visible:ring-ring/50 focus-visible:outline-none">
                {e.detail}
              </pre>
            )}
            {histories.length > 0 && (
              <div className="flex flex-wrap gap-x-5 gap-y-1 border-t border-border/60 px-6 py-2 text-xs whitespace-normal">
                {histories.map(([label, go]) => (
                  <button key={label} type="button" onClick={go} className="text-primary hover:underline">{label}</button>
                ))}
              </div>
            )}
          </TableCell>
        </TableRow>
      )}
    </Fragment>
  );
}
