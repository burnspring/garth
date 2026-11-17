import { useSearchParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { ExternalLink } from "lucide-react";

import { EmptyState } from "@/components/empty-state";
import { StatusBadge } from "@/components/status-badge";
import { Notice } from "@/components/notice";
import { Section } from "@/components/section";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { api } from "@/lib/api";
import { formatDay } from "@/lib/time";

/**
 * Your accounts on the git hosts this install uses. A session on a project
 * from that host fetches and pushes as you, so the host's own permissions —
 * branch protection, required reviews — are what apply.
 */
export function GitConnections() {
  const qc = useQueryClient();
  const [params] = useSearchParams();
  const gitError = params.get("git_error");
  const hosts = useQuery({ queryKey: ["git-hosts"], queryFn: api.gitHosts });
  const conns = useQuery({ queryKey: ["git-connections"], queryFn: api.gitConnections });
  const set = useMutation({
    mutationFn: ({ host, on }: { host: string; on: boolean }) => api.setGitConnection(host, on),
    onSuccess: (c, { host, on }) => {
      qc.setQueryData(["git-connections"], c);
      const name = hosts.data?.find((h) => h.id === host)?.name;
      toast.success(on ? `Connected to ${name} as ${c.find((x) => x.host_id === host)?.account}` : `Disconnected from ${name} — sessions on its projects can’t push until you reconnect`);
    },
    onError: (e) => toast.error(`Couldn’t change the connection: ${(e as Error).message}`),
  });
  const enabled = (hosts.data ?? []).filter((h) => h.enabled);
  return (
    <Section title="Git hosts" description="Sessions on a project from one of these fetch and push as you, so what you may do there is up to the host.">
      {gitError && <div className="p-4 pb-0"><Notice tone="danger" title="The connection didn’t finish">{gitError}</Notice></div>}
      {hosts.isLoading || conns.isLoading ? <div className="p-4"><Skeleton className="h-16 w-full" /></div> : enabled.length === 0 ? (
        <EmptyState title="No git hosts set up" description="An administrator connects this install to GitHub or GitLab first." />
      ) : (
        <ul className="divide-y divide-border/60">
          {enabled.map((h) => {
            const c = conns.data?.find((x) => x.host_id === h.id);
            return (
              <li key={h.id} className="flex flex-wrap items-center gap-3 px-4 py-3">
                <div className="min-w-0 flex-1">
                  <p className="text-sm font-medium">{h.name}</p>
                  <p className="truncate font-mono text-xs text-muted-foreground">{h.base_url}</p>
                </div>
                {c?.account ? (
                  <>
                    <span className="text-sm">as <span className="font-medium">{c.account}</span>{c.connected_at && <span className="text-muted-foreground"> · since {formatDay(c.connected_at)}</span>}</span>
                    <StatusBadge status="connected" />
                    <Button variant="outline" size="sm" onClick={() => set.mutate({ host: h.id, on: false })} disabled={set.isPending}>Disconnect</Button>
                  </>
                ) : (
                  <Button size="sm" onClick={() => set.mutate({ host: h.id, on: true })} disabled={set.isPending}>
                    Connect {h.name.split(" ")[0]} <ExternalLink className="h-3.5 w-3.5" />
                  </Button>
                )}
              </li>
            );
          })}
        </ul>
      )}
    </Section>
  );
}
