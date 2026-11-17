import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";

import { PageHeader } from "@/components/page-header";
import { Section } from "@/components/section";
import { QueryError } from "@/components/query-error";
import { StatusBadge } from "@/components/status-badge";
import { Notice } from "@/components/notice";
import { CopyableText } from "@/components/copyable-text";
import { FieldHelp } from "@/components/field-help";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Skeleton } from "@/components/ui/skeleton";
import { Switch } from "@/components/ui/switch";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Dialog, DialogBody, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { api } from "@/lib/api";
import { HOST_LABEL } from "@/lib/git-host";
import type { GitHost } from "@/lib/types";

/**
 * Where projects come from and push back to. Permissions live on the host:
 * a session fetches and pushes as the person, through their own connection,
 * so branch protection and reviews there decide what lands.
 */
export function AdminGitHostsPage() {
  const q = useQuery({ queryKey: ["git-hosts"], queryFn: api.gitHosts });
  const qc = useQueryClient();
  const [editing, setEditing] = useState<GitHost | null>(null);
  const patch = useMutation({
    mutationFn: ({ h, on }: { h: GitHost; on: boolean }) => api.patchGitHost(h.id, { kind: h.kind, base_url: h.base_url, enabled: on }),
    onSuccess: (data, { h, on }) => { qc.setQueryData(["git-hosts"], data); toast.success(on ? `People can connect ${h.name} and import from it` : `${h.name} is off — its projects can’t fetch or push as anyone until it’s back`); },
    onError: (e) => toast.error(`Couldn’t save: ${(e as Error).message}`),
  });
  const blank = (kind: "github" | "gitlab"): GitHost => ({
    id: `${kind}-${Math.random().toString(36).slice(2, 6)}`, kind, name: "", base_url: kind === "gitlab" ? "https://gitlab.com" : "https://",
    auth: "oauth", enabled: false, secret_set: false, projects: 0, people_connected: 0,
  });
  return (
    <div>
      <PageHeader title="Git hosts" description="The GitHub and GitLab this install works with. What each person may push or merge is decided there, not here." />
      {q.isLoading ? <Skeleton className="h-64 w-full" /> : q.error || !q.data ? (
        <QueryError title="Git hosts could not be read" error={q.error} fallback="Administrators only." onRetry={() => q.refetch()} />
      ) : (
        <div className="space-y-6">
          <Notice tone="info" title="Permissions come from the host">
            Each person connects their own account under Your profile → Connections. Their sessions fetch and push their branch as them, so the host’s branch protection, required reviews and checks apply as they would to anyone. Projects hosted only in Garth merge here instead.
          </Notice>
          {q.data.some((h) => h.enabled && h.auth === "oauth" && h.kind === "github") && (
            <Notice tone="attention" title="Prefer a GitHub App to an OAuth app">
              An OAuth app’s token reaches every repository the person can, to read and write. A GitHub App’s user token reaches only the repositories the app is installed on.
            </Notice>
          )}
          {q.data.map((h) => (
            <Section
              key={h.id}
              title={h.name}
              description={h.base_url}
              actions={<><StatusBadge status={h.enabled ? "active" : "inactive"} label={h.enabled ? "On" : "Off"} /><Button variant="outline" size="sm" onClick={() => setEditing(h)}>Set up…</Button><Switch checked={h.enabled} disabled={patch.isPending || (!h.enabled && !h.secret_set)} onCheckedChange={(v) => patch.mutate({ h, on: v })} aria-label={`Use ${h.name}`} /></>}
            >
              <div className="grid gap-4 p-4 sm:grid-cols-4">
                <div><p className="text-xs text-muted-foreground">How people connect</p><p className="mt-1 text-sm">{h.kind === "gitlab" ? "GitLab OAuth application" : h.auth === "github_app" ? "A GitHub App’s user tokens" : "GitHub OAuth app"}</p></div>
                <div><p className="text-xs text-muted-foreground">Client</p><p className="mt-1 truncate font-mono text-xs">{h.client_id && h.secret_set ? h.client_id : "Not set up"}</p></div>
                <div><p className="text-xs text-muted-foreground">Projects from it</p><p className="mt-1 text-sm tabular-nums">{h.projects}</p></div>
                <div><p className="text-xs text-muted-foreground">People connected</p><p className="mt-1 text-sm tabular-nums">{h.people_connected}</p></div>
              </div>
              {!h.secret_set && <p className="border-t border-border/60 px-4 py-2.5 text-xs text-muted-foreground">Set up its client id and secret to turn it on.</p>}
            </Section>
          ))}
          <Section title="Add a host">
            <div className="flex flex-wrap items-center gap-2 p-4">
              <Button variant="outline" onClick={() => setEditing({ ...blank("github"), name: "GitHub Enterprise" })}>GitHub Enterprise…</Button>
              <Button variant="outline" onClick={() => setEditing({ ...blank("gitlab"), name: "GitLab" })}>GitLab…</Button>
            </div>
          </Section>
        </div>
      )}
      {editing && <HostDialog key={editing.id} host={editing} onClose={() => setEditing(null)} />}
    </div>
  );
}

function HostDialog({ host, onClose }: { host: GitHost; onClose: () => void }) {
  const qc = useQueryClient();
  const [name, setName] = useState(host.name);
  const [base, setBase] = useState(host.base_url);
  const [authKind, setAuthKind] = useState(host.auth);
  const [clientId, setClientId] = useState(host.client_id ?? "");
  const [secret, setSecret] = useState("");
  const callback = `${location.origin}/auth/git/${host.id}/callback`;
  const save = useMutation({
    mutationFn: () => api.patchGitHost(host.id, { kind: host.kind, name: name.trim(), base_url: base.trim().replace(/\/+$/, ""), auth: authKind, client_id: clientId.trim(), client_secret: secret || undefined }),
    onSuccess: (data) => { qc.setQueryData(["git-hosts"], data); toast.success(`Saved “${name.trim()}”`); onClose(); },
    onError: (e) => toast.error(`Couldn’t save: ${(e as Error).message}`),
  });
  return (
    <Dialog open onOpenChange={(o) => !o && !save.isPending && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>Set up {host.name || HOST_LABEL[host.kind]}</DialogTitle>
          <DialogDescription>Register Garth on the host as {host.kind === "gitlab" ? "an OAuth application" : authKind === "github_app" ? "a GitHub App" : "an OAuth app"}, with this callback, then paste its client id and secret.</DialogDescription>
        </DialogHeader>
        <DialogBody className="space-y-4">
          <div className="space-y-1.5"><Label>Callback URL</Label><CopyableText text={callback} subject="the callback URL" /></div>
          <div className="space-y-1.5"><Label htmlFor="gh-name">Name</Label><Input id="gh-name" value={name} onChange={(e) => setName(e.target.value)} /></div>
          <div className="space-y-1.5">
            <Label htmlFor="gh-base">Address</Label>
            <Input id="gh-base" value={base} onChange={(e) => setBase(e.target.value)} className="font-mono md:text-xs" />
          </div>
          {host.kind === "github" && (
            <div className="space-y-1.5">
              <Label htmlFor="gh-auth">How people connect</Label>
              <Select value={authKind} onValueChange={(v) => setAuthKind(v as GitHost["auth"])}>
                <SelectTrigger id="gh-auth" className="w-full"><SelectValue>{(v) => (v === "github_app" ? "A GitHub App" : "An OAuth app")}</SelectValue></SelectTrigger>
                <SelectContent>
                  <SelectItem value="github_app">A GitHub App</SelectItem>
                  <SelectItem value="oauth">An OAuth app</SelectItem>
                </SelectContent>
              </Select>
              <FieldHelp>An app’s tokens reach only the repositories it is installed on.</FieldHelp>
            </div>
          )}
          <div className="space-y-1.5"><Label htmlFor="gh-client">Client id</Label><Input id="gh-client" value={clientId} onChange={(e) => setClientId(e.target.value)} className="font-mono md:text-xs" autoComplete="off" /></div>
          <div className="space-y-1.5">
            <Label htmlFor="gh-secret">Client secret</Label>
            <Input id="gh-secret" type="password" value={secret} onChange={(e) => setSecret(e.target.value)} placeholder={host.secret_set ? "•••••••• (unchanged)" : ""} className="font-mono md:text-xs" autoComplete="off" />
            <FieldHelp>Stored encrypted, and never shown again.</FieldHelp>
          </div>
        </DialogBody>
        <DialogFooter>
          <Button variant="outline" onClick={onClose} disabled={save.isPending}>Cancel</Button>
          <Button onClick={() => save.mutate()} disabled={save.isPending || !name.trim() || !/^https:\/\/[^/\s]+/.test(base.trim()) || !clientId.trim() || (!host.secret_set && !secret)}>{save.isPending ? "Saving…" : "Save"}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
