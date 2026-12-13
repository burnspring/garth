import { useState } from "react";
import { Link, useNavigate } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import { GitBranch, MoreHorizontal } from "lucide-react";

import { PageHeader } from "@/components/page-header";
import { Section } from "@/components/section";
import { EmptyState } from "@/components/empty-state";
import { QueryError } from "@/components/query-error";
import { StatusBadge } from "@/components/status-badge";
import { RelativeTime } from "@/components/relative-time";
import { EndSessionDialog } from "@/components/end-session-dialog";
import { DeleteSessionDialog } from "@/components/delete-session-dialog";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { useAuth } from "@/hooks/use-auth";
import { api } from "@/lib/api";
import { money, modelLabel } from "@/lib/format";
import { rowActivation } from "@/lib/row-activation";
import type { UsageSessionRow } from "@/lib/types";
import { EndReason } from "@/components/end-reason";

/** Your sessions across every project: back into one in a click, or end one whose page won't open. */
export function SessionsPage() {
  const q = useQuery({ queryKey: ["my-sessions"], queryFn: api.mySessions, refetchInterval: 10_000 });
  const { me } = useAuth();
  const navigate = useNavigate();
  const [ending, setEnding] = useState<UsageSessionRow | null>(null);
  const [deleting, setDeleting] = useState<UsageSessionRow | null>(null);
  if (q.isLoading) return <div className="space-y-4"><Skeleton className="h-8 w-56" /><Skeleton className="h-48 w-full" /></div>;
  if (q.error || !q.data) return <QueryError title="Your sessions could not be read" error={q.error} fallback="" onRetry={() => q.refetch()} />;
  const { active, ended } = q.data;

  return (
    <div>
      <PageHeader title="Sessions" description="Your sessions on every project. A paused one resumes when you open it; ending one keeps what it pushed." />
      <Section title="Active">
        {active.length === 0 ? (
          <EmptyState title="No sessions going" description="Open a project and start a session to work with the agent on your own branch." action={<Link to="/" className="text-sm font-medium text-primary hover:underline">Go to projects</Link>} />
        ) : (
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead className="w-full">Project</TableHead>
                <TableHead>State</TableHead>
                <TableHead className="hidden @xl:table-cell">Model</TableHead>
                <TableHead className="hidden @2xl:table-cell">Started</TableHead>
                <TableHead className="text-right">Cost</TableHead>
                <TableHead><span className="sr-only">Actions</span></TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {active.map((r) => (
                <TableRow key={r.session_id} {...rowActivation(`Open your session on ${r.project}`, () => navigate(`/sessions/${r.session_id}`))}>
                  <TableCell className="max-w-0">
                    <span className="block truncate font-medium">{r.project}</span>
                    <span className="flex items-center gap-1.5 truncate font-mono text-xs text-muted-foreground"><GitBranch className="h-3.5 w-3.5 shrink-0" aria-hidden />{r.branch}</span>
                    <EndReason state={r.state} text={r.error} />
                  </TableCell>
                  <TableCell><StatusBadge status={r.state} /></TableCell>
                  <TableCell className="hidden text-muted-foreground @xl:table-cell">{modelLabel(r.model)}</TableCell>
                  <TableCell className="hidden text-muted-foreground @2xl:table-cell"><RelativeTime iso={r.started} /></TableCell>
                  <TableCell className="text-right font-medium tabular-nums">{money(r.cost)}</TableCell>
                  <TableCell onClick={(e) => e.stopPropagation()} onKeyDown={(e) => e.stopPropagation()}>
                    <DropdownMenu>
                      <DropdownMenuTrigger render={<Button variant="ghost" size="icon-sm" aria-label={`Actions for your session on ${r.project}`} />}>
                        <MoreHorizontal className="h-4 w-4" />
                      </DropdownMenuTrigger>
                      <DropdownMenuContent align="end" className="w-44">
                        <DropdownMenuItem render={<Link to={`/projects/${r.project_id}`} />}>Open the project</DropdownMenuItem>
                        <DropdownMenuItem variant="destructive" onClick={() => setEnding(r)}>End session…</DropdownMenuItem>
                      </DropdownMenuContent>
                    </DropdownMenu>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </Section>

      {ended.length > 0 && (
        <Section title="Ended" description="The last ones that ended. Each opens read-only, as its transcript." className="mt-6">
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead className="w-full">Project</TableHead>
                <TableHead>State</TableHead>
                <TableHead className="hidden @2xl:table-cell">Started</TableHead>
                <TableHead className="hidden @xl:table-cell">Ended</TableHead>
                <TableHead className="text-right">Cost</TableHead>
                <TableHead><span className="sr-only">Actions</span></TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {ended.map((r) => (
                <TableRow key={r.session_id} {...rowActivation(`Read your session on ${r.project}`, () => navigate(`/sessions/${r.session_id}/transcript`))}>
                  <TableCell className="max-w-0">
                    <span className="block truncate font-medium">{r.project}</span>
                    <span className="flex items-center gap-1.5 truncate font-mono text-xs text-muted-foreground"><GitBranch className="h-3.5 w-3.5 shrink-0" aria-hidden />{r.branch}</span>
                    {r.error && <span className="block truncate text-xs text-muted-foreground">{r.error}</span>}
                  </TableCell>
                  <TableCell><StatusBadge status={r.state} /></TableCell>
                  <TableCell className="hidden text-muted-foreground @2xl:table-cell"><RelativeTime iso={r.started} /></TableCell>
                  <TableCell className="hidden text-muted-foreground @xl:table-cell"><RelativeTime iso={r.ended ?? ""} /></TableCell>
                  <TableCell className="text-right tabular-nums text-muted-foreground">{money(r.cost)}</TableCell>
                  <TableCell onClick={(e) => e.stopPropagation()} onKeyDown={(e) => e.stopPropagation()}>
                    <DropdownMenu>
                      <DropdownMenuTrigger render={<Button variant="ghost" size="icon-sm" aria-label={`Actions for your ended session on ${r.project}`} />}>
                        <MoreHorizontal className="h-4 w-4" />
                      </DropdownMenuTrigger>
                      <DropdownMenuContent align="end" className="w-44">
                        <DropdownMenuItem render={<Link to={`/projects/${r.project_id}`} />}>Open the project</DropdownMenuItem>
                        <DropdownMenuItem variant="destructive" onClick={() => setDeleting(r)}>Delete session…</DropdownMenuItem>
                      </DropdownMenuContent>
                    </DropdownMenu>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </Section>
      )}

      <DeleteSessionDialog
        session={deleting ? { id: deleting.session_id, branch: deleting.branch } : null}
        projectId={deleting?.project_id ?? ""}
        onClose={() => { setDeleting(null); q.refetch(); }}
      />
      <EndSessionDialog
        session={ending ? { id: ending.session_id, branch: ending.branch, username: me?.user.username ?? "" } : null}
        projectId={ending?.project_id ?? ""}
        mine
        onClose={() => { setEnding(null); q.refetch(); }}
      />
    </div>
  );
}
