import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { MoreHorizontal, Plus } from "lucide-react";

import { PageHeader } from "@/components/page-header";
import { EmptyState } from "@/components/empty-state";
import { TableCard } from "@/components/table-card";
import { QueryError } from "@/components/query-error";
import { RelativeTime } from "@/components/relative-time";
import { FieldHelp } from "@/components/field-help";
import { Notice } from "@/components/notice";
import { Section, Fact } from "@/components/section";
import { CopyableText } from "@/components/copyable-text";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Dialog, DialogBody, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from "@/components/ui/dialog";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Skeleton } from "@/components/ui/skeleton";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { api } from "@/lib/api";
import type { ToftInstall } from "@/lib/types";
import { plural } from "@/lib/format";

/**
 * The Toft installs this Garth deploys to. Each has a name people pick
 * it by; one is the default for new projects and sessions. Who may deploy
 * there is Toft's decision, not this page's.
 */
export function AdminToftInstallsPage() {
  const q = useQuery({ queryKey: ["toft-installs"], queryFn: api.toftInstalls });
  const qc = useQueryClient();
  const [editing, setEditing] = useState<ToftInstall | "new" | null>(null);
  const [removing, setRemoving] = useState<ToftInstall | null>(null);
  const makeDefault = useMutation({
    mutationFn: (t: ToftInstall) => api.updateToftInstall(t.id, { is_default: true }),
    onSuccess: (data, t) => { qc.setQueryData(["toft-installs"], data); toast.success(`New projects deploy to “${t.name}”`); },
    onError: (e) => toast.error(`Couldn’t save: ${(e as Error).message}`),
  });

  return (
    <div>
      <PageHeader
        title="Toft installs"
        description="Where sessions deploy what they build. With none, sessions have no Toft tab or deploy commands."
        actions={<Button data-page-action="create" onClick={() => setEditing("new")}><Plus className="h-4 w-4" /> Add install…</Button>}
      />
      <TableCard>
        {q.isLoading ? (
          <div className="space-y-3 p-4">{[0, 1, 2].map((i) => <Skeleton key={i} className="h-12 w-full" />)}</div>
        ) : q.error || !q.data ? (
          <div className="p-4"><QueryError title="Toft installs could not be read" error={q.error} fallback="Administrators only." onRetry={() => q.refetch()} /></div>
        ) : q.data.length === 0 ? (
          <EmptyState title="Toft is off" description="Sessions don’t offer deploying anywhere. Add an install to turn it on." />
        ) : (
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead className="w-full">Install</TableHead>
                <TableHead className="hidden text-right @md:table-cell">Projects</TableHead>
                <TableHead className="hidden @2xl:table-cell">Added</TableHead>
                <TableHead><span className="sr-only">Actions</span></TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {q.data.map((t) => (
                <TableRow key={t.id}>
                  <TableCell className="max-w-0">
                    <div className="flex items-center gap-2"><span className="truncate font-medium">{t.name}</span>{t.is_default && <Badge variant="secondary">Default</Badge>}</div>
                    <a href={t.url} target="_blank" rel="noopener noreferrer" className="block truncate font-mono text-xs text-muted-foreground hover:text-foreground hover:underline">{t.url}</a>
                  </TableCell>
                  <TableCell className="hidden text-right tabular-nums text-muted-foreground @md:table-cell">{t.projects}</TableCell>
                  <TableCell className="hidden text-muted-foreground @2xl:table-cell">{added(t.added_at) ? <><RelativeTime iso={t.added_at} /> by {t.added_by}</> : "—"}</TableCell>
                  <TableCell>
                    <DropdownMenu>
                      <DropdownMenuTrigger render={<Button variant="ghost" size="icon-sm" aria-label={`Actions for ${t.name}`} />}><MoreHorizontal className="h-4 w-4" /></DropdownMenuTrigger>
                      <DropdownMenuContent align="end" className="w-52">
                        <DropdownMenuItem onClick={() => setEditing(t)}>Edit…</DropdownMenuItem>
                        {!t.is_default && <DropdownMenuItem onClick={() => makeDefault.mutate(t)}>Make the default</DropdownMenuItem>}
                        {(!t.is_default || q.data.length === 1) && <><DropdownMenuSeparator /><DropdownMenuItem variant="destructive" onClick={() => setRemoving(t)}>Remove…</DropdownMenuItem></>}
                      </DropdownMenuContent>
                    </DropdownMenu>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </TableCard>
      <TrustGarthSection installs={q.data ?? []} />
      {(q.data ?? []).length > 1 && <p className="mt-3 text-xs text-muted-foreground">The default can’t be removed. Make another install the default first.</p>}

      {editing && <InstallDialog install={editing === "new" ? null : editing} onClose={() => setEditing(null)} />}
      {removing && <RemoveDialog install={removing} onClose={() => setRemoving(null)} />}
    </div>
  );
}

function InstallDialog({ install, onClose }: { install: ToftInstall | null; onClose: () => void }) {
  const qc = useQueryClient();
  const [name, setName] = useState(install?.name ?? "");
  const [url, setUrl] = useState(install?.url ?? "https://");
  const save = useMutation({
    mutationFn: () => (install ? api.updateToftInstall(install.id, { name, url }) : api.addToftInstall(name, url)),
    onSuccess: (data) => {
      qc.setQueryData(["toft-installs"], data);
      toast.success(install ? "Saved" : `Sessions can deploy to “${name.trim()}”`);
      onClose();
    },
    onError: (e) => toast.error(`Couldn’t save: ${(e as Error).message}`),
  });
  return (
    <Dialog open onOpenChange={(o) => !o && !save.isPending && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{install ? `Edit “${install.name}”` : "Add a Toft install"}</DialogTitle>
          <DialogDescription>People see the name; sessions sign in at the address.</DialogDescription>
        </DialogHeader>
        <form id="toft-install" onSubmit={(e) => { e.preventDefault(); save.mutate(); }}>
          <DialogBody className="space-y-4">
            <div className="space-y-1.5">
              <Label htmlFor="ti-name">Name</Label>
              <Input id="ti-name" value={name} onChange={(e) => setName(e.target.value)} placeholder="Production" autoFocus />
            </div>
            <div className="space-y-1.5">
              <Label htmlFor="ti-url">Address</Label>
              <Input id="ti-url" value={url} onChange={(e) => setUrl(e.target.value)} className="font-mono md:text-xs" aria-describedby="ti-url-help" />
              <FieldHelp id="ti-url-help">{install && install.projects > 0 ? `Changing it moves the ${plural(install.projects, "project")} that deploy here too.` : "The address people open the install at."}</FieldHelp>
            </div>
          </DialogBody>
        </form>
        <DialogFooter>
          <Button variant="outline" onClick={onClose} disabled={save.isPending}>Cancel</Button>
          <Button type="submit" form="toft-install" disabled={save.isPending || !name.trim()}>{save.isPending ? "Saving…" : install ? "Save" : "Add install"}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function RemoveDialog({ install, onClose }: { install: ToftInstall; onClose: () => void }) {
  const qc = useQueryClient();
  const remove = useMutation({
    mutationFn: () => api.removeToftInstall(install.id),
    onSuccess: (data) => { qc.setQueryData(["toft-installs"], data); toast.success(`Removed “${install.name}”`); onClose(); },
    onError: (e) => toast.error(`Couldn’t remove “${install.name}”: ${(e as Error).message}`),
  });
  return (
    <Dialog open onOpenChange={(o) => !o && !remove.isPending && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Remove “{install.name}”?</DialogTitle>
          <DialogDescription>
            Sessions stop offering it{install.is_default ? ", and with no other install Toft is off: sessions lose their Toft tab and deploy commands" : ""}. Apps already on {install.url} keep running there{install.projects > 0 ? `, and the ${plural(install.projects, "project")} that deploy there can’t deploy until it’s added back` : ""}.
          </DialogDescription>
        </DialogHeader>
        <DialogFooter>
          <Button variant="outline" onClick={onClose} disabled={remove.isPending}>Cancel</Button>
          <Button variant="destructive" onClick={() => remove.mutate()} disabled={remove.isPending}>{remove.isPending ? "Removing…" : "Remove"}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

/** What a Toft administrator enters (Admin → Authentication → Trusted issuers) so sessions sign in through Garth. */
function TrustGarthSection({ installs }: { installs: { id: string; name: string; url: string }[] }) {
  const q = useQuery({ queryKey: ["toft-issuer"], queryFn: api.toftIssuer });
  if (!q.data) return null;
  if (!q.data.enabled) {
    return (
      <Notice tone="neutral" className="mt-6" title="Sessions sign in to Toft with a code">
        Garth learns its public address the first time an administrator signs in over https. Then Toft can trust Garth to vouch for people, so sessions sign in on their own.
      </Notice>
    );
  }
  return (
    <Section className="mt-6" title="Sign sessions in through Garth" description="Add these under Admin → Authentication → Trusted issuers in each install, and sessions deploy without a sign-in code.">
      <div className="space-y-4 p-4">
        <dl className="grid gap-3 sm:grid-cols-2">
          <Fact label="Issuer"><CopyableText text={q.data.issuer} subject="the issuer" /></Fact>
          <Fact label="Subject claim"><span className="font-mono text-xs">{q.data.subject_claim}</span></Fact>
        </dl>
        {installs.length > 0 && (
          <div className="space-y-1.5">
            <p className="text-xs font-medium">Audience, per install</p>
            <ul className="space-y-1.5">
              {installs.map((t) => (
                <li key={t.id} className="flex flex-wrap items-center gap-2 text-sm"><span className="w-32 shrink-0 truncate">{t.name}</span><CopyableText text={t.url} subject="the audience" /></li>
              ))}
            </ul>
          </div>
        )}
      </div>
    </Section>
  );
}

/** An install with no time recorded has Go's zero time, year 1. */
function added(iso: string): boolean {
  const t = new Date(iso);
  return !Number.isNaN(t.getTime()) && t.getUTCFullYear() > 1970;
}
