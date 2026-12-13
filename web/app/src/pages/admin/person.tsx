import { Link, useNavigate, useParams } from "react-router-dom";
import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { Activity, CalendarDays, ChevronLeft, Coins, Wallet } from "lucide-react";

import { Section, Fact } from "@/components/section";
import { StatCard } from "@/components/stat-card";
import { StatusBadge } from "@/components/status-badge";
import { QueryError } from "@/components/query-error";
import { UserAvatar } from "@/components/user-avatar";
import { RelativeTime } from "@/components/relative-time";
import { EmptyState } from "@/components/empty-state";
import { SpendExplorer } from "@/components/spend-explorer";
import { TagsSection } from "@/components/tags-section";
import { Badge } from "@/components/ui/badge";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { useDocumentTitle } from "@/hooks/use-document-title";
import { api } from "@/lib/api";
import { money, modelLabel, percent, tokens } from "@/lib/format";
import { statColumns } from "@/lib/fact-grid";
import { formatDateTime } from "@/lib/time";
import { budgetTone } from "@/lib/budget";
import { SaveBar } from "@/components/save-bar";
import { Notice } from "@/components/notice";
import { Button } from "@/components/ui/button";
import { DeleteConfirmDialog } from "@/components/delete-confirm-dialog";

const ROLE = { owner: "Owner", editor: "Has access", viewer: "Has access", group: "Their group owns it" } as const;

export function AdminPersonPage() {
  const { name = "" } = useParams();
  const q = useQuery({ queryKey: ["admin-user", name], queryFn: () => api.adminUser(name), refetchInterval: 15_000 });
  const qc = useQueryClient();
  useDocumentTitle(name);
  if (q.isLoading) return <div className="space-y-4"><Skeleton className="h-12 w-72" /><Skeleton className="h-28 w-full" /><Skeleton className="h-64 w-full" /></div>;
  if (q.error || !q.data) return <QueryError title="This person could not be read" error={q.error} fallback="Administrators only." onRetry={() => q.refetch()} />;
  const u = q.data;
  const pct = percent(u.month_cost, u.budget);

  return (
    <div>
      <Link to="/admin/people" className="mb-3 inline-flex items-center gap-1 text-sm text-muted-foreground hover:text-foreground"><ChevronLeft className="h-4 w-4" /> People</Link>
      <div className="mb-6 flex flex-wrap items-center gap-4">
        <UserAvatar login={u.username} name={u.display_name} size="lg" />
        <div className="min-w-0">
          <div className="flex flex-wrap items-center gap-3">
            <h1 className="text-2xl font-semibold tracking-tight">{u.display_name || u.username}</h1>
            <StatusBadge status={u.status} />
            {u.admin && <Badge variant="secondary">Administrator</Badge>}
          </div>
          <p className="mt-0.5 text-sm text-muted-foreground"><span className="font-mono text-xs">{u.username}</span> · {u.email}</p>
        </div>
      </div>

      <div className={`mb-6 grid gap-4 ${statColumns(4)}`}>
        <StatCard label="This month" value={money(u.month_cost)} icon={<Wallet className="h-4 w-4" />} meter={pct} tone={budgetTone(pct)} description={u.budget ? `${pct}% of ${money(u.budget)}` : "No budget"} />
        <StatCard label="Today" value={money(u.today_cost)} icon={<CalendarDays className="h-4 w-4" />} meter={percent(u.today_cost, u.daily_budget)} tone={budgetTone(percent(u.today_cost, u.daily_budget))} description={u.daily_budget ? `of ${money(u.daily_budget)} a day` : "No daily budget"} />
        <StatCard label="Sessions, 30 days" value={u.sessions_30d} icon={<Activity className="h-4 w-4" />} />
        <StatCard label="Tokens, 30 days" value={tokens(u.tokens_30d)} icon={<Coins className="h-4 w-4" />} />
      </div>

      <div className="mb-6">
        <SpendExplorer scope={{ kind: "user", name: u.username }} splits={["project", "model"]} noun={`${u.username}’s`} />
      </div>

      <div className="grid items-start gap-6 lg:grid-cols-[minmax(0,1fr)_20rem]">
        <div className="space-y-6">
          <EmailSection key={u.email} name={u.username} email={u.email} verified={u.email_verified} />
          <Section title="Projects" description="Their own, their groups’, and the ones shared with them.">
            {u.projects.length === 0 ? <EmptyState title="No projects" /> : (
              <Table>
                <TableHeader><TableRow><TableHead className="w-full">Project</TableHead><TableHead>How</TableHead><TableHead className="text-right">Their spend</TableHead></TableRow></TableHeader>
                <TableBody>
                  {u.projects.map((p) => (
                    <TableRow key={p.id}>
                      <TableCell className="max-w-0"><Link to={`/projects/${p.id}`} className="truncate font-medium hover:underline">{p.name}</Link>{p.via && <span className="ml-2 text-xs text-muted-foreground">via {p.via}</span>}</TableCell>
                      <TableCell className="text-muted-foreground">{ROLE[p.role]}</TableCell>
                      <TableCell className="text-right tabular-nums">{money(p.month_cost)}</TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            )}
          </Section>
          <Section title="Recent sessions">
            <Table>
              <TableHeader><TableRow><TableHead className="w-full">Project</TableHead><TableHead className="hidden @xl:table-cell">Model</TableHead><TableHead>State</TableHead><TableHead className="hidden @md:table-cell">Started</TableHead><TableHead className="text-right">Cost</TableHead></TableRow></TableHeader>
              <TableBody>
                {u.recent.map((r) => (
                  <TableRow key={r.session_id}>
                    <TableCell className="max-w-0">{r.state === "stopped" || r.state === "failed" ? <Link to={`/sessions/${r.session_id}/transcript`} className="truncate font-medium hover:underline">{r.project}</Link> : <span className="truncate font-medium">{r.project}</span>}</TableCell>
                    <TableCell className="hidden text-muted-foreground @xl:table-cell">{modelLabel(r.model)}</TableCell>
                    <TableCell><StatusBadge status={r.state} /></TableCell>
                    <TableCell className="hidden text-muted-foreground @md:table-cell"><RelativeTime iso={r.started} /></TableCell>
                    <TableCell className="text-right font-medium tabular-nums">{money(r.cost)}</TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </Section>
        </div>
        <div className="space-y-6">
          <Section title="Account">
            <dl className="grid gap-4 p-4">
              <Fact label="Joined">{formatDateTime(u.joined)}</Fact>
              <Fact label="Last seen">{u.last_seen ? formatDateTime(u.last_seen) : "Never"}</Fact>
              <Fact label="Budget">{u.budget ? `${money(u.budget)} a month` : "No monthly limit"} · {u.daily_budget ? `${money(u.daily_budget)} a day` : "no daily limit"}</Fact>
            </dl>
          </Section>
          <TagsSection
            tags={u.tags ?? {}}
            editable
            description="Set by administrators. Their own value of a cost-allocation tag comes before their groups’."
            onSave={(next) => api.setUserTags(u.username, next).then(() => { qc.invalidateQueries({ queryKey: ["admin-user", name] }); qc.invalidateQueries({ queryKey: ["admin-tags"] }); })}
          />
          <DeletePersonSection username={u.username} owned={u.projects.filter((p) => p.role === "owner").map((p) => p.name)} />
          <Section title="Groups">
            {u.groups.length === 0 ? <EmptyState title="In no groups" /> : (
              <ul className="divide-y divide-border/60">
                {u.groups.map((g) => (
                  <li key={g.id} className="flex items-center gap-2 px-4 py-2.5 text-sm"><Link to={`/groups/${g.id}`} className="flex-1 truncate hover:underline">{g.name}</Link><span className="text-muted-foreground">{g.role === "manager" ? "Manager" : "Member"}</span></li>
                ))}
              </ul>
            )}
          </Section>
        </div>
      </div>
    </div>
  );
}

/**
 * Deleting a person, for an administrator. Someone who owns projects of their
 * own keeps them until those are deleted or transferred; the server refuses
 * anyway, so the button isn't offered.
 */
function DeletePersonSection({ username, owned }: { username: string; owned: string[] }) {
  const me = useQuery({ queryKey: ["me"], queryFn: api.me });
  const qc = useQueryClient();
  const navigate = useNavigate();
  const [open, setOpen] = useState(false);
  const del = useMutation({
    mutationFn: () => api.adminDeleteUser(username),
    onSuccess: () => { toast.success(`Deleted “${username}”`); qc.invalidateQueries({ queryKey: ["admin-users"] }); navigate("/admin/people"); },
    onError: (e) => toast.error(`Couldn’t delete “${username}”: ${(e as Error).message}`),
  });
  if (me.data?.user.username === username || username === "admin") return null;
  return (
    <Section title="Delete person" className="border-destructive/40">
      <div className="space-y-3 p-4">
        {owned.length > 0 ? (
          <Notice tone="neutral" title="They own projects">
            Delete or transfer {owned.length === 1 ? `“${owned[0]}”` : `their ${owned.length} projects`} first. A project’s owner moves it on its Settings.
          </Notice>
        ) : (
          <p className="text-xs text-muted-foreground">Their live sessions end and they’re signed out. Their sessions, sign-ins and shares go; their spend stays in the reports under their name.</p>
        )}
        <Button variant="destructive" disabled={owned.length > 0} onClick={() => setOpen(true)}>Delete person…</Button>
      </div>
      <DeleteConfirmDialog open={open} onClose={() => setOpen(false)} title={`Delete “${username}”?`}
        description="This can’t be undone. If they sign in again later, they arrive as someone new, by your Who can join rule."
        phrase={username} action="Delete person" pending={del.isPending} onConfirm={() => del.mutate()} />
    </Section>
  );
}

/**
 * The person's email, as an administrator sets it. An address set here (or
 * verified by the identity provider) is one Garth vouches for, which is what
 * lets their sessions sign in to Toft without a code.
 */
function EmailSection({ name, email, verified }: { name: string; email: string; verified: boolean }) {
  const qc = useQueryClient();
  const [v, setV] = useState(email);
  const save = useMutation({
    mutationFn: () => api.adminPatchUser(name, { email: v.trim() }),
    onSuccess: () => { toast.success("Saved"); qc.invalidateQueries({ queryKey: ["admin-user", name] }); },
    onError: (e) => toast.error(`Couldn’t save: ${(e as Error).message}`),
  });
  return (
    <Section title="Email" description={verified ? "Garth vouches for this address, so their sessions sign in to Toft on their own where Toft trusts Garth." : "Their own word until you set it here or their identity provider verifies it; until then their sessions sign in to Toft with a code."}>
      <div className="p-4">
        <Input aria-label="Email" type="email" value={v} onChange={(e) => setV(e.target.value)} placeholder="name@example.com" />
      </div>
      {/* Saving the address they already have is how an administrator vouches for it. */}
      <SaveBar dirty={!!v.trim() && (v.trim() !== email || !verified)} pending={save.isPending} onSave={() => save.mutate()} onDiscard={() => setV(email)} />
    </Section>
  );
}
