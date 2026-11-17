import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";

import { PageHeader } from "@/components/page-header";
import { Section } from "@/components/section";
import { QueryError } from "@/components/query-error";
import { FieldRow } from "@/components/field-row";
import { Notice } from "@/components/notice";
import { StatusBadge } from "@/components/status-badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Skeleton } from "@/components/ui/skeleton";
import { Switch } from "@/components/ui/switch";
import { api } from "@/lib/api";
import { formatDateTime } from "@/lib/time";
import type { NotifySettings } from "@/lib/types";
import { SaveBar } from "@/components/save-bar";

const ROWS = "divide-y divide-border/60 px-4 [&>*]:py-3.5";
const TLS: Record<NotifySettings["email"]["tls"], string> = { starttls: "STARTTLS", tls: "TLS", none: "None" };

/** How Garth reaches people: spending alerts, invitations, approvals. */
export function AdminNotificationsPage() {
  const q = useQuery({ queryKey: ["notify"], queryFn: api.notify });
  if (q.isLoading) return <Skeleton className="h-96 w-full max-w-3xl" />;
  if (q.error || !q.data) return <QueryError title="Notification settings could not be read" error={q.error} fallback="Administrators only." onRetry={() => q.refetch()} />;
  return (
    <div className="max-w-3xl">
      <PageHeader title="Email and Slack" description="How Garth reaches people outside the app: spending alerts, invitations and account approvals." />
      <div className="space-y-6">
        <EmailCard key={"e" + q.data.email.password_set} s={q.data} />
        <SlackCard key={"s" + q.data.slack.token_set} s={q.data} />
      </div>
    </div>
  );
}

/** The transport, its credential and the Send switch are one decision, so they save together (Toft's Admin → Email). */
function EmailCard({ s }: { s: NotifySettings }) {
  const qc = useQueryClient();
  const e = s.email;
  const init = { enabled: e.enabled, host: e.host, port: String(e.port), tls: e.tls, username: e.username, from: e.from, admin_address: e.admin_address ?? "", password: "" };
  const [d, setD] = useState(init);
  const [to, setTo] = useState("");
  const dirty = JSON.stringify(d) !== JSON.stringify(init);
  const portBad = !(Number(d.port) > 0 && Number(d.port) < 65536);
  const save = useMutation({
    mutationFn: () => api.saveNotify({ email: { ...d, port: Number(d.port), password: d.password || undefined } }),
    onSuccess: (x) => { qc.setQueryData(["notify"], x); toast.success(x.email.enabled ? `Garth sends email through ${x.email.host}` : "Saved — Garth doesn’t send email"); },
    onError: (err) => toast.error(`Couldn’t save: ${(err as Error).message}`),
  });
  const test = useMutation({ mutationFn: () => api.testNotify("email", to), onSuccess: (x) => { qc.setQueryData(["notify"], x); x.email.last_test?.ok ? toast.success(`Test email sent to ${to}`) : toast.error("Couldn’t send the test email"); } });
  const f = (k: "host" | "username" | "from" | "admin_address", label: string, help: string) => (
    <FieldRow htmlFor={`em-${k}`} label={label} help={help}><Input id={`em-${k}`} value={d[k]} onChange={(ev) => setD({ ...d, [k]: ev.target.value })} className={k === "host" ? "font-mono md:text-xs" : undefined} /></FieldRow>
  );
  return (
    <Section title="Email" actions={<StatusBadge status={e.enabled ? "active" : "inactive"} label={e.enabled ? "Sending" : "Off"} />}>
      <div className={ROWS}>
        <FieldRow htmlFor="em-on" label="Send email" help="When off, alerts that ask for email are shown in Garth only.">
          <Switch id="em-on" checked={d.enabled} onCheckedChange={(v) => setD({ ...d, enabled: v })} />
        </FieldRow>
        {f("host", "SMTP server", "Your relay, e.g. email-smtp.us-east-1.amazonaws.com.")}
        <FieldRow htmlFor="em-port" label="Port and security" help={portBad ? "A port between 1 and 65535." : "587 with STARTTLS, or 465 with TLS."}>
          <div className="flex w-full gap-2">
            <Input id="em-port" inputMode="numeric" value={d.port} onChange={(ev) => setD({ ...d, port: ev.target.value })} className="w-24 text-right tabular-nums" aria-invalid={portBad} />
            <Select value={d.tls} onValueChange={(v) => setD({ ...d, tls: v as typeof d.tls })}>
              <SelectTrigger className="flex-1" aria-label="Connection security"><SelectValue>{(v) => TLS[v as typeof d.tls]}</SelectValue></SelectTrigger>
              <SelectContent>{Object.entries(TLS).map(([k, v]) => <SelectItem key={k} value={k}>{v}</SelectItem>)}</SelectContent>
            </Select>
          </div>
        </FieldRow>
        {f("username", "User name", "Leave empty if the relay needs none.")}
        <FieldRow htmlFor="em-pass" label="Password" help={e.password_set ? "Leave blank to keep the stored password." : "Stored encrypted; never shown again."}>
          <Input id="em-pass" type="password" autoComplete="new-password" value={d.password} onChange={(ev) => setD({ ...d, password: ev.target.value })} placeholder={e.password_set ? "•••••••• (unchanged)" : ""} />
        </FieldRow>
        {f("from", "From", "The sender people see.")}
        {f("admin_address", "Administrators’ address", "Where administrator mail goes — newcomers waiting, spending alerts — e.g. a group like admins@example.com. Empty: each administrator’s own address.")}
      </div>
      <SaveBar dirty={dirty} pending={save.isPending} invalid={portBad || (d.enabled && !d.host)} onSave={() => save.mutate()} onDiscard={() => setD(init)} />
      <div className="space-y-3 border-t border-border/60 p-4">
        {e.last_test && <Notice tone={e.last_test.ok ? "ok" : "danger"} title={e.last_test.ok ? "Test sent" : "Test failed"}>{e.last_test.message} <span className="text-muted-foreground">({formatDateTime(e.last_test.at)})</span></Notice>}
        <div className="flex flex-wrap gap-2">
          <Input aria-label="Send the test to" type="email" placeholder="you@example.com" value={to} onChange={(ev) => setTo(ev.target.value)} className="w-64" />
          <Button variant="outline" onClick={() => test.mutate()} disabled={test.isPending || dirty || !to.includes("@")}>{test.isPending ? "Sending…" : "Send test email"}</Button>
          {dirty && <span className="self-center text-xs text-muted-foreground">Save first; the test uses the stored settings.</span>}
        </div>
      </div>
    </Section>
  );
}

function SlackCard({ s }: { s: NotifySettings }) {
  const qc = useQueryClient();
  const sl = s.slack;
  const init = { enabled: sl.enabled, default_channel: sl.default_channel, token: "" };
  const [d, setD] = useState(init);
  const dirty = JSON.stringify(d) !== JSON.stringify(init);
  const save = useMutation({
    mutationFn: () => api.saveNotify({ slack: { ...d, token: d.token || undefined } }),
    onSuccess: (x) => { qc.setQueryData(["notify"], x); toast.success(x.slack.enabled ? `Alerts can post to Slack, by default to ${x.slack.default_channel}` : "Saved — Garth doesn’t post to Slack"); },
    onError: (err) => toast.error(`Couldn’t save: ${(err as Error).message}`),
  });
  const test = useMutation({ mutationFn: () => api.testNotify("slack", d.default_channel), onSuccess: (x) => { qc.setQueryData(["notify"], x); x.slack.last_test?.ok ? toast.success(`Posted to ${d.default_channel}`) : toast.error("Couldn’t post to Slack"); } });
  return (
    <Section title="Slack" actions={<StatusBadge status={sl.enabled ? "active" : "inactive"} label={sl.enabled ? `On${sl.workspace ? ` · ${sl.workspace}` : ""}` : "Off"} />}>
      <div className={ROWS}>
        <FieldRow htmlFor="sl-on" label="Post to Slack" help="Alerts that ask for Slack post here.">
          <Switch id="sl-on" checked={d.enabled} onCheckedChange={(v) => setD({ ...d, enabled: v })} />
        </FieldRow>
        <FieldRow htmlFor="sl-token" label="Bot token" help={sl.token_set ? "Leave blank to keep the stored token." : "A Slack app’s xoxb- token with chat:write."}>
          <Input id="sl-token" type="password" autoComplete="new-password" value={d.token} onChange={(ev) => setD({ ...d, token: ev.target.value })} placeholder={sl.token_set ? "•••••••• (unchanged)" : "xoxb-…"} />
        </FieldRow>
        <FieldRow htmlFor="sl-ch" label="Default channel" help="Used when an alert names none. Invite the app to it.">
          <Input id="sl-ch" value={d.default_channel} onChange={(ev) => setD({ ...d, default_channel: ev.target.value })} className="font-mono md:text-xs" />
        </FieldRow>
      </div>
      <SaveBar dirty={dirty} pending={save.isPending} onSave={() => save.mutate()} onDiscard={() => setD(init)} />
      <div className="space-y-3 border-t border-border/60 p-4">
        {sl.last_test && <Notice tone={sl.last_test.ok ? "ok" : "danger"} title={sl.last_test.ok ? "Test posted" : "Test failed"}>{sl.last_test.message} <span className="text-muted-foreground">({formatDateTime(sl.last_test.at)})</span></Notice>}
        <Button variant="outline" onClick={() => test.mutate()} disabled={test.isPending || dirty}>{test.isPending ? "Posting…" : "Send test message"}</Button>
      </div>
    </Section>
  );
}
