import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { ChoiceButtons } from "@/components/choice-buttons";
import type { Policies } from "@/lib/types";
import { Ban, Check } from "lucide-react";

import { PageHeader } from "@/components/page-header";
import { Section, Fact } from "@/components/section";
import { QueryError } from "@/components/query-error";
import { Skeleton } from "@/components/ui/skeleton";
import { api } from "@/lib/api";
import { EgressEditor } from "@/components/egress-editor";
import { toneText } from "@/lib/tone";
import { Link } from "react-router-dom";
import { StatusBadge } from "@/components/status-badge";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";

export function AdminSandboxPage() {
  const q = useQuery({ queryKey: ["admin-sandbox"], queryFn: api.adminSandbox });
  if (q.isLoading) return <Skeleton className="h-64 w-full" />;
  if (q.error || !q.data) return <QueryError title="The sandbox could not be read" error={q.error} fallback="Administrators only." onRetry={() => q.refetch()} />;
  const s = q.data;
  return (
    <div>
      <PageHeader title="Sandbox" description="What every session runs in: one pod per person per project, from one template, on a warm pool." />
      <div className="grid grid-cols-[minmax(0,1fr)] gap-6 lg:grid-cols-2">
        <Section title="Template">
          <dl className="grid gap-4 p-4 sm:grid-cols-2">
            <Fact label="Image">{s.image && <span className="font-mono text-xs">{s.image}</span>}</Fact>
            <Fact label="Agent">Pi {s.pi_version}</Fact>
            <Fact label="Toft CLI">{s.toft_version}</Fact>
            <Fact label="Runtime">{s.runtime_class}</Fact>
            <Fact label="CPU limit">{s.cpu_limit}</Fact>
            <Fact label="Memory limit">{s.mem_limit}</Fact>
            <Fact label="Workspace">{s.disk}</Fact>
          </dl>
        </Section>
        <Section title="Network" description="Enforced by the cluster’s network policy, not by the agent.">
          <div className="grid gap-4 p-4 sm:grid-cols-2">
            <div>
              <p className="mb-2 text-xs font-medium text-muted-foreground">Can reach</p>
              <ul className="space-y-1.5 text-sm">{s.egress.map((e) => <li key={e} className="flex gap-2"><Check className={`mt-0.5 h-4 w-4 shrink-0 ${toneText.ok}`} aria-hidden />{e}</li>)}</ul>
            </div>
            <div>
              <p className="mb-2 text-xs font-medium text-muted-foreground">Can’t reach</p>
              <ul className="space-y-1.5 text-sm">{s.blocked.map((e) => <li key={e} className="flex gap-2"><Ban className={`mt-0.5 h-4 w-4 shrink-0 ${toneText.danger}`} aria-hidden />{e}</li>)}</ul>
            </div>
          </div>
        </Section>
        <div className="lg:col-span-2"><WarmPoolSection /></div>
        <div className="lg:col-span-2"><Lockdown /></div>
        <div className="lg:col-span-2"><EgressEditor /></div>
        <Section title="Credentials in a sandbox" className="lg:col-span-2">
          <dl className="grid gap-4 p-4 sm:grid-cols-2">
            <Fact label="Session token">The only one. Held in memory, never on disk; dead once the session ends</Fact>
            <Fact label="AWS">None. The gateway signs model calls with its own role</Fact>
            <Fact label="Git hosts">None. Garth adds the person’s token to fetches and to the push of their branch</Fact>
            <Fact label="Toft">None. Garth adds the person’s key to each deploy</Fact>
          </dl>
        </Section>
      </div>
    </div>
  );
}

/** What a sandbox may change about itself: nothing but the workspace. */
function Lockdown() {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["admin-policies"], queryFn: api.adminPolicies });
  const set = useMutation({
    mutationFn: (v: Policies["package_installs"]) => api.adminSavePolicies({ package_installs: v }),
    onSuccess: (p) => { qc.setQueryData(["admin-policies"], p); toast.success(p.package_installs === "off" ? "New sessions install nothing — only what their template has" : p.package_installs === "mirrors" ? "New sessions install project dependencies from your mirrors only" : "New sessions install project dependencies from public registries"); },
  });
  return (
    <Section title="Locked down" description="The template is the toolset. A session changes its workspace, never its system.">
      <div className="grid gap-x-8 gap-y-2 p-4 sm:grid-cols-2">
        {["Read-only root filesystem — writes go to /workspace and /tmp only", "Runs as uid 1000, no sudo, no package manager", "Every Linux capability dropped; no privilege escalation", "No service-account token; no cloud credentials", "Tools and libraries come from the template image — Python, Node, Go, R, DuckDB, git, toft", "A new tool means a new template image"].map((t) => (
          <p key={t} className="flex gap-2 text-sm"><Check className={`mt-0.5 h-4 w-4 shrink-0 ${toneText.ok}`} aria-hidden />{t}</p>
        ))}
      </div>
      <div className="space-y-3 border-t border-border/60 p-4">
        <p className="text-sm font-medium">Project dependencies</p>
        {q.data && (
          <ChoiceButtons
            label="Project dependencies"
            value={q.data.package_installs}
            onChange={(v) => set.mutate(v as Policies["package_installs"])}
            options={[
              { value: "off", label: "Off", hint: "pip, uv, npm and go get install nothing; only what the image has." },
              { value: "mirrors", label: "From your mirrors", hint: "Into the project only, from the mirrors below." },
              { value: "public", label: "Public registries", hint: "PyPI, npm and friends — into the project only." },
            ]}
          />
        )}
        {q.data?.package_installs === "mirrors" && (
          <ul className="space-y-1">{q.data.mirrors.map((m) => <li key={m.kind} className="flex gap-3 text-sm"><span className="w-12 text-muted-foreground">{m.kind}</span><span className="font-mono text-xs">{m.url}</span></li>)}</ul>
        )}
        <p className="text-xs text-muted-foreground">This decides the package registries, whatever the destinations below say. Dependencies land in the project’s own environment (.venv, node_modules), never the system.</p>
      </div>
    </Section>
  );
}

/**
 * The idle sandboxes the pool keeps for the next sessions. Garth replaces one
 * made from an older image, one a minute; the size is set on Settings.
 */
function WarmPoolSection() {
  const q = useQuery({ queryKey: ["admin-pool"], queryFn: api.adminPool, refetchInterval: 10_000 });
  const p = q.data;
  const stale = p?.idle.filter((x) => x.stale).length ?? 0;
  return (
    <Section
      title="Warm pool"
      description={<>Idle sandboxes kept ready so a session starts in seconds. A claimed one is someone’s session and isn’t listed. Change how many on <Link to="/admin/settings" className="font-medium text-primary hover:underline">Settings</Link>.</>}
    >
      {q.error ? (
        <div className="p-4"><QueryError title="The warm pool could not be read" error={q.error} fallback="" onRetry={() => q.refetch()} /></div>
      ) : !p ? (
        <div className="p-4"><Skeleton className="h-16 w-full" /></div>
      ) : (
        <div className="space-y-3 p-4">
          <p className="text-sm">
            {p.ready} of {p.size} ready{p.setting == null ? ", the size it was deployed with" : ""}. New ones are made from <span className="font-mono text-xs">{p.image || "—"}</span>.
            {stale > 0 && <span className="text-muted-foreground"> {stale} on an older image {stale === 1 ? "is" : "are"} being replaced, one a minute.</span>}
          </p>
          {p.idle.length > 0 && (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead className="w-full">Sandbox</TableHead>
                  <TableHead>Image</TableHead>
                  <TableHead>State</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {p.idle.map((x) => (
                  <TableRow key={x.name}>
                    <TableCell className="max-w-0 truncate font-mono text-xs">{x.name}</TableCell>
                    <TableCell className="whitespace-nowrap font-mono text-xs">{x.image}</TableCell>
                    <TableCell>{x.stale ? <StatusBadge status="pending" label="Being replaced" /> : <StatusBadge status={x.ready ? "active" : "pending"} label={x.ready ? "Ready" : "Starting"} />}</TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          )}
        </div>
      )}
    </Section>
  );
}
