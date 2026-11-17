import { useState } from "react";
import { Link } from "react-router-dom";
import { useMutation, useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { X } from "lucide-react";

import { Section } from "@/components/section";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { api } from "@/lib/api";

/**
 * A person's or a group's tags: key and value, one value per key. Only
 * administrators change them; everyone else sees them, when there are any.
 * Setting a key that is already there replaces its value.
 */
export function TagsSection({
  tags,
  editable,
  onSave,
  description,
}: {
  tags: Record<string, string>;
  editable: boolean;
  /** Replaces the whole set; resolves once saved. */
  onSave: (next: Record<string, string>) => Promise<unknown>;
  description?: string;
}) {
  const defined = useQuery({ queryKey: ["admin-tags"], queryFn: api.tags, enabled: editable });
  const [key, setKey] = useState("");
  const [value, setValue] = useState("");
  const save = useMutation({
    mutationFn: ({ next }: { next: Record<string, string>; say: string }) => onSave(next),
    onSuccess: (_r, { say }) => { toast.success(say); setValue(""); },
    onError: (e) => toast.error(`Couldn’t save the tags: ${(e as Error).message}`),
  });
  const keys = Object.keys(tags).sort();
  if (!editable && keys.length === 0) return null;
  const known = defined.data ?? [];
  const values = known.find((t) => t.key === key)?.values ?? [];
  const set = () => {
    if (!key || !value.trim()) return;
    save.mutate({ next: { ...tags, [key]: value.trim() }, say: `Set ${key} to “${value.trim()}”` });
  };
  const remove = (k: string) => {
    const next = { ...tags };
    delete next[k];
    save.mutate({ next, say: `Removed ${k}` });
  };

  return (
    <Section title="Tags" description={description ?? (editable ? "Set by administrators. A cost-allocation tag splits spend under Admin → Costs." : "Set by administrators.")}>
      {keys.length === 0 ? (
        // Where tags can be set but none exist anywhere, the footer below says so; once is enough.
        editable && known.length === 0 && !defined.isLoading ? null : <p className="p-4 text-sm text-muted-foreground">No tags.</p>
      ) : (
        <ul className="divide-y divide-border/60">
          {keys.map((k) => (
            <li key={k} className="flex items-center gap-2 px-4 py-2 text-sm">
              <span className="font-mono text-xs text-muted-foreground">{k}</span>
              <span className="min-w-0 flex-1 truncate">{tags[k]}</span>
              {editable && (
                <Button variant="ghost" size="icon-xs" aria-label={`Remove ${k}`} disabled={save.isPending} onClick={() => remove(k)}><X className="h-3.5 w-3.5" /></Button>
              )}
            </li>
          ))}
        </ul>
      )}
      {editable && (
        <div className="space-y-1.5 border-t border-border/60 p-4">
          {known.length === 0 && !defined.isLoading ? (
            <p className="text-xs text-muted-foreground">No tags exist yet. Add one under <Link to="/admin/tags" className="underline">Admin → Tags</Link>.</p>
          ) : (
            <>
              <p className="text-sm font-medium">Set a tag</p>
              <div className="flex flex-wrap gap-2">
                <Select value={key} onValueChange={(v) => setKey((v as string) ?? "")}>
                  <SelectTrigger size="sm" className="w-36" aria-label="Tag"><SelectValue>{(v) => (v ? String(v) : "Tag")}</SelectValue></SelectTrigger>
                  <SelectContent>{known.map((t) => <SelectItem key={t.key} value={t.key}>{t.key}</SelectItem>)}</SelectContent>
                </Select>
                <Input aria-label="Value" list="tag-values" className="h-8 min-w-0 flex-1" placeholder={key && tags[key] ? tags[key] : "value"} value={value} onChange={(e) => setValue(e.target.value)} onKeyDown={(e) => { if (e.key === "Enter") { e.preventDefault(); set(); } }} maxLength={64} />
                <datalist id="tag-values">{values.map((v) => <option key={v} value={v} />)}</datalist>
                <Button variant="outline" size="sm" onClick={set} disabled={!key || !value.trim() || save.isPending}>{save.isPending ? "Saving…" : "Set"}</Button>
              </div>
            </>
          )}
        </div>
      )}
    </Section>
  );
}
