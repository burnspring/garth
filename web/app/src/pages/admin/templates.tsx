import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { MoreHorizontal } from "lucide-react";

import { PageHeader } from "@/components/page-header";
import { TableCard } from "@/components/table-card";
import { Section } from "@/components/section";
import { QueryError } from "@/components/query-error";
import { StatusBadge } from "@/components/status-badge";
import { CopyableText } from "@/components/copyable-text";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Label } from "@/components/ui/label";
import {
  Dialog, DialogBody, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from "@/components/ui/dialog";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { Skeleton } from "@/components/ui/skeleton";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { api } from "@/lib/api";
import type { Group, SandboxTemplate } from "@/lib/types";
import { facts, plural } from "@/lib/format";

const EXAMPLE = `apiVersion: extensions.agents.x-k8s.io/v1beta1
kind: SandboxTemplate
metadata:
  name: garth-rust
  namespace: garth
  labels: { garth/template: "true" }
  annotations:
    garth/name: "Rust"
    garth/description: "Rust stable with cargo and clippy."
    garth/tools: "Rust 1.91, cargo, clippy, toft 0.9.14, Pi 1.5.0"
spec:
  podTemplate:
    spec:
      containers:
        - name: session
          image: garth-session-rust:0.1.0
          resources: { limits: { cpu: "2", memory: 3Gi } }`;

/**
 * Templates are the cluster's: every SandboxTemplate labelled
 * garth/template is picked up at run time. This page reads them; an
 * administrator only chooses the default and who may use each.
 */
export function AdminTemplatesPage() {
  const q = useQuery({ queryKey: ["templates"], queryFn: api.templates, refetchInterval: 15_000 });
  const qc = useQueryClient();
  const groups = useQuery({ queryKey: ["groups"], queryFn: api.groups });
  // Older templates name their groups; the server matches a group's name or id.
  const groupName = (v: string) => groups.data?.find((g) => g.id === v || g.name === v)?.name ?? v;
  const [limiting, setLimiting] = useState<SandboxTemplate | null>(null);
  const patch = useMutation({
    mutationFn: ({ id, p }: { id: string; p: Partial<Pick<SandboxTemplate, "is_default" | "who" | "groups">> }) => api.patchTemplate(id, p),
    onSuccess: (data, { id, p }) => {
      qc.setQueryData(["templates"], data);
      const t = data.find((x) => x.id === id);
      setLimiting(null);
      toast.success(p.is_default ? `New projects start on “${t?.name}”` : p.who === "everyone" ? `Everyone can use “${t?.name}”` : `Only some groups can use “${t?.name}”`);
    },
    onError: (e) => toast.error(`Couldn’t save: ${(e as Error).message}`),
  });

  return (
    <div>
      <PageHeader title="Templates" description="The images sessions run in. Each is a SandboxTemplate in the cluster, picked up as soon as it is applied; this page reads them." />
      <TableCard>
        {q.isLoading ? (
          <div className="space-y-3 p-4">{[0, 1, 2].map((i) => <Skeleton key={i} className="h-12 w-full" />)}</div>
        ) : q.error ? (
          <div className="p-4"><QueryError title="Templates could not be read" error={q.error} fallback="Administrators only." onRetry={() => q.refetch()} /></div>
        ) : (
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead className="w-full">Template</TableHead>
                <TableHead className="hidden @3xl:table-cell">Resources</TableHead>
                <TableHead className="hidden @2xl:table-cell">Warm</TableHead>
                <TableHead className="hidden @xl:table-cell">Who</TableHead>
                <TableHead className="hidden text-right @md:table-cell">In use</TableHead>
                <TableHead>State</TableHead>
                <TableHead><span className="sr-only">Actions</span></TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {(q.data ?? []).map((t) => (
                <TableRow key={t.id}>
                  <TableCell className="max-w-0">
                    <div className="flex items-center gap-2"><span className="truncate font-medium">{t.name}</span>{t.is_default && <Badge variant="secondary">Default</Badge>}</div>
                    <div className="truncate font-mono text-xs text-muted-foreground">{t.image}</div>
                    <div className="mt-1 flex flex-wrap gap-1">{t.tools.map((x) => <span key={x} className="rounded border border-border/60 px-1.5 text-2xs text-muted-foreground">{x}</span>)}</div>
                    {t.status === "failed" && t.status_message && <p className="mt-1 text-xs text-destructive">{t.status_message}</p>}
                  </TableCell>
                  <TableCell className="hidden text-muted-foreground @3xl:table-cell">{facts(t.cpu, t.memory, t.disk) || "—"}</TableCell>
                  <TableCell className="hidden tabular-nums text-muted-foreground @2xl:table-cell">{t.warm ? `${t.warm_ready} of ${t.warm}` : "None"}</TableCell>
                  <TableCell className="hidden text-muted-foreground @xl:table-cell">{t.who === "everyone" ? "Everyone" : t.groups.map(groupName).join(", ")}</TableCell>
                  <TableCell className="hidden text-right tabular-nums text-muted-foreground @md:table-cell">{plural(t.projects, "project")} · {t.live} live</TableCell>
                  <TableCell><StatusBadge status={t.status === "ready" ? "active" : t.status === "pulling" ? "pending" : "failed"} label={t.status === "ready" ? "Ready" : t.status === "pulling" ? "Pulling image" : "Can’t start"} /></TableCell>
                  <TableCell>
                    <DropdownMenu>
                      <DropdownMenuTrigger render={<Button variant="ghost" size="icon-sm" aria-label={`Actions for ${t.name}`} />}><MoreHorizontal className="h-4 w-4" /></DropdownMenuTrigger>
                      <DropdownMenuContent align="end" className="w-56">
                        <DropdownMenuItem disabled={t.is_default || t.status !== "ready"} onClick={() => patch.mutate({ id: t.id, p: { is_default: true } })}>Make the default</DropdownMenuItem>
                        <DropdownMenuSeparator />
                        <DropdownMenuItem disabled={t.who === "everyone"} onClick={() => patch.mutate({ id: t.id, p: { who: "everyone", groups: [] } })}>Let everyone use it</DropdownMenuItem>
                        <DropdownMenuItem disabled={t.is_default} onClick={() => setLimiting(t)}>Only some groups…</DropdownMenuItem>
                      </DropdownMenuContent>
                    </DropdownMenu>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </TableCard>

      {limiting && (
        <TemplateGroupsDialog
          template={limiting}
          groups={groups.data ?? []}
          pending={patch.isPending}
          onCancel={() => setLimiting(null)}
          onSave={(ids) => patch.mutate({ id: limiting.id, p: ids.length ? { who: "groups", groups: ids } : { who: "everyone", groups: [] } })}
        />
      )}

      <Section title="Adding a template" className="mt-6" description="Apply a SandboxTemplate with the garth/template label; it appears here within a minute. Removing it from the cluster removes it here — projects on it fall back to the default.">
        <div className="p-4"><CopyableText text={EXAMPLE} subject="the example template" /></div>
      </Section>
    </div>
  );
}

/** Who may put a project on a template: the members of the groups ticked. Administrators always may. */
function TemplateGroupsDialog({ template, groups, pending, onCancel, onSave }: {
  template: SandboxTemplate; groups: Group[]; pending: boolean; onCancel: () => void; onSave: (ids: string[]) => void;
}) {
  // Kept as ids; a name saved by an older Garth is read as its group's id.
  const [picked, setPicked] = useState<string[]>(() => template.groups.map((v) => groups.find((g) => g.id === v || g.name === v)?.id ?? v));
  const toggle = (id: string, on: boolean) => setPicked((p) => (on ? [...p, id] : p.filter((x) => x !== id)));
  const known = picked.filter((id) => groups.some((g) => g.id === id));
  return (
    <Dialog open onOpenChange={(o) => !o && !pending && onCancel()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Who can use {template.name}?</DialogTitle>
          <DialogDescription>With no group ticked, everyone can. With some ticked, only their members and administrators can put a project on it.</DialogDescription>
        </DialogHeader>
        <DialogBody>
          {groups.length === 0 ? (
            <p className="text-sm text-muted-foreground">There are no groups yet. Create them on Admin → Groups.</p>
          ) : (
            <ul className="max-h-72 space-y-2 overflow-y-auto">
              {groups.map((g) => (
                <li key={g.id} className="flex items-center gap-2">
                  <Checkbox id={`tg-${g.id}`} checked={picked.includes(g.id)} onCheckedChange={(on) => toggle(g.id, !!on)} />
                  <Label htmlFor={`tg-${g.id}`} className="font-normal">{g.name} <span className="text-muted-foreground">· {plural(g.members.length, "member")}</span></Label>
                </li>
              ))}
            </ul>
          )}
        </DialogBody>
        <DialogFooter>
          <Button variant="outline" onClick={onCancel} disabled={pending}>Cancel</Button>
          <Button onClick={() => onSave(known)} disabled={pending}>{pending ? "Saving…" : known.length ? `Limit to ${plural(known.length, "group")}` : "Let everyone use it"}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
