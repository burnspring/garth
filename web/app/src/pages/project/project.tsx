import { useState } from "react";
import { Link, Navigate, useNavigate, useParams, useSearchParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { ChevronLeft, Download, Eye, GitBranch, GitCommitHorizontal, Lock, MoreHorizontal, Play, Users, UsersRound } from "lucide-react";
import { FavoriteButton } from "@/components/favorite-button";
import { hostOf } from "@/lib/git-host";
import { lowerFirst, untilText } from "@/lib/share";
import { toneText } from "@/lib/tone";
import { cn } from "@/lib/utils";

import { QueryError } from "@/components/query-error";
import { Section, Fact } from "@/components/section";
import { EmptyState } from "@/components/empty-state";
import { StatusBadge } from "@/components/status-badge";
import { RelativeTime } from "@/components/relative-time";
import { UserAvatar } from "@/components/user-avatar";
import { Notice } from "@/components/notice";
import { FileBrowser } from "@/components/file-browser";
import { SpendExplorer } from "@/components/spend-explorer";
import { AgentSpendSection, FetchReposSection, GeneralSection, ToftAppsSection, VarsSection } from "@/pages/project/settings-sections";
import { MembersEditor, type DraftMember } from "@/components/members-editor";
import { ConfirmPhrase } from "@/components/confirm-phrase";
import { EndSessionDialog } from "@/components/end-session-dialog";
import { DeleteSessionDialog } from "@/components/delete-session-dialog";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { buttonVariants } from "@/components/ui/button-variants";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from "@/components/ui/dialog";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Tabs, TabsContent } from "@/components/ui/tabs";
import { PageTabsList, PageTabsTrigger } from "@/components/page-tabs";
import { useAuth } from "@/hooks/use-auth";
import { useDocumentTitle } from "@/hooks/use-document-title";
import { api } from "@/lib/api";
import { rowActivation } from "@/lib/row-activation";
import type { ProjectDetail } from "@/lib/types";
import { facts, plural } from "@/lib/format";
import { EndReason } from "@/components/end-reason";
import { OnThisPage } from "@/components/on-this-page";

const TABS = ["overview", "files", "sessions", "usage", "access", "settings"] as const;
type Tab = (typeof TABS)[number];

export function ProjectPage() {
  const { id = "", tab = "overview" } = useParams();
  const q = useQuery({ queryKey: ["project", id], queryFn: () => api.getProject(id) });
  if (q.isLoading) return <div className="space-y-4"><Skeleton className="h-8 w-72" /><Skeleton className="h-64 w-full" /></div>;
  if (q.error || !q.data) return <QueryError title="The project could not be read" error={q.error} fallback="It may have been deleted, or it isn’t shared with you." onRetry={() => q.refetch()} />;
  const owner = q.data.project.role === "owner";
  const allowed = TABS.filter((t) => t !== "settings" || owner);
  if (!allowed.includes(tab as Tab)) return <Navigate to={`/projects/${id}`} replace />;
  return <ProjectBody key={id} d={q.data} tab={tab as Tab} tabs={allowed} />;
}

function ProjectBody({ d, tab, tabs }: { d: ProjectDetail; tab: Tab; tabs: readonly Tab[] }) {
  const p = d.project;
  useDocumentTitle(p.name);
  const { me } = useAuth();
  const navigate = useNavigate();
  const qc = useQueryClient();
  const extras = useQuery({ queryKey: ["project-extras", p.id], queryFn: () => api.projectExtras(p.id) });
  const mine = d.sessions.find((x) => x.username === me?.user.username && (x.state === "running" || x.state === "starting" || x.state === "paused"));
  const [endingMine, setEndingMine] = useState(false);
  const liveCount = d.sessions.filter((x) => x.state === "running" || x.state === "starting").length;
  const pausedCount = d.sessions.filter((x) => x.state === "paused").length;

  const start = useMutation({
    mutationFn: () => api.startSession(p.id),
    onSuccess: (x) => {
      qc.invalidateQueries({ queryKey: ["project", p.id] });
      navigate(`/sessions/${x.id}`);
    },
    onError: (e) => toast.error(`Couldn’t start a session: ${(e as Error).message}`),
  });

  const LABEL: Record<Tab, string> = {
    overview: "Overview", files: "Files", sessions: "Sessions",
    usage: "Usage", access: "Access", settings: "Settings",
  };

  return (
    <div>
      <Link to="/" className="mb-3 inline-flex items-center gap-1 text-sm text-muted-foreground hover:text-foreground"><ChevronLeft className="h-4 w-4" /> Projects</Link>
      <div className="mb-6 flex flex-wrap items-start justify-between gap-4">
        <div className="min-w-0">
          <div className="flex flex-wrap items-center gap-3">
            <h1 className="text-2xl font-semibold tracking-tight text-foreground">{p.name}</h1>
            <FavoriteButton id={p.id} name={p.name} on={!!p.favorite} />
            {p.shared ? <Badge variant="secondary"><Users className="h-3 w-3" /> Shared</Badge> : <Badge variant="outline"><Lock className="h-3 w-3" /> Private</Badge>}
          </div>
          <p className="mt-1 max-w-prose text-sm text-muted-foreground">
            {extras.data?.owner_group ? `Owned by the group ${extras.data.owner_group.name}${p.role === "owner" ? " · you manage it" : ""}` : p.role === "owner" ? "Yours" : `Owned by ${p.owner}`}
            {p.via?.expires_at && ` · ${lowerFirst(untilText(p.via.expires_at)?.text)}`}
            {" · "}<span className="font-mono text-xs">{p.default_branch}</span>
            {liveCount > 0 && <> · {plural(liveCount, "live session")}</>}
            {pausedCount > 0 && <> · {pausedCount} paused</>}
          </p>
        </div>
        <div className="flex shrink-0 items-center gap-2">
          {p.archived_at && !mine ? (
            <Badge variant="outline">Archived</Badge>
          ) : mine ? (
            <>
              <Link to={`/sessions/${mine.id}`} className={buttonVariants()}>
                <Play className="h-4 w-4" /> {mine.state === "paused" ? "Resume your paused session" : "Resume your session"}
              </Link>
              <DropdownMenu>
                <DropdownMenuTrigger render={<Button variant="ghost" size="icon-sm" aria-label="Your session’s actions" />}>
                  <MoreHorizontal className="h-4 w-4" />
                </DropdownMenuTrigger>
                <DropdownMenuContent align="end" className="w-44">
                  <DropdownMenuItem variant="destructive" onClick={() => setEndingMine(true)}>End session…</DropdownMenuItem>
                </DropdownMenuContent>
              </DropdownMenu>
            </>
          ) : p.role === "viewer" ? (
            <Badge variant="outline"><Eye className="h-3 w-3" /> View only</Badge>
          ) : (
            <Button data-page-action="start-session" onClick={() => start.mutate()} disabled={start.isPending}>
              <Play className="h-4 w-4" /> {start.isPending ? "Starting…" : "Start a session"}
            </Button>
          )}
        </div>
      </div>

      <Tabs value={tab} onValueChange={(v) => navigate(v === "overview" ? `/projects/${p.id}` : `/projects/${p.id}/${v}`)}>
        <PageTabsList className="mb-6">
          {tabs.map((t) => <PageTabsTrigger key={t} value={t}>{LABEL[t]}</PageTabsTrigger>)}
        </PageTabsList>
        <TabsContent value="overview"><Overview d={d} /></TabsContent>
        <TabsContent value="files"><FilesTab d={d} /></TabsContent>
        <TabsContent value="sessions"><SessionsTab d={d} /></TabsContent>
        <TabsContent value="usage"><UsageTab d={d} /></TabsContent>
        <TabsContent value="access"><AccessTab d={d} /></TabsContent>
        {tabs.includes("settings") && <TabsContent value="settings"><SettingsTab d={d} /></TabsContent>}
      </Tabs>
      <EndSessionDialog session={endingMine && mine ? mine : null} projectId={p.id} mine onClose={() => setEndingMine(false)} />
    </div>
  );
}

function Overview({ d }: { d: ProjectDetail }) {
  const p = d.project;
  const log = d.log ?? [];
  return (
    <div className="grid items-start gap-6 lg:grid-cols-[minmax(0,1fr)_20rem]">
      <div className="space-y-6">
        <Section title={`Recent commits on ${p.default_branch}`} description="What every new session starts from. Sessions reach it only by a merge.">
          {log.length === 0 ? (
            <EmptyState title="No commits yet" />
          ) : (
            <ul className="divide-y divide-border/60">
              {log.map((c) => (
                <li key={c.hash} className="flex items-start gap-3 px-4 py-2.5">
                  <GitCommitHorizontal className="mt-0.5 h-4 w-4 shrink-0 text-muted-foreground" aria-hidden />
                  <div className="min-w-0 flex-1">
                    <p className="truncate text-sm">{c.subject}</p>
                    <p className="text-xs text-muted-foreground">{c.author} · {c.when}</p>
                  </div>
                  <span className="font-mono text-xs text-muted-foreground">{c.hash}</span>
                </li>
              ))}
            </ul>
          )}
        </Section>
        <Section title="What the agent reads" description={`Every session on this project follows these, as they are on ${p.default_branch}. A change reaches everyone only by a merge, and the merge shows it.`}>
          <ul className="divide-y divide-border/60">
            {[
              { path: "", label: "AGENTS.md", what: "The project’s instructions" },
              { path: "memory", label: "memory/", what: "Facts the agent keeps, one per file" },
              { path: ".pi/skills", label: ".pi/skills/", what: "Project skills; Toft’s deploy skills too, where Toft is on" },
            ].map((r) => (
              <li key={r.label} className="flex items-center gap-3 px-4 py-2.5">
                <Link to={`/projects/${p.id}/files${r.path ? `?path=${encodeURIComponent(r.path)}` : ""}`} className="font-mono text-xs font-medium text-primary hover:underline">{r.label}</Link>
                <span className="text-sm text-muted-foreground">{r.what}</span>
              </li>
            ))}
          </ul>
        </Section>
        <Section title="Live sessions" description="One per person; each in its own sandbox, on its own branch.">
          <SessionTable d={d} liveOnly />
        </Section>
      </div>
      <Section title="Summary">
        <dl className="grid gap-4 p-4">
          <Fact label="Owner"><span className="flex items-center gap-2"><UserAvatar login={p.owner} size="sm" />{p.owner}</span></Fact>
          <Fact label="Source">{p.upstream_url ? <span className="font-mono text-xs break-all">{p.upstream_url}</span> : "Hosted here"}</Fact>
          <Fact label="Merging">{hostOf(p.upstream_url) ? `Pull requests on ${hostOf(p.upstream_url)!.label} — its reviews and branch protection decide` : `Any session merges into ${p.default_branch} here`}</Fact>
          <Fact label="Default branch"><span className="font-mono text-xs">{p.default_branch}</span></Fact>
          <Fact label="People with access">{d.members.length === 0 ? "Only the owner" : `${d.members.length + 1} — ${[p.owner, ...d.members.map((m) => m.username)].join(", ")}`}</Fact>
          <Fact label="Sessions so far">{d.sessions.length}</Fact>
        </dl>
      </Section>
    </div>
  );
}

function SessionTable({ d, liveOnly = false }: { d: ProjectDetail; liveOnly?: boolean }) {
  const { me } = useAuth();
  const navigate = useNavigate();
  const [ending, setEnding] = useState<ProjectDetail["sessions"][number] | null>(null);
  const [deleting, setDeleting] = useState<ProjectDetail["sessions"][number] | null>(null);
  const live = (x: ProjectDetail["sessions"][number]) => x.state === "running" || x.state === "starting" || x.state === "paused";
  const rows = liveOnly ? d.sessions.filter(live) : d.sessions;
  // Who the server lets end a session: its person, the project's owner, an administrator.
  const mayManage = (x: ProjectDetail["sessions"][number]) => x.username === me?.user.username || d.project.role === "owner" || !!me?.admin;
  const mayEnd = (x: ProjectDetail["sessions"][number]) => live(x) && mayManage(x);
  const mayDelete = (x: ProjectDetail["sessions"][number]) => (x.state === "stopped" || x.state === "failed") && mayManage(x);
  if (rows.length === 0) return <EmptyState title={liveOnly ? "Nobody is working here right now" : "No sessions yet"} description="Start a session to work with the agent on your own branch." />;
  return (
    <>
    <Table>
      <TableHeader>
        <TableRow>
          <TableHead>Who</TableHead>
          <TableHead className="w-full">Branch</TableHead>
          <TableHead>State</TableHead>
          <TableHead className="hidden @xl:table-cell">Started</TableHead>
          <TableHead className="hidden @2xl:table-cell">Ended</TableHead>
          <TableHead><span className="sr-only">Actions</span></TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        {rows.map((x) => {
          const drivable = x.username === me?.user.username && (x.state === "running" || x.state === "starting" || x.state === "paused");
          return (
            <TableRow
              key={x.id}
              {...(drivable
                ? rowActivation(`Open session ${x.id}`, () => navigate(`/sessions/${x.id}`))
                : x.state === "stopped" || x.state === "failed"
                  ? rowActivation(`Read ${x.username}’s session ${x.id}`, () => navigate(`/sessions/${x.id}/transcript`))
                  : {})}
            >
              <TableCell><span className="flex items-center gap-2"><UserAvatar login={x.username} size="sm" />{x.username}</span></TableCell>
              <TableCell className="max-w-0">
                <span className="flex items-center gap-1.5 truncate font-mono text-xs"><GitBranch className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden />{x.branch}</span>
                <EndReason state={x.state} text={x.error} />
              </TableCell>
              <TableCell><StatusBadge status={x.state} /></TableCell>
              <TableCell className="hidden text-muted-foreground @xl:table-cell"><RelativeTime iso={x.created_at} /></TableCell>
              <TableCell className="hidden text-muted-foreground @2xl:table-cell"><RelativeTime iso={x.ended_at ?? ""} /></TableCell>
              <TableCell onClick={(e) => e.stopPropagation()} onKeyDown={(e) => e.stopPropagation()}>
                {(mayEnd(x) || mayDelete(x)) && (
                  <DropdownMenu>
                    <DropdownMenuTrigger render={<Button variant="ghost" size="icon-sm" aria-label={`Actions for ${x.username}’s session ${x.id}`} />}>
                      <MoreHorizontal className="h-4 w-4" />
                    </DropdownMenuTrigger>
                    <DropdownMenuContent align="end" className="w-44">
                      {mayEnd(x) && <DropdownMenuItem variant="destructive" onClick={() => setEnding(x)}>End session…</DropdownMenuItem>}
                      {mayDelete(x) && <DropdownMenuItem variant="destructive" onClick={() => setDeleting(x)}>Delete session…</DropdownMenuItem>}
                    </DropdownMenuContent>
                  </DropdownMenu>
                )}
              </TableCell>
            </TableRow>
          );
        })}
      </TableBody>
    </Table>
    <EndSessionDialog session={ending} projectId={d.project.id} mine={ending?.username === me?.user.username} onClose={() => setEnding(null)} />
    <DeleteSessionDialog session={deleting} projectId={d.project.id} onClose={() => setDeleting(null)} />
    </>
  );
}

function SessionsTab({ d }: { d: ProjectDetail }) {
  return (
    <Section title="Sessions" description="Every session on this project. Only the person who started one can drive it; an ended one opens read-only.">
      <SessionTable d={d} />
    </Section>
  );
}

function FilesTab({ d }: { d: ProjectDetail }) {
  const p = d.project;
  const [params] = useSearchParams();
  const startAt = params.get("path") ?? "";
  const [ref, setRef] = useState(p.default_branch);
  const branches = useQuery({ queryKey: ["branches", p.id], queryFn: () => api.projectBranches(p.id, p.default_branch) });
  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center gap-3">
        <Select value={ref} onValueChange={(v) => setRef(v as string)}>
          <SelectTrigger className="w-72" aria-label="Branch">
            <GitBranch className="h-3.5 w-3.5 text-muted-foreground" aria-hidden />
            <SelectValue>{(v) => <span className="font-mono text-xs">{v ?? p.default_branch}</span>}</SelectValue>
          </SelectTrigger>
          <SelectContent>
            {(branches.data ?? [{ name: p.default_branch, default: true, updated: "" }]).map((b) => (
              <SelectItem key={b.name} value={b.name}><span className="font-mono text-xs">{b.name}</span>{b.default && <span className="ml-2 text-xs text-muted-foreground">default</span>}</SelectItem>
            ))}
          </SelectContent>
        </Select>
        <span className="text-sm text-muted-foreground">Read-only. Files change through a session, and reach {p.default_branch} by a merge.</span>
        <a href={api.projectArchiveURL(p.id, ref)} download className={buttonVariants({ variant: "outline", size: "sm", className: "ml-auto" })}>
          <Download className="h-3.5 w-3.5" aria-hidden /> Download zip
        </a>
      </div>
      <FileBrowser
        key={`${ref}:${startAt}`}
        initialPath={startAt}
        source={{
          key: ["project-files", p.id, ref],
          list: (path) => api.projectTree(p.id, ref, path),
          read: (path) => api.projectBlob(p.id, ref, path),
        }}
      />
    </div>
  );
}

function UsageTab({ d }: { d: ProjectDetail }) {
  return <SpendExplorer scope={{ kind: "project", id: d.project.id }} splits={["person", "model"]} noun="this project’s" />;
}

/**
 * Whether the draft says what was saved: the server trims and lowercases names,
 * sorts the list and rewrites times, so the two are compared as it keeps them.
 */
function sameMembers(draft: DraftMember[], saved: DraftMember[]): boolean {
  const norm = (xs: DraftMember[]) => xs
    .filter((m) => m.username.trim())
    .map((m) => `${m.username.trim().toLowerCase()}|${m.role}|${m.expires_at ? new Date(m.expires_at).getTime() : ""}`)
    .sort()
    .join("\n");
  return norm(draft) === norm(saved);
}

function AccessTab({ d }: { d: ProjectDetail }) {
  const p = d.project;
  const qc = useQueryClient();
  const { me } = useAuth();
  const extras = useQuery({ queryKey: ["project-extras", p.id], queryFn: () => api.projectExtras(p.id) });
  const groups = useQuery({ queryKey: ["groups"], queryFn: api.groups });
  const canManage = p.role === "owner" || !!me?.admin;
  const [draft, setDraft] = useState<DraftMember[]>(d.members.map((m) => ({ ...m })));
  const [gDraft, setGDraft] = useState<DraftMember[] | null>(null);
  const savedGroups: DraftMember[] = (extras.data?.group_grants ?? []).map((g) => ({ username: g.group_id, role: g.role, expires_at: g.expires_at }));
  const groupRows = gDraft ?? savedGroups;
  const dirty = sameMembers(draft, d.members) === false;
  const gDirty = gDraft !== null && JSON.stringify(gDraft.filter((g) => g.username)) !== JSON.stringify(savedGroups);
  const save = useMutation({
    mutationFn: () => api.putMembers(p.id, draft.filter((m) => m.username.trim())),
    onSuccess: () => {
      toast.success("Saved");
      setDraft((xs) => xs.filter((m) => m.username.trim()));
      qc.invalidateQueries({ queryKey: ["project", p.id] });
      qc.invalidateQueries({ queryKey: ["projects"] });
    },
    onError: (e) => toast.error(`Couldn’t save access: ${(e as Error).message}`),
  });
  const saveGroups = useMutation({
    mutationFn: () => api.setGroupGrants(p.id, (gDraft ?? []).filter((g) => g.username).map((g) => {
      const grp = groups.data?.find((x) => x.id === g.username);
      return { group_id: g.username, name: grp?.name ?? g.username, role: g.role, members: grp?.members.length ?? 0, expires_at: g.expires_at };
    })),
    onSuccess: (x) => { qc.setQueryData(["project-extras", p.id], x); setGDraft(null); toast.success("Saved"); },
    onError: (e) => toast.error(`Couldn’t save group access: ${(e as Error).message}`),
  });
  const owner = extras.data?.owner_group;

  if (!canManage) {
    return (
      <div className="max-w-3xl space-y-6">
        <Section title="People with access" description="Only the owner changes who has access."><AccessList d={d} ownerGroup={owner?.name} /></Section>
        {savedGroups.length > 0 && (
          <Section title="Groups with access">
            <ul className="divide-y divide-border/60">{(extras.data?.group_grants ?? []).map((g) => (
              <li key={g.group_id} className="flex items-center gap-2 px-4 py-2.5 text-sm"><UsersRound className="h-4 w-4 text-muted-foreground" aria-hidden /><span className="flex-1">{g.name} <span className="text-muted-foreground">· {plural(g.members, "person", "people")}</span></span><span className="text-muted-foreground">{g.expires_at ? ` · ${lowerFirst(untilText(g.expires_at)?.text)}` : ""}</span></li>
            ))}</ul>
          </Section>
        )}
      </div>
    );
  }
  return (
    <div className="max-w-3xl space-y-6">
      {p.role !== "owner" && me?.admin && <Notice tone="info">You’re changing this project’s access as an administrator. It’s recorded under Activity.</Notice>}
      <Section
        title="People with access"
        description="Everyone here can start sessions and merge. Give a share an end date when it’s temporary — access, and any live session, ends with it."
      >
        <div className="space-y-4 p-4">
          <div className="flex items-center gap-2 text-sm">
            {owner ? <UsersRound className="h-5 w-5 text-muted-foreground" aria-hidden /> : <UserAvatar login={p.owner} size="sm" />}
            <span className="font-medium">{owner ? owner.name : p.owner}</span>
            <span className="text-muted-foreground">{owner ? "Owner — its managers act as owners" : "Owner"}</span>
          </div>
          <MembersEditor value={draft} onChange={setDraft} disabled={save.isPending} />
          {dirty && (
            <div className="flex justify-end gap-2 border-t border-border/60 pt-4">
              <Button variant="outline" onClick={() => setDraft(d.members.map((m) => ({ ...m })))} disabled={save.isPending}>Discard</Button>
              <Button onClick={() => save.mutate()} disabled={save.isPending}>{save.isPending ? "Saving…" : "Save access"}</Button>
            </div>
          )}
        </div>
      </Section>
      <Section title="Groups with access" description="Everyone in the group has access, including people who join it later. An end date ends it for all of them.">
        <div className="space-y-4 p-4">
          {extras.isLoading ? <Skeleton className="h-10 w-full" /> : (
            <MembersEditor
              value={groupRows}
              onChange={(v) => setGDraft(v)}
              disabled={saveGroups.isPending}
              addLabel="Add group"
              options={(groups.data ?? []).filter((g) => g.id !== owner?.id).map((g) => ({ value: g.id, label: `${g.name} (${g.members.length})` }))}
            />
          )}
          {gDirty && (
            <div className="flex justify-end gap-2 border-t border-border/60 pt-4">
              <Button variant="outline" onClick={() => setGDraft(null)} disabled={saveGroups.isPending}>Discard</Button>
              <Button onClick={() => saveGroups.mutate()} disabled={saveGroups.isPending}>{saveGroups.isPending ? "Saving…" : "Save group access"}</Button>
            </div>
          )}
        </div>
      </Section>
    </div>
  );
}

function AccessList({ d, ownerGroup }: { d: ProjectDetail; ownerGroup?: string }) {
  const p = d.project;
  return (
    <ul className="divide-y divide-border/60">
      <li className="flex items-center gap-2 px-4 py-2.5 text-sm">{ownerGroup ? <UsersRound className="h-5 w-5 text-muted-foreground" aria-hidden /> : <UserAvatar login={p.owner} size="sm" />}<span className="flex-1">{ownerGroup ?? p.owner}</span><span className="text-muted-foreground">Owner</span></li>
      {d.members.map((m) => {
        const until = untilText(m.expires_at);
        return (
          <li key={m.username} className="flex items-center gap-2 px-4 py-2.5 text-sm"><UserAvatar login={m.username} size="sm" /><span className="flex-1">{m.username}</span>
            {until && <span className={cn("text-xs", until.tone ? toneText[until.tone] : "text-muted-foreground")}>{until.text}</span>}
</li>
        );
      })}
    </ul>
  );
}

function SettingsTab({ d }: { d: ProjectDetail }) {
  const p = d.project;
  const [open, setOpen] = useState(false);
  const [typed, setTyped] = useState("");
  const qc = useQueryClient();
  const navigate = useNavigate();
  // Toft apps only where an administrator attached a Toft install.
  const toft = (useQuery({ queryKey: ["toft-installs"], queryFn: api.toftInstalls }).data ?? []).length > 0;
  const del = useMutation({
    mutationFn: () => api.deleteProject(p.id),
    onSuccess: () => {
      toast.success(`Deleted “${p.name}”`);
      qc.invalidateQueries({ queryKey: ["projects"] });
      navigate("/");
    },
    onError: (e) => toast.error(`Couldn’t delete “${p.name}”: ${(e as Error).message}`),
  });
  return (
    <div className="grid items-start gap-10 lg:grid-cols-[minmax(0,48rem)_12rem]">
    {/* Ten sections on one page: the list of them, where the page was empty. */}
    <OnThisPage label="Settings sections" sections={SETTINGS_SECTIONS.filter(([id]) => toft || id !== "toft-apps")} />
    <div className="min-w-0 space-y-6">
      <GeneralSection p={p} />
      <VarsSection p={p} />
      <FetchReposSection p={p} />
      {toft && <ToftAppsSection p={p} />}
      <AgentSpendSection p={p} />
      <TemplateSection p={p} />
      <TransferSection p={p} />
      <ArchiveSection p={p} />
      <Section id="danger" title="Danger zone" className="border-destructive/40">
        <div className="flex flex-wrap items-center justify-between gap-4 p-4">
          <div className="min-w-0">
            <p className="text-sm font-medium">Delete this project</p>
            <p className="max-w-prose text-xs text-muted-foreground">The repository, every branch and every session go, for everyone it is shared with. Live sandboxes are stopped and linked Toft apps unlinked.</p>
          </div>
          <Button variant="destructive" onClick={() => { setTyped(""); setOpen(true); }}>Delete project…</Button>
        </div>
      </Section>
      <Dialog open={open} onOpenChange={(o) => !del.isPending && setOpen(o)}>
        <DialogContent className="sm:max-w-lg">
          <DialogHeader>
            <DialogTitle>Delete “{p.name}”?</DialogTitle>
            <DialogDescription>This can’t be undone. The repository and its history are removed, with every session branch on it. Its sessions stop, and its Toft apps are unlinked here; the apps stay on Toft, and their pages offer Open in Garth until someone unlinks them there.</DialogDescription>
          </DialogHeader>
          <div className="space-y-1.5">
            <p className="text-sm">Type <ConfirmPhrase text={p.name} /> to confirm.</p>
            <Input aria-label="Project name" value={typed} onChange={(e) => setTyped(e.target.value)} autoFocus />
          </div>
          <DialogFooter>
            <Button variant="outline" onClick={() => setOpen(false)} disabled={del.isPending}>Cancel</Button>
            <Button variant="destructive" disabled={typed !== p.name || del.isPending} onClick={() => del.mutate()}>{del.isPending ? "Deleting…" : "Delete project"}</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
    </div>
  );
}

const SETTINGS_SECTIONS = [
  ["general", "General"], ["environment", "Environment"], ["fetch", "Other repositories"], ["toft-apps", "Toft apps"],
  ["agent", "Agent and spending"], ["template", "Sandbox template"], ["ownership", "Ownership"], ["archive", "Archive"], ["danger", "Danger zone"],
] as const;

function TemplateSection({ p }: { p: ProjectDetail["project"] }) {
  const qc = useQueryClient();
  const extras = useQuery({ queryKey: ["project-extras", p.id], queryFn: () => api.projectExtras(p.id) });
  const templates = useQuery({ queryKey: ["templates"], queryFn: api.templates });
  const usable = (templates.data ?? []).filter((t) => t.status === "ready");
  const current = templates.data?.find((t) => t.id === extras.data?.template_id);
  const set = useMutation({
    mutationFn: (t: string) => api.setProjectTemplate(p.id, t),
    onSuccess: (x) => { qc.setQueryData(["project-extras", p.id], x); toast.success(`New sessions start on “${templates.data?.find((t) => t.id === x.template_id)?.name}”`); },
    onError: (e) => toast.error(`Couldn’t change the template: ${(e as Error).message}`),
  });
  return (
    <Section id="template" title="Sandbox template" description="The image every new session on this project starts from. Sessions already running keep theirs.">
      <div className="space-y-3 p-4">
        {!extras.data || !templates.data ? <Skeleton className="h-9 w-72" /> : (
          <Select value={extras.data.template_id} onValueChange={(v) => set.mutate(v as string)} disabled={set.isPending}>
            <SelectTrigger className="w-full sm:w-80" aria-label="Sandbox template"><SelectValue>{(v) => templates.data?.find((t) => t.id === v)?.name ?? "Choose…"}</SelectValue></SelectTrigger>
            <SelectContent>{usable.map((t) => <SelectItem key={t.id} value={t.id}>{t.name}{t.is_default ? " (default)" : ""}</SelectItem>)}</SelectContent>
          </Select>
        )}
        {current && (
          <div className="text-xs text-muted-foreground">
            {current.description && <p>{current.description}</p>}
            <p className="mt-1"><span className="font-mono">{current.image}</span>{facts(current.cpu, current.memory, current.disk) && ` · ${facts(current.cpu, current.memory, current.disk)}`}</p>
          </div>
        )}
      </div>
    </Section>
  );
}

function TransferSection({ p }: { p: ProjectDetail["project"] }) {
  const qc = useQueryClient();
  const extras = useQuery({ queryKey: ["project-extras", p.id], queryFn: () => api.projectExtras(p.id) });
  const groups = useQuery({ queryKey: ["groups"], queryFn: api.groups });
  const [to, setTo] = useState<string | null>(null);
  const [open, setOpen] = useState(false);
  const [typed, setTyped] = useState("");
  // Only to a group you manage (an administrator: any group), so nobody is handed a project they didn't ask for.
  const { me } = useAuth();
  const eligible = (groups.data ?? []).filter((g) => g.my_role === "manager" || me?.admin);
  const target = eligible.find((g) => g.id === to);
  const owner = extras.data?.owner_group;
  const transfer = useMutation({
    mutationFn: () => api.transferProject(p.id, p.name, to!),
    onSuccess: (x) => {
      qc.setQueryData(["project-extras", p.id], x);
      qc.invalidateQueries({ queryKey: ["groups"] });
      qc.invalidateQueries({ queryKey: ["projects"] });
      toast.success(`“${p.name}” now belongs to “${target?.name}”`);
      setOpen(false);
    },
    onError: (e) => toast.error(`Couldn’t transfer “${p.name}”: ${(e as Error).message}`),
  });
  return (
    <Section id="ownership" title="Ownership" description="A group-owned project outlives any one person: the group’s managers act as its owners.">
      <div className="flex flex-wrap items-end gap-3 p-4">
        <div className="min-w-0 flex-1 space-y-1">
          <p className="text-xs text-muted-foreground">Owned by</p>
          <p className="flex items-center gap-2 text-sm font-medium">{owner ? <><UsersRound className="h-4 w-4 text-muted-foreground" aria-hidden />{owner.name}</> : <><UserAvatar login={p.owner} size="xs" />{p.owner}</>}</p>
        </div>
        <Select value={to} onValueChange={(v) => setTo(v as string)}>
          <SelectTrigger className="w-60" aria-label="Group to transfer to"><SelectValue>{(v) => (v ? eligible.find((g) => g.id === v)?.name : "Choose a group…")}</SelectValue></SelectTrigger>
          <SelectContent>{eligible.filter((g) => g.id !== owner?.id).map((g) => <SelectItem key={g.id} value={g.id}>{g.name} ({g.members.length})</SelectItem>)}</SelectContent>
        </Select>
        <Button variant="outline" disabled={!to} onClick={() => { setTyped(""); setOpen(true); }}>Transfer…</Button>
      </div>
      <p className="border-t border-border/60 px-4 py-2.5 text-xs text-muted-foreground">You can transfer to a group you manage. To hand it to another group, ask one of its managers to make you a manager first.</p>
      <Dialog open={open} onOpenChange={(o) => !transfer.isPending && setOpen(o)}>
        <DialogContent className="sm:max-w-lg">
          <DialogHeader>
            <DialogTitle>Transfer “{p.name}” to “{target?.name}”?</DialogTitle>
            <DialogDescription>
              The group’s {target?.members.filter((m) => m.role === "manager").length} manager(s) become its owners: they change access, transfer and delete it.
              {owner ? ` “${owner.name}” no longer owns it.` : ` You keep access; you can’t take ownership back yourself.`} Sessions and branches are unchanged.
            </DialogDescription>
          </DialogHeader>
          <div className="space-y-1.5">
            <p className="text-sm">Type <ConfirmPhrase text={p.name} /> to confirm.</p>
            <Input aria-label="Project name" value={typed} onChange={(e) => setTyped(e.target.value)} autoFocus />
          </div>
          <DialogFooter>
            <Button variant="outline" onClick={() => setOpen(false)} disabled={transfer.isPending}>Cancel</Button>
            <Button disabled={typed !== p.name || transfer.isPending} onClick={() => transfer.mutate()}>{transfer.isPending ? "Transferring…" : "Transfer project"}</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </Section>
  );
}

/** Archive: kept and readable, no new sessions, out of everyone's project list. */
function ArchiveSection({ p }: { p: ProjectDetail["project"] }) {
  const qc = useQueryClient();
  const set = useMutation({
    mutationFn: (on: boolean) => api.archiveProject(p.id, on),
    onSuccess: (_x, on) => {
      qc.invalidateQueries({ queryKey: ["project", p.id] });
      qc.invalidateQueries({ queryKey: ["projects"] });
      toast.success(on ? `Archived “${p.name}”` : `“${p.name}” is back`, { description: on ? "It’s under Archived on the projects page." : undefined });
    },
    onError: (e) => toast.error(`Couldn’t change it: ${(e as Error).message}`),
  });
  return (
    <Section id="archive" title={p.archived_at ? "Archived" : "Archive"}>
      <div className="flex flex-wrap items-center justify-between gap-4 p-4">
        <p className="min-w-0 max-w-prose text-xs text-muted-foreground">
          {p.archived_at
            ? "Everyone with access can still read it and its branches. Nobody can start a session until it’s unarchived."
            : "Put it away when nobody is working on it: it stays readable, leaves everyone’s project list, and takes no new sessions. Undo it any time."}
        </p>
        <Button variant="outline" disabled={set.isPending} onClick={() => set.mutate(!p.archived_at)}>
          {set.isPending ? "Saving…" : p.archived_at ? "Unarchive" : "Archive project"}
        </Button>
      </div>
    </Section>
  );
}
