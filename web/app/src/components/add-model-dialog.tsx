import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { ExternalLink } from "lucide-react";

import { Button } from "@/components/ui/button";
import {
  Dialog, DialogBody, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Skeleton } from "@/components/ui/skeleton";
import { Notice } from "@/components/notice";
import { FieldHelp } from "@/components/field-help";
import { StatusBadge } from "@/components/status-badge";
import { ChoiceButtons } from "@/components/choice-buttons";
import { Switch } from "@/components/ui/switch";
import { api } from "@/lib/api";
import type { CatalogModel, OpenRouterModel } from "@/lib/types";
import { cn } from "@/lib/utils";

const ACCESS: Record<CatalogModel["access"], { label: string; tone: "ok" | "attention" | "neutral" }> = {
  granted: { label: "Access granted", tone: "ok" },
  pending: { label: "Access requested", tone: "attention" },
  not_requested: { label: "No access", tone: "neutral" },
};

type Price = { input: string; output: string; cache_read: string; cache_write: string };

/** Pick a model Bedrock offers here (or name one by id), or one OpenRouter lists; check its price, and offer it. */
export function AddModelDialog({ open, onOpenChange }: { open: boolean; onOpenChange: (o: boolean) => void }) {
  const qc = useQueryClient();
  const [source, setSource] = useState<"bedrock" | "openrouter">("bedrock");
  const [pick, setPick] = useState<string | null>(null);
  const cat = useQuery({ queryKey: ["model-catalog"], queryFn: api.modelCatalog, enabled: open && source === "bedrock" });
  const orq = useQuery({ queryKey: ["openrouter-catalog"], queryFn: api.openRouterCatalog, enabled: open && source === "openrouter" });
  const [find, setFind] = useState("");
  const [freeOnly, setFreeOnly] = useState(true);
  const orChosen = source === "openrouter" ? orq.data?.models.find((m) => m.id === pick) : undefined;
  const [custom, setCustom] = useState({ id: "", label: "" });
  const [price, setPrice] = useState<Price>({ input: "", output: "", cache_read: "", cache_write: "" });
  const chosen = source === "bedrock" ? cat.data?.find((m) => m.id === pick) : undefined;
  const isCustom = pick === "custom";

  const choose = (m: CatalogModel | "custom") => {
    if (m === "custom") {
      setPick("custom");
      setPrice({ input: "", output: "", cache_read: "", cache_write: "" });
      return;
    }
    setPick(m.id);
    setPrice({ input: String(m.input_per_mtok), output: String(m.output_per_mtok), cache_read: String(m.cache_read_per_mtok), cache_write: String(m.cache_write_per_mtok) });
  };
  const nums = Object.values(price).map(Number);
  const priceBad = nums.some((n, i) => Object.values(price)[i] === "" || !(n >= 0));
  const blocked = !!chosen && chosen.access !== "granted";
  const invalid = !pick || priceBad || blocked || (isCustom && (!custom.id.trim() || !custom.label.trim())) || (source === "openrouter" && !orChosen);
  const chooseOR = (m: OpenRouterModel) => {
    setPick(m.id);
    setPrice({ input: String(m.input_per_mtok), output: String(m.output_per_mtok), cache_read: String(m.cache_read_per_mtok), cache_write: String(m.cache_write_per_mtok) });
  };
  const switchSource = (v: "bedrock" | "openrouter") => { setSource(v); setPick(null); };
  const q = find.trim().toLowerCase();
  const orList = (orq.data?.models ?? []).filter((m) => (!freeOnly || m.free) && (!q || `${m.name} ${m.id}`.toLowerCase().includes(q)));
  const name = source === "openrouter" ? orChosen?.name : isCustom ? custom.label : chosen?.label;

  const add = useMutation({
    mutationFn: () => api.adminAddModel({
      id: source === "openrouter" ? orChosen!.id : isCustom ? custom.id.trim() : chosen!.id,
      label: source === "openrouter" ? orChosen!.name : isCustom ? custom.label.trim() : chosen!.label,
      provider: source === "openrouter" ? "OpenRouter" : "Amazon Bedrock",
      enabled: true,
      input_per_mtok: Number(price.input), output_per_mtok: Number(price.output),
      cache_read_per_mtok: Number(price.cache_read), cache_write_per_mtok: Number(price.cache_write),
    }),
    onSuccess: (data) => {
      qc.setQueryData(["admin-models"], data);
      qc.invalidateQueries({ queryKey: ["model-catalog"] });
      qc.invalidateQueries({ queryKey: ["openrouter-catalog"] });
      toast.success(`${name} is offered to everyone`);
      onOpenChange(false);
    },
    onError: (e) => toast.error(`Couldn’t add the model: ${(e as Error).message}`),
  });

  const priceField = (k: keyof Price, label: string) => (
    <div className="space-y-1">
      <Label htmlFor={`mp-${k}`} className="text-xs">{label}</Label>
      <div className="relative">
        <span className="pointer-events-none absolute top-1/2 left-2.5 -translate-y-1/2 text-sm text-muted-foreground">$</span>
        <Input id={`mp-${k}`} inputMode="decimal" value={price[k]} onChange={(e) => setPrice({ ...price, [k]: e.target.value })} className="pl-6 text-right tabular-nums" />
      </div>
    </div>
  );

  return (
    <Dialog open={open} onOpenChange={(o) => !add.isPending && onOpenChange(o)}>
      <DialogContent scrollable className="sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>Add a model</DialogTitle>
          <DialogDescription>{source === "bedrock" ? "Models Amazon Bedrock offers in us-east-1. A model must be granted to this AWS account before sessions can use it." : "Models OpenRouter lists. Calls go through Garth with the control plane’s OpenRouter key and are metered like Bedrock’s."}</DialogDescription>
        </DialogHeader>
        <DialogBody className="space-y-5">
          <ChoiceButtons
            label="Provider"
            value={source}
            onChange={(v) => switchSource(v as "bedrock" | "openrouter")}
            options={[{ value: "bedrock", label: "Amazon Bedrock", hint: "Claude, on this AWS account." }, { value: "openrouter", label: "OpenRouter", hint: "Many vendors’ models, free ones included." }]}
          />
          {source === "openrouter" ? (
            <OpenRouterList loading={orq.isLoading} configured={orq.data?.configured ?? true} error={orq.data?.error ?? (orq.error as Error | null)?.message} models={orList} pick={pick} onPick={chooseOR} find={find} setFind={setFind} freeOnly={freeOnly} setFreeOnly={setFreeOnly} />
          ) : cat.isLoading ? (
            <div className="space-y-2">{[0, 1, 2, 3].map((i) => <Skeleton key={i} className="h-12 w-full" />)}</div>
          ) : (
            <div role="radiogroup" aria-label="Model" className="divide-y divide-border/60 rounded-md border border-border/60">
              {(cat.data ?? []).map((m) => (
                <button
                  key={m.id}
                  type="button"
                  role="radio"
                  aria-checked={pick === m.id}
                  disabled={m.added}
                  onClick={() => choose(m)}
                  className={cn("flex w-full items-center gap-3 px-3 py-2.5 text-left transition-colors disabled:cursor-default", pick === m.id ? "bg-accent" : "hover:bg-muted/60", m.added && "opacity-60")}
                >
                  <span className={cn("flex h-4 w-4 shrink-0 items-center justify-center rounded-full border", pick === m.id ? "border-primary" : "border-input")}>{pick === m.id && <span className="h-2 w-2 rounded-full bg-primary" />}</span>
                  <span className="min-w-0 flex-1">
                    <span className="block text-sm font-medium">{m.label}</span>
                    <span className="block truncate font-mono text-xs text-muted-foreground">{m.id}</span>
                  </span>
                  <span className="hidden text-xs text-muted-foreground tabular-nums sm:block">{m.context} · ${m.input_per_mtok} / ${m.output_per_mtok}</span>
                  {m.added ? <StatusBadge status="added" label="Added" tone="neutral" /> : <StatusBadge status={m.access} label={ACCESS[m.access].label} tone={ACCESS[m.access].tone} />}
                </button>
              ))}
              <button type="button" role="radio" aria-checked={isCustom} onClick={() => choose("custom")} className={cn("flex w-full items-center gap-3 px-3 py-2.5 text-left", isCustom ? "bg-accent" : "hover:bg-muted/60")}>
                <span className={cn("flex h-4 w-4 shrink-0 items-center justify-center rounded-full border", isCustom ? "border-primary" : "border-input")}>{isCustom && <span className="h-2 w-2 rounded-full bg-primary" />}</span>
                <span className="min-w-0 flex-1">
                  <span className="block text-sm font-medium">Another model or inference profile</span>
                  <span className="block text-xs text-muted-foreground">By its Bedrock id or ARN, e.g. an application inference profile for cost tracking</span>
                </span>
              </button>
            </div>
          )}

          {blocked && (
            <Notice
              tone={chosen!.access === "pending" ? "attention" : "neutral"}
              title={chosen!.access === "pending" ? "AWS hasn’t granted it yet" : "This account has no access yet"}
              action={<a href="https://us-east-1.console.aws.amazon.com/bedrock/home?region=us-east-1#/modelaccess" target="_blank" rel="noopener noreferrer" className="inline-flex items-center gap-1 text-sm font-medium text-primary hover:underline">Bedrock model access <ExternalLink className="h-3.5 w-3.5" /></a>}
            >
              {chosen!.access === "pending" ? "Access was requested; it can be added once AWS grants it." : "Request access in the Bedrock console first. Anthropic models ask for a short use-case form, once per account."}
            </Notice>
          )}

          {isCustom && (
            <div className="grid gap-3 sm:grid-cols-2">
              <div className="space-y-1.5">
                <Label htmlFor="mc-id">Model id or ARN</Label>
                <Input id="mc-id" value={custom.id} onChange={(e) => setCustom({ ...custom, id: e.target.value })} placeholder="arn:aws:bedrock:us-east-1:…:application-inference-profile/…" className="font-mono md:text-xs" />
              </div>
              <div className="space-y-1.5">
                <Label htmlFor="mc-label">Name people see</Label>
                <Input id="mc-label" value={custom.label} onChange={(e) => setCustom({ ...custom, label: e.target.value })} placeholder="Claude Sonnet 4.6 (team profile)" />
              </div>
            </div>
          )}

          {pick && !blocked && (
            <div className="space-y-2">
              <p className="text-sm font-medium">Price per million tokens</p>
              <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
                {priceField("input", "Input")}
                {priceField("output", "Output")}
                {priceField("cache_read", "Cache read")}
                {priceField("cache_write", "Cache write")}
              </div>
              <FieldHelp>{source === "openrouter" ? "From OpenRouter’s list. Spend is metered at what OpenRouter reports it charged, or at these rates when it doesn’t say." : isCustom ? "Enter the rates AWS bills for it; every cost figure here is priced from them." : "Filled in from the list price. Change them if your agreement with AWS differs — costs are metered at these rates."}</FieldHelp>
            </div>
          )}
        </DialogBody>
        <DialogFooter>
          <Button variant="outline" onClick={() => onOpenChange(false)} disabled={add.isPending}>Cancel</Button>
          <Button onClick={() => add.mutate()} disabled={invalid || add.isPending}>{add.isPending ? "Adding…" : "Add model"}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

/** OpenRouter's models, searchable, free ones by default. A model that can't call tools can't drive the agent, so it can't be picked. */
function OpenRouterList({ loading, configured, error, models, pick, onPick, find, setFind, freeOnly, setFreeOnly }: {
  loading: boolean; configured: boolean; error?: string; models: OpenRouterModel[]; pick: string | null; onPick: (m: OpenRouterModel) => void;
  find: string; setFind: (v: string) => void; freeOnly: boolean; setFreeOnly: (v: boolean) => void;
}) {
  if (!configured) return <Notice tone="neutral" title="OpenRouter isn’t set up">Add its key under OpenRouter on this page; its models then appear here.</Notice>;
  if (error) return <Notice tone="danger" title="OpenRouter’s models couldn’t be read">{error}</Notice>;
  const shown = models.slice(0, 100);
  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center gap-3">
        <Input aria-label="Find a model" placeholder="Find a model…" value={find} onChange={(e) => setFind(e.target.value)} className="min-w-0 flex-1" />
        <label className="flex items-center gap-2 text-sm"><Switch checked={freeOnly} onCheckedChange={setFreeOnly} aria-label="Free models only" /> Free only</label>
      </div>
      {freeOnly && <p className="text-xs text-muted-foreground">Free models are rate-limited by OpenRouter, and some of their providers keep prompts to train on. Don’t use them on code you can’t share.</p>}
      {loading ? (
        <div className="space-y-2">{[0, 1, 2, 3].map((i) => <Skeleton key={i} className="h-12 w-full" />)}</div>
      ) : shown.length === 0 ? (
        <p className="py-6 text-center text-sm text-muted-foreground">No models match.</p>
      ) : (
        <div role="radiogroup" aria-label="Model" className="max-h-80 divide-y divide-border/60 overflow-y-auto rounded-md border border-border/60">
          {shown.map((m) => {
            const off = m.added || !m.tools;
            return (
              <button
                key={m.id}
                type="button"
                role="radio"
                aria-checked={pick === m.id}
                disabled={off}
                onClick={() => onPick(m)}
                className={cn("flex w-full items-center gap-3 px-3 py-2.5 text-left transition-colors disabled:cursor-default", pick === m.id ? "bg-accent" : "hover:bg-muted/60", off && "opacity-60")}
              >
                <span className={cn("flex h-4 w-4 shrink-0 items-center justify-center rounded-full border", pick === m.id ? "border-primary" : "border-input")}>{pick === m.id && <span className="h-2 w-2 rounded-full bg-primary" />}</span>
                <span className="min-w-0 flex-1">
                  <span className="block truncate text-sm font-medium">{m.name}</span>
                  <span className="block truncate font-mono text-xs text-muted-foreground">{m.id}</span>
                </span>
                <span className="hidden text-xs text-muted-foreground tabular-nums sm:block">{m.context ? `${Math.round(m.context / 1000)}K` : ""}{m.free ? "" : ` · $${m.input_per_mtok.toFixed(2)} / $${m.output_per_mtok.toFixed(2)}`}</span>
                {m.added ? <StatusBadge status="added" label="Added" tone="neutral" /> : !m.tools ? <StatusBadge status="no-tools" label="No tool use" tone="neutral" /> : m.free ? <StatusBadge status="free" label="Free" tone="ok" /> : null}
              </button>
            );
          })}
        </div>
      )}
      {models.length > shown.length && <p className="text-xs text-muted-foreground">Showing 100 of {models.length}; narrow the search to see others.</p>}
    </div>
  );
}
