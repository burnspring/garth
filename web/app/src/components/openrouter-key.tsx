import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";

import { Section } from "@/components/section";
import { FieldHelp } from "@/components/field-help";
import { QueryError } from "@/components/query-error";
import { RelativeTime } from "@/components/relative-time";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Skeleton } from "@/components/ui/skeleton";
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from "@/components/ui/dialog";
import { api } from "@/lib/api";
import type { OpenRouterKey } from "@/lib/types";

/**
 * OpenRouter's key, on Admin → Models. Write-only: once saved, the page knows
 * its last four characters, who set it and when.
 */
export function OpenRouterKeySection() {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["openrouter-key"], queryFn: api.openRouterKey });
  const [draft, setDraft] = useState("");
  const [editing, setEditing] = useState(false);
  const [removing, setRemoving] = useState(false);
  const done = (k: OpenRouterKey) => {
    qc.setQueryData(["openrouter-key"], k);
    qc.invalidateQueries({ queryKey: ["openrouter-catalog"] });
    qc.invalidateQueries({ queryKey: ["model-catalog"] });
  };
  const save = useMutation({
    mutationFn: () => api.setOpenRouterKey(draft.trim()),
    onSuccess: (k) => { done(k); setDraft(""); setEditing(false); toast.success("Saved"); },
    onError: (e) => toast.error("Couldn’t save the key", { description: (e as Error).message }),
  });
  const remove = useMutation({
    mutationFn: api.removeOpenRouterKey,
    onSuccess: (k) => { done(k); setRemoving(false); toast.success("Removed the OpenRouter key"); },
    onError: (e) => toast.error("Couldn’t remove the key", { description: (e as Error).message }),
  });

  const k = q.data;
  const description = "Lets sessions use OpenRouter’s models beside Bedrock’s. Sessions never see it; Garth’s gateway adds it to each call.";
  let body: React.ReactNode;
  if (q.isLoading) body = <Skeleton className="h-9 w-full max-w-md" />;
  else if (q.error || !k) body = <QueryError title="The key’s state could not be read" error={q.error} fallback="Administrators only." onRetry={() => q.refetch()} />;
  else if (k.source === "settings" && k.key && !editing) {
    body = (
      <div className="flex flex-wrap items-center justify-between gap-3">
        <p className="text-sm">
          <span className="font-mono text-xs">sk-or-…{k.key.last4}</span>
          <span className="text-muted-foreground">, saved by {k.key.set_by} <RelativeTime iso={k.key.set_at} /></span>
        </p>
        <div className="flex gap-2">
          <Button variant="outline" size="sm" onClick={() => setEditing(true)}>Replace…</Button>
          <Button variant="outline" size="sm" onClick={() => setRemoving(true)}>Remove…</Button>
        </div>
      </div>
    );
  } else {
    const pending = save.isPending;
    body = (
      <form className="space-y-1.5" onSubmit={(e) => { e.preventDefault(); if (draft.trim()) save.mutate(); }}>
        <Label htmlFor="or-key">{editing ? "New key" : "API key"}</Label>
        <div className="flex max-w-xl flex-wrap gap-2">
          <Input id="or-key" type="password" autoComplete="off" spellCheck={false} placeholder="sk-or-v1-…" value={draft} onChange={(e) => setDraft(e.target.value)} className="min-w-0 flex-1 font-mono" disabled={pending} />
          {editing && <Button type="button" variant="outline" onClick={() => { setEditing(false); setDraft(""); }} disabled={pending}>Cancel</Button>}
          <Button type="submit" disabled={pending || !draft.trim()}>{pending ? "Checking…" : editing ? "Replace key" : "Save key"}</Button>
        </div>
        <FieldHelp>Checked with OpenRouter, then stored encrypted and never shown again. Takes effect at once.</FieldHelp>
      </form>
    );
  }

  return (
    <Section title="OpenRouter" description={description}>
      <div className="p-4">{body}</div>
      <Dialog open={removing} onOpenChange={(o) => !o && !remove.isPending && setRemoving(false)}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>Remove the OpenRouter key?</DialogTitle>
            <DialogDescription>Sessions can’t call OpenRouter models until a key is added again; the models stay listed here, and their usage history stays.</DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button variant="outline" onClick={() => setRemoving(false)} disabled={remove.isPending}>Cancel</Button>
            <Button variant="destructive" onClick={() => remove.mutate()} disabled={remove.isPending}>{remove.isPending ? "Removing…" : "Remove key"}</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </Section>
  );
}
