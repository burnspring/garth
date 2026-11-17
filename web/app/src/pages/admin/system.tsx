import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { CircleCheck, CircleX, TriangleAlert } from "lucide-react";

import { PageHeader } from "@/components/page-header";
import { Section, Fact } from "@/components/section";
import { QueryError } from "@/components/query-error";
import { RelativeTime } from "@/components/relative-time";
import { Notice } from "@/components/notice";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { api } from "@/lib/api";
import { formatGB } from "@/lib/bytes";
import { formatDateTime } from "@/lib/time";
import { toneText } from "@/lib/tone";
import type { CheckState, HealthCheck } from "@/lib/types";
import { facts, plural } from "@/lib/format";

const ICON: Record<CheckState, { icon: typeof CircleCheck; tone: "ok" | "attention" | "danger"; word: string }> = {
  ok: { icon: CircleCheck, tone: "ok", word: "Passing" },
  warn: { icon: TriangleAlert, tone: "attention", word: "Worth a look" },
  fail: { icon: CircleX, tone: "danger", word: "Failing" },
};
const GROUPS: HealthCheck["group"][] = ["Control plane", "Cluster", "Model gateway", "Storage", "Integrations"];

/**
 * Admin → System: is everything Garth leans on answering, and what is
 * running. The checks are what a support conversation starts with; the
 * versions are what it asks next.
 */
export function AdminSystemPage() {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["system"], queryFn: api.systemInfo });
  const recheck = useMutation({
    mutationFn: api.checkSystem,
    onSuccess: (x) => {
      qc.setQueryData(["system"], x);
      const bad = x.checks.filter((c) => c.state === "fail").length;
      if (bad) toast.error(`${plural(bad, "check")} failing`); else toast.success("Every check ran");
    },
    onError: (e) => toast.error(`Couldn’t run the checks: ${(e as Error).message}`),
  });
  const header = (
    <PageHeader
      title="System"
      description="Whether the cluster, the model gateway, storage and the integrations answer — and the versions of everything a session runs."
      actions={<Button variant="outline" onClick={() => recheck.mutate()} disabled={recheck.isPending || !q.data}>{recheck.isPending ? "Checking…" : "Run checks again"}</Button>}
    />
  );
  if (q.isLoading) return <div>{header}<Skeleton className="h-96 w-full" /></div>;
  if (q.error || !q.data) return <div>{header}<QueryError title="System information could not be read" error={q.error} fallback="Administrators only." onRetry={() => q.refetch()} /></div>;
  const s = q.data;
  const fails = s.checks.filter((c) => c.state === "fail");
  const warns = s.checks.filter((c) => c.state === "warn");

  return (
    <div>
      {header}
      {fails.length > 0 ? (
        <Notice size="md" tone="danger" className="mb-6" title={`${plural(fails.length, "check")} failing`}>
          {fails.map((f) => f.name).join(", ")}. Sessions keep running; what each one touches is said beside it below.
        </Notice>
      ) : warns.length > 0 ? (
        <Notice size="md" tone="attention" className="mb-6" title="Everything answers">{warns.length} worth a look: {warns.map((w) => w.name).join(", ")}.</Notice>
      ) : (
        <Notice size="md" tone="ok" className="mb-6" title="Every check passes" />
      )}

      <div className="grid grid-cols-[minmax(0,1fr)] items-start gap-6 lg:grid-cols-[minmax(0,1fr)_22rem]">
        <Section title="Checks" description={`Run ${formatDateTime(s.checked_at)} — every few minutes, and when you ask.`}>
          <div className="divide-y divide-border/60">
            {GROUPS.map((g) => {
              const rows = s.checks.filter((c) => c.group === g);
              if (!rows.length) return null;
              return (
                <div key={g} className="px-4 py-3">
                  <h3 className="mb-1.5 text-sm font-semibold">{g}</h3>
                  <ul className="space-y-2">
                    {rows.map((c) => {
                      const m = ICON[c.state];
                      const Icon = m.icon;
                      return (
                        <li key={c.id} className="flex items-start gap-2.5 text-sm">
                          <Icon className={`mt-0.5 h-4 w-4 shrink-0 ${toneText[m.tone]}`} aria-label={m.word} />
                          <div className="min-w-0 flex-1">
                            <p className="font-medium">{c.name}</p>
                            <p className="text-xs break-words text-muted-foreground">{c.detail}</p>
                          </div>
                          <span className="shrink-0 text-xs text-muted-foreground tabular-nums">{c.took_ms} ms</span>
                        </li>
                      );
                    })}
                  </ul>
                </div>
              );
            })}
          </div>
        </Section>

        <div className="space-y-6">
          <Section title="Garth">
            <dl className="grid gap-4 p-4">
              <Fact label="Version"><span className="font-mono text-xs">{s.version} · {s.commit}</span></Fact>
              <Fact label="Built">{formatDateTime(s.built_at)} · {s.go}</Fact>
              <Fact label="Up since"><RelativeTime iso={s.started_at} /></Fact>
              <Fact label="Host"><span className="font-mono text-xs">{s.host}</span></Fact>
              <Fact label="Data"><span className="font-mono text-xs break-all">{s.data_dir}</span></Fact>
              <Fact label="Stored tokens">{s.credential_key.kind === "kms"
                ? <>Encrypted with KMS key <span className="font-mono text-xs">{s.credential_key.id}</span></>
                : <span className={toneText.attention}>Encrypted with a key in the data directory, beside them. Use a KMS key.</span>}</Fact>
              <Fact label="Database">{facts(formatGB(s.database.size), plural(s.database.users, "person", "people"), plural(s.database.projects, "project"), plural(s.database.sessions, "session"))}</Fact>
            </dl>
          </Section>
          <Section title="Cluster">
            <dl className="grid gap-4 p-4">
              <Fact label="Kubernetes">{s.cluster.name ? <>{s.cluster.name} <span className="font-mono text-xs">{s.cluster.version}</span> · {plural(s.cluster.nodes, "node")}</> : null}</Fact>
              <Fact label="agent-sandbox"><span className="font-mono text-xs">{s.cluster.agent_sandbox}</span></Fact>
              <Fact label="Runtime classes">{s.cluster.runtime_classes.join(", ")}</Fact>
            </dl>
          </Section>
          <Section title="In every session">
            <ul className="divide-y divide-border/60">
              {s.components.map((c) => (
                <li key={c.name} className="px-4 py-2.5 text-sm">
                  <div className="flex justify-between gap-3"><span>{c.name}</span><span className="font-mono text-xs text-muted-foreground">{c.version}</span></div>
                  {c.note && <p className="text-xs text-muted-foreground">{c.note}</p>}
                </li>
              ))}
            </ul>
          </Section>
        </div>
      </div>
    </div>
  );
}
