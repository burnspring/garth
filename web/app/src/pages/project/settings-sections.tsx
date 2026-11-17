import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { KeyRound, MoreHorizontal, Plus, X } from "lucide-react";

import { Section } from "@/components/section";
import { FieldRow } from "@/components/field-row";
import { EmptyState } from "@/components/empty-state";
import { RelativeTime } from "@/components/relative-time";
import { Notice } from "@/components/notice";
import { StatusBadge } from "@/components/status-badge";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { Skeleton } from "@/components/ui/skeleton";
import {
  Dialog, DialogBody, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from "@/components/ui/dialog";
import {
  DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { api } from "@/lib/api";
import { modelLabel, money } from "@/lib/format";
import type { Project, ProjectSettings, ProjectVar } from "@/lib/types";
import { SaveBar } from "@/components/save-bar";

function useSettings(p: Project) {
  return useQuery({
    queryKey: ["project-settings", p.id],
    queryFn: () => api.projectSettings(p.id, { name: p.name, default_branch: p.default_branch }),
  });
}

function useSaveSettings(p: Project) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (patch: Partial<Omit<ProjectSettings, "vars">>) => api.saveProjectSettings(p.id, patch),
    onSuccess: (s) => {
      qc.setQueryData(["project-settings", p.id], s);
      qc.invalidateQueries({ queryKey: ["projects"] });
      toast.success("Saved");
    },
    onError: (e) => toast.error(`Couldn’t save: ${(e as Error).message}`),
  });
}

/** Name, description and default branch. Numbers and words save together; nothing here touches the repository's history. */
export function GeneralSection({ p }: { p: Project }) {
  const q = useSettings(p);
  const branches = useQuery({ queryKey: ["branches", p.id], queryFn: () => api.projectBranches(p.id, p.default_branch) });
  const save = useSaveSettings(p);
  const [draft, setDraft] = useState<{ name: string; description: string; default_branch: string } | null>(null);
  if (q.isLoading || !q.data) return <Skeleton className="h-48 w-full" />;
  const s = q.data;
  const d = draft ?? { name: s.name, description: s.description, default_branch: s.default_branch };
  const dirty = d.name !== s.name || d.description !== s.description || d.default_branch !== s.default_branch;
  const fromHost = !!p.upstream_url;
  const sessionBranches = (branches.data ?? []).filter((b) => !b.name.startsWith("session/"));
  return (
    <Section id="general" title="General">
      <div className="divide-y divide-border/60 px-4 [&>*]:py-3.5">
        <FieldRow htmlFor="ps-name" label="Name" help="Shown on the project list and in every session. The address keeps its id, so links still work.">
          <Input id="ps-name" value={d.name} onChange={(e) => setDraft({ ...d, name: e.target.value })} />
        </FieldRow>
        <FieldRow htmlFor="ps-desc" label="Description" help="One or two lines for the project list. The agent reads AGENTS.md, not this.">
          <Textarea id="ps-desc" rows={2} value={d.description} onChange={(e) => setDraft({ ...d, description: e.target.value })} />
        </FieldRow>
        <FieldRow htmlFor="ps-owner-merges" label="Protect instructions" help="When on, only the owner merges a branch that changes AGENTS.md, memory/ or .pi/.">
          <Switch id="ps-owner-merges" checked={s.owner_merges_instructions} disabled={save.isPending} onCheckedChange={(on) => save.mutate({ owner_merges_instructions: on })} />
        </FieldRow>
        <FieldRow
          htmlFor="ps-branch"
          label="Default branch"
          help={fromHost ? "Set on the git host for a project from one; this follows it." : "New sessions branch from it and merges land on it. Running sessions keep their base."}
        >
          <Select value={d.default_branch} disabled={fromHost} onValueChange={(v) => setDraft({ ...d, default_branch: v as string })}>
            <SelectTrigger id="ps-branch" className="w-full"><SelectValue>{(v) => <span className="font-mono text-xs">{v ?? s.default_branch}</span>}</SelectValue></SelectTrigger>
            <SelectContent>
              {(sessionBranches.length ? sessionBranches : [{ name: s.default_branch }]).map((b) => <SelectItem key={b.name} value={b.name}><span className="font-mono text-xs">{b.name}</span></SelectItem>)}
            </SelectContent>
          </Select>
        </FieldRow>
      </div>
      <SaveBar dirty={dirty} pending={save.isPending} invalid={!d.name.trim()} onDiscard={() => setDraft(null)}
        onSave={() => save.mutate(d, { onSuccess: () => setDraft(null) })} />
    </Section>
  );
}

/** The model new sessions use, and the project's own spending limits. */
export function AgentSpendSection({ p }: { p: Project }) {
  const q = useSettings(p);
  const models = useQuery({ queryKey: ["models"], queryFn: api.models });
  const policies = useQuery({ queryKey: ["admin-policies"], queryFn: api.adminPolicies });
  const save = useSaveSettings(p);
  const [month, setMonth] = useState<string | null>(null);
  const [day, setDay] = useState<string | null>(null);
  if (q.isLoading || !q.data) return <Skeleton className="h-48 w-full" />;
  const s = q.data;
  const m = month ?? (s.monthly_budget?.toString() ?? "");
  const dd = day ?? (s.daily_budget?.toString() ?? "");
  const bad = (v: string) => v.trim() !== "" && !(Number(v) > 0);
  const dirty = m !== (s.monthly_budget?.toString() ?? "") || dd !== (s.daily_budget?.toString() ?? "");
  const block = policies.data?.on_budget_exceeded === "block";
  const offered = (models.data ?? []).filter((x) => x.enabled);
  return (
    <Section id="agent" title="Agent and spending" description="These apply to everyone’s sessions on this project, on top of their own budgets.">
      <div className="divide-y divide-border/60 px-4 [&>*]:py-3.5">
        <FieldRow htmlFor="ps-model" label="Model" help="When set, sessions here start on it instead of each person’s own default. They can still switch in a session.">
          <Select value={s.default_model ?? "personal"} onValueChange={(v) => save.mutate({ default_model: v === "personal" ? undefined : (v as string) })} disabled={save.isPending}>
            <SelectTrigger id="ps-model" className="w-full"><SelectValue>{(v) => (v === "personal" || !v ? "Each person’s default" : modelLabel(v as string))}</SelectValue></SelectTrigger>
            <SelectContent>
              <SelectItem value="personal">Each person’s default</SelectItem>
              {offered.map((x) => <SelectItem key={x.id} value={x.id}>{x.label}</SelectItem>)}
            </SelectContent>
          </Select>
        </FieldRow>
        <FieldRow htmlFor="ps-month" label="Monthly budget (USD)" help={bad(m) ? <span className="text-destructive">A positive number, or empty for none.</span> : `Everyone’s spend here together. Empty for none.${s.monthly_budget ? ` Now ${money(s.monthly_budget)}.` : ""}`}>
          <Input id="ps-month" inputMode="decimal" value={m} onChange={(e) => setMonth(e.target.value)} aria-invalid={bad(m)} className="sm:w-32" />
        </FieldRow>
        <FieldRow htmlFor="ps-day" label="Daily budget (USD)" help={bad(dd) ? <span className="text-destructive">A positive number, or empty for none.</span> : "Resets at midnight UTC. Empty for none."}>
          <Input id="ps-day" inputMode="decimal" value={dd} onChange={(e) => setDay(e.target.value)} aria-invalid={bad(dd)} className="sm:w-32" />
        </FieldRow>
      </div>
      <p className="border-t border-border/60 px-4 py-2.5 text-xs text-muted-foreground">
        At a limit, sessions on this project {block ? "stop calling the model until the period resets — the workspace and conversation are kept" : "carry on, and you and the administrators are warned"}. That is set in Admin → Settings.
      </p>
      <SaveBar dirty={dirty} pending={save.isPending} invalid={bad(m) || bad(dd)} onDiscard={() => { setMonth(null); setDay(null); }}
        onSave={() => save.mutate(
          { monthly_budget: m.trim() ? Number(m) : undefined, daily_budget: dd.trim() ? Number(dd) : undefined },
          { onSuccess: () => { setMonth(null); setDay(null); } },
        )} />
    </Section>
  );
}

/**
 * Variables and secrets every new session gets in its environment — the
 * agent's way to an API key without anybody pasting it into the conversation.
 * A secret is write-only: it reaches the sandbox, never this page.
 */
export function VarsSection({ p }: { p: Project }) {
  const q = useSettings(p);
  const qc = useQueryClient();
  const [editing, setEditing] = useState<ProjectVar | "new" | null>(null);
  const [removing, setRemoving] = useState<ProjectVar | null>(null);
  const del = useMutation({
    mutationFn: (name: string) => api.deleteProjectVar(p.id, name),
    onSuccess: (s, name) => { qc.setQueryData(["project-settings", p.id], s); setRemoving(null); toast.success(`Removed ${name}`); },
    onError: (e) => toast.error(`Couldn’t remove it: ${(e as Error).message}`),
  });
  return (
    <Section
      id="environment"
      title="Environment"
      description="Set in every new session’s sandbox, for the agent and the terminal. Sessions already running keep what they started with."
      actions={<div className="flex items-center gap-2"><Button variant="outline" size="sm" onClick={() => setEditing("new")}><Plus className="h-3.5 w-3.5" /> Add variable…</Button></div>}
    >
      {q.isLoading || !q.data ? <Skeleton className="m-4 h-24" /> : q.data.vars.length === 0 ? (
        <EmptyState size="inline" title="No variables" description="Add an API key or a connection string the agent needs. Mark it secret and nobody can read it back." />
      ) : (
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead className="w-full">Name</TableHead>
              <TableHead className="hidden @lg:table-cell">Value</TableHead>
              <TableHead className="hidden @xl:table-cell">Changed</TableHead>
              <TableHead><span className="sr-only">Actions</span></TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {q.data.vars.map((v) => (
              <TableRow key={v.name}>
                <TableCell className="max-w-0">
                  <span className="flex items-center gap-2">
                    <span className="truncate font-mono text-xs">{v.name}</span>
                    {v.secret && <Badge variant="outline"><KeyRound className="h-3 w-3" /> Secret</Badge>}
                    {(v.blocked ?? []).length > 0 && <StatusBadge status="blocked" label="Blocked" tone="attention" />}
                  </span>
                </TableCell>
                <TableCell className="hidden max-w-60 truncate font-mono text-xs text-muted-foreground @lg:table-cell">{v.secret ? `•••••••• → ${v.hosts.join(", ")}` : v.value}</TableCell>
                <TableCell className="hidden text-xs text-muted-foreground @xl:table-cell"><RelativeTime iso={v.updated_at} /> by {v.updated_by}</TableCell>
                <TableCell>
                  <DropdownMenu>
                    <DropdownMenuTrigger render={<Button variant="ghost" size="icon-sm" aria-label={`Actions for ${v.name}`} />}><MoreHorizontal className="h-4 w-4" /></DropdownMenuTrigger>
                    <DropdownMenuContent align="end">
                      <DropdownMenuItem onClick={() => setEditing(v)}>{v.secret ? "Replace value…" : "Edit…"}</DropdownMenuItem>
                      <DropdownMenuItem variant="destructive" onClick={() => setRemoving(v)}>Remove…</DropdownMenuItem>
                    </DropdownMenuContent>
                  </DropdownMenu>
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}
      <p className="border-t border-border/60 px-4 py-2.5 text-xs text-muted-foreground">
        Anyone with access can start a session, and a session can print its environment — share a secret only with people who may hold it.
      </p>
      {editing && <VarDialog key={editing === "new" ? "new" : editing.name} p={p} v={editing === "new" ? null : editing} onClose={() => setEditing(null)} />}
      <Dialog open={!!removing} onOpenChange={(o) => !o && !del.isPending && setRemoving(null)}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>Remove {removing?.name}?</DialogTitle>
            <DialogDescription>New sessions won’t have it. Sessions already running keep it until they end.{removing?.secret && " The value can’t be recovered."}</DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button variant="outline" onClick={() => setRemoving(null)} disabled={del.isPending}>Cancel</Button>
            <Button variant="destructive" onClick={() => removing && del.mutate(removing.name)} disabled={del.isPending}>{del.isPending ? "Removing…" : "Remove variable"}</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </Section>
  );
}

function VarDialog({ p, v, onClose }: { p: Project; v: ProjectVar | null; onClose: () => void }) {
  const qc = useQueryClient();
  const [name, setName] = useState(v?.name ?? "");
  const [secret, setSecret] = useState(v?.secret ?? true);
  const [value, setValue] = useState(v && !v.secret ? v.value ?? "" : "");
  const [hosts, setHosts] = useState((v?.hosts ?? []).join(", "));
  const hostList = hosts.split(/[\s,]+/).map((h) => h.trim().toLowerCase()).filter(Boolean);
  // The server refuses moving a secret without its value: someone else's secret can't be redirected.
  const movesSecret = !!v?.secret && !value && (hostList.length !== v.hosts.length || hostList.some((h) => !v.hosts.includes(h)));
  const save = useMutation({
    mutationFn: () => api.putProjectVar(p.id, { name: name.trim(), secret, value: value || undefined, hosts: secret ? hostList : undefined }),
    onSuccess: (s) => { qc.setQueryData(["project-settings", p.id], s); toast.success(v ? `Updated ${name}` : `Added ${name}`); onClose(); },
    onError: (e) => toast.error(`Couldn’t save ${name || "the variable"}: ${(e as Error).message}`),
  });
  return (
    <Dialog open onOpenChange={(o) => !o && !save.isPending && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{v ? `Change ${v.name}` : "Add a variable"}</DialogTitle>
          <DialogDescription>New sessions on {p.name} get it. Running sessions don’t.</DialogDescription>
        </DialogHeader>
        <DialogBody className="space-y-4">
          <div className="space-y-1.5">
            <Label htmlFor="var-name">Name</Label>
            <Input id="var-name" value={name} disabled={!!v} onChange={(e) => setName(e.target.value.toUpperCase().replace(/[^A-Z0-9_]/g, "_"))} placeholder="OPENWEATHER_API_KEY" className="font-mono md:text-xs" autoFocus={!v} />
          </div>
          <div className="space-y-1.5">
            <Label htmlFor="var-value">Value</Label>
            <Input
              id="var-value"
              type={secret ? "password" : "text"}
              value={value}
              onChange={(e) => setValue(e.target.value)}
              placeholder={v?.secret ? "•••••••• (unchanged)" : ""}
              className="font-mono md:text-xs"
              autoComplete="off"
              autoFocus={!!v}
            />
            {v?.secret && <p className="text-xs text-muted-foreground">Leave it blank to keep the stored value.</p>}
          </div>
          <div className="flex items-start justify-between gap-4">
            <div>
              <Label htmlFor="var-secret">Secret</Label>
              <p className="text-xs text-muted-foreground">Stored encrypted and never shown again — here or in the activity log.</p>
            </div>
            <Switch id="var-secret" checked={secret} disabled={!!v?.secret} onCheckedChange={setSecret} />
          </div>
          {secret && (
            <div className="space-y-1.5">
              <Label htmlFor="var-hosts">Sent to</Label>
              <Input id="var-hosts" value={hosts} onChange={(e) => setHosts(e.target.value)} placeholder="api.openweathermap.org" className="font-mono md:text-xs" />
              <p className="text-xs text-muted-foreground">The sandbox sees a placeholder. Requests to these hosts get the real value. Each must be under Admin → Sandbox.</p>
              {movesSecret && <p className="text-xs text-muted-foreground">Changing where it’s sent needs the value again.</p>}
            </div>
          )}
          {(v?.blocked ?? []).length > 0 && <Notice tone="attention">Sandboxes can’t reach <span className="font-mono text-xs">{v!.blocked!.join(", ")}</span>, so the secret goes nowhere there until an administrator lists it under Admin → Sandbox.</Notice>}
          {v?.secret === false && secret && <Notice tone="info">Once it’s secret it stays secret. To make it plain again, remove it and add it back.</Notice>}
        </DialogBody>
        <DialogFooter>
          <Button variant="outline" onClick={onClose} disabled={save.isPending}>Cancel</Button>
          <Button onClick={() => save.mutate()} disabled={save.isPending || !name.trim() || (!v && !value) || (secret && hostList.length === 0) || movesSecret}>
            {save.isPending ? "Saving…" : v ? "Save" : "Add variable"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

/**
 * Repositories a session may fetch as its person besides the trusted sources —
 * a shared library, a design-tokens repo. Anything not listed is refused at
 * the pod listener even when the person can read it, so a teammate's committed
 * extension can't pull your private repos into a branch everyone reads.
 */
export function FetchReposSection({ p }: { p: Project }) {
  const q = useSettings(p);
  const save = useSaveSettings(p);
  const [adding, setAdding] = useState("");
  const list = q.data?.fetch_repos ?? [];
  const put = (next: string[]) => save.mutate({ fetch_repos: next });
  const add = () => {
    const v = adding.trim().replace(/^https?:\/\//, "").replace(/\.git$/, "").replace(/\/+$/, "");
    if (!v || list.includes(v)) return setAdding("");
    put([...list, v]);
    setAdding("");
  };
  return (
    <Section id="fetch" title="Other repositories" description="What a session may fetch with the person’s own git access, beyond the trusted sources. Everything else is refused.">
      {q.isLoading || !q.data ? <Skeleton className="m-4 h-16" /> : (
        <div className="space-y-3 p-4">
          <ul className="divide-y divide-border/60 rounded-md border border-border/60">
            {list.length === 0 && <li className="px-3 py-2.5 text-sm text-muted-foreground">None. Sessions fetch from trusted sources only.</li>}
            {list.map((r) => (
              <li key={r} className="flex items-center gap-2 px-3 py-1.5">
                <span className="flex-1 truncate font-mono text-xs">{r}</span>
                <Button variant="ghost" size="icon-sm" aria-label={`Remove ${r}`} disabled={save.isPending} onClick={() => put(list.filter((x) => x !== r))}><X className="h-4 w-4" /></Button>
              </li>
            ))}
          </ul>
          <div className="flex gap-2">
            <Input aria-label="Repository to allow" value={adding} onChange={(e) => setAdding(e.target.value)} onKeyDown={(e) => { if (e.key === "Enter") { e.preventDefault(); add(); } }} placeholder="github.com/your-org/shared-lib" className="font-mono md:text-xs" />
            <Button variant="outline" onClick={add} disabled={!adding.trim() || save.isPending}><Plus className="h-4 w-4" /> Add</Button>
          </div>
        </div>
      )}
    </Section>
  );
}

/**
 * The Toft apps this project deploys to, each on a listed install. An app is
 * linked to one project, which is what "Open in Garth" on the app's page
 * opens; the first link also sets the install the project's sessions use.
 */
export function ToftAppsSection({ p }: { p: Project }) {
  const qc = useQueryClient();
  const apps = useQuery({ queryKey: ["toft-apps", p.id], queryFn: () => api.toftApps(p.id) });
  const installs = useQuery({ queryKey: ["toft-installs"], queryFn: api.toftInstalls });
  const [install, setInstall] = useState<string | null>(null);
  const [app, setApp] = useState("");
  const list = installs.data ?? [];
  const chosen = install ?? list.find((t) => t.is_default)?.id ?? list[0]?.id ?? null;
  const name = (id: string | null) => list.find((t) => t.id === id)?.name ?? "Pick an install";
  const link = useMutation({
    mutationFn: () => api.linkToftApp(p.id, chosen!, app.trim()),
    onSuccess: (x) => {
      qc.setQueryData(["toft-apps", p.id], x);
      qc.invalidateQueries({ queryKey: ["project-settings", p.id] });
      toast.success(`Linked “${app.trim()}”`);
      setApp("");
    },
    onError: (e) => toast.error("Couldn’t link the app", { description: (e as Error).message }),
  });
  const unlink = useMutation({
    mutationFn: (a: { install_id: string; app: string }) => api.unlinkToftApp(p.id, a.install_id, a.app),
    onSuccess: (x, a) => { qc.setQueryData(["toft-apps", p.id], x); toast.success(`Unlinked “${a.app}”`); },
    onError: (e) => toast.error("Couldn’t unlink the app", { description: (e as Error).message }),
  });
  return (
    <Section id="toft-apps" title="Toft apps" description="The apps this project deploys to. Open in Garth on an app’s page in Toft opens this project.">
      {apps.isLoading || installs.isLoading ? <Skeleton className="m-4 h-16" /> : (
        <div className="space-y-3 p-4">
          <ul className="divide-y divide-border/60 rounded-md border border-border/60">
            {(apps.data ?? []).length === 0 && <li className="px-3 py-2.5 text-sm text-muted-foreground">None linked.</li>}
            {(apps.data ?? []).map((a) => (
              <li key={`${a.install_id}/${a.app}`} className="flex items-center gap-2 px-3 py-1.5">
                <span className="min-w-0 flex-1 truncate">
                  <span className="font-mono text-xs">{a.app}</span>
                  <span className="text-xs text-muted-foreground"> on {a.install_name ?? "an install that was removed"} · linked by {a.added_by} <RelativeTime iso={a.added_at} /></span>
                </span>
                <Button variant="ghost" size="icon-sm" aria-label={`Unlink ${a.app}`} disabled={unlink.isPending} onClick={() => unlink.mutate(a)}><X className="h-4 w-4" /></Button>
              </li>
            ))}
          </ul>
          {list.length === 0 ? (
            <Notice tone="neutral">No Toft install is listed. An administrator adds one in Admin → Toft installs.</Notice>
          ) : (
            <div className="flex flex-wrap gap-2">
              {list.length > 1 && (
                <Select value={chosen} onValueChange={(v) => setInstall(v as string)}>
                  <SelectTrigger aria-label="Toft install" className="w-44"><SelectValue>{(v) => name(v as string | null)}</SelectValue></SelectTrigger>
                  <SelectContent>{list.map((t) => <SelectItem key={t.id} value={t.id}>{t.name}</SelectItem>)}</SelectContent>
                </Select>
              )}
              <Input aria-label="App name on Toft" value={app} onChange={(e) => setApp(e.target.value)} onKeyDown={(e) => { if (e.key === "Enter" && app.trim()) { e.preventDefault(); link.mutate(); } }} placeholder="sales-dashboard" className="min-w-40 flex-1 font-mono md:text-xs" />
              <Button variant="outline" onClick={() => link.mutate()} disabled={!app.trim() || !chosen || link.isPending}><Plus className="h-4 w-4" /> {link.isPending ? "Linking…" : "Link app"}</Button>
            </div>
          )}
        </div>
      )}
    </Section>
  );
}
