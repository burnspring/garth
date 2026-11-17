import { useState } from "react";
import { Link } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";

import { PageHeader } from "@/components/page-header";
import { OnThisPage } from "@/components/on-this-page";
import { Section } from "@/components/section";
import { QueryError } from "@/components/query-error";
import { FieldRow } from "@/components/field-row";
import { ChoiceButtons } from "@/components/choice-buttons";
import { Notice } from "@/components/notice";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";
import { Switch } from "@/components/ui/switch";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { RelativeTime } from "@/components/relative-time";
import { api } from "@/lib/api";
import type { Policies } from "@/lib/types";
import { formatExactTime, knownTimeZones, zoneFormattable } from "@/lib/time";
import { plural } from "@/lib/format";
import { SaveBar } from "@/components/save-bar";

const ZONES = ["UTC", ...knownTimeZones().filter((z) => z !== "UTC")];

type NumKey = "default_user_budget" | "default_user_daily_budget" | "org_budget" | "org_daily_budget" | "session_idle_minutes" | "session_max_hours" | "max_sessions_per_user" | "warm_sandboxes";
const WARM_MAX = 10;
/** A number field's value is allowed: the warm pool counts from 0, every other number is positive. */
const valid = (k: NumKey, v: string) => k === "warm_sandboxes" ? v === "" || (Number.isInteger(Number(v)) && Number(v) >= 0 && Number(v) <= WARM_MAX) : Number(v) > 0;
const ROWS = "divide-y divide-border/60 px-4 [&>*]:py-3.5";

export function AdminSettingsPage() {
  const q = useQuery({ queryKey: ["admin-policies"], queryFn: api.adminPolicies });
  if (q.isLoading) return <Skeleton className="h-96 w-full max-w-3xl" />;
  if (q.error || !q.data) return <QueryError title="Settings could not be read" error={q.error} fallback="Administrators only." onRetry={() => q.refetch()} />;
  return <PoliciesForm key="p" p={q.data} />;
}

function PoliciesForm({ p }: { p: Policies }) {
  const qc = useQueryClient();
  const methods = useQuery({ queryKey: ["sign-in-methods"], queryFn: api.signInMethods });
  const [draft, setDraft] = useState<Partial<Record<NumKey, string>>>({});
  const save = useMutation({
    mutationFn: (patch: Partial<Policies>) => api.adminSavePolicies(patch),
    onSuccess: (next, patch) => {
      qc.setQueryData(["admin-policies"], next);
      setDraft((d) => { const n = { ...d }; for (const k of Object.keys(patch)) delete n[k as NumKey]; return n; });
      toast.success("Saved");
    },
    onError: (e) => toast.error(`Couldn’t save: ${(e as Error).message}`),
  });
  const pending = Object.keys(draft) as NumKey[];
  const num = (k: NumKey, label: string, help: string, unit: string, optional = false, placeholder = "None") => {
    const v = draft[k] ?? (p[k] == null ? "" : String(p[k]));
    const bad = v === "" ? !optional : !valid(k, v);
    const why = k === "warm_sandboxes" ? `A whole number from 0 to ${WARM_MAX}.` : optional ? "A positive number, or empty for none." : "A positive number.";
    return (
      <FieldRow htmlFor={k} label={label} help={bad ? <span className="text-destructive">{why}</span> : help}>
        <div className="flex items-center gap-2">
          <Input id={k} inputMode="decimal" className="w-28 text-right" value={v} placeholder={optional ? placeholder : undefined} aria-invalid={bad}
            onChange={(e) => setDraft({ ...draft, [k]: e.target.value })} />
          <span className="w-16 text-xs text-muted-foreground">{unit}</span>
        </div>
      </FieldRow>
    );
  };
  const invalid = pending.some((k) => { const v = draft[k]!; return v === "" ? !["default_user_budget", "default_user_daily_budget", "org_budget", "org_daily_budget", "warm_sandboxes"].includes(k) : !valid(k, v); });
  const pool = useQuery({ queryKey: ["admin-pool"], queryFn: api.adminPool });

  return (
    <div>
      <PageHeader title="Settings" description="How Garth behaves: spending limits, how long sessions live, the sandbox, and what people may create. Switches save at once; numbers save together." />
      <div className="grid items-start gap-10 lg:grid-cols-[minmax(0,48rem)_12rem]">
      <OnThisPage label="Settings sections" sections={[["org-policy", "Org policy"], ["spending", "Spending"], ["sessions", "Sessions"], ["time-zone", "Time zone"], ["sandbox", "Sandbox"], ["projects", "Projects"], ["sign-in", "Sign-in"], ["more", "More settings"]]} />
      <div className="min-w-0 space-y-6">
        <OrgPolicySection />
        <Section id="spending" title="Spending">
          <div className={ROWS}>
            {num("default_user_daily_budget", "Each person, per day", "Model spend a day, midnight to midnight UTC. People can be given their own on People.", "USD/day", true)}
            {num("default_user_budget", "Each person, per month", "Model spend a calendar month.", "USD/month", true)}
            {num("org_daily_budget", "Organization, per day", "All model spend together.", "USD/day", true)}
            {num("org_budget", "Organization, per month", "All model spend together.", "USD/month", true)}
            <FieldRow htmlFor="on-exceeded" label="At the limit" help="When a person — or the organization — reaches a daily or monthly budget.">
              <ChoiceButtons
                label="At the limit"
                value={p.on_budget_exceeded}
                onChange={(v) => save.mutate({ on_budget_exceeded: v as Policies["on_budget_exceeded"] })}
                options={[{ value: "warn", label: "Warn", hint: "The person and administrators are told; sessions keep working." }, { value: "block", label: "Stop model calls", hint: "New model calls are refused until next month or a higher budget." }]}
              />
            </FieldRow>
          </div>
        </Section>
        <Section id="sessions" title="Sessions">
          <div className={ROWS}>
            {num("session_idle_minutes", "Pause when idle", "No messages, agent work or terminal input for this long: the sandbox goes, the workspace stays. Resuming takes under half a minute.", "minutes")}
            {num("session_max_hours", "Longest session", "Ended after this, idle or not.", "hours")}
            {num("max_sessions_per_user", "Live sessions per person", "Across all projects; one per project always.", "sessions")}
          </div>
        </Section>
        <InstallName current={p.install_name ?? ""} />
        <InstallTimeZone current={p.display_time_zone ?? ""} />
        <Section id="sandbox" title="Sandbox">
          <div className={ROWS}>
            {num("warm_sandboxes", "Warm sandboxes", `Idle sandboxes kept ready, so a session starts in seconds; each holds its memory while it waits. ${pool.data ? `The pool keeps ${pool.data.size} now.` : ""}`, "sandboxes", true, pool.data ? String(pool.data.size) : "As deployed")}
            <FieldRow htmlFor="sandbox-link" label="Image, network and package installs" help="What a sandbox runs, what it can reach, and where it installs packages from.">
              <Link id="sandbox-link" to="/admin/sandbox" className="text-sm font-medium text-primary hover:underline">Sandbox</Link>
            </FieldRow>
          </div>
        </Section>
        <Section id="projects" title="Projects">
          <div className={ROWS}>
            <FieldRow htmlFor="terminal" label="Terminal in sessions" help="A shell in the session’s sandbox, beside the agent. It reaches nothing the agent can’t.">
              <Switch id="terminal" checked={p.allow_terminal} onCheckedChange={(v) => save.mutate({ allow_terminal: v })} />
            </FieldRow>
            <FieldRow htmlFor="group-creation" label="Who can create groups" help="Groups are self-service: whoever creates one manages it. Administrators see and can change every group.">
              <ChoiceButtons
                label="Who can create groups"
                value={p.group_creation}
                onChange={(v) => save.mutate({ group_creation: v as Policies["group_creation"] })}
                options={[{ value: "everyone", label: "Everyone", hint: "Anyone who signs in." }, { value: "admins", label: "Administrators", hint: "Others ask an administrator." }]}
              />
            </FieldRow>
            <FieldRow htmlFor="private" label="Private projects" help="When off, every new project is shared with everyone.">
              <Switch id="private" checked={p.allow_private_projects} onCheckedChange={(v) => save.mutate({ allow_private_projects: v })} />
            </FieldRow>
            <FieldRow htmlFor="imports-link" label="Importing from git" help="Which repositories may become projects is set on Trusted sources.">
              <Link id="imports-link" to="/admin/sources" className="text-sm font-medium text-primary hover:underline">Trusted sources</Link>
            </FieldRow>
          </div>
        </Section>
        <Section id="sign-in" title="Sign-in">
          <div className="p-4">
            {methods.data?.dev ? (
              <Notice tone="attention" title="Development sign-in">Anyone who can reach this page can sign in with any username. Single sign-on (OIDC) replaces it before Garth leaves the team.</Notice>
            ) : methods.data ? (
              <p className="text-sm text-muted-foreground">
                {methods.data.oidc ? `People sign in with ${methods.data.oidc.display_name || "single sign-on"}.` : "Single sign-on isn’t set up."}
                {methods.data.local ? " The local administrator account is on." : ""}
                {" "}<Link to="/admin/sign-in" className="font-medium text-primary hover:underline">Sign-in settings</Link>
              </p>
            ) : (
              <Skeleton className="h-5 w-64" />
            )}
          </div>
        </Section>
        <Section id="more" title="More settings" description="Lists kept on pages of their own.">
          <ul className="grid gap-x-6 gap-y-2 p-4 text-sm sm:grid-cols-2">
            {[
              ["/admin/models", "Models", "Which models sessions may use, and OpenRouter’s key"],
              ["/admin/sign-in", "Sign-in", "Single sign-on and the local administrator"],
              ["/admin/toft", "Toft installs", "Where sessions deploy"],
              ["/admin/sources", "Trusted sources", "Which repositories may become projects"],
              ["/admin/git-hosts", "Git hosts", "Connections for pushing upstream"],
              ["/admin/notifications", "Email and Slack", "Where alerts go"],
            ].map(([href, label, what]) => (
              <li key={href}><Link to={href} className="font-medium text-primary hover:underline">{label}</Link><span className="block text-xs text-muted-foreground">{what}</span></li>
            ))}
          </ul>
        </Section>
      <SaveBar placement="sticky" dirty={pending.length > 0} pending={save.isPending} invalid={invalid}
        summary={plural(pending.length, "unsaved change")} onDiscard={() => setDraft({})}
        onSave={() => save.mutate(Object.fromEntries(pending.map((k) => [k, draft[k] === "" ? undefined : Number(draft[k])])))} />
      </div>
      </div>
    </div>
  );
}

/** What the install calls itself in email and Slack, as Toft’s install name. */
function InstallName({ current }: { current: string }) {
  const qc = useQueryClient();
  const [name, setName] = useState(current);
  const typed = name.trim();
  const save = useMutation({
    mutationFn: () => api.adminSavePolicies({ install_name: typed }),
    onSuccess: (next) => { qc.setQueryData(["admin-policies"], next); toast.success("Saved"); },
    onError: (e) => toast.error(`Couldn’t save: ${(e as Error).message}`),
  });
  return (
    <Section id="name" title="Name">
      <div className={ROWS}>
        <FieldRow htmlFor="install-name" label="This install’s name"
          help={`What emails and Slack posts call it, as in “Sent by ${typed || "Garth"}”. Empty is Garth. Not an address.`}>
          <Input id="install-name" value={name} maxLength={60} placeholder="Garth" onChange={(e) => setName(e.target.value)}
            onKeyDown={(e) => { if (e.key === "Enter" && typed !== current) save.mutate(); }} />
        </FieldRow>
      </div>
      <SaveBar dirty={typed !== current} pending={save.isPending} onSave={() => save.mutate()} onDiscard={() => setName(current)} />
    </Section>
  );
}

/** The zone times are shown in for whoever hasn't chosen their own on their profile. */
function InstallTimeZone({ current }: { current: string }) {
  const qc = useQueryClient();
  const [zone, setZone] = useState(current);
  const typed = zone.trim();
  const bad = typed !== "" && !zoneFormattable(typed);
  const save = useMutation({
    mutationFn: () => api.adminSavePolicies({ display_time_zone: typed }),
    onSuccess: async (next) => {
      qc.setQueryData(["admin-policies"], next);
      toast.success("Saved");
      // Your own pages follow it too, unless you chose a zone of your own.
      await qc.invalidateQueries({ queryKey: ["me"] });
    },
    onError: (e) => toast.error(`Couldn’t save: ${(e as Error).message}`),
  });
  return (
    <Section id="time-zone" title="Time zone">
      <div className={ROWS}>
        <FieldRow htmlFor="display-time-zone" label="Show times in"
          help={bad ? <span className="text-destructive">Not a time zone name — try one like America/New_York.</span>
            : `For everyone who hasn’t chosen a zone on their profile. Empty is each person’s browser.${typed ? ` Now there: ${formatExactTime(new Date().toISOString(), typed)}` : ""}`}>
          <Input id="display-time-zone" value={zone} placeholder="Each person’s browser" list="display-time-zone-names" aria-invalid={bad}
            onChange={(e) => setZone(e.target.value)}
            onKeyDown={(e) => { if (e.key === "Enter" && !bad && typed !== current) save.mutate(); }} />
          <datalist id="display-time-zone-names">{ZONES.map((z) => <option key={z} value={z} />)}</datalist>
        </FieldRow>
      </div>
      <SaveBar dirty={typed !== current} pending={save.isPending} invalid={bad} onSave={() => save.mutate()} onDiscard={() => setZone(current)} />
    </Section>
  );
}

/**
 * The org policy: one project hosted in Garth whose policy/base/ every
 * session follows. Picking it is the only control here; the policy itself is
 * changed by working in a session on that project and merging.
 */
function OrgPolicySection() {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["org-policy"], queryFn: api.orgPolicy });
  const set = useMutation({
    mutationFn: (id: string) => api.setOrgPolicy(id),
    onSuccess: (st) => { qc.setQueryData(["org-policy"], st); toast.success(st.project ? `Sessions now follow “${st.project.name}”` : "No org policy: sessions follow none"); },
    onError: (e) => toast.error(`Couldn’t save: ${(e as Error).message}`),
  });
  if (q.isLoading) return <Skeleton className="h-40 w-full" />;
  if (q.error || !q.data) return <QueryError title="The org policy could not be read" error={q.error} fallback="Administrators only." onRetry={() => q.refetch()} />;
  const st = q.data;
  const NONE = "__none";
  const parts = [st.system ? "SYSTEM.md" : null, st.skills.length ? `${st.skills.length} ${st.skills.length === 1 ? "skill" : "skills"} (${st.skills.join(", ")})` : null, st.prompts.length ? `${st.prompts.length} ${st.prompts.length === 1 ? "command" : "commands"} (${st.prompts.map((n) => "/" + n).join(", ")})` : null].filter(Boolean);
  return (
    <Section id="org-policy" title="Org policy" description="A baseline every session follows: prompt text, skills and commands, kept in policy/base/ of one project. It guides the agent; the sandbox and its network rules are what enforce.">
      <div className={ROWS}>
        <FieldRow htmlFor="org-policy" label="Policy project" help="Hosted in Garth. Only its owner merges changes to policy/, after reading them; everyone can read it.">
          <Select value={st.project?.id ?? NONE} disabled={set.isPending} onValueChange={(v) => set.mutate(v === NONE ? "" : (v as string))}>
            <SelectTrigger id="org-policy" className="w-64"><SelectValue>{(v) => (!v || v === NONE ? "None" : st.candidates.find((c) => c.id === v)?.name ?? st.project?.name ?? String(v))}</SelectValue></SelectTrigger>
            <SelectContent>
              <SelectItem value={NONE}>None</SelectItem>
              {st.candidates.map((c) => <SelectItem key={c.id} value={c.id}>{c.name}</SelectItem>)}
            </SelectContent>
          </Select>
        </FieldRow>
        {st.project && (
          <div className="space-y-3">
            {st.error && <Notice tone="danger" title="Sessions can’t start">{st.error}. Fix policy/base/ in the project, or set the policy project to None.</Notice>}
            <dl className="grid gap-3 text-sm sm:grid-cols-2">
              <div><dt className="text-xs text-muted-foreground">New sessions get</dt><dd className="font-mono text-xs">{st.commit ? st.commit.slice(0, 10) : "—"}</dd></div>
              <div><dt className="text-xs text-muted-foreground">Last change to the baseline</dt><dd>{st.last_change ? <>{st.last_change.author}, <RelativeTime iso={st.last_change.when} /></> : "None yet"}</dd></div>
              <div className="sm:col-span-2"><dt className="text-xs text-muted-foreground">In it</dt><dd>{parts.length ? parts.join(" · ") : "Nothing yet: add policy/base/SYSTEM.md, skills/ or prompts/ in a session on the project."}</dd></div>
            </dl>
            <Link to={`/projects/${st.project.id}`} className="inline-block text-sm font-medium text-primary hover:underline">Open “{st.project.name}”</Link>
          </div>
        )}
      </div>
    </Section>
  );
}
