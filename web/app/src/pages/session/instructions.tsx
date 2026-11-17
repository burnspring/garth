import type { ReactNode } from "react";
import { Link } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";

import { Notice } from "@/components/notice";
import { QueryError } from "@/components/query-error";
import { Skeleton } from "@/components/ui/skeleton";
import { api } from "@/lib/api";

/**
 * "Instructions in effect": what this session's agent follows, broadest
 * first, and where each comes from. The org baseline is shown at the commit
 * the session was started with, which never changes for its life.
 */
export function InstructionsPanel({ sessionId, projectId }: { sessionId: string; projectId: string }) {
  const q = useQuery({ queryKey: ["session-instructions", sessionId], queryFn: () => api.sessionInstructions(sessionId) });
  if (q.isLoading) return <Skeleton className="h-48 w-full" />;
  if (q.error || !q.data) return <QueryError title="Couldn’t read what the agent follows" error={q.error} fallback="" onRetry={() => q.refetch()} />;
  const { org, personal } = q.data;
  const layers: { n: number; name: string; from: ReactNode; detail?: ReactNode }[] = [
    { n: 1, name: "Garth", from: "Built into the sandbox", detail: "How to work here and deploy to Toft; the toft-cli and toft-sdk skills; /deploy and the other Toft commands." },
    {
      n: 2,
      name: "Org policy",
      from: org ? <Link to={`/projects/${org.project_id}`} className="hover:underline">{org.project_name}</Link> : "None set",
      detail: org ? (
        <>
          <span className="font-mono">{org.commit.slice(0, 10)}</span>
          {" · "}
          {[org.system ? "prompt text" : null, org.skills.length ? `skills: ${org.skills.join(", ")}` : null, org.prompts.length ? `commands: ${org.prompts.map((p) => "/" + p).join(", ")}` : null].filter(Boolean).join(" · ") || "empty"}
        </>
      ) : undefined,
    },
    { n: 3, name: "This project", from: <Link to={`/projects/${projectId}`} className="hover:underline">AGENTS.md, memory/ and .pi/</Link> },
    { n: 4, name: "Your own", from: <Link to="/me/agent" className="hover:underline">{personal ? "Personal instructions" : "None"}</Link> },
  ];
  return (
    <div className="space-y-4">
      <p className="text-xs text-muted-foreground">What the agent is told to follow, broadest first. Later layers add to earlier ones; they guide the agent but don’t enforce anything.</p>
      <ol className="divide-y divide-border/60 rounded-lg border border-border/60">
        {layers.map((l) => (
          <li key={l.n} className="space-y-0.5 px-3 py-2.5">
            <div className="flex items-baseline justify-between gap-3 text-sm">
              <span className="font-medium">{l.n}. {l.name}</span>
              <span className="min-w-0 truncate text-muted-foreground">{l.from}</span>
            </div>
            {l.detail && <p className="text-xs text-muted-foreground">{l.detail}</p>}
          </li>
        ))}
      </ol>
      {org && org.shadowed.length > 0 && (
        <Notice tone="attention">
          This project has its own {org.shadowed.length === 1 ? "skill" : "skills"} named {org.shadowed.join(", ")}, the same as the org policy’s. The agent uses the org’s; rename the project’s to use both.
        </Notice>
      )}
    </div>
  );
}
