import { useEffect, useRef, useState } from "react";
import { Checkbox } from "@/components/ui/checkbox";
import { useNavigate, useSearchParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { FolderGit2, Lock, Plus, Upload, Users, UsersRound } from "lucide-react";
import { formatBytes } from "@/lib/bytes";

import { PageHeader } from "@/components/page-header";
import { TableCard } from "@/components/table-card";
import { FilterBar } from "@/components/filter-bar";
import { SearchInput } from "@/components/search-input";
import { EmptyState } from "@/components/empty-state";
import { QueryError } from "@/components/query-error";
import { UserAvatar } from "@/components/user-avatar";
import { MembersEditor, type DraftMember } from "@/components/members-editor";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Dialog, DialogBody, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Skeleton } from "@/components/ui/skeleton";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { FieldError, FieldHelp } from "@/components/field-help";
import { api } from "@/lib/api";
import { useAuth } from "@/hooks/use-auth";
import { rowActivation } from "@/lib/row-activation";
import type { AdminProject, Project } from "@/lib/types";
import { fieldErrorId } from "@/lib/utils";
import { sourceRefusal } from "@/lib/sources";
import { lowerFirst, untilText } from "@/lib/share";
import { toneSurface } from "@/lib/tone";
import { cn } from "@/lib/utils";
import { FavoriteButton } from "@/components/favorite-button";
import { RelativeTime } from "@/components/relative-time";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";

type Tab = "own" | "group" | "direct" | "all";
const TAB_NOUN: Record<Tab, string> = { own: "projects of yours", group: "group projects", direct: "projects shared with you", all: "projects" };
const TAB_LABEL: Record<Tab, string> = { own: "Yours", group: "Your groups", direct: "Shared with you", all: "All projects" };
/** The filter is this list's; the strip above (Favorites or Recently opened) is a shortcut and stays put. */
const filterScope = (strip: string | null) => strip ? `The filter applies to this list; ${strip} above isn’t filtered.` : undefined;

export function ProjectsPage() {
  const navigate = useNavigate();
  const [tabPick, setTab] = useState<Tab | null>(null);
  const [groupPick, setGroupPick] = useState<string>("all");
  const [q, setQ] = useState("");
  const [creating, setCreating] = useState(false);
  // ?new=1 (the command palette's "New project…") opens the dialog once.
  const [params, setParams] = useSearchParams();
  useEffect(() => {
    if (params.get("new") === "1") { setCreating(true); setParams({}, { replace: true }); }
  }, [params, setParams]);
  const projects = useQuery({ queryKey: ["projects"], queryFn: api.listProjects });
  // Administrators also get every project, whoever has it; they open as viewers.
  const isAdmin = !!useAuth().me?.admin;
  const every = useQuery({ queryKey: ["admin-projects"], queryFn: api.adminProjects, enabled: isAdmin, refetchInterval: 10_000 });

  const [showArchived, setShowArchived] = useState(false);
  const everything = projects.data ?? [];
  const allSearched = (every.data ?? []).filter((p) => !p.archived_at === !showArchived)
    .filter((p) => !q || `${p.name} ${p.owner} ${p.source}`.toLowerCase().includes(q.toLowerCase()))
    .sort((a, b) => (b.last_activity ?? "").localeCompare(a.last_activity ?? "") || a.name.localeCompare(b.name));
  const rows = everything.filter((p) => !p.archived_at === !showArchived);
  const searched = rows.filter((p) => !q || (p.name + " " + p.owner + " " + (p.upstream_url ?? "") + " " + (p.via?.group ?? "")).toLowerCase().includes(q.toLowerCase()));
  const by = (k: Tab) => searched.filter((p) => (p.via?.kind ?? (p.role === "owner" ? "own" : "direct")) === k);
  const groupsHere = [...new Set(by("group").map((p) => p.via?.group ?? ""))].filter(Boolean).sort();
  // Until somebody picks, open on the first tab with something in it.
  // An administrator with nothing of their own opens on everyone's.
  const tab: Tab = tabPick ?? ((["own", "group", "direct"] as Tab[]).find((k) => by(k).length) ?? (isAdmin ? "all" : "own"));
  const count = (k: Tab) => (k === "all" ? allSearched.length : by(k).length);
  const shown = by(tab).filter((p) => tab !== "group" || groupPick === "all" || p.via?.group === groupPick)
    .sort((a, b) => (b.last_opened ?? "").localeCompare(a.last_opened ?? "") || a.name.localeCompare(b.name));
  const favorites = rows.filter((p) => p.favorite);
  const recent = [...rows].filter((p) => p.last_opened).sort((a, b) => (b.last_opened ?? "").localeCompare(a.last_opened ?? "")).slice(0, 4);
  // Recents repeat the list below until the list is long enough to scroll.
  const strip = favorites.length ? favorites : rows.length > 8 ? recent : [];
  const stripName = strip.length ? (favorites.length ? "Favorites" : "Recently opened") : null;
  const kinds = (["own", "group", "direct"] as Tab[]).filter((k) => rows.some((p) => (p.via?.kind ?? (p.role === "owner" ? "own" : "direct")) === k));
  const tabs: Tab[] = isAdmin ? [...kinds, "all"] : kinds;
  const archivedCount = (tab === "all" ? every.data ?? [] : everything).filter((p) => p.archived_at).length;
  const list = tab === "all" ? every : projects;

  return (
    <div>
      <PageHeader
        title="Projects"
        description="Each session runs the agent in its own sandbox, on its own branch."
        actions={<Button data-page-action="create" onClick={() => setCreating(true)}><Plus className="h-4 w-4" /> New project…</Button>}
      />

      {!projects.isLoading && strip.length > 0 && (
        <div className="mb-8">
          <h2 className="mb-3 text-sm font-semibold">{favorites.length ? "Favorites" : "Recently opened"}{!favorites.length && <span className="ml-2 font-normal text-muted-foreground">Star a project to keep it here</span>}</h2>
          <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
            {strip.map((p) => (
              <div key={p.id} role="link" tabIndex={0} onClick={() => navigate(`/projects/${p.id}`)} onKeyDown={(e) => { if (e.key === "Enter") navigate(`/projects/${p.id}`); }}
                className="group flex cursor-pointer flex-col rounded-lg border border-border/60 bg-card p-3 shadow-sm transition-colors hover:border-border focus-visible:outline-2 focus-visible:outline-ring">
                <div className="flex items-start gap-2">
                  <span className="min-w-0 flex-1 truncate font-medium">{p.name}</span>
                  <div className="-mt-1 -mr-1"><FavoriteButton id={p.id} name={p.name} on={!!p.favorite} /></div>
                </div>
                <p className="mt-1 truncate text-xs text-muted-foreground"><ViaText p={p} /></p>
                <p className="mt-2 text-xs text-muted-foreground">{p.last_opened ? <>Opened <RelativeTime iso={p.last_opened} /></> : "Not opened yet"}</p>
              </div>
            ))}
          </div>
        </div>
      )}

      <div className="mb-4 flex flex-wrap items-end justify-between gap-3">
        {/* One kind of project needs no tabs to choose between. */}
        {tabs.length > 1 || isAdmin ? (
          <FilterBar
            label="How you have them"
            value={tab}
            onChange={(v) => { setTab(v as Tab); setGroupPick("all"); }}
            options={tabs.map((k) => ({ label: `${TAB_LABEL[k]} (${count(k)})`, value: k }))}
          />
        ) : <span />}
        <div className="flex w-full flex-wrap items-center gap-2 sm:w-auto">
          {tab === "group" && groupsHere.length > 1 && (
            <Select value={groupPick} onValueChange={(v) => setGroupPick(v as string)}>
              <SelectTrigger className="w-44" aria-label="Group"><SelectValue>{(v) => (v === "all" || !v ? "Every group" : (v as string))}</SelectValue></SelectTrigger>
              <SelectContent>
                <SelectItem value="all">Every group</SelectItem>
                {groupsHere.map((g) => <SelectItem key={g} value={g}>{g}</SelectItem>)}
              </SelectContent>
            </Select>
          )}
          <SearchInput placeholder="Filter projects…" value={q} onChange={setQ} className="w-full sm:w-64" aria-label="Filter projects" />
          {(archivedCount > 0 || showArchived) && (
            <Button variant="ghost" size="sm" aria-pressed={showArchived} onClick={() => setShowArchived((v) => !v)}>
              {showArchived ? "Back to active projects" : `Archived (${archivedCount})`}
            </Button>
          )}
        </div>
      </div>

      <TableCard>
        {list.isLoading ? (
          <div className="space-y-3 p-4">{[0, 1, 2].map((i) => <Skeleton key={i} className="h-10 w-full" />)}</div>
        ) : list.error ? (
          <div className="p-4"><QueryError title="The project list could not be read" error={list.error} fallback="Sign in again to see your projects." onRetry={() => list.refetch()} /></div>
        ) : tab === "all" ? (
          allSearched.length === 0 ? (
            <EmptyState size="inline" title={q ? `No projects match “${q}”` : showArchived ? "No archived projects" : "No projects yet"} description={q ? filterScope(stripName) : undefined}
              action={q ? <Button variant="outline" size="sm" onClick={() => setQ("")}>Clear the filter</Button> : undefined} />
          ) : <AllProjectsTable rows={allSearched} />
        ) : rows.length === 0 ? (
          <EmptyState
            icon={<FolderGit2 className="h-8 w-8" />}
            title="No projects yet"
            description="Create one to start a session with the agent, or ask a teammate to share theirs with you."
          />
        ) : shown.length === 0 ? (
          <EmptyState
            size="inline"
            title={q ? `No ${TAB_NOUN[tab]} match “${q}”` : tab === "own" ? "You don’t own a project yet" : tab === "group" ? "None of your groups has a project yet" : "Nobody has shared a project with you"}
            description={q ? filterScope(stripName) : undefined}
            action={q ? (
              <div className="flex flex-wrap justify-center gap-2">
                {tabs.filter((k) => k !== tab && count(k) > 0).map((k) => (
                  <Button key={k} size="sm" onClick={() => setTab(k)}>Show {count(k)} in {TAB_LABEL[k]}</Button>
                ))}
                <Button variant="outline" size="sm" onClick={() => setQ("")}>Clear the filter</Button>
              </div>
            ) : undefined}
          />
        ) : (
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead className="w-10"><span className="sr-only">Favorite</span></TableHead>
                <TableHead className="w-full">Project</TableHead>
                <TableHead className="hidden @xl:table-cell">{tab === "own" ? "Access" : tab === "group" ? "Group" : "Shared by"}</TableHead>
                <TableHead className="hidden @2xl:table-cell">Opened</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {shown.map((p) => {
                const until = untilText(p.via?.expires_at);
                return (
                  <TableRow key={p.id} {...rowActivation(`Open ${p.name}`, () => navigate(`/projects/${p.id}`))}>
                    <TableCell className="pr-0"><FavoriteButton id={p.id} name={p.name} on={!!p.favorite} /></TableCell>
                    <TableCell className="max-w-0">
                      <div className="flex items-center gap-2">
                        <span className="truncate font-medium">{p.name}</span>
                        {until && <span className={cn("shrink-0 rounded-full border px-1.5 text-2xs", until.tone ? toneSurface[until.tone] : "border-border text-muted-foreground")}>{until.text}</span>}
                      </div>
                      <div className="truncate text-xs text-muted-foreground">{p.upstream_url ? <span className="font-mono">{p.upstream_url}</span> : <>Hosted here · <span className="font-mono">{p.default_branch}</span></>}</div>
                    </TableCell>
                    <TableCell className="hidden @xl:table-cell">
                      {tab === "own" ? (
                        p.shared ? <Badge variant="secondary"><Users className="h-3 w-3" /> Shared</Badge> : <Badge variant="outline"><Lock className="h-3 w-3" /> Private</Badge>
                      ) : tab === "group" ? (
                        <span className="flex items-center gap-1.5"><UsersRound className="h-3.5 w-3.5 text-muted-foreground" aria-hidden />{p.via?.group}{p.owner === p.via?.group && <span className="text-xs text-muted-foreground">owns it</span>}</span>
                      ) : (
                        <span className="flex items-center gap-2"><UserAvatar login={p.via?.shared_by} size="xs" />{p.via?.shared_by}</span>
                      )}
                    </TableCell>
                    <TableCell className="hidden text-muted-foreground @2xl:table-cell">{p.last_opened ? <RelativeTime iso={p.last_opened} /> : "Never"}</TableCell>
                  </TableRow>
                );
              })}
            </TableBody>
          </Table>
        )}
      </TableCard>

      <NewProjectDialog open={creating} onOpenChange={setCreating} />
    </div>
  );
}

/** Every project, for administrators: they open any of them as a viewer. */
function AllProjectsTable({ rows }: { rows: AdminProject[] }) {
  const navigate = useNavigate();
  return (
    <Table>
      <TableHeader>
        <TableRow>
          <TableHead className="w-full">Project</TableHead>
          <TableHead className="hidden @xl:table-cell">Owner</TableHead>
          <TableHead className="hidden @2xl:table-cell">Last session</TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        {rows.map((p) => (
          <TableRow key={p.id} {...rowActivation(`Open ${p.name}`, () => navigate(`/projects/${p.id}`))}>
            <TableCell className="max-w-0">
              <div className="flex items-center gap-2">
                <span className="truncate font-medium">{p.name}</span>
                {!p.shared && <Badge variant="outline"><Lock className="h-3 w-3" /> Private</Badge>}
              </div>
              <div className="truncate font-mono text-xs text-muted-foreground">{p.source}</div>
            </TableCell>
            <TableCell className="hidden @xl:table-cell">
              {p.owner_kind === "group"
                ? <span className="flex items-center gap-1.5"><UsersRound className="h-3.5 w-3.5 text-muted-foreground" aria-hidden />{p.owner}</span>
                : <span className="flex items-center gap-2"><UserAvatar login={p.owner} size="xs" />{p.owner}</span>}
            </TableCell>
            <TableCell className="hidden text-muted-foreground @2xl:table-cell">{p.last_activity ? <RelativeTime iso={p.last_activity} /> : "Never"}</TableCell>
          </TableRow>
        ))}
      </TableBody>
    </Table>
  );
}

function ViaText({ p }: { p: Project }) {
  const v = p.via;
  if (!v || v.kind === "own") return <>Yours · {p.shared ? "shared" : "private"}</>;
  if (v.kind === "group") return <>{v.group}{p.owner === v.group ? " owns it" : " has access"}</>;
  const until = untilText(v.expires_at);
  return <>Shared by {v.shared_by}{until ? ` · ${lowerFirst(until.text)}` : ""}</>;
}

type Source = "empty" | "template" | "git" | "zip";

function NewProjectDialog({ open, onOpenChange }: { open: boolean; onOpenChange: (o: boolean) => void }) {
  const qc = useQueryClient();
  const navigate = useNavigate();
  const [name, setName] = useState("");
  const [upstream, setUpstream] = useState("");
  const [starter, setStarter] = useState("");
  const [zip, setZip] = useState<File | null>(null);
  const [source, setSource] = useState<Source>("empty");
  const [dragging, setDragging] = useState(false);
  const zipInput = useRef<HTMLInputElement>(null);
  const [startNow, setStartNow] = useState(true);
  const starters = useQuery({ queryKey: ["starters"], queryFn: api.starters, enabled: open });
  const [members, setMembers] = useState<DraftMember[]>([]);
  const [error, setError] = useState("");
  const sources = useQuery({ queryKey: ["source-policy"], queryFn: api.sourcePolicy, enabled: open });
  const importing = sources.data?.mode !== "off";
  // Only the chosen source's fields count, so switching away and back loses nothing typed.
  const url = source === "git" ? upstream.trim() : "";
  const file = source === "zip" ? zip : null;
  const refused = source === "git" ? sourceRefusal(sources.data, upstream) : "";
  const SOURCES: { id: Source; label: string; about: string }[] = [
    { id: "empty", label: "Empty", about: "AGENTS.md, memory/ and .pi/skills/" },
    ...((starters.data ?? []).length ? [{ id: "template" as const, label: "Template", about: "A working app that deploys to Toft" }] : []),
    ...(importing ? [{ id: "git" as const, label: "Import from git", about: "Cloned once into a copy here" }, { id: "zip" as const, label: "Upload a zip", about: "Its files become the first commit" }] : []),
  ];

  const create = useMutation({
    mutationFn: async () => {
      const shares = members.filter((m) => m.username.trim()).map((m) => ({ username: m.username.trim(), role: m.role }));
      const p = file
        ? await api.createProjectFromZip({ name: name.trim(), members: shares }, file)
        : await api.createProject({
            name: name.trim(),
            upstream_url: url || undefined,
            starter: source === "template" ? starter || undefined : undefined,
            members: shares,
          });
      // Straight into a session: the project is only ever made to work on.
      const x = startNow ? await api.startSession(p.id).catch(() => null) : null;
      return { p, x };
    },
    onSuccess: ({ p, x }) => {
      toast.success(`Created “${p.name}”`, { description: startNow && !x ? "The session couldn’t start; start one from the project." : undefined });
      qc.invalidateQueries({ queryKey: ["projects"] });
      onOpenChange(false);
      navigate(x ? `/sessions/${x.id}` : `/projects/${p.id}`);
    },
    onError: (e) => setError((e as Error).message),
  });

  return (
    <Dialog open={open} onOpenChange={(o) => { if (!create.isPending) onOpenChange(o); }}>
      <DialogContent scrollable className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>New project</DialogTitle>
          <DialogDescription>A git repository hosted here, with the team’s memory and skills inside it.</DialogDescription>
        </DialogHeader>
        <DialogBody>
          <form id="new-project" className="space-y-5" onSubmit={(e) => { e.preventDefault(); setError(""); create.mutate(); }}>
            <div className="space-y-1.5">
              <Label htmlFor="np-name">Name</Label>
              <Input id="np-name" autoFocus value={name} onChange={(e) => setName(e.target.value)} maxLength={80} aria-invalid={!!error} aria-describedby={error ? fieldErrorId("np-name") : undefined} />
              <FieldError field="np-name">{error || undefined}</FieldError>
            </div>
            <div className="space-y-1.5">
              <Label id="np-source">Start from</Label>
              {/* One source at a time: the three optional fields this replaces
                  were mutually exclusive but looked combinable. */}
              <div role="group" aria-labelledby="np-source" className="grid grid-cols-2 gap-2">
                {SOURCES.map((o) => (
                  <button
                    key={o.id}
                    type="button"
                    aria-pressed={source === o.id}
                    onClick={() => setSource(o.id)}
                    className={`rounded-md border px-3 py-2 text-left text-sm ${source === o.id ? "border-primary bg-primary/5" : "border-border/60 hover:bg-muted/50"}`}
                  >
                    <span className="block font-medium">{o.label}</span>
                    <span className="block text-xs text-muted-foreground">{o.about}</span>
                  </button>
                ))}
              </div>
              {sources.data?.mode === "off" && <FieldHelp>Importing is turned off here.</FieldHelp>}
            </div>
            {source === "template" && (
              <div className="space-y-1.5">
                <Label id="np-template">Template</Label>
                <div role="group" aria-labelledby="np-template" className="grid gap-2 sm:grid-cols-2">
                  {(starters.data ?? []).map((t) => (
                    <button
                      key={t.id}
                      type="button"
                      aria-pressed={starter === t.id}
                      onClick={() => setStarter(t.id)}
                      className={`rounded-md border px-3 py-2 text-left text-sm ${starter === t.id ? "border-primary bg-primary/5" : "border-border/60 hover:bg-muted/50"}`}
                    >
                      <span className="block font-medium">{t.label}</span>
                      <span className="block text-xs text-muted-foreground">{t.about}</span>
                    </button>
                  ))}
                </div>
                <FieldHelp>A working app with a toft.toml: deploy it to Toft as it is, then change it.</FieldHelp>
              </div>
            )}
            {source === "git" && (
              <div className="space-y-1.5">
                <Label htmlFor="np-upstream">Repository URL</Label>
                <Input id="np-upstream" value={upstream} onChange={(e) => setUpstream(e.target.value)} placeholder="https://github.com/org/repo.git" className="font-mono md:text-xs" aria-invalid={!!refused} aria-describedby={refused ? fieldErrorId("np-upstream") : "np-upstream-help"} />
                {refused ? <FieldError field="np-upstream">{refused}</FieldError> : (
                  <FieldHelp id="np-upstream-help">
                    {sources.data?.mode === "listed" ? `Allowed from ${sources.data.patterns.join(", ")}.` : "Cloned once; sessions work on the copy here."}
                  </FieldHelp>
                )}
              </div>
            )}
            {source === "zip" && (
              <div className="space-y-1.5">
                <Label htmlFor="np-zip">Archive</Label>
                <label
                  htmlFor="np-zip"
                  onDragOver={(e) => { e.preventDefault(); setDragging(true); }}
                  onDragLeave={() => setDragging(false)}
                  onDrop={(e) => { e.preventDefault(); setDragging(false); const f = e.dataTransfer.files?.[0]; if (f) setZip(f); }}
                  className={`flex cursor-pointer flex-col items-center gap-1 rounded-md border border-dashed px-4 py-6 text-center text-sm focus-within:ring-2 focus-within:ring-ring ${dragging ? "border-primary bg-primary/5" : "border-border hover:bg-muted/50"}`}
                >
                  <Upload className="h-5 w-5 text-muted-foreground" aria-hidden />
                  {zip ? <span className="font-medium break-all">{zip.name}</span> : <span><span className="font-medium text-primary">Choose a .zip</span> or drop it here</span>}
                  <span className="text-xs text-muted-foreground">{zip ? formatBytes(zip.size) : "Up to 256 MB"}</span>
                  <input id="np-zip" ref={zipInput} type="file" accept=".zip,application/zip" className="sr-only" onChange={(e) => setZip(e.target.files?.[0] ?? null)} aria-describedby="np-zip-help" />
                </label>
                <FieldHelp id="np-zip-help">A single top folder and any .git/ are left out.</FieldHelp>
              </div>
            )}
            <div className="space-y-1.5">
              <Label>Share with</Label>
              <MembersEditor value={members} onChange={setMembers} />
              <FieldHelp>{members.some((m) => m.username.trim()) ? "They can start sessions and merge, like you. Add an end date for a temporary share." : "Nobody yet — the project is private to you."}</FieldHelp>
            </div>
            <div className="flex items-center gap-2">
              <Checkbox id="np-start" checked={startNow} onCheckedChange={(v) => setStartNow(!!v)} />
              <Label htmlFor="np-start" className="font-normal">Start a session on it now</Label>
            </div>
          </form>
        </DialogBody>
        <DialogFooter>
          <Button variant="outline" onClick={() => onOpenChange(false)} disabled={create.isPending}>Cancel</Button>
          <Button type="submit" form="new-project" disabled={create.isPending || !name.trim() || !!refused || (source === "git" && !url) || (source === "zip" && !file) || (source === "template" && !starter)}>
            {create.isPending ? (url || file ? "Importing…" : "Creating…") : startNow ? "Create and start a session" : "Create project"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

