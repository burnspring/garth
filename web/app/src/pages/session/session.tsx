import { useEffect, useMemo, useRef, useState } from "react";
import { Link, useNavigate, useParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import ReactMarkdown from "react-markdown";
import { NEW_TAB_LINKS } from "@/lib/markdown-links";
import remarkGfm from "remark-gfm";
import { toast } from "sonner";
import {
  ArrowUp, Brain, ChevronDown, ChevronLeft, ChevronRight, CircleStop, GitBranch,
  Check, GitMerge, Loader2, Lock, MoreHorizontal, Paperclip, Sparkles, SquareTerminal, Terminal, X,
} from "lucide-react";

import { QueryError } from "@/components/query-error";
import { Notice } from "@/components/notice";
import { StatusDot } from "@/components/status-dot";
import { EmptyState } from "@/components/empty-state";
import { FileBrowser } from "@/components/file-browser";
import { CopyableText } from "@/components/copyable-text";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Skeleton } from "@/components/ui/skeleton";
import { buttonVariants } from "@/components/ui/button-variants";
import {
  Dialog, DialogBody, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from "@/components/ui/dialog";
import {
  DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Tabs, TabsContent } from "@/components/ui/tabs";
import { PageTabsList, PageTabsTrigger } from "@/components/page-tabs";
import { InstructionsPanel } from "@/pages/session/instructions";
import { useAuth } from "@/hooks/use-auth";
import { useDocumentTitle } from "@/hooks/use-document-title";
import { api, ApiError } from "@/lib/api";
import { money, modelLabel, percent, tokens, plural } from "@/lib/format";
import { formatElapsed } from "@/lib/time";
import { toneSurface, toneText } from "@/lib/tone";
import type { MergeResult, SessionDetail } from "@/lib/types";
import { cn } from "@/lib/utils";
import { useSessionSocket, type Block, type Item } from "./use-session-socket";
import { Terminal as Shell } from "./terminal";
import { Presence, ShareSessionDialog } from "./share-session";
import { PreviewPanel } from "./preview";
import { SidePanelHandle, useSidePanelWidth } from "./side-panel-width";
import { StartProgress } from "./start-progress";
import { InstructionChanges } from "@/components/instruction-changes";
import { Checkbox } from "@/components/ui/checkbox";
import type { FileContent, FileEntry, InstructionChange } from "@/lib/types";
import { RelativeTime } from "@/components/relative-time";
import { StatusBadge } from "@/components/status-badge";
import { hostOf } from "@/lib/git-host";
import { ShipBar } from "./ship";

export function SessionPage() {
  const { id = "" } = useParams();
  const q = useQuery({ queryKey: ["session", id], queryFn: () => api.getSession(id) });
  if (q.isLoading) return <div className="space-y-4"><Skeleton className="h-8 w-72" /><Skeleton className="h-[60vh] w-full" /></div>;
  if (q.error || !q.data) return <QueryError title="The session could not be read" error={q.error} fallback="It may have ended, or the project isn’t shared with you." onRetry={() => q.refetch()} />;
  if (q.data.session.state === "paused") return <PausedSession key={id} d={q.data} />;
  return <SessionWorkspace key={id} d={q.data} />;
}

function PausedSession({ d }: { d: SessionDetail }) {
  const x = d.session, p = d.project;
  useDocumentTitle(`${p.name} — paused`);
  const qc = useQueryClient();
  const resume = useMutation({
    mutationFn: () => api.resumeSession(x.id),
    onSuccess: () => { toast.success("Session resumed"); qc.invalidateQueries({ queryKey: ["session", x.id] }); qc.invalidateQueries({ queryKey: ["project", p.id] }); },
    onError: (e) => {
      toast.error(`Couldn’t resume: ${(e as Error).message}`);
      // Past the age limit the server ends it instead: read it again.
      qc.invalidateQueries({ queryKey: ["session", x.id] });
      qc.invalidateQueries({ queryKey: ["project", p.id] });
    },
  });
  const { me } = useAuth();
  const navigate = useNavigate();
  const canManage = d.mine || p.role === "owner" || !!me?.admin;
  const [ending, setEnding] = useState(false);
  const end = useMutation({
    mutationFn: () => api.stopSession(x.id),
    onSuccess: () => {
      toast.success("Session ended");
      qc.invalidateQueries({ queryKey: ["project", p.id] });
      navigate(`/projects/${p.id}`);
    },
    onError: (e) => toast.error(`Couldn’t end the session: ${(e as Error).message}`),
  });
  return (
    <div className="mx-auto max-w-xl py-16">
      <Link to={`/projects/${p.id}`} className="mb-6 inline-flex items-center gap-1 text-sm text-muted-foreground hover:text-foreground"><ChevronLeft className="h-4 w-4" /> {p.name}</Link>
      <div className="rounded-lg border border-border/60 bg-card p-6 shadow-sm">
        <div className="flex items-center gap-2">
          <StatusDot status="paused" />
          <h1 className="text-2xl font-semibold tracking-tight">Session paused</h1>
        </div>
        <p className="mt-2 text-sm text-muted-foreground">Its sandbox was given back; nothing is running and nothing is spent but disk. The workspace is kept: the clone on <span className="font-mono text-xs">{x.branch}</span>, uncommitted changes, and the conversation with the agent.</p>
        <ul className="mt-4 space-y-1.5 text-sm">
          <li>• Resuming usually takes under half a minute — a new sandbox mounts the same workspace.</li>
          <li>• The agent picks up the conversation where it was.</li>
          <li>• Anything that was running (a dev server, a long command) has to be started again.</li>
        </ul>
        <div className="mt-6 flex gap-2">
          <Button onClick={() => resume.mutate()} disabled={resume.isPending}>
            {resume.isPending ? <Loader2 className="h-4 w-4 animate-spin" /> : null}{resume.isPending ? "Resuming…" : "Resume session"}
          </Button>
          <Link to={`/projects/${p.id}`} className={buttonVariants({ variant: "outline" })}>Back to the project</Link>
          {canManage && <Button variant="ghost" className="ml-auto text-destructive" onClick={() => setEnding(true)}>End session…</Button>}
        </div>
      </div>
      <Dialog open={ending} onOpenChange={(o) => !end.isPending && setEnding(o)}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>End this session?</DialogTitle>
            <DialogDescription>
              Its saved workspace is deleted, including changes that were never pushed, and the agent can’t pick the conversation back up; its transcript stays readable. What it pushed to <span className="font-mono text-xs">{x.branch}</span> stays, and can still be merged. You can start a new session on the project afterwards.
            </DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button variant="outline" onClick={() => setEnding(false)} disabled={end.isPending}>Cancel</Button>
            <Button variant="destructive" onClick={() => end.mutate()} disabled={end.isPending}>{end.isPending ? "Ending…" : "End session"}</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}

function SessionWorkspace({ d }: { d: SessionDetail }) {
  const x = d.session, p = d.project;
  useDocumentTitle(`${p.name} — session`);
  const { me } = useAuth();
  const navigate = useNavigate();
  const qc = useQueryClient();
  const s = useSessionSocket(x.id);
  const [panel, setPanel] = useState("changes");
  const side = useSidePanelWidth();
  const [ending, setEnding] = useState(false);
  const [merge, setMerge] = useState<MergeResult | null>(null);
  const [reviewing, setReviewing] = useState(false);
  const instructions = useQuery({ queryKey: ["instruction-changes", x.id], queryFn: () => api.instructionChanges(x.id), enabled: !hostOf(p.upstream_url) });
  const [term, setTerm] = useState(false);
  const [sharing, setSharing] = useState(false);
  // The control plane warns five minutes before the idle limit pauses the session.
  const [idleWarn, setIdleWarn] = useState(false);
  useEffect(() => s.on((m) => { if (m.type === "idle_warning") setIdleWarn(true); }), [s.on]);
  const policies = useQuery({ queryKey: ["admin-policies"], queryFn: api.adminPolicies });
  const terminalAllowed = policies.data?.allow_terminal !== false;
  const live = s.phase === "ready";
  const model = s.model ?? me?.model ?? "";
  // A guest watches or drives, as invited; the control plane drops what their
  // access doesn't allow, so the page doesn't offer it (internal/server/hub.go, allowed).
  const guests = useQuery({ queryKey: ["session-guests", x.id], queryFn: () => api.sessionGuests(x.id), enabled: !d.mine });
  const access: Access = d.mine ? "owner" : (guests.data ?? []).find((g) => g.username === me?.user.username)?.access ?? "watch";
  const owner = access === "owner";
  // Toft is on when an administrator attached an install; the person then has a default.
  const toftURL = me?.toft_url || "";
  const canManage = d.mine || p.role === "owner" || !!me?.admin;
  // Opening Changes reads git again: files edited in a terminal show up
  // without a commit (commits and pushes arrive on their own).
  useEffect(() => {
    if (panel === "changes" && live) s.send({ type: "git", op: "status" });
  }, [panel, live, s.send]);
  // Paused from elsewhere (the idle limit, an administrator, another tab): read
  // the session again, which shows the Paused screen.
  useEffect(() => {
    if (s.phase === "paused") qc.invalidateQueries({ queryKey: ["session", x.id] });
  }, [s.phase, qc, x.id]);

  const doMerge = useMutation({
    mutationFn: (confirm: boolean) => api.mergeSession(x.id, confirm ? { head: instructions.data?.head ?? "" } : undefined),
    onSuccess: (r) => {
      setMerge(r);
      setReviewing(false);
      qc.invalidateQueries({ queryKey: ["project", p.id] });
      if (r.status === "fast_forward" || r.status === "merged") toast.success(`Merged into ${p.default_branch}`);
      else if (r.status === "up_to_date") toast.info(`${p.default_branch} already has this branch`);
      else if (r.status === "no_branch") toast.warning("Nothing pushed yet — commit and push first");
      else toast.error(`Conflicts with ${p.default_branch}`);
    },
    onError: (e) => {
      // The branch changed instruction files since the list was read: show them.
      const changes = e instanceof ApiError ? (e.body.instruction_changes as InstructionChange[] | undefined) : undefined;
      if (changes && e instanceof ApiError && e.status === 409) {
        qc.setQueryData(["instruction-changes", x.id], { head: (e.body.head as string) ?? "", changes });
        if (e.body.branch_moved) toast.info("The branch changed since you read it — read the changes again");
        setReviewing(true);
        return;
      }
      toast.error(`Couldn’t merge: ${(e as Error).message}`);
    },
  });
  const pause = useMutation({
    mutationFn: () => api.pauseSession(x.id),
    onSuccess: () => { toast.success("Session paused — nothing is spent while it waits"); qc.invalidateQueries({ queryKey: ["session", x.id] }); qc.invalidateQueries({ queryKey: ["project", p.id] }); },
    onError: (e) => toast.error(`Couldn’t pause: ${(e as Error).message}`),
  });
  const end = useMutation({
    mutationFn: () => api.stopSession(x.id),
    onSuccess: () => {
      toast.success("Session ended");
      qc.invalidateQueries({ queryKey: ["project", p.id] });
      navigate(`/projects/${p.id}`);
    },
    onError: (e) => toast.error(`Couldn’t end the session: ${(e as Error).message}`),
  });

  const stateWord = s.phase === "ready" ? (s.busy ? "Working" : "Idle") : s.phase === "connecting" || s.phase === "setting-up" ? "Starting" : s.phase === "ended" ? "Ended" : s.phase === "paused" ? "Paused" : s.phase === "disconnected" ? "Disconnected" : s.phase === "replaced" ? "Open elsewhere" : "Error";
  const stateStatus = s.phase === "ready" ? (s.busy ? "starting" : "running") : s.phase === "connecting" || s.phase === "setting-up" ? "starting" : s.phase === "ended" ? "stopped" : s.phase === "paused" ? "paused" : "failed";

  return (
    <div className="flex h-[calc(100vh-5.5rem)] min-h-[32rem] flex-col gap-3">
      {/* Header strip */}
      <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
        <Link to={`/projects/${p.id}`} className="flex items-center gap-1 text-sm text-muted-foreground hover:text-foreground">
          <ChevronLeft className="h-4 w-4" aria-hidden /> {p.name}
        </Link>
        <span className="flex items-center gap-1.5 font-mono text-xs text-muted-foreground"><GitBranch className="h-3.5 w-3.5" aria-hidden />{x.branch}</span>
        <span className="flex items-center gap-1.5 text-sm"><StatusDot status={stateStatus} />{stateWord}</span>
        <div className="flex w-full flex-wrap items-center gap-2 sm:ml-auto sm:w-auto">
          <Presence sessionId={x.id} me={me?.user.username ?? ""} />
          <ModelMenu s={s} model={model} live={live && access !== "watch"} />
          <button
            type="button"
            onClick={() => setPanel("usage")}
            className="rounded-md border border-border/60 bg-card px-2.5 py-1 text-xs font-medium tabular-nums shadow-sm hover:bg-muted/60"
            aria-label={`This session has cost ${money(s.usage.cost)} so far. Open usage.`}
          >
            {money(s.usage.cost)}
          </button>
          {terminalAllowed && owner && (
            <Button variant={term ? "secondary" : "outline"} size="sm" aria-pressed={term} onClick={() => setTerm((t) => !t)}>
              <SquareTerminal className="h-3.5 w-3.5" /> Terminal
            </Button>
          )}
          {hostOf(p.upstream_url) || p.role === "viewer" ? null : (
            <Button variant="outline" size="sm" onClick={() => ((instructions.data?.changes ?? []).length ? setReviewing(true) : doMerge.mutate(false))} disabled={doMerge.isPending}>
              <GitMerge className="h-3.5 w-3.5" /> {doMerge.isPending ? "Merging…" : (instructions.data?.changes ?? []).length ? `Merge into ${p.default_branch}…` : `Merge into ${p.default_branch}`}
            </Button>
          )}
          <DropdownMenu>
            <DropdownMenuTrigger render={<Button variant="ghost" size="icon-sm" aria-label="Session actions" />}>
              <MoreHorizontal className="h-4 w-4" />
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end" className="w-48">
              <DropdownMenuItem render={<Link to={`/projects/${p.id}/files`} />}>Browse {p.default_branch}</DropdownMenuItem>
              {d.mine && <DropdownMenuItem onClick={() => setSharing(true)}>Share session…</DropdownMenuItem>}
              {canManage && <DropdownMenuItem onClick={() => pause.mutate()}>Pause session</DropdownMenuItem>}
              {canManage && <DropdownMenuItem variant="destructive" onClick={() => setEnding(true)}>End session…</DropdownMenuItem>}
            </DropdownMenuContent>
          </DropdownMenu>
        </div>
      </div>

      {s.blocked && <BudgetBlocked message={s.blocked} onRetry={s.clearBlocked} />}
      {/* Fix with Garth: the session's person ships the fix to the live app. */}
      {x.fix && d.mine && (
        <ShipBar sessionId={x.id} fix={x.fix} on={s.on} unpushed={!!s.git && (s.git.files.length > 0 || s.git.unpushed > 0)} />
      )}
      {idleWarn && live && access !== "watch" && (
        <Notice tone="neutral" action={<Button size="sm" variant="outline" onClick={() => { s.send({ type: "keepalive" }); setIdleWarn(false); }}>Keep working</Button>}>
          Nothing has happened here for {(policies.data?.session_idle_minutes ?? 60) - 5} minutes. This session pauses in 5 minutes to stop spending; your work and the conversation are kept.
        </Notice>
      )}
      {reviewing && (
        <MergeInstructionsDialog
          key={instructions.data?.head}
          changes={instructions.data?.changes ?? []}
          base={p.default_branch}
          pending={doMerge.isPending}
          onMerge={() => doMerge.mutate(true)}
          onClose={() => setReviewing(false)}
        />
      )}
      {merge?.status === "conflict" && (
        <Notice tone="danger" title={`Conflicts with ${p.default_branch}`} action={<Button variant="ghost" size="icon-xs" aria-label="Dismiss" onClick={() => setMerge(null)}><X /></Button>}>
          {p.default_branch} was left where it was. Conflicting files: <span className="font-mono text-xs">{(merge.conflicts ?? []).join(", ")}</span>. Ask the agent to merge {p.default_branch} into this branch and resolve them, then merge again.
        </Notice>
      )}

      {/* Workspace: the conversation, and the side panel */}
      <div
        ref={side.row}
        style={{ "--side": `${side.width}px` } as React.CSSProperties}
        className="grid min-h-0 flex-1 grid-cols-[minmax(0,1fr)] grid-rows-[minmax(0,1fr)_minmax(14rem,40%)] gap-3 lg:grid-cols-[minmax(0,1fr)_var(--side)] lg:grid-rows-[minmax(0,1fr)]"
      >
        <div className="flex min-h-0 flex-col gap-3">
          <div className="flex min-h-0 flex-1 flex-col"><Conversation s={s} live={live} project={p.name} access={access} toftURL={toftURL} /></div>
          {term && terminalAllowed && owner && <Shell s={s} live={live} onClose={() => setTerm(false)} />}
        </div>
        <div className="relative flex min-h-0 flex-col rounded-lg border border-border/60 bg-card shadow-sm">
          <SidePanelHandle size={side} />
          <Tabs value={panel} onValueChange={(v) => setPanel(v as string)} className="flex min-h-0 flex-1 flex-col gap-0">
            <PageTabsList className="shrink-0 border-border/60 px-2">
              <PageTabsTrigger value="changes">Changes{s.git && s.git.files.length > 0 && <span className="ml-1 rounded-full bg-muted px-1.5 text-2xs tabular-nums">{s.git.files.length}</span>}</PageTabsTrigger>
              <PageTabsTrigger value="files">Files</PageTabsTrigger>
              <PageTabsTrigger value="preview">Preview</PageTabsTrigger>
              {owner && toftURL && <PageTabsTrigger value="toft">Toft</PageTabsTrigger>}
              <PageTabsTrigger value="usage">Usage</PageTabsTrigger>
              <PageTabsTrigger value="instructions">Instructions</PageTabsTrigger>
            </PageTabsList>
            <div className="min-h-0 flex-1 overflow-y-auto">
              <TabsContent value="changes" className="p-4"><ChangesPanel s={s} branch={x.branch} base={p.default_branch} live={live} owner={owner} /></TabsContent>
              <TabsContent value="files" className="p-2"><FilesPanel s={s} sessionId={x.id} live={live} access={access} /></TabsContent>
              <TabsContent value="preview" className="h-full p-3"><PreviewPanel s={s} sessionId={x.id} live={live} /></TabsContent>
              {owner && toftURL && <TabsContent value="toft" className="p-4"><ToftPanel s={s} sessionId={x.id} preferredURL={me?.toft_url} live={live} owner={p.role === "owner"} /></TabsContent>}
              <TabsContent value="usage" className="p-4"><UsagePanel s={s} model={model} started={x.created_at} /></TabsContent>
              <TabsContent value="instructions" className="p-4"><InstructionsPanel sessionId={x.id} projectId={p.id} /></TabsContent>
            </div>
          </Tabs>
        </div>
      </div>

      {sharing && <ShareSessionDialog sessionId={x.id} projectId={p.id} owner={me?.user.username ?? ""} onClose={() => setSharing(false)} />}
      <Dialog open={ending} onOpenChange={(o) => !end.isPending && setEnding(o)}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>End this session?</DialogTitle>
            <DialogDescription>
              The sandbox and its workspace are deleted. What you pushed to <span className="font-mono text-xs">{x.branch}</span> stays, and can still be merged.
              {s.git && (s.git.files.length > 0 || s.git.unpushed > 0) && " You have changes that are not pushed — they go with it."}
            </DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button variant="outline" onClick={() => setEnding(false)} disabled={end.isPending}>Cancel</Button>
            <Button variant="destructive" onClick={() => end.mutate()} disabled={end.isPending}>{end.isPending ? "Ending…" : "End session"}</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}

type Socket = ReturnType<typeof useSessionSocket>;
/** Who this browser is in the session: its person, or a guest who drives or watches. */
type Access = "owner" | "drive" | "watch";

// ---------------- the conversation ----------------

/** Things to ask for first; deploying only where Toft is on (toftURL). */
function suggestions(toftURL: string) {
  return [
    "Read AGENTS.md and memory/, then tell me what this project is",
    toftURL ? "Build a small Flask page that says hello and deploy it to Toft" : "Build a small Flask page that says hello and run it",
    "Run the tests and fix whatever fails",
    toftURL ? `Remember that we deploy to ${new URL(toftURL).host}` : "Remember to run the tests before every commit",
  ];
}

function Conversation({ s, live, project, access, toftURL }: { s: Socket; live: boolean; project: string; access: Access; toftURL: string }) {
  const watching = access === "watch";
  const scroller = useRef<HTMLDivElement>(null);
  const stick = useRef(true);
  const [text, setText] = useState("");
  const [attached, setAttached] = useState<string[]>([]);
  const fileInput = useRef<HTMLInputElement>(null);
  const area = useRef<HTMLTextAreaElement>(null);
  // ↑ and ↓ walk back through what was sent in this session, as a shell
  // does: newest first, and back down to what was being typed.
  const sent = useMemo(() => {
    const out: string[] = [];
    for (const it of s.items) if (it.kind === "user" && it.text.trim() && out[out.length - 1] !== it.text) out.push(it.text);
    return out.reverse();
  }, [s.items]);
  const recall = useRef({ at: -1, draft: "" });
  const fit = (el: HTMLTextAreaElement) => { el.style.height = "auto"; el.style.height = Math.min(el.scrollHeight, 220) + "px"; };
  const show = (v: string) => {
    setText(v);
    requestAnimationFrame(() => { const el = area.current; if (el) { fit(el); el.setSelectionRange(v.length, v.length); } });
  };
  const onRecallKey = (e: React.KeyboardEvent<HTMLTextAreaElement>) => {
    const el = e.currentTarget;
    if (e.altKey || e.ctrlKey || e.metaKey || e.shiftKey || el.selectionStart !== el.selectionEnd) return false;
    const r = recall.current;
    if (e.key === "ArrowUp" && !el.value.slice(0, el.selectionStart).includes("\n") && r.at + 1 < sent.length) {
      if (r.at === -1) r.draft = el.value;
      r.at += 1;
      show(sent[r.at]);
      return true;
    }
    if (e.key === "ArrowDown" && r.at >= 0 && !el.value.slice(el.selectionEnd).includes("\n")) {
      r.at -= 1;
      show(r.at === -1 ? r.draft : sent[r.at]);
      return true;
    }
    return false;
  };

  useEffect(() => {
    const el = scroller.current;
    if (el && stick.current) el.scrollTop = el.scrollHeight;
  }, [s.items]);

  const upload = useMutation({
    mutationFn: async (files: File[]) => {
      const paths: string[] = [];
      for (const f of files) {
        const r = await s.request<{ paths: string[] }>({ type: "fs", op: "upload", path: "uploads", name: f.name, data: await fileBase64(f) }, 300_000);
        paths.push(...r.paths);
      }
      return paths;
    },
    onSuccess: (paths) => setAttached((a) => [...a, ...paths]),
    onError: (e) => toast.error(`Couldn’t attach: ${(e as Error).message}`),
  });

  const submit = () => {
    const body = text.trim();
    if (!body && attached.length === 0) return;
    const message = attached.length ? `${body}\n\nAttached files (in the workspace): ${attached.map((a) => "`" + a + "`").join(", ")}` : body;
    const ok = s.send({ type: "pi", cmd: s.busy ? { type: "prompt", message, streamingBehavior: "steer" } : { type: "prompt", message } });
    if (!ok) return toast.error("Couldn’t send — the sandbox is not connected");
    stick.current = true;
    recall.current = { at: -1, draft: "" };
    setText("");
    setAttached([]);
    if (area.current) area.current.style.height = "";
  };

  const empty = s.items.filter((i) => i.kind !== "system").length === 0;

  return (
    <div className="flex min-h-0 flex-col rounded-lg border border-border/60 bg-card shadow-sm">
      <div
        ref={scroller}
        onScroll={(e) => { const el = e.currentTarget; stick.current = el.scrollHeight - el.scrollTop - el.clientHeight < 80; }}
        className="min-h-0 flex-1 overflow-y-auto px-4 py-4 sm:px-6"
      >
        <div className="mx-auto max-w-3xl space-y-5">
          {s.items.map((it, i) => <ItemView key={i} it={it} />)}
          {empty && live && !watching && (
            <div className="pt-6">
              <EmptyState
                size="inline"
                icon={<Sparkles className="h-8 w-8" />}
                title={`Ready to work on ${project}`}
                description="The agent sees this project’s files, memory and skills, and can run commands in its sandbox."
              />
              <div className="mt-2 grid gap-2 sm:grid-cols-2">
                {suggestions(toftURL).map((t) => (
                  <button key={t} type="button" onClick={() => { setText(t); area.current?.focus(); }} className="rounded-lg border border-border/60 bg-background px-3 py-2.5 text-left text-sm text-foreground transition-colors hover:border-border hover:bg-muted/60">
                    {t}
                  </button>
                ))}
              </div>
            </div>
          )}
          {!live && (s.phase === "connecting" || s.phase === "setting-up") && (
            s.startSteps.length > 0 ? <StartProgress steps={s.startSteps} /> : <div className="flex items-center gap-2 py-8 text-sm text-muted-foreground"><Loader2 className="h-4 w-4 animate-spin" />Waiting for the sandbox…</div>
          )}
          {s.phase === "error" && s.startSteps.length > 0 && (
            <StartProgress steps={s.startSteps} failed={s.lastError || "It stopped here."} />
          )}
          {s.busy && (
            <div className="flex items-center gap-2 text-sm text-muted-foreground"><Loader2 className="h-3.5 w-3.5 animate-spin" />Working…</div>
          )}
        </div>
      </div>

      {(s.phase === "disconnected" || s.phase === "replaced") && (
        <div className="px-4">
          <Notice tone={s.phase === "replaced" ? "neutral" : "attention"} action={<Button size="sm" variant="outline" onClick={() => s.reconnect()}>{s.phase === "replaced" ? "Use it here" : "Reconnect now"}</Button>}>
            {s.phase === "replaced" ? "This session is open in another tab or window, which now drives it." : "The connection to the sandbox dropped. Reconnecting on its own; the agent keeps its place."}
          </Notice>
        </div>
      )}

      {/* Composer */}
      <div className="border-t border-border/60 p-3">
        <div className="mx-auto max-w-3xl">
          {attached.length > 0 && (
            <div className="mb-2 flex flex-wrap gap-1.5">
              {attached.map((a) => (
                <span key={a} className="inline-flex items-center gap-1 rounded-md border border-border/60 bg-muted px-2 py-0.5 font-mono text-xs">
                  {a}
                  <button type="button" aria-label={`Remove ${a}`} onClick={() => setAttached((xs) => xs.filter((y) => y !== a))} className="text-muted-foreground hover:text-foreground"><X className="h-3 w-3" /></button>
                </span>
              ))}
            </div>
          )}
          <div className="flex items-end gap-2 rounded-lg border border-input bg-background px-2 py-1.5 focus-within:border-ring focus-within:ring-[3px] focus-within:ring-ring/20">
            <input ref={fileInput} type="file" multiple className="hidden" onChange={(e) => { const f = e.target.files ? [...e.target.files] : []; if (f.length) upload.mutate(f); e.target.value = ""; }} />
            {access === "owner" && (
              <Button variant="ghost" size="icon-sm" aria-label="Attach files" onClick={() => fileInput.current?.click()} disabled={!live || upload.isPending}>
                {upload.isPending ? <Loader2 className="h-4 w-4 animate-spin" /> : <Paperclip className="h-4 w-4" />}
              </Button>
            )}
            <textarea
              ref={area}
              rows={1}
              value={text}
              disabled={!live || !!s.blocked || watching}
              aria-label="Message the agent"
              placeholder={watching ? "You’re watching — the session’s person and drivers talk to the agent" : s.blocked ? "Over budget — the agent can’t call the model" : live ? (s.busy ? "Steer the agent — it reads this after the current step" : "Ask the agent…") : s.phase === "connecting" || s.phase === "setting-up" ? "Waiting for the sandbox…" : "Not connected"}
              onChange={(e) => { recall.current.at = -1; setText(e.target.value); fit(e.target); }}
              onKeyDown={(e) => {
                if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) { e.preventDefault(); submit(); return; }
                if (!e.nativeEvent.isComposing && onRecallKey(e)) e.preventDefault();
              }}
              className="max-h-[220px] min-h-8 flex-1 resize-none bg-transparent py-1 text-sm outline-none placeholder:text-muted-foreground"
            />
            {s.busy && !watching && (
              <Button variant="outline" size="sm" onClick={() => { if (!s.stop()) toast.error("Couldn’t stop — the sandbox isn’t connected", { description: "Reconnecting; press Stop again once it’s back." }); }}>
                <CircleStop className="h-3.5 w-3.5" /> Stop
              </Button>
            )}
            <Button size="icon-sm" aria-label={s.busy ? "Steer" : "Send"} onClick={submit} disabled={!live || watching || (!text.trim() && attached.length === 0)}>
              <ArrowUp className="h-4 w-4" />
            </Button>
          </div>
          <div className="mt-1.5 flex flex-wrap items-center justify-between gap-2">
            <p className="text-2xs text-muted-foreground">Enter to send · Shift+Enter for a new line · ↑ for an earlier message · the agent runs commands in this session’s sandbox only</p>
            <ContextMeter s={s} live={live} />
          </div>
        </div>
      </div>
    </div>
  );
}

function ItemView({ it }: { it: Item }) {
  if (it.kind === "user") {
    return (
      <div className="flex flex-col items-end gap-1">
        <span className="text-2xs text-muted-foreground">You</span>
        <div className="max-w-[85%] rounded-lg bg-accent px-3.5 py-2 text-sm whitespace-pre-wrap text-accent-foreground">{it.text}</div>
      </div>
    );
  }
  if (it.kind === "system") {
    return (
      <p className={cn("text-center text-xs", it.tone === "danger" ? toneText.danger : it.tone === "ok" ? toneText.ok : "text-muted-foreground")}>{it.text}</p>
    );
  }
  return (
    <div className="space-y-2">
      {it.blocks.filter(Boolean).map((b, i) => <BlockView key={i} b={b} />)}
      {it.error && <Notice tone="danger">{it.error}</Notice>}
      {it.empty && (
        <Notice tone="attention" title="The model ended its turn without a reply">
          {modelLabel(it.model ?? "")} sent back no text and no next step. Send the message again, or switch to another model from the model menu.
        </Notice>
      )}
    </div>
  );
}

function BlockView({ b }: { b: Block }) {
  const [open, setOpen] = useState(false);
  if (b.type === "text") {
    return <div className="prose-wb text-sm"><ReactMarkdown remarkPlugins={[remarkGfm]} components={NEW_TAB_LINKS}>{b.text}</ReactMarkdown></div>;
  }
  if (b.type === "thinking") {
    return (
      <div>
        <button type="button" onClick={() => setOpen((o) => !o)} aria-expanded={open} className="flex items-center gap-1.5 text-xs text-muted-foreground hover:text-foreground">
          <Brain className="h-3.5 w-3.5" aria-hidden /> Thinking {open ? <ChevronDown className="h-3 w-3" /> : <ChevronRight className="h-3 w-3" />}
        </button>
        {open && <p className="mt-1 border-l-2 border-border pl-3 text-xs whitespace-pre-wrap text-muted-foreground">{b.text}</p>}
      </div>
    );
  }
  const args = b.args as Record<string, unknown> | undefined;
  const summary = String(args?.command ?? args?.path ?? args?.file_path ?? (args ? JSON.stringify(args) : ""));
  return (
    <div className={cn("overflow-hidden rounded-md border", b.isError ? "border-tone-danger-border" : "border-border/60")}>
      <button type="button" onClick={() => setOpen((o) => !o)} aria-expanded={open} className="flex w-full items-center gap-2 bg-muted/40 px-3 py-1.5 text-left hover:bg-muted">
        {b.running ? <Loader2 className="h-3.5 w-3.5 shrink-0 animate-spin text-muted-foreground" /> : <Terminal className={cn("h-3.5 w-3.5 shrink-0", b.isError ? toneText.danger : "text-muted-foreground")} aria-hidden />}
        <span className="shrink-0 text-xs font-medium">{b.name}</span>
        <span className="min-w-0 flex-1 truncate font-mono text-xs text-muted-foreground">{summary}</span>
        {b.isError && <span className={cn("shrink-0 rounded border px-1.5 text-2xs", toneSurface.danger)}>Failed</span>}
        {open ? <ChevronDown className="h-3.5 w-3.5 shrink-0 text-muted-foreground" /> : <ChevronRight className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />}
      </button>
      {open && (
        <div className="space-y-px bg-terminal font-mono text-xs text-terminal-foreground">
          <pre className="overflow-x-auto px-3 py-2 whitespace-pre-wrap">{typeof b.args === "string" ? b.args : JSON.stringify(b.args, null, 2)}</pre>
          {b.result != null && <pre className="max-h-80 overflow-auto border-t border-white/10 px-3 py-2 whitespace-pre-wrap">{b.result || "(no output)"}</pre>}
        </div>
      )}
    </div>
  );
}

// ---------------- side panels ----------------

const CODE_WORD: Record<string, { label: string; tone: "attention" | "ok" | "danger" }> = {
  M: { label: "Modified", tone: "attention" }, A: { label: "Added", tone: "ok" }, "?": { label: "New", tone: "ok" },
  D: { label: "Deleted", tone: "danger" }, R: { label: "Renamed", tone: "attention" },
};

function ChangesPanel({ s, branch, base, live, owner }: { s: Socket; branch: string; base: string; live: boolean; owner: boolean }) {
  const [msg, setMsg] = useState("");
  const [pushing, setPushing] = useState(false);
  const [diff, setDiff] = useState<{ diff: string; untracked: string } | null>(null);
  const [loadingDiff, setLoadingDiff] = useState(false);

  useEffect(() => s.on((m) => {
    if (m.type !== "git_result") return;
    if (m.op === "commit_push") {
      setPushing(false);
      if (m.error) toast.error(`Couldn’t push: ${String(m.error).split("\n")[0]}`);
      else { toast.success(m.committed ? `Committed and pushed to ${branch}` : `Pushed ${branch}`); setMsg(""); s.send({ type: "git", op: "status" }); }
    }
    if (m.op === "diff") { setLoadingDiff(false); if (!m.error) setDiff({ diff: String(m.diff ?? ""), untracked: String(m.untracked ?? "") }); }
  }), [s.on, s.send, branch]);

  // An answer lost with the connection never comes: stop waiting for it.
  useEffect(() => {
    if (!live) { setPushing(false); setLoadingDiff(false); }
  }, [live]);

  const files = s.git?.files ?? [];
  // With the box left empty, the commit is named after what changed.
  const suggested = suggestMessage(files);
  return (
    <div className="space-y-4">
      <div className="flex items-center justify-between">
        <h3 className="text-sm font-semibold">Uncommitted changes</h3>
        <div className="flex gap-1">
          <Button variant="ghost" size="xs" onClick={() => s.send({ type: "git", op: "status" })} disabled={!live}>Refresh</Button>
          <Button variant="outline" size="xs" onClick={() => { setLoadingDiff(true); s.send({ type: "git", op: "diff" }); }} disabled={!live || loadingDiff}>{loadingDiff ? "Loading…" : "View diff"}</Button>
        </div>
      </div>
      {!s.git ? (
        <Skeleton className="h-16 w-full" />
      ) : files.length === 0 ? (
        <p className="text-sm text-muted-foreground">Nothing uncommitted.{s.git.unpushed > 0 && ` ${plural(s.git.unpushed, "commit")} not pushed.`}</p>
      ) : (
        <ul className="divide-y divide-border/60 rounded-md border border-border/60">
          {files.map((f) => {
            const c = CODE_WORD[f.code.trim()[0] ?? "?"] ?? CODE_WORD["M"];
            return (
              <li key={f.path} className="flex items-center gap-2 px-3 py-1.5">
                <span className={cn("inline-flex h-4 min-w-4 items-center justify-center rounded border px-1 font-mono text-2xs font-semibold", toneSurface[c.tone])} title={c.label}>{f.code.trim()[0] === "?" ? "U" : f.code.trim()[0]}</span>
                <span className="min-w-0 flex-1 truncate font-mono text-xs">{f.path}</span>
              </li>
            );
          })}
        </ul>
      )}
      {s.git && s.git.unpushed > 0 && files.length > 0 && <p className="text-xs text-muted-foreground">{plural(s.git.unpushed, "commit")} not pushed yet.</p>}
      {owner ? (
      <div className="space-y-2 border-t border-border/60 pt-4">
        <Input aria-label="Commit message" placeholder={suggested || "Commit message"} value={msg} onChange={(e) => setMsg(e.target.value)} disabled={!live} />
        <Button className="w-full" disabled={!live || pushing || (!files.length && !s.git?.unpushed)} onClick={() => { setPushing(true); s.send({ type: "git", op: "commit_push", message: msg.trim() || suggested || "Session changes" }); }}>
          {pushing ? "Pushing…" : "Commit and push"}
        </Button>
        <p className="text-xs text-muted-foreground">Pushes to <span className="font-mono">{branch}</span>. Merge puts it on {base} for the team — memory and skills included — or push any branch yourself from the terminal.</p>
      </div>
      ) : (
        <p className="border-t border-border/60 pt-4 text-xs text-muted-foreground">The session’s person commits and pushes <span className="font-mono">{branch}</span>.</p>
      )}
      <div className="border-t border-border/60 pt-4 text-xs text-muted-foreground">
        {!s.backup ? (
          <p>Unpushed work is saved to Garth after each turn and every few minutes, so it survives the sandbox.</p>
        ) : s.backup.ok ? (
          <p>Unpushed work saved <RelativeTime iso={s.backup.at} />. It survives the sandbox going away.</p>
        ) : (
          <Notice tone="attention" title="The last backup was skipped">
            {s.backup.file ? <>It would have included <span className="font-mono">{s.backup.file}</span>, which looks like a secret. Move it out of the project or add it to .gitignore.</> : s.backup.error}
          </Notice>
        )}
      </div>

      <Dialog open={!!diff} onOpenChange={(o) => !o && setDiff(null)}>
        <DialogContent scrollable className="sm:max-w-4xl">
          <DialogHeader>
            <DialogTitle>Uncommitted changes</DialogTitle>
            <DialogDescription>Against the last commit on <span className="font-mono text-xs">{branch}</span>.</DialogDescription>
          </DialogHeader>
          <DialogBody className="overflow-auto">
            <DiffView text={diff?.diff ?? ""} />
            {diff?.untracked && (
              <div className="mt-4">
                <p className="mb-1 text-xs font-medium">New files, not yet tracked</p>
                <pre className="font-mono text-xs text-muted-foreground">{diff.untracked}</pre>
              </div>
            )}
          </DialogBody>
          <DialogFooter><Button variant="outline" onClick={() => setDiff(null)}>Close</Button></DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}

function DiffView({ text }: { text: string }) {
  if (!text.trim()) return <p className="text-sm text-muted-foreground">No changes to tracked files.</p>;
  return (
    <pre className="w-max min-w-full rounded-md border border-border/60 font-mono text-xs leading-5">
      {text.split("\n").map((l, i) => (
        <div
          key={i}
          className={cn(
            "px-3",
            l.startsWith("+") && !l.startsWith("+++") && "bg-tone-ok-surface text-tone-ok-fg",
            l.startsWith("-") && !l.startsWith("---") && "bg-tone-danger-surface text-tone-danger-fg",
            l.startsWith("@@") && "bg-tone-info-surface text-tone-info-fg",
            (l.startsWith("diff ") || l.startsWith("index ") || l.startsWith("+++") || l.startsWith("---")) && "font-semibold text-muted-foreground",
          )}
        >
          {l || " "}
        </div>
      ))}
    </pre>
  );
}

function FilesPanel({ s, sessionId, live, access }: { s: Socket; sessionId: string; live: boolean; access: Access }) {
  return (
    <div className="space-y-2">
      <div className="flex items-center justify-between px-2 pt-1">
        <p className="text-xs text-muted-foreground">The sandbox’s working copy, including what isn’t committed.</p>
      </div>
      {access === "watch" ? (
        <p className="px-2 py-6 text-sm text-muted-foreground">Watching shows the conversation only; a guest who drives can read the workspace.</p>
      ) : !live ? (
        <p className="px-2 py-6 text-sm text-muted-foreground">The workspace is readable while the session runs.</p>
      ) : (
        <FileBrowser
          height="h-[calc(100vh-15rem)]"
          source={{
            key: ["session-files", sessionId],
            list: (path) => s.request<{ entries: FileEntry[] }>({ type: "fs", op: "list", path }).then((r) => r.entries),
            read: (path) => s.request<{ file: FileContent }>({ type: "fs", op: "read", path }).then((r) => r.file),
            upload: access !== "owner" ? undefined : async (dir, files) => {
              const paths: string[] = [];
              for (const f of files) {
                const data = await fileBase64(f);
                const r = await s.request<{ paths: string[] }>({ type: "fs", op: "upload", path: dir, name: f.name, data }, 300_000);
                paths.push(...r.paths);
              }
              return { paths };
            },
          }}
        />
      )}
    </div>
  );
}

function fileBase64(f: File): Promise<string> {
  return new Promise((resolve, reject) => {
    const r = new FileReader();
    r.onload = () => resolve(String(r.result).replace(/^data:[^,]*,/, ""));
    r.onerror = () => reject(r.error ?? new Error("couldn’t read the file"));
    r.readAsDataURL(f);
  });
}

/**
 * Deploys leave the pod through Garth, which adds the person's Toft key on
 * the way out; no key is kept in the session (no credential but the session
 * token ever enters a pod). The person only picks where.
 */
function ToftPanel({ s, sessionId, preferredURL, live, owner }: { s: Socket; sessionId: string; preferredURL?: string; live: boolean; owner: boolean }) {
  const apps = useQuery({ queryKey: ["session-toft-apps", sessionId], queryFn: () => api.sessionToftApps(sessionId), refetchInterval: 15_000, enabled: live });
  const installs = useQuery({ queryKey: ["toft-installs"], queryFn: api.toftInstalls });
  const guests = useQuery({ queryKey: ["session-guests", sessionId], queryFn: () => api.sessionGuests(sessionId), refetchInterval: 15_000 });
  const [chosen, setChosen] = useState<string | null>(null);
  const list = installs.data ?? [];
  const current = list.find((t) => t.id === chosen) ?? list.find((t) => t.url === preferredURL) ?? list.find((t) => t.is_default);
  const driving = (guests.data ?? []).filter((g) => g.access === "drive" && g.online);
  const blocked = driving.length > 0;
  const signedIn = !!current && (!!s.toft.viaGarth || s.toft.state === "signed_in" || /^Signed in/.test(s.toft.status ?? ""));
  return (
    <div className="space-y-4">
      <div className="flex items-start justify-between gap-2">
        <div>
          <h3 className="text-sm font-semibold">Deploy to Toft as you</h3>
          <p className="mt-1 text-xs text-muted-foreground">The agent’s <span className="font-mono">toft</span> deploys through Garth, which signs each request as you. No Toft key is kept in this session.</p>
        </div>
      </div>
      {installs.isLoading ? <Skeleton className="h-9 w-full" /> : list.length === 0 ? (
        <Notice tone="neutral" title="No Toft install yet">An administrator adds one under Admin → Toft installs.</Notice>
      ) : (
        <div className="space-y-1.5">
          <Label htmlFor="toft-install">Deploys go to</Label>
          <Select value={current?.id ?? null} onValueChange={(v) => { setChosen(v as string); s.send({ type: "toft", op: "use", install_id: v }); const t = list.find((x) => x.id === v); if (t) toast.success(`The agent deploys to “${t.name}”`); }}>
            <SelectTrigger id="toft-install" className="w-full" disabled={!live}>
              <SelectValue>{(v) => list.find((t) => t.id === v)?.name ?? "Choose an install…"}</SelectValue>
            </SelectTrigger>
            <SelectContent>
              {list.map((t) => (
                <SelectItem key={t.id} value={t.id}>
                  <span>{t.name}</span><span className="ml-2 font-mono text-xs text-muted-foreground">{new URL(t.url).host}</span>
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          {current && <p className="font-mono text-xs text-muted-foreground">{current.url}</p>}
        </div>
      )}
      {current && live && !blocked && (
        <div className="space-y-2 rounded-md border border-border/60 p-3">
          <p className="text-sm">{s.toft.status ?? "Checking…"}</p>
          {s.toft.state === "waiting" && s.toft.code ? (
            <div className="space-y-1.5">
              <p className="text-xs text-muted-foreground">Approve this code at {current.name} — in your own browser, signed in there as you:</p>
              <CopyableText text={s.toft.code} subject="the code" />
              {s.toft.link && <a href={s.toft.link} target="_blank" rel="noreferrer" className={buttonVariants({ variant: "outline", size: "sm" })}>Open {current.name}</a>}
            </div>
          ) : s.toft.viaGarth ? null : (
            <Button size="sm" variant="outline" onClick={() => { s.setToft({ state: "starting", status: s.toft.status }); s.send({ type: "toft", op: "login", install_id: current.id }); }} disabled={s.toft.state === "starting"}>
              {s.toft.state === "starting" ? "Asking for a code…" : /^Signed in/.test(s.toft.status ?? "") ? "Sign in again" : `Sign in to ${current.name}`}
            </Button>
          )}
          {s.toft.state === "failed" && s.toft.output && <p className="text-xs text-tone-danger-fg">{s.toft.output}</p>}
          <p className="text-xs text-muted-foreground">The key stays with Garth for this session only, and is revoked when it ends.</p>
        </div>
      )}
      <div className="rounded-md border border-border/60 p-3">
        <div className="flex items-center gap-2">
          <StatusDot status={blocked ? "paused" : !live ? "stopped" : signedIn ? "running" : "stopped"} />
          <span className="text-sm font-medium">{blocked ? "Off while a guest drives" : !live ? "Session not running" : signedIn ? "Ready to deploy" : "Not signed in to Toft"}</span>
        </div>
        <p className="mt-1 text-xs text-muted-foreground">
          {blocked
            ? `${driving.map((g) => g.username).join(", ")} is driving. Deploys, fetches from your git hosts and pushes resume when they stop.`
            : signedIn || !live
              ? "Toft decides what you may do there. Each deploy is in the audit log with this session."
              : list.length === 0
                ? "The agent can’t deploy until an administrator adds a Toft install."
                : "The agent can’t deploy until you sign in above. Toft then decides what you may do there."}
        </p>
      </div>
      {current && live && !blocked && (
        <div className="space-y-2">
          <div className="flex items-center justify-between gap-2">
            <h4 className="text-xs font-medium">This project’s apps on {current.name}</h4>
          </div>
          {apps.isLoading ? <Skeleton className="h-12 w-full" /> : (apps.data?.apps ?? []).length === 0 ? (
            <p className="text-xs text-muted-foreground">None linked. {owner ? "Link one in the project’s settings." : "The project’s owner links them in its settings."}</p>
          ) : (
            <ul className="divide-y divide-border/60 rounded-md border border-border/60">
              {apps.data!.apps.map((a) => (
                <li key={a.app} className="space-y-1.5 px-3 py-2">
                  <div className="flex items-center gap-2">
                    <span className="min-w-0 flex-1 truncate font-mono text-xs">{a.app}</span>
                    {a.deploy && <StatusBadge status={a.deploy.status === "success" ? "success" : a.deploy.status === "failed" ? "failed" : "building"} label={a.deploy.status === "success" ? "Deployed" : a.deploy.status === "failed" ? "Build failed" : "Building"} />}
                    {!a.known && apps.data!.signed_in && <span className="text-xs text-muted-foreground">Not on Toft yet</span>}
                  </div>
                  {a.url && <a href={a.url} target="_blank" rel="noreferrer" className="block truncate text-xs text-primary hover:underline">{a.url}</a>}
                  {a.deploy && <p className="text-xs text-muted-foreground">Last deploy <RelativeTime iso={a.deploy.created_at} />{a.deploy.branch ? <> from <span className="font-mono">{a.deploy.branch}</span></> : null}</p>}
                  {a.error && <p className="text-xs text-tone-danger-fg">{a.error}</p>}
                </li>
              ))}
            </ul>
          )}
          {apps.data && !apps.data.signed_in && (apps.data.apps.length ?? 0) > 0 && <p className="text-xs text-muted-foreground">Sign in above to see how their last deploys went.</p>}
        </div>
      )}
      {current && !blocked && (
        <div className="space-y-1.5">
          <p className="text-xs font-medium">Type in the conversation</p>
          <ul className="space-y-1 text-xs">
            {[["/deploy", "deploy this project and give the URL"], ["/fix-deploy", "read a failed build’s log, fix it, deploy again"], ["/try-app", "deploy this branch as a separate new app"], ["/toft-status", "the app’s URL, state and last deploys"], ["/toft-logs", "what the running app is logging"]].map(([cmd, what]) => (
              <li key={cmd}><span className="font-mono">{cmd}</span> <span className="text-muted-foreground">— {what}</span></li>
            ))}
          </ul>
        </div>
      )}
    </div>
  );
}

function UsagePanel({ s, model, started }: { s: Socket; model: string; started: string }) {
  const me = useQuery({ queryKey: ["my-usage"], queryFn: api.myUsage });
  const [, tick] = useState(0);
  useEffect(() => { const t = setInterval(() => tick((n) => n + 1), 30_000); return () => clearInterval(t); }, []);
  const u = s.usage;
  const last = u.turns.slice(-12);
  const maxTurn = Math.max(0.0001, ...last.map((t) => t.cost));
  const monthPct = me.data ? percent(me.data.month, me.data.budget) : undefined;
  const perHour = useMemo(() => {
    const hours = Math.max(1 / 60, (Date.now() - new Date(started).getTime()) / 3_600_000);
    return u.cost / hours;
  }, [u.cost, started]);

  return (
    <div className="space-y-5">
      <div>
        <p className="text-xs text-muted-foreground">This session · live</p>
        <p className="mt-1 text-3xl font-semibold tracking-tight tabular-nums">{money(u.cost)}</p>
        <p className="mt-1 text-xs text-muted-foreground">{modelLabel(model)} · running {formatElapsed(started)} · about {money(perHour)} an hour</p>
      </div>
      <dl className="grid grid-cols-2 gap-3">
        {[
          ["Input tokens", tokens(u.input)],
          ["Output tokens", tokens(u.output)],
          ["Cache reads", tokens(u.cacheRead)],
          ["Model calls", String(u.turns.length)],
        ].map(([k, v]) => (
          <div key={k} className="rounded-md border border-border/60 px-3 py-2">
            <dt className="text-xs text-muted-foreground">{k}</dt>
            <dd className="mt-0.5 text-sm font-medium tabular-nums">{v}</dd>
          </div>
        ))}
      </dl>
      <div>
        <p className="mb-2 text-xs font-medium">Cost per model call</p>
        {last.length === 0 ? (
          <p className="text-xs text-muted-foreground">Nothing yet — the figure moves as the agent works.</p>
        ) : (
          <div className="flex h-16 items-end gap-1" role="img" aria-label="Cost of the last model calls">
            {last.map((t, i) => (
              <div key={i} className="flex-1 rounded-sm bg-primary/80" style={{ height: `${Math.max(4, (t.cost / maxTurn) * 100)}%` }} title={`${money(t.cost)} · ${tokens(t.input)} in, ${tokens(t.output)} out`} />
            ))}
          </div>
        )}
      </div>
      <div className="space-y-2 border-t border-border/60 pt-4">
        <div className="flex items-center justify-between">
          <p className="text-xs font-medium">Your month</p>
        </div>
        {me.data ? (
          <>
            <div className="flex items-baseline justify-between text-sm">
              <span className="tabular-nums font-medium">{money(me.data.month)}</span>
              {me.data.budget && <span className="text-xs text-muted-foreground">of {money(me.data.budget)} budget</span>}
            </div>
            {monthPct !== undefined && (
              <div className="h-1.5 rounded-full bg-muted"><div className={cn("h-1.5 rounded-full", monthPct >= 100 ? "bg-tone-danger-solid" : monthPct >= 80 ? "bg-tone-attention-solid" : "bg-primary")} style={{ width: `${monthPct}%` }} /></div>
            )}
            <Link to="/usage" className="text-xs text-primary hover:underline">See all your usage</Link>
          </>
        ) : <Skeleton className="h-8 w-full" />}
      </div>
      <p className="text-2xs text-muted-foreground">Session figures are Pi’s own, priced from its model catalog as each call ends. The gateway’s metered figure replaces them.</p>
    </div>
  );
}



// ---------------- model, context, budget ----------------

/** The session's model, switchable mid-conversation: Pi's set_model, over the socket. */
function ModelMenu({ s, model, live }: { s: Socket; model: string; live: boolean }) {
  const models = useQuery({ queryKey: ["models"], queryFn: api.models });
  const offered = (models.data ?? []).filter((m) => m.enabled && m.available);
  const limited = (models.data ?? []).filter((m) => m.enabled && !m.available);
  const ask = useMutation({
    mutationFn: (m: { id: string; label: string }) => api.requestModel(m.id),
    onSuccess: (_, m) => toast.success(`Asked the administrators for ${m.label}`, { description: "They add you to one of its groups on Admin → Groups." }),
    onError: (e) => toast.error("Couldn’t ask for the model", { description: (e as Error).message }),
  });
  return (
    <DropdownMenu>
      <DropdownMenuTrigger
        render={<Button variant="outline" size="sm" disabled={!live || s.busy} aria-label={`Model: ${modelLabel(model)}. Change model`} />}
      >
        <Sparkles className="h-3.5 w-3.5 text-muted-foreground" /> {modelLabel(model)} <ChevronDown className="h-3 w-3 text-muted-foreground" />
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="w-64">
        {offered.map((m) => (
          <DropdownMenuItem
            key={m.id}
            onClick={() => m.id !== model && s.send({ type: "pi", cmd: { type: "set_model", provider: m.provider === "OpenRouter" ? "openrouter" : "amazon-bedrock", modelId: m.id } })}
            aria-current={m.id === model ? "true" : undefined}
            className="flex items-start gap-2"
          >
            <Check className={cn("mt-0.5 h-3.5 w-3.5 shrink-0", m.id === model ? "opacity-100" : "opacity-0")} aria-hidden />
            <span className="min-w-0">
              <span className="block">{m.label}</span>
              <span className="block text-xs text-muted-foreground">{m.input_per_mtok === 0 && m.output_per_mtok === 0 ? "Free" : `${money(m.input_per_mtok)} in · ${money(m.output_per_mtok)} out per million tokens`}{m.provider === "OpenRouter" ? " · OpenRouter" : ""}</span>
            </span>
          </DropdownMenuItem>
        ))}
        {limited.map((m) => (
          <DropdownMenuItem key={m.id} disabled={ask.isPending} onClick={() => ask.mutate(m)} className="flex items-start gap-2">
            <Lock className="mt-0.5 h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden />
            <span className="min-w-0">
              <span className="block text-muted-foreground">{m.label}</span>
              <span className="block text-xs text-muted-foreground">Limited to some groups. Ask for access</span>
            </span>
          </DropdownMenuItem>
        ))}
        <p className="border-t border-border/60 px-2 py-1.5 text-2xs text-muted-foreground">Takes effect on the next message. The conversation carries on with the new model.</p>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

/** How full the model's context is (Pi's own estimate), and the two ways to make room. */
function ContextMeter({ s, live }: { s: Socket; live: boolean }) {
  const [fresh, setFresh] = useState(false);
  const c = s.context;
  const pct = c?.percent == null ? null : Math.round(c.percent);
  const tone = pct === null ? undefined : pct >= 85 ? "danger" : pct >= 65 ? "attention" : undefined;
  return (
    <>
      <DropdownMenu>
        <DropdownMenuTrigger
          render={<button type="button" disabled={!live} className="flex items-center gap-1.5 rounded px-1 text-2xs text-muted-foreground hover:text-foreground disabled:opacity-50" aria-label={pct === null ? "Context window" : `Context window ${pct}% full`} />}
        >
          <span className="h-1.5 w-14 rounded-full bg-muted" aria-hidden>
            <span className={cn("block h-1.5 rounded-full", tone === "danger" ? "bg-tone-danger-solid" : tone === "attention" ? "bg-tone-attention-solid" : "bg-primary/70")} style={{ width: `${Math.max(2, pct ?? 0)}%` }} />
          </span>
          <span className={cn("tabular-nums", tone && toneText[tone])}>{pct === null ? "Context —" : `Context ${pct}%`}</span>
          <ChevronDown className="h-3 w-3" aria-hidden />
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end" className="w-72">
          <div className="px-2 py-1.5 text-xs text-muted-foreground">
            {c && c.tokens !== null ? `${tokens(c.tokens)} of ${tokens(c.window)} tokens the model sees on each call.` : "How much of the model’s window the conversation fills. It shows after the agent’s next reply."}
            {pct !== null && pct >= 65 && " Near the top, the agent summarizes on its own; doing it now keeps it in your hands."}
          </div>
          <DropdownMenuItem disabled={s.busy} onClick={() => s.send({ type: "pi", cmd: { type: "compact" } })}>Summarize the earlier conversation</DropdownMenuItem>
          <DropdownMenuItem disabled={s.busy} onClick={() => setFresh(true)}>Start a new conversation…</DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
      <Dialog open={fresh} onOpenChange={setFresh}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>Start a new conversation?</DialogTitle>
            <DialogDescription>
              The agent forgets this conversation and starts again from AGENTS.md and the project’s memory. The workspace, the branch and everything you’ve committed stay as they are, and this conversation stays in the session’s history.
            </DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button variant="outline" onClick={() => setFresh(false)}>Cancel</Button>
            <Button onClick={() => { s.send({ type: "pi", cmd: { type: "new_session" } }); setFresh(false); }}>Start a new conversation</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}

/** The gateway refused a model call: a budget is spent. The workspace is untouched; only the agent stops. */
function BudgetBlocked({ message, onRetry }: { message: string; onRetry: () => void }) {
  return (
    <Notice
      tone="danger"
      title="Over budget — the agent has stopped"
      action={<div className="flex gap-2"><Link to="/usage" className={buttonVariants({ size: "sm", variant: "outline" })}>Your usage</Link><Button size="sm" variant="outline" onClick={onRetry}>Try again</Button></div>}
    >
      {message.replace(/^.*?budget_exceeded:?\s*/i, "")} Your workspace, branch and conversation are kept: you can still commit, push and merge, or use the terminal. The agent works again when the budget resets or an administrator raises it.
    </Notice>
  );
}

/**
 * A merge that changes AGENTS.md, memory/ or .pi/ changes what every agent on
 * the project follows, including teammates' extensions that run in their
 * sandboxes. So it is read and confirmed, never a one-click merge.
 */
function MergeInstructionsDialog({ changes, base, pending, onMerge, onClose }: { changes: InstructionChange[]; base: string; pending: boolean; onMerge: () => void; onClose: () => void }) {
  const [read, setRead] = useState(false);
  return (
    <Dialog open onOpenChange={(o) => !o && !pending && onClose()}>
      <DialogContent scrollable className="sm:max-w-xl">
        <DialogHeader>
          <DialogTitle>This merge changes what every agent follows</DialogTitle>
          <DialogDescription>
            {plural(changes.length, "file")} in AGENTS.md, memory/ or .pi/. Once on {base}, every session on this project reads {changes.length === 1 ? "it" : "them"}, and .pi/ extensions run in everyone’s sandbox.
          </DialogDescription>
        </DialogHeader>
        <DialogBody className="space-y-4">
          <InstructionChanges changes={changes} />
          <label className="flex items-start gap-2 text-sm">
            <Checkbox checked={read} onCheckedChange={(v) => setRead(!!v)} className="mt-0.5" />
            <span>I’ve read these changes, and they’re right for everyone on the project</span>
          </label>
        </DialogBody>
        <DialogFooter>
          <Button variant="outline" onClick={onClose} disabled={pending}>Cancel</Button>
          <Button onClick={onMerge} disabled={!read || pending}>{pending ? "Merging…" : `Merge into ${base}`}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

/** "Add app.py; update server.js and 2 more": a commit message from the changed files. */
function suggestMessage(files: { path: string; code: string }[]): string {
  if (!files.length) return "";
  const name = (p: string) => p.split("/").pop() ?? p;
  const groups: Record<string, string[]> = { Add: [], Update: [], Remove: [], Rename: [] };
  for (const f of files) {
    const c = f.code.trim()[0] ?? "M";
    (c === "?" || c === "A" ? groups.Add : c === "D" ? groups.Remove : c === "R" ? groups.Rename : groups.Update).push(name(f.path));
  }
  const part = (verb: string, xs: string[]) => {
    if (!xs.length) return "";
    const shown = xs.slice(0, 2).join(", ");
    return `${verb} ${shown}${xs.length > 2 ? ` and ${xs.length - 2} more` : ""}`;
  };
  const parts = Object.entries(groups).map(([v, xs]) => part(v, xs)).filter(Boolean);
  const text = parts.map((p, i) => (i === 0 ? p : p[0].toLowerCase() + p.slice(1))).join("; ");
  return text.length > 72 ? text.slice(0, 71) + "…" : text;
}
