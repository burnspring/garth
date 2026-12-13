import { useState } from "react";
import { Navigate, useNavigate, useSearchParams } from "react-router-dom";
import { useQueryClient } from "@tanstack/react-query";
import { Clock, Loader2, LogOut } from "lucide-react";

import { PublicFrame } from "@/components/layout/public-frame";
import { TableCard } from "@/components/table-card";
import { Notice } from "@/components/notice";
import { FieldError, FieldHelp } from "@/components/field-help";
import { Button } from "@/components/ui/button";
import { buttonVariants } from "@/components/ui/button-variants";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { useAuth } from "@/hooks/use-auth";
import { useDocumentTitle } from "@/hooks/use-document-title";
import { api, ApiError } from "@/lib/api";
import { useQuery } from "@tanstack/react-query";
import { Ban, Hourglass, UserX } from "lucide-react";
import { fieldErrorId } from "@/lib/utils";

export function LoginPage() {
  useDocumentTitle("Sign in");
  const { me } = useAuth();
  const [params] = useSearchParams();
  const navigate = useNavigate();
  const qc = useQueryClient();
  const [name, setName] = useState("");
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  const redirect = params.get("redirect");
  const to = redirect && redirect.startsWith("/") && !redirect.startsWith("//") ? redirect : "/";

  const denied = params.get("denied") as "pending" | "refused" | "suspended" | null;
  const via = params.get("via");
  const methods = useQuery({ queryKey: ["sign-in-methods"], queryFn: api.signInMethods });
  const ssoError = params.get("sso_error");
  if (me && !denied) return <Navigate to={to} replace />;

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    setPending(true);
    setError("");
    try {
      await api.login(name);
      await qc.invalidateQueries({ queryKey: ["me"] });
      navigate(to, { replace: true });
    } catch (err) {
      const denied = err instanceof ApiError ? (err.body.denied as string | undefined) : undefined;
      setPending(false);
      if (denied) {
        navigate(`/login?denied=${denied}`, { replace: true });
        return;
      }
      setError((err as Error).message);
    }
  };

  return (
    <PublicFrame>
      <div className="mx-auto grid w-full max-w-5xl flex-1 content-center gap-10 px-4 py-14 sm:px-6 sm:py-20 lg:grid-cols-2 lg:items-center lg:gap-16">
        <div>
          <h1 className="text-4xl leading-[1.05] font-semibold tracking-tighter text-balance sm:text-5xl">
            Sign in to Garth
          </h1>
          <p className="mt-4 max-w-md text-lg leading-relaxed text-pretty text-muted-foreground">
            Your team’s projects, with a coding agent in a sandbox of its own
          </p>
        </div>
        <TableCard className="w-full p-6 sm:p-8">
          {denied && <DoorMessage kind={denied} />}
          {params.get("expired") && (
            <Notice className="mb-6" tone="neutral" icon={<Clock className="h-4 w-4 shrink-0" />}>Your session ended. Sign in again.</Notice>
          )}
          {params.get("signed_out") && (
            <Notice className="mb-6" tone="neutral" icon={<LogOut className="h-4 w-4 shrink-0" />}>You signed out.</Notice>
          )}
          {denied === "pending" || denied === "suspended" ? (
            <div className="flex gap-2">
              {/* Signing in again is the check: an approved person goes straight in. */}
              {via === "github" || via === "oidc" ? (
                <a href={`${via === "github" ? "/auth/github/login" : "/auth/login"}?redirect=${encodeURIComponent(to)}`} className={buttonVariants({ variant: "outline" })}>Sign in again</a>
              ) : (
                <Button variant="outline" onClick={() => navigate("/login", { replace: true })}>Sign in again</Button>
              )}
              <Button variant="ghost" onClick={() => navigate("/login", { replace: true })}>Sign in as someone else</Button>
            </div>
          ) : (
          <div className="space-y-6">
          {ssoError && <Notice tone="danger" title="Sign-in didn’t finish">{ssoError}</Notice>}
          {methods.data?.oidc && (
            <a href={`/auth/login?redirect=${encodeURIComponent(to)}`} className={buttonVariants({ size: "lg", className: "w-full" })}>
              Sign in with {methods.data.oidc.display_name}
            </a>
          )}
          {methods.data?.github && (
            <a href={`/auth/github/login?redirect=${encodeURIComponent(to)}`} className={buttonVariants({ size: "lg", variant: methods.data.oidc ? "outline" : "default", className: "w-full" })}>
              <GitHubMark className="h-4 w-4" /> Continue with GitHub
            </a>
          )}
          {methods.data && !methods.data.dev && !methods.data.oidc && !methods.data.github && !methods.data.local && (
            <Notice tone="attention" title="No way to sign in is set up">An administrator turns on single sign-on, or the development sign-in, on the control plane.</Notice>
          )}
          {methods.data?.dev !== false && (
          <form onSubmit={submit} className="space-y-4">
            <div className="space-y-1.5">
              <Label htmlFor="username">Username</Label>
              <Input
                id="username"
                autoFocus
                autoComplete="username"
                value={name}
                onChange={(e) => setName(e.target.value)}
                aria-invalid={!!error}
                aria-describedby={error ? fieldErrorId("username") : "username-help"}
              />
              {error ? (
                <FieldError field="username">{error}</FieldError>
              ) : (
                <FieldHelp id="username-help">Development sign-in: any username. Single sign-on replaces this.</FieldHelp>
              )}
            </div>
            <Button type="submit" className="w-full" size="lg" disabled={pending || !name.trim()}>
              {pending && <Loader2 className="h-4 w-4 animate-spin" />}
              {pending ? "Signing in…" : "Sign in"}
            </Button>
          </form>
          )}
          {methods.data?.local && <LocalAdminSignIn to={to} open={!methods.data.oidc && !methods.data.github && !methods.data.dev} />}
          </div>
          )}
        </TableCard>
      </div>
    </PublicFrame>
  );
}

/**
 * The local administrator's password sign-in, for when single sign-on is broken or not set up.
 * Folded away behind a link when another way in is offered.
 */
function LocalAdminSignIn({ to, open }: { to: string; open: boolean }) {
  const navigate = useNavigate();
  const qc = useQueryClient();
  const [shown, setShown] = useState(open);
  const [username, setUsername] = useState("admin");
  const [password, setPassword] = useState("");
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");

  if (!shown) {
    return (
      <Button variant="link" className="h-auto w-full p-0 text-muted-foreground" onClick={() => setShown(true)}>
        Sign in as the local administrator
      </Button>
    );
  }

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    setPending(true);
    setError("");
    try {
      await api.localLogin(username, password);
      await qc.invalidateQueries({ queryKey: ["me"] });
      navigate(to, { replace: true });
    } catch (err) {
      setPending(false);
      setError((err as Error).message);
    }
  };

  return (
    <form onSubmit={submit} className="space-y-4 border-t border-border/60 pt-6">
      <div className="space-y-1.5">
        <Label htmlFor="local-username">Username</Label>
        <Input id="local-username" autoComplete="username" value={username} onChange={(e) => setUsername(e.target.value)} />
      </div>
      <div className="space-y-1.5">
        <Label htmlFor="local-password">Password</Label>
        <Input
          id="local-password"
          type="password"
          autoFocus={!open}
          autoComplete="current-password"
          value={password}
          onChange={(e) => setPassword(e.target.value)}
          aria-invalid={!!error}
          aria-describedby={error ? fieldErrorId("local-password") : "local-password-help"}
        />
        {error ? (
          <FieldError field="local-password">{error}</FieldError>
        ) : (
          <FieldHelp id="local-password-help">Set on the control plane with <span className="font-mono">garth local-admin enable</span>.</FieldHelp>
        )}
      </div>
      <Button type="submit" variant={open ? "default" : "outline"} className="w-full" size="lg" disabled={pending || !username.trim() || !password}>
        {pending && <Loader2 className="h-4 w-4 animate-spin" />}
        {pending ? "Signing in…" : "Sign in"}
      </Button>
    </form>
  );
}

/** What an administrator wrote for this person, from Admin → Messages (Toft's denied notice). */
function DoorMessage({ kind }: { kind: "pending" | "refused" | "suspended" }) {
  const q = useQuery({ queryKey: ["messages"], queryFn: api.messages });
  const title = { pending: "Your account is waiting for approval", refused: "You need an invitation", suspended: "Your account is suspended" }[kind];
  const icon = { pending: <Hourglass className="h-4 w-4 shrink-0" />, refused: <UserX className="h-4 w-4 shrink-0" />, suspended: <Ban className="h-4 w-4 shrink-0" /> }[kind];
  return (
    <Notice className="mb-6" tone={kind === "pending" ? "info" : "attention"} icon={icon} title={title}>
      <p className="leading-relaxed whitespace-pre-line">{q.data?.[kind] ?? "…"}</p>
    </Notice>
  );
}

/** GitHub's mark, for its sign-in button (lucide no longer ships brand icons). */
function GitHubMark({ className }: { className?: string }) {
  return (
    <svg viewBox="0 0 16 16" aria-hidden className={className} fill="currentColor">
      <path d="M8 0C3.58 0 0 3.58 0 8c0 3.54 2.29 6.53 5.47 7.59.4.07.55-.17.55-.38 0-.19-.01-.82-.01-1.49-2.01.37-2.53-.49-2.69-.94-.09-.23-.48-.94-.82-1.13-.28-.15-.68-.52-.01-.53.63-.01 1.08.58 1.23.82.72 1.21 1.87.87 2.33.66.07-.52.28-.87.51-1.07-1.78-.2-3.64-.89-3.64-3.95 0-.87.31-1.59.82-2.15-.08-.2-.36-1.02.08-2.12 0 0 .67-.21 2.2.82.64-.18 1.32-.27 2-.27.68 0 1.36.09 2 .27 1.53-1.04 2.2-.82 2.2-.82.44 1.1.16 1.92.08 2.12.51.56.82 1.27.82 2.15 0 3.07-1.87 3.75-3.65 3.95.29.25.54.73.54 1.48 0 1.07-.01 1.93-.01 2.2 0 .21.15.46.55.38A8.013 8.013 0 0016 8c0-4.42-3.58-8-8-8z" />
    </svg>
  );
}
