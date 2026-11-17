import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ExternalLink, RotateCw } from "lucide-react";
import { Button } from "@/components/ui/button";
import { buttonVariants } from "@/components/ui/button-variants";
import { Skeleton } from "@/components/ui/skeleton";
import { api } from "@/lib/api";

type Socket = { request: <T>(m: Record<string, unknown>, timeoutMs?: number) => Promise<T> };
import { EmptyState } from "@/components/empty-state";
import { StatusDot } from "@/components/status-dot";

// The app running in the sandbox, seen through Garth: a port the shim
// finds listening is served at /p/<link>/<port>/ to people with access to
// the project — never on the internet. The page runs in an opaque origin
// (it is the agent's, so untrusted), so it can't act as you here.

export function PreviewPanel({ s, sessionId, live }: { s: Socket; sessionId: string; live: boolean }) {
  const ports = useQuery({
    queryKey: ["preview-ports", sessionId],
    queryFn: () => s.request<{ ports: { port: number; process: string }[] }>({ type: "fs", op: "ports" }).then((r) => r.ports),
    enabled: live,
    refetchInterval: 5_000,
  });
  const base = useQuery({ queryKey: ["preview-base", sessionId], queryFn: () => api.previewBase(sessionId), enabled: live, staleTime: 6 * 3_600_000 });
  const [chosen, setChosen] = useState<number | null>(null);
  const [n, setN] = useState(0);
  const list = ports.data ?? [];
  const port = chosen && list.some((p) => p.port === chosen) ? chosen : list[0]?.port;
  const url = base.data && port ? `${base.data.base}${port}/` : "";
  if (!live) return <EmptyState size="inline" title="The session isn’t running" description="Previews are of apps running in the sandbox." />;
  return (
    <div className="flex h-full min-h-[24rem] flex-col gap-3">
      <div className="space-y-1">
        <p className="text-xs text-muted-foreground">Ports listening in the sandbox</p>
        {ports.isLoading ? <Skeleton className="h-7 w-48" /> : list.length === 0 ? (
          <p className="text-sm text-muted-foreground">Nothing is listening yet. Ask the agent to start the app on a port from 1024 up, on 0.0.0.0.</p>
        ) : (
          <div className="flex flex-wrap gap-1.5">
            {list.map((p) => (
              <button key={p.port} type="button" aria-pressed={port === p.port} onClick={() => setChosen(p.port)}
                className={`flex max-w-full items-center gap-1.5 rounded-md border px-2 py-1 text-xs ${port === p.port ? "border-primary bg-accent text-accent-foreground" : "border-border/60 hover:bg-muted/60"}`}>
                <StatusDot status="running" /> <span className="font-mono">{p.port}</span> <span className="truncate text-muted-foreground">{p.process}</span>
              </button>
            ))}
          </div>
        )}
      </div>
      {url && (
        <>
          <div className="flex items-center gap-1 rounded-md border border-border/60 bg-muted/40 px-2 py-1">
            <span className="min-w-0 flex-1 truncate font-mono text-xs text-muted-foreground">:{port}/</span>
            <Button variant="ghost" size="icon-xs" aria-label="Reload the preview" onClick={() => setN((x) => x + 1)}><RotateCw /></Button>
            <a href={url} target="_blank" rel="noopener noreferrer" aria-label="Open the preview in a new tab" className={buttonVariants({ variant: "ghost", size: "icon-xs" })}><ExternalLink /></a>
          </div>
          <iframe key={`${port}-${n}`} title={`Preview of port ${port}`} src={url} sandbox="allow-scripts allow-forms allow-popups allow-modals" className="min-h-0 w-full flex-1 rounded-md border border-border/60 bg-white" />
        </>
      )}
      <p className="text-2xs text-muted-foreground">Only people with this project see it. The page can’t use your Garth sign-in.</p>
    </div>
  );
}
