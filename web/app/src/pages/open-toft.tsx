import { useState } from "react";
import { Link, useNavigate, useSearchParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";

import { PageHeader } from "@/components/page-header";
import { Section, Fact } from "@/components/section";
import { QueryError } from "@/components/query-error";
import { Notice } from "@/components/notice";
import { FieldHelp } from "@/components/field-help";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Skeleton } from "@/components/ui/skeleton";
import { api } from "@/lib/api";

/**
 * /open/toft — where "Open in Garth" on a Toft app's page lands. The link
 * only navigates; nothing happens until the person picks an action here.
 * It opens the project linked to the app, or one on the same repository
 * (linking it), or imports the repository as a new project.
 */
export function OpenFromToftPage() {
  const [params] = useSearchParams();
  const navigate = useNavigate();
  const qc = useQueryClient();
  const toft = params.get("toft") ?? "";
  const app = params.get("app") ?? "";
  // The app's id on Toft: what the link is matched on, since a slug can be reused.
  const appId = params.get("app_id") ?? undefined;
  const repo = params.get("repo") ?? undefined;
  const subdir = params.get("subdir") ?? "";
  // Fix with Garth: the failure, by id, and the branch the app deploys from.
  const fixParam = params.get("fix") ?? undefined;
  const branch = params.get("branch") ?? undefined;
  const q = useQuery({
    queryKey: ["open-toft", toft, app, appId, repo, fixParam, branch],
    queryFn: () => api.openFromToft({ toft, app, app_id: appId, repo, fix: fixParam, branch }),
    retry: false,
  });
  const [name, setName] = useState<string | null>(null);

  const go = useMutation({
    mutationFn: async (mode: "start" | "link" | "import") => {
      const o = q.data!;
      let projectId = o.project?.id;
      if (mode === "import") {
        const p = await api.createProject({ name: (name ?? o.app).trim(), upstream_url: o.repo });
        projectId = p.id;
      }
      if (mode === "link" || mode === "import") await api.linkToftApp(projectId!, o.install.id, o.app, appId);
      const fix = o.fix && o.branch && appId
        ? { fix: `${o.fix.kind}:${o.fix.id}`, branch: o.branch, install_id: o.install.id, app: o.app, app_id: appId }
        : undefined;
      return api.startSession(projectId!, fix);
    },
    onSuccess: (x) => {
      qc.invalidateQueries({ queryKey: ["projects"] });
      navigate(`/sessions/${x.id}`);
    },
    onError: (e) => toast.error("Couldn’t open the app", { description: (e as Error).message }),
  });

  const fixing = !!fixParam;
  const header = fixing
    ? <PageHeader title="Fix with Garth" description="A session on the app’s project, started from the branch the app deploys from, with the failure as the agent’s first message." />
    : <PageHeader title="Open from Toft" description="Pick up a Toft app where its code lives: a session on the app’s project." />;
  if (!toft || !app) return <div className="max-w-2xl">{header}<Notice tone="attention" title="This link is incomplete">It needs the Toft install and the app. Use Open in Garth on the app’s page in Toft.</Notice></div>;
  if (q.isLoading) return <div className="max-w-2xl">{header}<Skeleton className="h-40 w-full" /></div>;
  if (q.error || !q.data) return <div className="max-w-2xl">{header}<QueryError title="This link can’t be opened" error={q.error} fallback="Try Open in Garth again from the app’s page." onRetry={() => q.refetch()} /></div>;
  const o = q.data;
  // No project has the app, and it names no repository to import: nothing here.
  if (o.match === "none" && !o.hidden && !o.repo) return <div className="max-w-2xl">{header}<Notice tone="neutral" size="md">Not found</Notice></div>;
  const viewer = o.project?.role === "viewer";
  const pending = go.isPending;
  // Every button below starts the fix too; a project that can't take one
  // offers none of them.
  const blocked = !!o.fix_refusal;
  const verb = o.fix ? "fix" : "session";

  return (
    <div className="max-w-2xl">
      {header}
      <Section title={o.app} description={`An app on ${o.install.name}`}>
        <dl className="grid gap-4 p-4 sm:grid-cols-2">
          <Fact label="Toft install"><span className="font-mono text-xs">{o.install.url}</span></Fact>
          <Fact label="Repository">{o.repo ? <span className="break-all font-mono text-xs">{o.repo}{subdir ? ` (${subdir})` : ""}</span> : "Not named"}</Fact>
          {o.fix && <Fact label="Failure">{o.fix.what.charAt(0).toUpperCase() + o.fix.what.slice(1)}</Fact>}
          {o.branch && <Fact label="Deploys from"><span className="font-mono text-xs">{o.branch}</span></Fact>}
        </dl>
        {o.fix && (
          <div className="border-t border-border/60 p-4">
            <Notice tone="attention" title="The fix goes live when you ship it">
              The agent reads the failure and works on a session branch cut from <span className="font-mono">{o.branch}</span>. Nothing changes on Toft until you press Ship: that pushes the fix onto <span className="font-mono">{o.branch}</span> and redeploys the app, with no review in between.
            </Notice>
          </div>
        )}
        {o.fix_refusal && (
          <div className="border-t border-border/60 p-4">
            <Notice tone="attention" title="This project can’t take the fix">{o.fix_refusal}.</Notice>
          </div>
        )}
        <div className="space-y-3 border-t border-border/60 p-4">
          {o.match === "linked" && o.project && (
            viewer ? (
              <Notice tone="neutral">The app’s project is <Link className="font-medium text-primary hover:underline" to={`/projects/${o.project.id}`}>“{o.project.name}”</Link>. You can read it but not start a session; its owner can make you an editor.</Notice>
            ) : (
              <>
                <p className="text-sm">The app’s project is <Link className="font-medium text-primary hover:underline" to={`/projects/${o.project.id}`}>“{o.project.name}”</Link>. {o.fix ? "If you have a session on it already, the failure goes into that one." : "A session picks up where your last one on it left off."}</p>
                <Button onClick={() => go.mutate("start")} disabled={pending || blocked}>{pending ? "Starting…" : o.fix ? "Start the fix" : "Start a session"}</Button>
              </>
            )
          )}

          {o.match === "repo" && o.project && (
            <>
              <p className="text-sm">No project is linked to this app yet, but <Link className="font-medium text-primary hover:underline" to={`/projects/${o.project.id}`}>“{o.project.name}”</Link> is on the same repository.</p>
              {viewer ? (
                <Notice tone="neutral">You can read it but not start a session; its owner can make you an editor.</Notice>
              ) : (
                <div className="flex flex-wrap gap-2">
                  {o.project.can_manage && <Button onClick={() => go.mutate("link")} disabled={pending || blocked}>{pending ? "Starting…" : `Link the app and start the ${verb}`}</Button>}
                  <Button variant={o.project.can_manage ? "outline" : "default"} onClick={() => go.mutate("start")} disabled={pending || blocked}>{`Start the ${verb} without linking`}</Button>
                </div>
              )}
              {!o.project.can_manage && !viewer && <FieldHelp>Only the project’s owner links an app to it.</FieldHelp>}
            </>
          )}

          {o.match === "none" && o.hidden && (
            <Notice tone="neutral">This app is linked to a project you can’t open. Ask the app’s owner on Toft to share it with you in Garth.</Notice>
          )}

          {o.match === "none" && !o.hidden && o.import && (
            <>
              <p className="text-sm">No project has this app or its repository. Import the repository as a new project of yours, linked to the app.</p>
              <div className="space-y-1.5">
                <Label htmlFor="ot-name">Project name</Label>
                <Input id="ot-name" value={name ?? o.app} onChange={(e) => setName(e.target.value)} className="max-w-sm" />
              </div>
              <Button onClick={() => go.mutate("import")} disabled={pending || !(name ?? o.app).trim()}>{pending ? "Importing…" : `Import and start the ${verb}`}</Button>
            </>
          )}

          {o.match === "none" && !o.hidden && !o.import && (
            <Notice tone="attention" title="Nothing to open yet">Garth can’t import it: {o.import_refusal}. A project’s owner can link the app in the project’s settings, under Toft apps.</Notice>
          )}
        </div>
      </Section>
    </div>
  );
}
