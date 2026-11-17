import { useState } from "react";
import { Link, useParams } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import ReactMarkdown from "react-markdown";
import { NEW_TAB_LINKS } from "@/lib/markdown-links";
import remarkGfm from "remark-gfm";
import { ChevronDown, ChevronLeft, ChevronRight, GitBranch, Terminal } from "lucide-react";

import { QueryError } from "@/components/query-error";
import { StatusBadge } from "@/components/status-badge";
import { Section, Fact } from "@/components/section";
import { Skeleton } from "@/components/ui/skeleton";
import { useDocumentTitle } from "@/hooks/use-document-title";
import { api } from "@/lib/api";
import { modelLabel, money, tokens } from "@/lib/format";
import { formatClock, formatDateTime, formatDuration } from "@/lib/time";
import { toneSurface, toneText } from "@/lib/tone";
import { cn } from "@/lib/utils";
import type { TranscriptEntry } from "@/lib/types";

const OUTCOME = {
  merged: "Merged",
  pull_request: "Pull request opened",
  pushed: "Pushed, not merged",
  nothing: "Nothing pushed",
} as const;

/**
 * An ended session, read-only: what was asked, what the agent ran, what it
 * cost and what became of the branch. From Pi's session file, which is kept
 * with the branch when the sandbox goes.
 */
export function TranscriptPage() {
  const { id = "" } = useParams();
  const q = useQuery({ queryKey: ["transcript", id], queryFn: () => api.transcript(id) });
  useDocumentTitle(q.data ? `${q.data.username}’s session on ${q.data.project}` : "Session");
  if (q.isLoading) return <div className="space-y-4"><Skeleton className="h-8 w-72" /><Skeleton className="h-[60vh] w-full" /></div>;
  if (q.error || !q.data) return <QueryError title="This session could not be read" error={q.error} fallback="It may be older than the history kept, or the project isn’t shared with you." onRetry={() => q.refetch()} />;
  const t = q.data;
  return (
    <div>
      <Link to={`/projects/${t.project_id}/sessions`} className="mb-3 inline-flex items-center gap-1 text-sm text-muted-foreground hover:text-foreground"><ChevronLeft className="h-4 w-4" /> {t.project}</Link>
      <div className="mb-6 flex flex-wrap items-center gap-3">
        <h1 className="text-2xl font-semibold tracking-tight">{t.username}’s session on {t.project}</h1>
        <StatusBadge status={t.state} />
      </div>
      <div className="grid grid-cols-[minmax(0,1fr)] items-start gap-6 lg:grid-cols-[minmax(0,1fr)_20rem]">
        <Section title="Conversation" description="Read-only. Expand a command to see what it printed.">
          <ol className="mx-auto max-w-3xl space-y-4 p-4 sm:p-6">
            {t.entries.map((e, i) => <Entry key={i} e={e} who={t.username} />)}
          </ol>
        </Section>
        <div className="space-y-6">
          <Section title="Summary">
            <dl className="grid gap-4 p-4">
              <Fact label="Who">{t.username}</Fact>
              <Fact label="Branch"><span className="flex items-center gap-1.5 font-mono text-xs"><GitBranch className="h-3.5 w-3.5 text-muted-foreground" aria-hidden />{t.branch}</span></Fact>
              <Fact label="When">{formatDateTime(t.started)}{t.ended && ` · ${formatDuration(t.started, t.ended)}`}</Fact>
              <Fact label="Model">{modelLabel(t.model)}</Fact>
              <Fact label="Cost">{money(t.cost)} · {tokens(t.input_tokens + t.output_tokens)} tokens</Fact>
              <Fact label="Outcome">
                {OUTCOME[t.outcome.kind]}
                {t.outcome.detail && <span className="block text-xs text-muted-foreground">{t.outcome.detail}</span>}
                {t.outcome.url && <a href={t.outcome.url} target="_blank" rel="noreferrer" className="block text-xs text-primary hover:underline">Open it</a>}
              </Fact>
            </dl>
          </Section>
        </div>
      </div>
    </div>
  );
}

function Entry({ e, who }: { e: TranscriptEntry; who: string }) {
  const [open, setOpen] = useState(false);
  const time = <span className="text-2xs text-muted-foreground tabular-nums">{formatClock(e.at)}</span>;
  if (e.role === "system") return <li className="text-center text-xs text-muted-foreground">{e.text} {time}</li>;
  if (e.role === "user") {
    return (
      <li className="flex flex-col items-end gap-1">
        <span className="text-2xs text-muted-foreground">{e.author ?? who} · {formatClock(e.at)}</span>
        <div className="max-w-[85%] rounded-lg bg-accent px-3.5 py-2 text-sm whitespace-pre-wrap text-accent-foreground">{e.text}</div>
      </li>
    );
  }
  if (e.role === "tool" && e.tool) {
    return (
      <li className={cn("overflow-hidden rounded-md border", e.tool.error ? "border-tone-danger-border" : "border-border/60")}>
        <button type="button" onClick={() => setOpen((o) => !o)} aria-expanded={open} className="flex w-full items-center gap-2 bg-muted/40 px-3 py-1.5 text-left hover:bg-muted">
          <Terminal className={cn("h-3.5 w-3.5 shrink-0", e.tool.error ? toneText.danger : "text-muted-foreground")} aria-hidden />
          <span className="shrink-0 text-xs font-medium">{e.tool.name}</span>
          <span className="min-w-0 flex-1 truncate font-mono text-xs text-muted-foreground">{e.tool.summary}</span>
          {e.tool.error && <span className={cn("shrink-0 rounded border px-1.5 text-2xs", toneSurface.danger)}>Failed</span>}
          {time}
          {open ? <ChevronDown className="h-3.5 w-3.5 shrink-0 text-muted-foreground" /> : <ChevronRight className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />}
        </button>
        {open && <pre className="max-h-80 overflow-auto bg-terminal px-3 py-2 font-mono text-xs whitespace-pre-wrap text-terminal-foreground">{e.tool.output || "(no output)"}</pre>}
      </li>
    );
  }
  return <li className="prose-wb min-w-0 text-sm [&_pre]:overflow-x-auto"><ReactMarkdown remarkPlugins={[remarkGfm]} components={NEW_TAB_LINKS}>{e.text}</ReactMarkdown></li>;
}
