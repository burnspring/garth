import { useQuery } from "@tanstack/react-query";

import { PageHeader } from "@/components/page-header";
import { Section } from "@/components/section";
import { QueryError } from "@/components/query-error";
import { RelativeTime } from "@/components/relative-time";
import { UserAvatar } from "@/components/user-avatar";
import { EmptyState } from "@/components/empty-state";
import { Notice } from "@/components/notice";
import { Skeleton } from "@/components/ui/skeleton";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { api } from "@/lib/api";
import { money } from "@/lib/format";
import { cn } from "@/lib/utils";

const gb = (n: number) => (n >= 10 ? n.toFixed(0) : n.toFixed(1)) + " GB";

/**
 * Where the bytes are. A running session's workspace is on its node's own
 * disk (fast for git and installs); a paused one is a snapshot in object
 * storage, restored onto any warm pod. Disks draw like Toft's: the fraction
 * leads, brand colour until the warning line, then attention, then danger.
 */
export function AdminStoragePage() {
  const q = useQuery({ queryKey: ["storage"], queryFn: api.storage, refetchInterval: 30_000 });
  if (q.isLoading) return <div className="space-y-4"><Skeleton className="h-8 w-56" /><Skeleton className="h-40 w-full" /><Skeleton className="h-64 w-full" /></div>;
  if (q.error || !q.data) return <QueryError title="Storage could not be read" error={q.error} fallback="Administrators only." onRetry={() => q.refetch()} />;
  const s = q.data;
  const stale = s.snapshots.filter((x) => Date.now() - new Date(x.paused_at).getTime() > 14 * 86_400_000);

  return (
    <div>
      <PageHeader title="Storage" description="Disk on the nodes, the workspaces of running sessions, the snapshots of paused ones, and project repositories." />
      <div className="grid gap-6 lg:grid-cols-2">
        {s.disks.map((d) => {
          const pct = Math.round((d.used_gb / d.size_gb) * 100);
          const tone = pct >= s.danger_at ? "bg-tone-danger-solid" : pct >= s.warn_at ? "bg-tone-attention-solid" : "bg-primary";
          return (
            <Section key={d.mount} title={d.label} description={<span className="font-mono text-xs">{d.mount}</span>}>
              <div className="space-y-3 p-4">
                <div className="flex items-baseline justify-between">
                  <span className={cn("text-2xl font-semibold tracking-tight tabular-nums", pct >= s.danger_at ? "text-tone-danger-fg" : pct >= s.warn_at ? "text-tone-attention-fg" : "")}>{pct}% full</span>
                  <span className="text-sm text-muted-foreground tabular-nums">{gb(d.used_gb)} of {gb(d.size_gb)} · {gb(d.size_gb - d.used_gb)} free</span>
                </div>
                <div className="relative h-2 rounded-full bg-muted">
                  <div className={cn("h-2 rounded-full", tone)} style={{ width: `${pct}%` }} />
                  <div className="absolute top-[-3px] h-[14px] w-px bg-tone-attention-solid" style={{ left: `${s.warn_at}%` }} title={`Warning at ${s.warn_at}%`} />
                </div>
                <ul className="space-y-0.5">{d.holds.map((h) => <li key={h} className="font-mono text-xs text-muted-foreground">{h}</li>)}</ul>
              </div>
            </Section>
          );
        })}
      </div>

      <Section title="Running workspaces" className="mt-6" description="On their node’s own disk while the session runs. Work in progress is saved to the repository every few minutes, so a lost node loses minutes, not the session.">
        {s.workspaces.length === 0 ? <EmptyState title="No sessions running" /> : (
          <Table>
            <TableHeader><TableRow><TableHead>Person</TableHead><TableHead className="w-full">Project</TableHead><TableHead className="hidden @2xl:table-cell">Node</TableHead><TableHead className="hidden @xl:table-cell">Last saved</TableHead><TableHead className="text-right">Used</TableHead></TableRow></TableHeader>
            <TableBody>
              {s.workspaces.sort((a, b) => b.used_gb - a.used_gb).map((w) => (
                <TableRow key={w.session_id}>
                  <TableCell><span className="flex items-center gap-2"><UserAvatar login={w.username} size="xs" />{w.username}</span></TableCell>
                  <TableCell className="max-w-0 truncate font-medium">{w.project}</TableCell>
                  <TableCell className="hidden font-mono text-xs text-muted-foreground @2xl:table-cell">{w.node}</TableCell>
                  <TableCell className="hidden text-muted-foreground @xl:table-cell"><RelativeTime iso={w.last_saved} /></TableCell>
                  <TableCell className="text-right tabular-nums">{gb(w.used_gb)}</TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </Section>

      <Section title="Paused sessions" className="mt-6" description={`Snapshots in ${s.snapshot_store.bucket} — ${gb(s.snapshot_store.total_gb)}, about ${money(s.snapshot_store.monthly_cost)} a month. Caches like node_modules aren’t kept; they rebuild on resume.`}>
        {stale.length > 0 && <div className="px-4 pt-4"><Notice tone="neutral">{stale.length} paused for more than two weeks. Ending a session deletes its snapshot; its branch stays.</Notice></div>}
        {s.snapshots.length === 0 ? <EmptyState title="Nothing paused" /> : (
          <Table>
            <TableHeader><TableRow><TableHead>Person</TableHead><TableHead className="w-full">Project</TableHead><TableHead>Paused</TableHead><TableHead className="text-right">Snapshot</TableHead></TableRow></TableHeader>
            <TableBody>
              {s.snapshots.map((x) => (
                <TableRow key={x.session_id}>
                  <TableCell><span className="flex items-center gap-2"><UserAvatar login={x.username} size="xs" />{x.username}</span></TableCell>
                  <TableCell className="max-w-0 truncate font-medium">{x.project}</TableCell>
                  <TableCell className="text-muted-foreground"><RelativeTime iso={x.paused_at} /></TableCell>
                  <TableCell className="text-right tabular-nums">{gb(x.size_gb)}</TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </Section>

      <div className="mt-6 grid items-start gap-6 lg:grid-cols-2">
        <Section title="Project repositories" description="Bare repositories on the control plane.">
          <Table>
            <TableHeader><TableRow><TableHead className="w-full">Project</TableHead><TableHead className="text-right">Branches</TableHead><TableHead className="text-right">Size</TableHead></TableRow></TableHeader>
            <TableBody>
              {s.repos.map((r) => (
                <TableRow key={r.project_id}><TableCell className="max-w-0 truncate">{r.project}</TableCell><TableCell className="text-right tabular-nums text-muted-foreground">{r.branches}</TableCell><TableCell className="text-right tabular-nums">{r.size_mb >= 1024 ? gb(r.size_mb / 1024) : `${r.size_mb.toFixed(r.size_mb < 10 ? 1 : 0)} MB`}</TableCell></TableRow>
              ))}
            </TableBody>
          </Table>
        </Section>
        <Section title="Session images" description="Cached on each node. An image no template uses can be removed.">
          {s.images.length === 0 ? <EmptyState title="No images cached" description="A node pulls a template’s image the first time a session starts there." /> : (
          <Table>
            <TableHeader><TableRow><TableHead className="w-full">Image</TableHead><TableHead className="text-right">Size</TableHead></TableRow></TableHeader>
            <TableBody>
              {s.images.map((i) => (
                <TableRow key={i.image}>
                  <TableCell className="max-w-0"><span className="block truncate font-mono text-xs">{i.image}</span><span className="block truncate text-xs text-muted-foreground">{i.templates.length ? i.templates.join(", ") : "No template uses it"}</span></TableCell>
                  <TableCell className="text-right tabular-nums">{gb(i.size_gb)}</TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
          )}
        </Section>
      </div>
    </div>
  );
}
