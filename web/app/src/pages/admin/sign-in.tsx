import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { Loader2 } from "lucide-react";

import { PageHeader } from "@/components/page-header";
import { Section } from "@/components/section";
import { QueryError } from "@/components/query-error";
import { FieldRow } from "@/components/field-row";
import { Notice } from "@/components/notice";
import { CopyableText } from "@/components/copyable-text";
import { StatusBadge } from "@/components/status-badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";
import { Switch } from "@/components/ui/switch";
import { api } from "@/lib/api";
import { JoinModeSection } from "@/components/join-mode";
import { formatDateTime } from "@/lib/time";
import type { GitHubSignIn, OidcConfig } from "@/lib/types";
import { SaveBar } from "@/components/save-bar";

const ROWS = "divide-y divide-border/60 px-4 [&>*]:py-3.5";
type Draft = Omit<OidcConfig, "secret_set" | "last_test" | "redirect_uri" | "enabled"> & { client_secret: string };

export function AdminSignInPage() {
  const q = useQuery({ queryKey: ["oidc"], queryFn: api.oidc });
  if (q.isLoading) return <Skeleton className="h-96 w-full max-w-3xl" />;
  if (q.error || !q.data) return <QueryError title="Sign-in settings could not be read" error={q.error} fallback="Administrators only." onRetry={() => q.refetch()} />;
  return <OidcForm key="o" c={q.data} />;
}

function OidcForm({ c }: { c: OidcConfig }) {
  const qc = useQueryClient();
  const init: Draft = { display_name: c.display_name, issuer: c.issuer, client_id: c.client_id, client_secret: "", scopes: c.scopes, username_claim: c.username_claim, groups_claim: c.groups_claim, admin_group: c.admin_group, sync_groups: c.sync_groups };
  const [d, setD] = useState<Draft>(init);
  const dirty = JSON.stringify(d) !== JSON.stringify(init);
  const complete = !!c.issuer && !!c.client_id && c.secret_set;
  const issuerBad = d.issuer !== "" && !/^https:\/\/[^\s/]+/.test(d.issuer);

  const save = useMutation({
    mutationFn: () => api.saveOidc({ ...d, client_secret: d.client_secret || undefined }),
    onSuccess: (x) => { qc.setQueryData(["oidc"], x); setD({ ...d, client_secret: "" }); toast.success("Saved"); },
    onError: (e) => toast.error(`Couldn’t save: ${(e as Error).message}`),
  });
  const test = useMutation({
    mutationFn: api.testOidc,
    onSuccess: (x) => { qc.setQueryData(["oidc"], x); if (x.last_test?.ok) toast.success("The provider answered"); else toast.error("Couldn’t reach the provider"); },
  });
  const enable = useMutation({
    mutationFn: (on: boolean) => api.saveOidc({ enabled: on }),
    onSuccess: (x) => { qc.setQueryData(["oidc"], x); toast.success(x.enabled ? `People sign in with ${x.display_name}` : "Single sign-on is off — development sign-in is back"); },
  });
  const field = (k: keyof Draft, label: string, help: string, opts: { mono?: boolean; placeholder?: string } = {}) => (
    <FieldRow htmlFor={`oidc-${k}`} label={label} help={help}>
      <Input id={`oidc-${k}`} value={String(d[k])} placeholder={opts.placeholder} onChange={(e) => setD({ ...d, [k]: e.target.value })} className={opts.mono ? "font-mono md:text-xs" : undefined} aria-invalid={k === "issuer" && issuerBad} />
    </FieldRow>
  );

  return (
    <div className="max-w-3xl">
      <PageHeader title="Sign-in" description="How people sign in: with GitHub, or your organization’s identity provider over OpenID Connect — Okta, Entra ID, Google Workspace, Keycloak, Dex." />
      <div className="space-y-6">
        <JoinModeSection />
        <GitHubSection />
        <Section
          title="Single sign-on (OIDC)"
          actions={<StatusBadge status={c.enabled ? "active" : complete ? "inactive" : "pending"} label={c.enabled ? "On" : complete ? "Off" : "Not set up"} />}
        >
          <div className={ROWS}>
            <FieldRow htmlFor="oidc-redirect" label="Redirect URI" help="Register this with the identity provider as the application’s redirect.">
              <CopyableText text={c.redirect_uri} subject="the redirect URI" />
            </FieldRow>
            {field("display_name", "Button label", "What the sign-in page’s button says.")}
            {field("issuer", "Issuer URL", issuerBad ? "An https:// address — the provider’s issuer, without /.well-known." : "Discovery is read from its /.well-known/openid-configuration.", { mono: true, placeholder: "https://login.example.com" })}
            {field("client_id", "Client ID", "From the application you registered.", { mono: true })}
            <FieldRow htmlFor="oidc-secret" label="Client secret" help={c.secret_set ? "Leave blank to keep the stored secret." : "Stored encrypted; never shown again."}>
              <Input id="oidc-secret" type="password" autoComplete="new-password" value={d.client_secret} onChange={(e) => setD({ ...d, client_secret: e.target.value })} placeholder={c.secret_set ? "•••••••• (unchanged)" : ""} />
            </FieldRow>
            {field("scopes", "Scopes", "Space-separated. Include groups if group sync is on.", { mono: true })}
          </div>
        </Section>

        <Section title="Who someone is" description="Read from the ID token when they sign in.">
          <div className={ROWS}>
            {field("username_claim", "Username claim", "Becomes their username here. Usernames can’t change later.", { mono: true })}
            {field("groups_claim", "Groups claim", "The claim listing their groups at the provider.", { mono: true })}
            <FieldRow htmlFor="oidc-sync" label="Sync groups" help="Each provider group becomes a Garth group, membership updated at every sign-in. People’s own groups are untouched.">
              <Switch id="oidc-sync" checked={d.sync_groups} onCheckedChange={(v) => setD({ ...d, sync_groups: v })} />
            </FieldRow>
            {field("admin_group", "Administrators group", "Members of this provider group are administrators here. Empty: administrators are set by hand on People.", { mono: true })}
          </div>
        </Section>
        {/* Saves both cards above: they are one draft. */}
        <SaveBar placement="page" dirty={dirty} pending={save.isPending} invalid={issuerBad} onSave={() => save.mutate()} onDiscard={() => setD(init)} />

        <Section title="Test and switch on">
          <div className="space-y-4 p-4">
            {c.last_test && (
              <Notice tone={c.last_test.ok ? "ok" : "danger"} title={c.last_test.ok ? "The provider answered" : "The test failed"}>
                {c.last_test.message} <span className="text-muted-foreground">({formatDateTime(c.last_test.at)})</span>
              </Notice>
            )}
            <div className="flex flex-wrap items-center gap-3">
              <Button variant="outline" onClick={() => test.mutate()} disabled={test.isPending || dirty}>
                {test.isPending && <Loader2 className="h-4 w-4 animate-spin" />}{test.isPending ? "Testing…" : "Test the connection"}
              </Button>
              {dirty && <span className="text-xs text-muted-foreground">Save first; the test uses the stored settings.</span>}
            </div>
            <div className="flex flex-wrap items-center justify-between gap-4 border-t border-border/60 pt-4">
              <div>
                <p className="text-sm font-medium">Sign in with {c.display_name || "single sign-on"}</p>
                <p className="max-w-prose text-xs text-muted-foreground">{c.enabled ? "Development sign-in is off. Everyone signs in through the provider." : "When on, development sign-in switches off and the sign-in page shows only this provider."}</p>
              </div>
              <Switch checked={c.enabled} disabled={!c.last_test?.ok || enable.isPending} onCheckedChange={(v) => enable.mutate(v)} aria-label="Single sign-on" />
            </div>
            {!c.last_test?.ok && <p className="text-xs text-muted-foreground">Can be switched on once a test has passed.</p>}
          </div>
        </Section>
      </div>
    </div>
  );
}

/**
 * Sign in with GitHub, as Toft offers it: for an install without an identity
 * provider of its own. Who may join still follows Who can join above, so with
 * approval on, a newcomer waits in the queue on People.
 */
function GitHubSection() {
  const q = useQuery({ queryKey: ["github-sign-in"], queryFn: api.githubSignIn });
  if (q.isLoading) return <Skeleton className="h-56 w-full" />;
  if (q.error || !q.data) return <QueryError title="GitHub sign-in could not be read" error={q.error} fallback="Administrators only." onRetry={() => q.refetch()} />;
  return <GitHubForm key={q.data.client_id} g={q.data} />;
}

function GitHubForm({ g }: { g: GitHubSignIn }) {
  const qc = useQueryClient();
  const [clientId, setClientId] = useState(g.client_id);
  const [secret, setSecret] = useState("");
  const dirty = clientId.trim() !== g.client_id || secret !== "";
  const complete = !!g.client_id && g.secret_set;
  const save = useMutation({
    mutationFn: () => api.saveGitHubSignIn({ client_id: clientId.trim(), client_secret: secret || undefined }),
    onSuccess: (x) => { qc.setQueryData(["github-sign-in"], x); setSecret(""); toast.success("Saved"); },
    onError: (e) => toast.error(`Couldn’t save: ${(e as Error).message}`),
  });
  const enable = useMutation({
    mutationFn: (on: boolean) => api.saveGitHubSignIn({ enabled: on }),
    onSuccess: async (x) => {
      qc.setQueryData(["github-sign-in"], x);
      await qc.invalidateQueries({ queryKey: ["sign-in-methods"] });
      toast.success(x.enabled ? "People can sign in with GitHub" : "GitHub sign-in is off");
    },
    onError: (e) => toast.error(`Couldn’t ${g.enabled ? "turn it off" : "turn it on"}: ${(e as Error).message}`),
  });
  return (
    <Section
      title="Sign in with GitHub"
      description="Anyone with a GitHub account can sign in; Who can join decides whether they get in."
      actions={<StatusBadge status={g.enabled ? "active" : complete ? "inactive" : "pending"} label={g.enabled ? "On" : complete ? "Off" : "Not set up"} />}
    >
      <div className={ROWS}>
        <FieldRow htmlFor="gh-callback" label="Authorization callback URL" help="Register a GitHub OAuth app with this callback (GitHub → Settings → Developer settings → OAuth Apps).">
          <CopyableText text={g.callback_url} subject="the callback URL" />
        </FieldRow>
        <FieldRow htmlFor="gh-client-id" label="Client ID" help="From the OAuth app’s page.">
          <Input id="gh-client-id" value={clientId} onChange={(e) => setClientId(e.target.value)} className="font-mono md:text-xs" />
        </FieldRow>
        <FieldRow htmlFor="gh-secret" label="Client secret" help={g.secret_set ? "Leave blank to keep the stored secret." : "Generate one on the OAuth app’s page. Stored encrypted; never shown again."}>
          <Input id="gh-secret" type="password" autoComplete="new-password" value={secret} onChange={(e) => setSecret(e.target.value)} placeholder={g.secret_set ? "•••••••• (unchanged)" : ""} />
        </FieldRow>
        <div className="flex flex-wrap items-center justify-between gap-4">
          <div>
            <p className="text-sm font-medium">Show “Continue with GitHub”</p>
            <p className="max-w-prose text-xs text-muted-foreground">{complete ? "On the sign-in page, beside any other way in." : "Save the client ID and secret first."}</p>
          </div>
          <Switch checked={g.enabled} disabled={!complete || dirty || enable.isPending} onCheckedChange={(v) => enable.mutate(v)} aria-label="Sign in with GitHub" />
        </div>
      </div>
      <SaveBar dirty={dirty} pending={save.isPending} invalid={!clientId.trim()} onSave={() => save.mutate()} onDiscard={() => { setClientId(g.client_id); setSecret(""); }} />
    </Section>
  );
}
