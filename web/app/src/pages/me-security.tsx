import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { Monitor, Smartphone } from "lucide-react";

import { Section, Fact } from "@/components/section";
import { QueryError } from "@/components/query-error";
import { RelativeTime } from "@/components/relative-time";
import { Notice } from "@/components/notice";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from "@/components/ui/dialog";
import { api } from "@/lib/api";
import { formatDateTime } from "@/lib/time";
import type { SignInSession } from "@/lib/types";
import { plural } from "@/lib/format";

/**
 * Where you are signed in, and the way to end the ones you don't recognise.
 * Signing a browser out ends its cookie; it does not end a coding session,
 * which keeps running for you to open from anywhere else.
 */
export function SecurityTab() {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["sign-ins"], queryFn: api.signIns });
  const policies = useQuery({ queryKey: ["admin-policies"], queryFn: api.adminPolicies });
  const [confirmAll, setConfirmAll] = useState(false);
  const one = useMutation({
    mutationFn: (s: SignInSession) => api.revokeSignIn(s.id),
    onSuccess: (x, s) => { qc.setQueryData(["sign-ins"], x); toast.success(`Signed out ${s.client}`); },
    onError: (e) => toast.error(`Couldn’t sign it out: ${(e as Error).message}`),
  });
  const all = useMutation({
    mutationFn: api.revokeOtherSignIns,
    onSuccess: (x) => { qc.setQueryData(["sign-ins"], x); setConfirmAll(false); toast.success("Signed out everywhere else"); },
    onError: (e) => toast.error(`Couldn’t sign the others out: ${(e as Error).message}`),
  });
  const others = (q.data ?? []).filter((s) => !s.current);
  const sso = policies.data?.sign_in === "oidc";

  return (
    <div className="max-w-3xl space-y-6">
      <Section
        title="Where you’re signed in"
        description="Each browser that signed in as you. Signing one out ends its access at once; sessions with the agent keep running."
        actions={<div className="flex items-center gap-2">{others.length > 0 && <Button variant="outline" size="sm" onClick={() => setConfirmAll(true)}>Sign out everywhere else…</Button>}</div>}
      >
        {q.isLoading ? <Skeleton className="m-4 h-24" /> : q.error ? (
          <div className="p-4"><QueryError title="Your sign-ins could not be read" error={q.error} fallback="" onRetry={() => q.refetch()} /></div>
        ) : (
          <ul className="divide-y divide-border/60">
            {(q.data ?? []).map((s) => {
              const Icon = /iphone|android/i.test(s.client) ? Smartphone : Monitor;
              return (
                <li key={s.id} className="flex items-center gap-3 px-4 py-3">
                  <Icon className="h-5 w-5 shrink-0 text-muted-foreground" aria-hidden />
                  <div className="min-w-0 flex-1">
                    <p className="flex flex-wrap items-center gap-2 text-sm font-medium">{s.client}{s.current && <Badge variant="secondary">This browser</Badge>}</p>
                    <p className="text-xs text-muted-foreground">
                      <span className="font-mono">{s.ip}</span>{s.location && ` · ${s.location}`} · signed in {formatDateTime(s.signed_in_at)} · active <RelativeTime iso={s.last_active} />
                    </p>
                  </div>
                  {!s.current && (
                    <Button variant="outline" size="sm" disabled={one.isPending && one.variables?.id === s.id} onClick={() => one.mutate(s)}>
                      {one.isPending && one.variables?.id === s.id ? "Signing out…" : "Sign out"}
                    </Button>
                  )}
                </li>
              );
            })}
          </ul>
        )}
      </Section>

      <Section title="How you sign in">
        <dl className="grid gap-4 p-4 sm:grid-cols-2">
          <Fact label="Method">{sso ? "Your organization’s single sign-on" : "Development sign-in (a username)"}</Fact>
          <Fact label="Password and two-factor">{sso ? "Managed by your identity provider" : "None — anyone who reaches the page can sign in as anyone"}</Fact>
        </dl>
        {!sso && <div className="px-4 pb-4"><Notice tone="attention">This install is still on development sign-in. Treat anything here as visible to whoever can reach it until single sign-on is on.</Notice></div>}
      </Section>

      <Dialog open={confirmAll} onOpenChange={(o) => !all.isPending && setConfirmAll(o)}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>Sign out {plural(others.length, "other browser")}?</DialogTitle>
            <DialogDescription>They’ll need to sign in again. This browser stays signed in, and your sessions with the agent keep running.</DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button variant="outline" onClick={() => setConfirmAll(false)} disabled={all.isPending}>Cancel</Button>
            <Button onClick={() => all.mutate()} disabled={all.isPending}>{all.isPending ? "Signing out…" : "Sign out everywhere else"}</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
