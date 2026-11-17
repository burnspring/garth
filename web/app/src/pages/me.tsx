import { useState } from "react";
import { Navigate, useNavigate, useParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";

import { Section, Fact } from "@/components/section";
import { QueryError } from "@/components/query-error";
import { UserAvatar } from "@/components/user-avatar";
import { FieldRow } from "@/components/field-row";
import { FieldHelp } from "@/components/field-help";
import { Badge } from "@/components/ui/badge";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Skeleton } from "@/components/ui/skeleton";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Tabs, TabsContent } from "@/components/ui/tabs";
import { PageTabsList, PageTabsTrigger } from "@/components/page-tabs";
import { useAuth } from "@/hooks/use-auth";
import { useDocumentTitle } from "@/hooks/use-document-title";
import { api } from "@/lib/api";
import { GitConnections } from "@/components/git-connections";
import { SecurityTab } from "@/pages/me-security";
import { MyTimeZone } from "@/components/my-time-zone";
import { modelLabel } from "@/lib/format";
import { formatDateTime } from "@/lib/time";
import type { Profile } from "@/lib/types";
import { SaveBar } from "@/components/save-bar";

const TABS = ["overview", "agent", "connections", "security"] as const;

export function MePage() {
  const { tab = "overview" } = useParams();
  const navigate = useNavigate();
  useDocumentTitle("Your profile");
  const { me } = useAuth();
  const q = useQuery({ queryKey: ["profile"], queryFn: api.profile });
  const models = useQuery({ queryKey: ["models"], queryFn: api.models });
  if (!TABS.includes(tab as (typeof TABS)[number])) return <Navigate to="/me" replace />;
  if (q.isLoading) return <div className="space-y-4"><Skeleton className="h-16 w-80" /><Skeleton className="h-64 w-full" /></div>;
  if (q.error || !q.data) return <QueryError title="Your profile could not be read" error={q.error} fallback="" onRetry={() => q.refetch()} />;
  const p = q.data;

  return (
    <div className="max-w-[61.5rem]">
      <div className="mb-6 flex flex-wrap items-center gap-4">
        <UserAvatar login={me?.user.username} name={p.display_name} size="lg" />
        <div className="min-w-0">
          <div className="flex items-center gap-3">
            <h1 className="text-2xl font-semibold tracking-tight">{p.display_name || p.username}</h1>
            {p.admin && <Badge variant="secondary">Administrator</Badge>}

          </div>
          <p className="mt-0.5 text-sm text-muted-foreground"><span className="font-mono text-xs">{me?.user.username ?? p.username}</span> · {p.email}</p>
        </div>
      </div>
      <Tabs value={tab} onValueChange={(v) => navigate(v === "overview" ? "/me" : `/me/${v}`)}>
        <PageTabsList className="mb-6">
          <PageTabsTrigger value="overview">Overview</PageTabsTrigger>
          <PageTabsTrigger value="agent">Agent</PageTabsTrigger>
          <PageTabsTrigger value="connections">Connections</PageTabsTrigger>
          <PageTabsTrigger value="security">Security</PageTabsTrigger>
        </PageTabsList>
        <TabsContent value="overview"><OverviewTab key={p.username} p={p} /></TabsContent>
        <TabsContent value="agent"><AgentTab key={p.username} p={p} models={(models.data ?? []).filter((m) => m.enabled && m.available)} /></TabsContent>
        <TabsContent value="connections"><ConnectionsTab key={p.username} p={p} /></TabsContent>
        <TabsContent value="security"><SecurityTab /></TabsContent>
      </Tabs>
    </div>
  );
}

function useSave() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (patch: Partial<Profile>) => api.saveProfile(patch),
    onSuccess: (p) => { qc.setQueryData(["profile"], p); toast.success("Saved"); },
    onError: (e) => toast.error(`Couldn’t save: ${(e as Error).message}`),
  });
}

function OverviewTab({ p }: { p: Profile }) {
  const [draft, setDraft] = useState({ display_name: p.display_name, email: p.email, git_name: p.git_name, git_email: p.git_email });
  const save = useSave();
  const dirty = (Object.keys(draft) as (keyof typeof draft)[]).some((k) => draft[k] !== p[k]);
  const field = (k: keyof typeof draft, label: string, help: string, mono = false) => (
    <FieldRow htmlFor={`me-${k}`} label={label} help={help}>
      <Input id={`me-${k}`} value={draft[k]} onChange={(e) => setDraft({ ...draft, [k]: e.target.value })} className={mono ? "font-mono md:text-xs" : undefined} />
    </FieldRow>
  );
  return (
    <div className="flex gap-10">
      <div className="max-w-3xl flex-1 space-y-6">
        <Section title="About you">
          <div className="divide-y divide-border/60 px-4 [&>*]:py-3.5">
            {field("display_name", "Name", "How teammates see you on projects and sessions.")}
            {field("email", "Email", "Where budget warnings go.")}
          </div>
        </Section>
        <Section title="Git identity" description="Your session commits carry this name and address.">
          <div className="divide-y divide-border/60 px-4 [&>*]:py-3.5">
            {field("git_name", "Author name", "The name on your commits.")}
            {field("git_email", "Author email", "Use the address your git host knows, so commits link to you.", true)}
          </div>
        </Section>
        <SaveBar placement="page" dirty={dirty} pending={save.isPending} onSave={() => save.mutate(draft)}
          onDiscard={() => setDraft({ display_name: p.display_name, email: p.email, git_name: p.git_name, git_email: p.git_email })} />
        <MyTimeZone user={p.time_zone} />
      </div>
      <div className="hidden w-56 shrink-0 lg:block">
        <Section title="Account">
          <dl className="grid gap-4 p-4">
            <Fact label="Username"><span className="font-mono text-xs">{p.username}</span></Fact>
            <Fact label="Role">{p.admin ? "Administrator" : "Member"}</Fact>
            <Fact label="Joined">{formatDateTime(p.created_at)}</Fact>
            <Fact label="Last seen">{formatDateTime(p.last_seen)}</Fact>
          </dl>
        </Section>
      </div>
    </div>
  );
}

function AgentTab({ p, models }: { p: Profile; models: { id: string; label: string }[] }) {
  const save = useSave();
  const [instr, setInstr] = useState(p.personal_instructions);
  return (
    <div className="max-w-3xl space-y-6">
      <Section title="Defaults">
        <div className="divide-y divide-border/60 px-4 [&>*]:py-3.5">
          <FieldRow htmlFor="me-model" label="Model" help="New sessions start on this one. Administrators choose which are offered.">
            <Select value={p.default_model} onValueChange={(v) => save.mutate({ default_model: v as string })}>
              <SelectTrigger id="me-model" className="w-full"><SelectValue>{(v) => (v ? modelLabel(v as string) : "Choose…")}</SelectValue></SelectTrigger>
              <SelectContent>{models.map((m) => <SelectItem key={m.id} value={m.id}>{m.label}</SelectItem>)}</SelectContent>
            </Select>
          </FieldRow>
          <FieldRow htmlFor="me-budget-mail" label="Budget warnings" help="An email at 80% and 100% of your monthly budget.">
            <Switch id="me-budget-mail" checked={p.notify_budget} onCheckedChange={(v) => save.mutate({ notify_budget: v })} />
          </FieldRow>
        </div>
      </Section>
      <Section title="Personal instructions" description="Added to every session you start, on every project. Only you see them; the project’s AGENTS.md still applies.">
        <div className="space-y-2 p-4">
          <Label htmlFor="me-instr" className="sr-only">Personal instructions</Label>
          <Textarea id="me-instr" rows={5} value={instr} onChange={(e) => setInstr(e.target.value)} aria-describedby="me-instr-help" />
          <FieldHelp id="me-instr-help">Keep project facts in the project’s memory instead, so teammates get them too.</FieldHelp>
        </div>
        <SaveBar dirty={instr !== p.personal_instructions} pending={save.isPending} onSave={() => save.mutate({ personal_instructions: instr })} onDiscard={() => setInstr(p.personal_instructions)} />
      </Section>
    </div>
  );
}

function ConnectionsTab({ p }: { p: Profile }) {
  const save = useSave();
  const installs = useQuery({ queryKey: ["toft-installs"], queryFn: api.toftInstalls });
  const list = installs.data ?? [];
  const current = list.find((t) => t.url === p.toft_url) ?? list.find((t) => t.is_default);
  return (
    <div className="max-w-3xl space-y-6">
      {list.length > 0 && <Section title="Toft">
        <div className="divide-y divide-border/60 px-4 [&>*]:py-3.5">
          <FieldRow htmlFor="me-toft" label="Deploy to" help="Where your sessions deploy unless you choose another. Garth signs each deploy as you.">
            <Select value={current?.id ?? null} onValueChange={(v) => { const t = list.find((x) => x.id === v); if (t) save.mutate({ toft_url: t.url }); }}>
              <SelectTrigger id="me-toft" className="w-full sm:w-64" disabled={save.isPending || installs.isLoading}>
                <SelectValue>{(v) => list.find((t) => t.id === v)?.name ?? "Choose an install…"}</SelectValue>
              </SelectTrigger>
              <SelectContent>{list.map((t) => <SelectItem key={t.id} value={t.id}>{t.name}{t.is_default ? " (default)" : ""}</SelectItem>)}</SelectContent>
            </Select>
          </FieldRow>
        </div>
      </Section>}
      <GitConnections />
    </div>
  );
}
