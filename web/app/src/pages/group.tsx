import { useState } from "react";
import { Link, useNavigate, useParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { ChevronLeft, MoreHorizontal, Plus } from "lucide-react";

import { Section } from "@/components/section";
import { TagsSection } from "@/components/tags-section";
import { QueryError } from "@/components/query-error";
import { EmptyState } from "@/components/empty-state";
import { Notice } from "@/components/notice";
import { UserAvatar } from "@/components/user-avatar";
import { ConfirmPhrase } from "@/components/confirm-phrase";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from "@/components/ui/dialog";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Skeleton } from "@/components/ui/skeleton";
import { Textarea } from "@/components/ui/textarea";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { useDocumentTitle } from "@/hooks/use-document-title";
import { useAuth } from "@/hooks/use-auth";
import { api } from "@/lib/api";
import type { Group, GroupMember } from "@/lib/types";
import { plural } from "@/lib/format";
import { SaveBar } from "@/components/save-bar";

const ACCESS = { owner: "Owns it", editor: "Has access", viewer: "Has access" } as const;

export function GroupPage() {
  const { id = "" } = useParams();
  const q = useQuery({ queryKey: ["group", id], queryFn: () => api.group(id) });
  if (q.isLoading) return <div className="space-y-4"><Skeleton className="h-8 w-64" /><Skeleton className="h-64 w-full" /></div>;
  if (q.error || !q.data) return <QueryError title="The group could not be read" error={q.error} fallback="It may have been deleted." onRetry={() => q.refetch()} />;
  return <GroupBody key={id} g={q.data} />;
}

function GroupBody({ g }: { g: Group }) {
  useDocumentTitle(g.name);
  const qc = useQueryClient();
  const navigate = useNavigate();
  const { me } = useAuth();
  const asAdmin = g.source === "local" && g.my_role !== "manager" && !!me?.admin;
  const manager = g.source === "local" && (g.my_role === "manager" || asAdmin);
  const [adding, setAdding] = useState("");
  const [bulk, setBulk] = useState(false);
  const [editing, setEditing] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [typed, setTyped] = useState("");
  const users = useQuery({ queryKey: ["admin-users"], queryFn: api.adminUsers, enabled: manager });

  const patch = useMutation({
    mutationFn: ({ say: _say, ...p }: { name?: string; description?: string; members?: GroupMember[]; org_wide?: boolean; say?: string }) => api.patchGroup(g.id, p),
    onSuccess: (_n, p) => { toast.success(p.say ?? "Saved"); qc.invalidateQueries({ queryKey: ["group", g.id] }); qc.invalidateQueries({ queryKey: ["groups"] }); },
    onError: (e) => toast.error(`Couldn’t save: ${(e as Error).message}`),
  });
  const del = useMutation({
    mutationFn: () => api.deleteGroup(g.id),
    onSuccess: () => { toast.success(`Deleted “${g.name}”`); qc.invalidateQueries({ queryKey: ["groups"] }); navigate("/groups"); },
    onError: (e) => { toast.error((e as Error).message); setDeleting(false); },
  });

  const managers = g.members.filter((m) => m.role === "manager").length;
  // An org-wide group may have no manager of its own: administrators manage it.
  const lastManager = !g.org_wide && managers <= 1;
  const setMembers = (members: GroupMember[], say: string) => patch.mutate({ members, say });
  const add = () => {
    const name = adding.trim().toLowerCase();
    if (!name || g.members.some((m) => m.username === name)) return setAdding("");
    setMembers([...g.members, { username: name, display_name: name, role: "member" }], `Added ${name} to “${g.name}”`);
    setAdding("");
  };
  const owned = g.projects.filter((p) => p.access === "owner");
  const candidates = (users.data ?? []).filter((u) => u.status === "active" && !g.members.some((m) => m.username === u.username));

  return (
    <div>
      <Link to="/groups" className="mb-3 inline-flex items-center gap-1 text-sm text-muted-foreground hover:text-foreground"><ChevronLeft className="h-4 w-4" /> Groups</Link>
      <div className="mb-6 flex flex-wrap items-start justify-between gap-4">
        <div className="min-w-0">
          <div className="flex flex-wrap items-center gap-3">
            <h1 className="text-2xl font-semibold tracking-tight">{g.name}</h1>
            {g.source === "oidc" && <Badge variant="outline">From sign-in</Badge>}
            {g.org_wide && <Badge variant="secondary">Org-wide</Badge>}
          </div>
          <p className="mt-1 max-w-prose text-sm text-muted-foreground">{g.description || "No description."} · {plural(g.members.length, "person", "people")} · created by {g.created_by}</p>
        </div>
        {manager && (
          <DropdownMenu>
            <DropdownMenuTrigger render={<Button variant="outline" size="icon-sm" aria-label={`Actions for ${g.name}`} />}><MoreHorizontal className="h-4 w-4" /></DropdownMenuTrigger>
            <DropdownMenuContent align="end" className="w-48">
              <DropdownMenuItem onClick={() => setEditing(true)}>Rename…</DropdownMenuItem>
              <DropdownMenuSeparator />
              <DropdownMenuItem variant="destructive" onClick={() => { setTyped(""); setDeleting(true); }}>Delete group…</DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        )}
      </div>

      {asAdmin && <Notice tone="info" className="mb-6">You’re not in this group; you can change it as an administrator. Changes are recorded under Activity.</Notice>}
      {g.source === "oidc" && <Notice tone="info" className="mb-6">This group comes from your organization’s sign-in. Its members change in the identity provider and arrive here when each person next signs in.</Notice>}

      <div className="grid items-start gap-6 lg:grid-cols-[minmax(0,1fr)_22rem]">
        <div className="min-w-0 space-y-6">
          <Section title="People" description={manager ? "Managers add and remove people, and can make others managers." : g.org_wide ? "Administrators and the group’s managers change who is in it." : "Only the group’s managers change who is in it."}>
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead className="w-full">Person</TableHead>
                  <TableHead>Role</TableHead>
                  {manager && <TableHead><span className="sr-only">Actions</span></TableHead>}
                </TableRow>
              </TableHeader>
              <TableBody>
                {g.members.map((m) => (
                  <TableRow key={m.username}>
                    <TableCell className="max-w-0">
                      <span className="flex items-center gap-2"><UserAvatar login={m.username} name={m.display_name} size="sm" />{m.display_name ? <><span className="truncate">{m.display_name}</span><span className="truncate font-mono text-xs text-muted-foreground">{m.username}</span></> : <span className="truncate">{m.username}</span>}</span>
                    </TableCell>
                    <TableCell><span className="text-muted-foreground">{m.role === "manager" ? "Manager" : "Member"}</span></TableCell>
                    {manager && (
                      <TableCell>
                        <DropdownMenu>
                          <DropdownMenuTrigger render={<Button variant="ghost" size="icon-sm" aria-label={`Actions for ${m.username}`} />}><MoreHorizontal className="h-4 w-4" /></DropdownMenuTrigger>
                          <DropdownMenuContent align="end" className="w-48">
                            {m.role === "member" ? (
                              <DropdownMenuItem onClick={() => setMembers(g.members.map((x) => (x.username === m.username ? { ...x, role: "manager" } : x)), `${m.username} can now manage “${g.name}”`)}>Make manager</DropdownMenuItem>
                            ) : (
                              <DropdownMenuItem disabled={lastManager} onClick={() => setMembers(g.members.map((x) => (x.username === m.username ? { ...x, role: "member" } : x)), `${m.username} is now a member of “${g.name}”`)}>Make member</DropdownMenuItem>
                            )}
                            <DropdownMenuItem variant="destructive" disabled={m.role === "manager" && lastManager} onClick={() => setMembers(g.members.filter((x) => x.username !== m.username), `Removed ${m.username} from “${g.name}”`)}>Remove from group</DropdownMenuItem>
                          </DropdownMenuContent>
                        </DropdownMenu>
                      </TableCell>
                    )}
                  </TableRow>
                ))}
              </TableBody>
            </Table>
            {manager && (
              <div className="space-y-1.5 border-t border-border/60 p-4">
                <Label htmlFor="grp-add">Add a person</Label>
                <div className="flex gap-2">
                  <Input id="grp-add" list="grp-people" value={adding} onChange={(e) => setAdding(e.target.value)} onKeyDown={(e) => { if (e.key === "Enter") { e.preventDefault(); add(); } }} placeholder="username" />
                  <datalist id="grp-people">{candidates.map((u) => <option key={u.username} value={u.username}>{u.display_name}</option>)}</datalist>
                  <Button variant="outline" onClick={add} disabled={!adding.trim() || patch.isPending}><Plus className="h-4 w-4" /> Add</Button>
                </div>
                <div className="flex flex-wrap items-center justify-between gap-2">
                  {lastManager ? <p className="text-xs text-muted-foreground">A group always keeps one manager.</p> : <span />}
                  <Button variant="ghost" size="sm" onClick={() => setBulk(true)}>Add several…</Button>
                </div>
              </div>
            )}
          </Section>

          <TagsSection
            tags={g.tags ?? {}}
            editable={!!me?.admin}
            description={me?.admin ? "Set by administrators. Members without their own value of a cost-allocation tag get the group’s." : undefined}
            onSave={(next) => api.setGroupTags(g.id, next).then(() => { qc.invalidateQueries({ queryKey: ["group", g.id] }); qc.invalidateQueries({ queryKey: ["admin-tags"] }); })}
          />

          <GroupDefaultsSection g={g} admin={!!me?.admin} />
        </div>
        <div className="space-y-6">
          {me?.admin && <OrgWideSection g={g} managers={managers} pending={patch.isPending} onChange={(on) => patch.mutate({ org_wide: on, say: on ? `“${g.name}” is now org-wide` : `“${g.name}” is no longer org-wide` })} />}

          <Section title="Projects" description="What this group owns or has been given.">
            {g.projects.length === 0 ? (
              <EmptyState title="No projects yet" description="A project’s owner shares it with the group on its Access tab, or transfers it to the group." />
            ) : (
              <ul className="divide-y divide-border/60">
                {g.projects.map((p) => (
                  <li key={p.id} className="flex items-center gap-3 px-4 py-2.5">
                    <Link to={`/projects/${p.id}`} className="min-w-0 flex-1 truncate text-sm font-medium hover:underline">{p.name}</Link>
                    <span className="text-xs text-muted-foreground">{ACCESS[p.access]}</span>
                  </li>
                ))}
              </ul>
            )}
            {owned.length > 0 && <p className="border-t border-border/60 px-4 py-2.5 text-xs text-muted-foreground">{g.org_wide ? "Every administrator and the group’s managers act as owners of the projects it owns." : "The group’s managers act as owners of the projects it owns."}</p>}
          </Section>
        </div>
      </div>

      {editing && <RenameDialog g={g} onClose={() => setEditing(false)} onSave={(name, description) => { patch.mutate({ name, description, say: "Saved" }); setEditing(false); }} />}

      {bulk && <BulkAddDialog g={g} onClose={() => setBulk(false)} />}
      <Dialog open={deleting} onOpenChange={(o) => !del.isPending && setDeleting(o)}>
        <DialogContent className="sm:max-w-lg">
          <DialogHeader>
            <DialogTitle>Delete “{g.name}”?</DialogTitle>
            <DialogDescription>
              {owned.length > 0
                ? `It owns ${plural(owned.length, "project")} (${owned.map((p) => p.name).join(", ")}). Transfer them to someone first; a group that owns projects can’t be deleted.`
                : `Its ${plural(g.members.length, "person", "people")} lose the access it gave them to ${plural(g.projects.length, "project")}. This can’t be undone.`}
            </DialogDescription>
          </DialogHeader>
          {owned.length === 0 && (
            <div className="space-y-1.5">
              <p className="text-sm">Type <ConfirmPhrase text={g.name} /> to confirm.</p>
              <Input aria-label="Group name" value={typed} onChange={(e) => setTyped(e.target.value)} autoFocus />
            </div>
          )}
          <DialogFooter>
            <Button variant="outline" onClick={() => setDeleting(false)} disabled={del.isPending}>{owned.length ? "Close" : "Cancel"}</Button>
            {owned.length === 0 && <Button variant="destructive" disabled={typed !== g.name || del.isPending} onClick={() => del.mutate()}>{del.isPending ? "Deleting…" : "Delete group"}</Button>}
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}

function RenameDialog({ g, onClose, onSave }: { g: Group; onClose: () => void; onSave: (name: string, description: string) => void }) {
  const [name, setName] = useState(g.name);
  const [desc, setDesc] = useState(g.description);
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader><DialogTitle>Rename group</DialogTitle></DialogHeader>
        <div className="space-y-4">
          <div className="space-y-1.5"><Label htmlFor="rg-name">Name</Label><Input id="rg-name" value={name} onChange={(e) => setName(e.target.value)} /></div>
          <div className="space-y-1.5"><Label htmlFor="rg-desc">What it’s for</Label><Textarea id="rg-desc" rows={2} value={desc} onChange={(e) => setDesc(e.target.value)} /></div>
        </div>
        <DialogFooter>
          <Button variant="outline" onClick={onClose}>Cancel</Button>
          <Button disabled={!name.trim()} onClick={() => onSave(name.trim(), desc.trim())}>Save</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

/** Paste a list of usernames or addresses: one at a time is slow past a handful. */
function BulkAddDialog({ g, onClose }: { g: Group; onClose: () => void }) {
  const qc = useQueryClient();
  const [text, setText] = useState("");
  const [skipped, setSkipped] = useState<{ name: string; why: string }[]>([]);
  const add = useMutation({
    mutationFn: () => api.addGroupMembers(g.id, text),
    onSuccess: (r) => {
      qc.invalidateQueries({ queryKey: ["group", g.id] });
      qc.invalidateQueries({ queryKey: ["groups"] });
      if (r.added.length) toast.success(`Added ${r.added.length} ${r.added.length === 1 ? "person" : "people"} to “${g.name}”`);
      if (r.skipped.length) {
        setSkipped(r.skipped);
        setText(r.skipped.map((x) => x.name).join("\n"));
      } else onClose();
    },
    onError: (e) => toast.error("Couldn’t add them", { description: (e as Error).message }),
  });
  return (
    <Dialog open onOpenChange={(o) => !o && !add.isPending && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Add people to “{g.name}”</DialogTitle>
          <DialogDescription>Usernames or email addresses, separated by commas, spaces or new lines. Someone who hasn’t signed in yet can be added by username; they’re in the group when they first sign in.</DialogDescription>
        </DialogHeader>
        <div className="space-y-2 px-4">
          <Textarea aria-label="People to add" rows={6} value={text} onChange={(e) => setText(e.target.value)} placeholder={"dana\nbob@example.com"} className="font-mono md:text-xs" />
          {skipped.length > 0 && (
            <Notice tone="attention" title={`${skipped.length} not added`}>
              <ul className="space-y-0.5">{skipped.map((x) => <li key={x.name}><span className="font-mono text-xs">{x.name}</span>: {x.why}</li>)}</ul>
            </Notice>
          )}
        </div>
        <DialogFooter>
          <Button variant="outline" onClick={onClose} disabled={add.isPending}>{skipped.length ? "Done" : "Cancel"}</Button>
          <Button onClick={() => add.mutate()} disabled={!text.trim() || add.isPending}>{add.isPending ? "Adding…" : "Add people"}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

/** What the group gives its members where they have nothing of their own; an administrator sets it. */
/** Administrators only: whether every administrator manages the group and owns its projects. */
function OrgWideSection({ g, managers, pending, onChange }: { g: Group; managers: number; pending: boolean; onChange: (on: boolean) => void }) {
  // Turning it off would leave a local group with nobody to manage it; the server refuses, so say so here.
  const stuck = g.org_wide && g.source === "local" && managers === 0;
  return (
    <Section title="Org-wide" description="For a group that belongs to the organization rather than one team.">
      <div className="space-y-3 p-4">
        <div className="flex items-start justify-between gap-4">
          <div className="space-y-0.5">
            <Label htmlFor="grp-org-wide">Managed by administrators</Label>
            <p className="text-xs text-muted-foreground">Every administrator manages it and owns the projects it owns.</p>
          </div>
          <Switch id="grp-org-wide" aria-label="Managed by administrators" checked={g.org_wide} disabled={pending || stuck} onCheckedChange={onChange} />
        </div>
        {stuck && <Notice tone="attention">Make someone a manager of the group before turning this off.</Notice>}
      </div>
    </Section>
  );
}

function GroupDefaultsSection({ g, admin }: { g: Group; admin: boolean }) {
  const qc = useQueryClient();
  const models = useQuery({ queryKey: ["models"], queryFn: api.models });
  const initial = { model: g.default_model ?? "", month: g.member_budget?.toString() ?? "", day: g.member_daily_budget?.toString() ?? "" };
  const [d, setD] = useState(initial);
  const dirty = d.model !== initial.model || d.month !== initial.month || d.day !== initial.day;
  const num = (v: string) => (v.trim() === "" ? null : Number(v));
  const bad = [d.month, d.day].some((v) => v.trim() !== "" && (Number.isNaN(Number(v)) || Number(v) < 0));
  const save = useMutation({
    mutationFn: () => api.setGroupDefaults(g.id, { default_model: d.model, member_budget: num(d.month), member_daily_budget: num(d.day) }),
    onSuccess: () => { toast.success("Saved"); qc.invalidateQueries({ queryKey: ["group", g.id] }); },
    onError: (e) => toast.error(`Couldn’t save: ${(e as Error).message}`),
  });
  const label = (id: string) => (id ? models.data?.find((m) => m.id === id)?.label ?? id : "The organization’s default");
  if (!admin) {
    if (!g.default_model && g.member_budget == null && g.member_daily_budget == null) return null;
    return (
      <Section title="For members" description="Set by an administrator. A person’s own settings come first.">
        <dl className="grid gap-4 p-4 sm:grid-cols-3">
          <div><dt className="text-xs text-muted-foreground">Model</dt><dd className="text-sm">{label(g.default_model ?? "")}</dd></div>
          <div><dt className="text-xs text-muted-foreground">Monthly budget</dt><dd className="text-sm tabular-nums">{g.member_budget != null ? `$${g.member_budget}` : "—"}</dd></div>
          <div><dt className="text-xs text-muted-foreground">Daily budget</dt><dd className="text-sm tabular-nums">{g.member_daily_budget != null ? `$${g.member_daily_budget}` : "—"}</dd></div>
        </dl>
      </Section>
    );
  }
  return (
    <Section title="For members" description="What members get where they have nothing of their own. Someone in several groups gets the largest budget and the first model they may use.">
      <div className="grid gap-4 p-4 sm:grid-cols-3">
        <div className="space-y-1.5">
          <Label htmlFor="gd-model">Model</Label>
          <Select value={d.model} onValueChange={(v) => setD({ ...d, model: (v as string) ?? "" })}>
            <SelectTrigger id="gd-model" className="w-full"><SelectValue>{(v) => label((v as string) ?? "")}</SelectValue></SelectTrigger>
            <SelectContent>
              <SelectItem value="">The organization’s default</SelectItem>
              {(models.data ?? []).map((m) => <SelectItem key={m.id} value={m.id}>{m.label}</SelectItem>)}
            </SelectContent>
          </Select>
        </div>
        <div className="space-y-1.5">
          <Label htmlFor="gd-month">Monthly budget per person</Label>
          <Input id="gd-month" inputMode="decimal" value={d.month} onChange={(e) => setD({ ...d, month: e.target.value })} placeholder="None" />
        </div>
        <div className="space-y-1.5">
          <Label htmlFor="gd-day">Daily budget per person</Label>
          <Input id="gd-day" inputMode="decimal" value={d.day} onChange={(e) => setD({ ...d, day: e.target.value })} placeholder="None" />
        </div>
      </div>
      <SaveBar dirty={dirty} pending={save.isPending} invalid={bad} onSave={() => save.mutate()} onDiscard={() => setD(initial)} />
    </Section>
  );
}
