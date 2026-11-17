import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { Plus, X } from "lucide-react";

import { Section } from "@/components/section";
import { ChoiceButtons } from "@/components/choice-buttons";
import { FieldHelp } from "@/components/field-help";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";
import { api } from "@/lib/api";
import type { EgressPolicy } from "@/lib/types";
import { SaveBar } from "@/components/save-bar";

/** Where a sandbox may connect beyond the gateway and git: the public internet, or only a list. */
export function EgressEditor() {
  const q = useQuery({ queryKey: ["egress"], queryFn: api.egressPolicy });
  if (!q.data) return <Skeleton className="h-48 w-full" />;
  return <Editor key={JSON.stringify(q.data)} saved={q.data} />;
}

function Editor({ saved }: { saved: EgressPolicy }) {
  const qc = useQueryClient();
  const { waiting = [], ...policy } = saved;
  const [d, setD] = useState<EgressPolicy>(policy);
  const [host, setHost] = useState("");
  const [why, setWhy] = useState("");
  const dirty = JSON.stringify(d) !== JSON.stringify(policy);
  const save = useMutation({
    mutationFn: () => api.saveEgressPolicy(d),
    onSuccess: (p) => { qc.invalidateQueries({ queryKey: ["egress"] }); toast.success(p.mode === "listed" ? `New sandboxes reach only ${p.destinations.length} listed destinations` : "New sandboxes reach the public internet"); },
    onError: (e) => toast.error(`Couldn’t save: ${(e as Error).message}`),
  });
  const add = () => {
    const h = host.trim().toLowerCase().replace(/^https?:\/\//, "").replace(/\/.*$/, "");
    if (!h || d.destinations.some((x) => x.host === h)) return;
    setD({ ...d, destinations: [...d.destinations, { host: h, why: why.trim() }] });
    setHost(""); setWhy("");
  };
  return (
    <Section id="egress" title="Allowed destinations" description="Where a session’s sandbox may connect, besides the model gateway and the project’s git. Applies to sandboxes started after a save.">
      <div className="space-y-4 p-4">
        <ChoiceButtons
          label="Sandbox internet access"
          value={d.mode}
          onChange={(v) => setD({ ...d, mode: v as EgressPolicy["mode"] })}
          options={[
            { value: "internet", label: "Public internet", hint: "Any public address on ports 80 and 443. Private ranges stay blocked." },
            { value: "listed", label: "Listed only (recommended)", hint: "Only the hosts below. Stops a session sending what it reads elsewhere; packages come from mirrors." },
          ]}
        />
        {d.mode === "listed" && (
          <>
            <ul className="divide-y divide-border/60 rounded-md border border-border/60">
              {d.destinations.map((x) => (
                <li key={x.host} className="flex items-center gap-3 px-3 py-1.5">
                  <span className="w-56 shrink-0 truncate font-mono text-xs">{x.host}</span>
                  <span className="min-w-0 flex-1 truncate text-xs text-muted-foreground">{x.why}</span>
                  <Button variant="ghost" size="icon-sm" aria-label={`Remove ${x.host}`} onClick={() => setD({ ...d, destinations: d.destinations.filter((y) => y.host !== x.host) })}><X className="h-4 w-4" /></Button>
                </li>
              ))}
            </ul>
            <div className="flex flex-wrap gap-2">
              <Input aria-label="Host" value={host} onChange={(e) => setHost(e.target.value)} placeholder="registry.npmjs.org" className="w-56 font-mono md:text-xs" />
              <Input aria-label="What it is for" value={why} onChange={(e) => setWhy(e.target.value)} onKeyDown={(e) => { if (e.key === "Enter") { e.preventDefault(); add(); } }} placeholder="What it’s for" className="min-w-40 flex-1" />
              <Button variant="outline" onClick={add} disabled={!host.trim()}><Plus className="h-4 w-4" /> Add</Button>
            </div>
            <FieldHelp>A host, or <span className="font-mono">*.example.com</span> for its subdomains.</FieldHelp>
          </>
        )}
        {d.mode === "listed" && waiting.some((w) => !d.destinations.some((x) => x.host === w.host)) && (
          <div className="space-y-1.5">
            <p className="text-sm font-medium">Waiting for a listing</p>
            <FieldHelp>Project secrets are bound to these hosts. Sandboxes can’t reach them, so the secrets go nowhere until a host is listed.</FieldHelp>
            <ul className="divide-y divide-border/60 rounded-md border border-border/60">
              {waiting.filter((w) => !d.destinations.some((x) => x.host === w.host)).map((w) => (
                <li key={w.host} className="flex items-center gap-3 px-3 py-1.5">
                  <span className="w-56 shrink-0 truncate font-mono text-xs">{w.host}</span>
                  <span className="min-w-0 flex-1 truncate text-xs text-muted-foreground">{w.projects.join(", ")}</span>
                  <Button variant="ghost" size="sm" onClick={() => setD({ ...d, destinations: [...d.destinations, { host: w.host, why: `Secret for ${w.projects.join(", ")}` }] })}><Plus className="h-4 w-4" /> List</Button>
                </li>
              ))}
            </ul>
          </div>
        )}
      </div>
      <SaveBar dirty={dirty} pending={save.isPending} invalid={d.mode === "listed" && d.destinations.length === 0} onSave={() => save.mutate()} onDiscard={() => setD(policy)} />
    </Section>
  );
}
