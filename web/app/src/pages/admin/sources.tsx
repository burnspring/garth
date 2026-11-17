import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { Plus, X } from "lucide-react";

import { PageHeader } from "@/components/page-header";
import { Section } from "@/components/section";
import { QueryError } from "@/components/query-error";
import { ChoiceButtons } from "@/components/choice-buttons";
import { FieldHelp } from "@/components/field-help";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Skeleton } from "@/components/ui/skeleton";
import { api } from "@/lib/api";
import { normalizeRepo, sourceRefusal } from "@/lib/sources";
import type { SourcePolicy } from "@/lib/types";
import { toneText } from "@/lib/tone";
import { plural } from "@/lib/format";
import { SaveBar } from "@/components/save-bar";

export function AdminSourcesPage() {
  const q = useQuery({ queryKey: ["source-policy"], queryFn: api.sourcePolicy });
  if (q.isLoading) return <Skeleton className="h-80 w-full max-w-3xl" />;
  if (q.error || !q.data) return <QueryError title="Trusted sources could not be read" error={q.error} fallback="Administrators only." onRetry={() => q.refetch()} />;
  return <SourcesEditor key="s" saved={q.data} />;
}

/** The mode, its list and nothing else are one decision, so they save together (Toft's source-policy editor). */
function SourcesEditor({ saved }: { saved: SourcePolicy }) {
  const qc = useQueryClient();
  const [draft, setDraft] = useState<SourcePolicy>(saved);
  const [adding, setAdding] = useState("");
  const [test, setTest] = useState("");
  const dirty = JSON.stringify(draft) !== JSON.stringify(saved);
  const save = useMutation({
    mutationFn: () => api.saveSourcePolicy(draft),
    onSuccess: (p) => {
      qc.setQueryData(["source-policy"], p);
      toast.success(p.mode === "off" ? "Importing is off — new projects start empty" : p.mode === "any" ? "Projects can be imported from any git URL" : `Projects can be imported from ${plural(p.patterns.length, "trusted source")}`);
    },
    onError: (e) => toast.error(`Couldn’t save: ${(e as Error).message}`),
  });
  const add = () => {
    const v = adding.trim();
    if (!v) return;
    const norm = v.endsWith("/*") ? normalizeRepo(v.slice(0, -2)) + "/*" : normalizeRepo(v);
    if (!draft.patterns.includes(norm)) setDraft({ ...draft, patterns: [...draft.patterns, norm] });
    setAdding("");
  };
  const refusal = test ? sourceRefusal(draft, test) : null;
  const emptyList = draft.mode === "listed" && draft.patterns.length === 0;

  return (
    <div className="max-w-3xl">
      <PageHeader title="Trusted sources" description="Which git repositories may become projects, and which a session may fetch as the person running it. Anything else is refused, even if they can read it." />
      <div className="space-y-6">
        <Section title="Importing projects">
          <div className="space-y-5 p-4">
            <ChoiceButtons
              label="Importing projects"
              value={draft.mode}
              onChange={(v) => setDraft({ ...draft, mode: v as SourcePolicy["mode"] })}
              options={[
                { value: "listed", label: "Trusted sources only", hint: "Only repositories matching the list below." },
                { value: "any", label: "Any git URL", hint: "Anyone may import any repository they can reach." },
                { value: "off", label: "Off", hint: "Projects start empty here; nothing is imported." },
              ]}
            />
            {draft.mode === "listed" && (
              <div className="space-y-3">
                <ul className="divide-y divide-border/60 rounded-md border border-border/60">
                  {draft.patterns.length === 0 && <li className="px-3 py-2.5 text-sm text-muted-foreground">No sources yet — nothing can be imported.</li>}
                  {draft.patterns.map((p) => (
                    <li key={p} className="flex items-center gap-2 px-3 py-1.5">
                      <span className="flex-1 font-mono text-xs">{p}</span>
                      <Button variant="ghost" size="icon-sm" aria-label={`Remove ${p}`} onClick={() => setDraft({ ...draft, patterns: draft.patterns.filter((x) => x !== p) })}><X className="h-4 w-4" /></Button>
                    </li>
                  ))}
                </ul>
                <div className="space-y-1.5">
                  <Label htmlFor="src-add">Add a source</Label>
                  <div className="flex gap-2">
                    <Input id="src-add" value={adding} onChange={(e) => setAdding(e.target.value)} onKeyDown={(e) => { if (e.key === "Enter") { e.preventDefault(); add(); } }} placeholder="github.com/your-org/*" className="font-mono md:text-xs" aria-describedby="src-add-help" />
                    <Button variant="outline" onClick={add} disabled={!adding.trim()}><Plus className="h-4 w-4" /> Add</Button>
                  </div>
                  <FieldHelp id="src-add-help">A host and path. <span className="font-mono">*</span> matches one name; a trailing <span className="font-mono">/*</span> matches everything under it.</FieldHelp>
                </div>
              </div>
            )}
          </div>
          <SaveBar dirty={dirty} pending={save.isPending} invalid={emptyList} onSave={() => save.mutate()} onDiscard={() => setDraft(saved)} />
        </Section>

        <Section title="Try a URL" description="Checks against the settings above, saved or not.">
          <div className="space-y-2 p-4">
            <Input aria-label="Repository URL to check" value={test} onChange={(e) => setTest(e.target.value)} placeholder="https://github.com/burnspring/billing.git" className="font-mono md:text-xs" />
            {test && <p className={`text-sm ${refusal ? toneText.danger : toneText.ok}`}>{refusal ?? `Allowed — ${normalizeRepo(test)}`}</p>}
          </div>
        </Section>

        <Section title="Existing projects">
          <p className="p-4 text-sm text-muted-foreground">A change here applies to new imports only. Projects already imported keep working; their source is shown on each project’s summary.</p>
        </Section>
      </div>
    </div>
  );
}
