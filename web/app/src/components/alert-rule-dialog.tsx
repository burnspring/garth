import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";

import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Dialog, DialogBody, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { FieldError, FieldHelp } from "@/components/field-help";
import { Notice } from "@/components/notice";
import { api } from "@/lib/api";
import { AUDIENCE, CHANNEL, METRIC, SCOPE, allowsPercent, deliverySentence, ruleSentence } from "@/lib/alerts";
import type { AlertAudience, AlertChannel, AlertMetric, AlertRule, AlertScope } from "@/lib/types";
import { fieldErrorId } from "@/lib/utils";

type Draft = Pick<AlertRule, "scope" | "subject" | "subject_label" | "metric" | "threshold" | "unit" | "channels" | "audience" | "slack_channel">;

const BLANK_ADMIN: Draft = { scope: "org", metric: "month", threshold: 80, unit: "budget_pct", channels: ["in_app", "email"], audience: "admins" };
const BLANK_SELF: Draft = { scope: "self", subject: "me", metric: "month", threshold: 80, unit: "budget_pct", channels: ["in_app"], audience: "person" };

/**
 * Create or edit one alert rule. `mode` decides what can be watched: an
 * administrator picks the organization, everyone, a person or a project; a
 * person watches only their own spending and is the only one told.
 */
export function AlertRuleDialog({
  open, onOpenChange, mode, rule, preset,
}: {
  open: boolean;
  onOpenChange: (o: boolean) => void;
  mode: "admin" | "self";
  rule?: AlertRule | null;
  /** Prefill for a new rule, e.g. a person picked on People. */
  preset?: Partial<Draft>;
}) {
  const qc = useQueryClient();
  const [d, setD] = useState<Draft>(() => (rule ? { ...rule } : { ...(mode === "self" ? BLANK_SELF : BLANK_ADMIN), ...preset }));
  const [amount, setAmount] = useState(String(rule?.threshold ?? preset?.threshold ?? (mode === "self" ? BLANK_SELF : BLANK_ADMIN).threshold));
  const users = useQuery({ queryKey: ["admin-users"], queryFn: api.adminUsers, enabled: mode === "admin" });
  const projects = useQuery({ queryKey: ["projects"], queryFn: api.listProjects, enabled: mode === "admin" });
  const set = (p: Partial<Draft>) => setD((x) => {
    const n = { ...x, ...p };
    if (!allowsPercent(n.scope, n.metric)) n.unit = "usd";
    return n;
  });

  const n = Number(amount);
  const amountBad = !(amount.trim() !== "" && Number.isFinite(n) && n > 0) || (d.unit === "budget_pct" && n > 500);
  const needsSubject = d.scope === "user" || d.scope === "project";
  const subjectMissing = needsSubject && !d.subject;
  const noChannel = d.channels.length === 0;
  const slackMissing = d.channels.includes("slack") && !d.slack_channel?.trim();
  const invalid = amountBad || subjectMissing || noChannel || slackMissing;
  const preview = { ...d, threshold: amountBad ? 0 : n };

  const save = useMutation({
    mutationFn: () => api.saveAlert({ ...(rule ? { id: rule.id } : {}), ...d, threshold: n, enabled: rule?.enabled ?? true }),
    onSuccess: () => {
      toast.success(rule ? "Saved" : "Alert created", { description: `${ruleSentence(preview)}, ${deliverySentence(preview)}.` });
      qc.invalidateQueries({ queryKey: [mode === "self" ? "my-alerts" : "admin-alerts"] });
      onOpenChange(false);
    },
    onError: (e) => toast.error(`Couldn’t save the alert: ${(e as Error).message}`),
  });

  const userOptions = (users.data ?? []).filter((u) => u.status !== "invited");
  const scopes: AlertScope[] = ["org", "each_user", "user", "project"];
  const metrics: AlertMetric[] = ["month", "day", "rate", "session"];

  return (
    <Dialog open={open} onOpenChange={(o) => !save.isPending && onOpenChange(o)}>
      <DialogContent scrollable className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{rule ? "Edit alert" : "New spending alert"}</DialogTitle>
          <DialogDescription>
            {mode === "self" ? "Only you are told. Your budget is set by an administrator." : "Checked every minute against the gateway’s meter. An alert fires once when the line is crossed, and again only after the figure has dropped back below it."}
          </DialogDescription>
        </DialogHeader>
        <DialogBody>
          <form id="alert-form" className="space-y-5" onSubmit={(e) => { e.preventDefault(); if (!invalid) save.mutate(); }}>
            {mode === "admin" && (
              <div className="grid gap-3 sm:grid-cols-2">
                <div className="space-y-1.5">
                  <Label htmlFor="al-scope">Watch</Label>
                  <Select value={d.scope} onValueChange={(v) => set({ scope: v as AlertScope, subject: undefined, subject_label: undefined })}>
                    <SelectTrigger id="al-scope" className="w-full"><SelectValue>{(v) => (v ? SCOPE[v as AlertScope] : "Choose…")}</SelectValue></SelectTrigger>
                    <SelectContent>{scopes.map((s) => <SelectItem key={s} value={s}>{SCOPE[s]}</SelectItem>)}</SelectContent>
                  </Select>
                </div>
                {d.scope === "user" && (
                  <div className="space-y-1.5">
                    <Label htmlFor="al-user">Person</Label>
                    <Select value={d.subject ?? null} onValueChange={(v) => set({ subject: v as string, subject_label: userOptions.find((u) => u.username === v)?.display_name || (v as string) })}>
                      <SelectTrigger id="al-user" className="w-full"><SelectValue>{(v) => (v ? userOptions.find((u) => u.username === v)?.display_name || (v as string) : "Choose a person…")}</SelectValue></SelectTrigger>
                      <SelectContent>{userOptions.map((u) => <SelectItem key={u.username} value={u.username}>{u.display_name || u.username}</SelectItem>)}</SelectContent>
                    </Select>
                  </div>
                )}
                {d.scope === "project" && (
                  <div className="space-y-1.5">
                    <Label htmlFor="al-project">Project</Label>
                    <Select value={d.subject ?? null} onValueChange={(v) => set({ subject: v as string, subject_label: (projects.data ?? []).find((p) => p.id === v)?.name })}>
                      <SelectTrigger id="al-project" className="w-full"><SelectValue>{(v) => (v ? (projects.data ?? []).find((p) => p.id === v)?.name ?? d.subject_label ?? (v as string) : "Choose a project…")}</SelectValue></SelectTrigger>
                      <SelectContent>{(projects.data ?? []).map((p) => <SelectItem key={p.id} value={p.id}>{p.name}</SelectItem>)}</SelectContent>
                    </Select>
                  </div>
                )}
                {d.scope === "each_user" && (
                  <p className="self-end pb-2 text-xs text-muted-foreground">Checked for every person separately.</p>
                )}
              </div>
            )}

            <div className="grid gap-3 sm:grid-cols-[minmax(0,1fr)_9rem_auto]">
              <div className="space-y-1.5">
                <Label htmlFor="al-metric">When</Label>
                <Select value={d.metric} onValueChange={(v) => set({ metric: v as AlertMetric })}>
                  <SelectTrigger id="al-metric" className="w-full"><SelectValue>{(v) => (v ? METRIC[v as AlertMetric].label : "Choose…")}</SelectValue></SelectTrigger>
                  <SelectContent>{metrics.map((m) => <SelectItem key={m} value={m}>{METRIC[m].label}</SelectItem>)}</SelectContent>
                </Select>
              </div>
              <div className="space-y-1.5">
                <Label htmlFor="al-amount">Passes</Label>
                <div className="relative">
                  {d.unit === "usd" && <span className="pointer-events-none absolute top-1/2 left-2.5 -translate-y-1/2 text-sm text-muted-foreground">$</span>}
                  <Input id="al-amount" inputMode="decimal" value={amount} onChange={(e) => setAmount(e.target.value)}
                    className={d.unit === "usd" ? "pl-6 text-right tabular-nums" : "pr-7 text-right tabular-nums"}
                    aria-invalid={amountBad} aria-describedby={amountBad ? fieldErrorId("al-amount") : undefined} />
                  {d.unit === "budget_pct" && <span className="pointer-events-none absolute top-1/2 right-2.5 -translate-y-1/2 text-sm text-muted-foreground">%</span>}
                </div>
              </div>
              <div className="space-y-1.5">
                <Label htmlFor="al-unit">Of</Label>
                <Select value={d.unit} onValueChange={(v) => set({ unit: v as Draft["unit"] })} disabled={!allowsPercent(d.scope, d.metric)}>
                  <SelectTrigger id="al-unit" className="w-full sm:w-36"><SelectValue>{(v) => (v === "budget_pct" ? "the budget" : d.metric === "rate" ? "dollars an hour" : "dollars")}</SelectValue></SelectTrigger>
                  <SelectContent>
                    <SelectItem value="usd">{d.metric === "rate" ? "dollars an hour" : "dollars"}</SelectItem>
                    <SelectItem value="budget_pct">the budget</SelectItem>
                  </SelectContent>
                </Select>
              </div>
            </div>
            {amountBad && amount !== "" && <FieldError field="al-amount">{d.unit === "budget_pct" ? "A percentage above 0, up to 500." : "An amount above $0."}</FieldError>}
            {!allowsPercent(d.scope, d.metric) && (
              <FieldHelp>{d.metric === "rate" ? "A rate is dollars an hour." : d.metric === "session" ? "A session has no budget of its own." : "Projects have no budget, so the line is in dollars."}</FieldHelp>
            )}

            <fieldset className="space-y-2">
              <legend className="text-sm font-medium">Tell them</legend>
              <div className="flex flex-wrap gap-x-5 gap-y-2">
                {(["in_app", "email", "slack"] as AlertChannel[]).map((c) => (
                  <label key={c} className="flex items-center gap-2 text-sm">
                    <Checkbox checked={d.channels.includes(c)} onCheckedChange={(on) => set({ channels: on ? [...d.channels, c] : d.channels.filter((x) => x !== c) })} />
                    {CHANNEL[c]}
                  </label>
                ))}
              </div>
              {noChannel && <p className="text-xs text-destructive">Choose at least one way to be told.</p>}
              {d.channels.includes("slack") && (
                <div className="space-y-1.5 pt-1">
                  <Label htmlFor="al-slack">Slack channel</Label>
                  <Input id="al-slack" value={d.slack_channel ?? ""} onChange={(e) => set({ slack_channel: e.target.value })} placeholder="#garth-costs" className="font-mono md:text-xs" aria-invalid={slackMissing} />
                </div>
              )}
            </fieldset>

            {mode === "admin" && (d.scope === "each_user" || d.scope === "user") && (
              <div className="space-y-1.5">
                <Label htmlFor="al-aud">Who</Label>
                <Select value={d.audience} onValueChange={(v) => set({ audience: v as AlertAudience })}>
                  <SelectTrigger id="al-aud" className="w-full"><SelectValue>{(v) => (v ? AUDIENCE[v as AlertAudience] : "Choose…")}</SelectValue></SelectTrigger>
                  <SelectContent>{(["admins", "person", "both"] as AlertAudience[]).map((a) => <SelectItem key={a} value={a}>{AUDIENCE[a]}</SelectItem>)}</SelectContent>
                </Select>
              </div>
            )}

            <Notice tone="info" icon={null}>
              <span className="font-medium">{ruleSentence(preview)}</span>, {deliverySentence(preview)}.
            </Notice>
          </form>
        </DialogBody>
        <DialogFooter>
          <Button variant="outline" onClick={() => onOpenChange(false)} disabled={save.isPending}>Cancel</Button>
          <Button type="submit" form="alert-form" disabled={invalid || save.isPending}>{save.isPending ? "Saving…" : rule ? "Save alert" : "Create alert"}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
