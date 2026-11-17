import { useCallback, useEffect, useRef, useState } from "react";
import { api } from "@/lib/api";

// The session socket: the control plane relays the pod's shim. Pi's RPC events
// arrive as {type:"pi",event}; git, toft and status messages beside them.
// Everything here is live — the shim already sends it.

export type Block =
  | { type: "text"; text: string }
  | { type: "thinking"; text: string }
  | { type: "tool"; id: string; name: string; args: unknown; result?: string; isError?: boolean; running?: boolean };

export type Item =
  | { kind: "user"; text: string }
  | { kind: "assistant"; blocks: Block[]; error?: string; model?: string; cost?: number; empty?: boolean }
  | { kind: "system"; text: string; tone?: "neutral" | "danger" | "ok" };

export interface UsageTotals {
  input: number;
  output: number;
  cacheRead: number;
  cacheWrite: number;
  cost: number;
  turns: { at: number; cost: number; input: number; output: number }[];
}
const ZERO: UsageTotals = { input: 0, output: 0, cacheRead: 0, cacheWrite: 0, cost: 0, turns: [] };

/**
 * One step of the session's start-up, as the control plane (the sandbox) and
 * the shim (the project, saved work, the agent) report it: when its first
 * note came, and its latest note.
 */
export interface StartStep { key: string; at: number; text: string }

export type Phase = "connecting" | "setting-up" | "ready" | "ended" | "paused" | "disconnected" | "replaced" | "error";

export interface GitStatus { branchLine: string; files: { code: string; path: string }[]; unpushed: number }
export interface ToftState {
  state?: "starting" | "waiting" | "signed_in" | "failed";
  /** Signed in through Garth's trusted issuer; there is no sign-in to do. */
  viaGarth?: boolean;
  code?: string;
  link?: string;
  install?: string;
  output?: string;
  status?: string;
}

type Listener = (m: Record<string, unknown>) => void;

function textOf(content: unknown): string {
  if (typeof content === "string") return content;
  if (Array.isArray(content)) return content.filter((c) => c?.type === "text").map((c) => c.text).join("\n");
  return "";
}

/** Pi's own estimate of how full the model's context window is (get_session_stats). */
export interface ContextUsage { tokens: number | null; window: number; percent: number | null }

/** The gateway refuses a model call past a budget with `budget_exceeded` in its error; Pi passes the sentence on. */
const BUDGET = /budget_exceeded|over (?:its|your|the) (?:daily |monthly )?budget|budget (?:is )?(?:reached|exceeded)/i;

export function useSessionSocket(sessionId: string) {
  const [items, setItems] = useState<Item[]>([]);
  const [phase, setPhaseState] = useState<Phase>("connecting");
  const [startSteps, setStartSteps] = useState<StartStep[]>([]);
  const [busy, setBusy] = useState(false);
  const [usage, setUsage] = useState<UsageTotals>(ZERO);
  const [git, setGit] = useState<GitStatus | null>(null);
  const [toft, setToft] = useState<ToftState>({});
  const [lastError, setLastError] = useState("");
  const [context, setContext] = useState<ContextUsage | null>(null);
  const [model, setModel] = useState<string | null>(null);
  const [blocked, setBlocked] = useState<string | null>(null);
  /** The last time the shim saved the workspace to the control plane, or why it couldn't. */
  const [backup, setBackup] = useState<{ at: string; ok: boolean; error?: string; file?: string } | null>(null);
  const ws = useRef<WebSocket | null>(null);
  const listeners = useRef(new Set<Listener>());
  // Bumped to reconnect after the connection drops; the history replays.
  const [attempt, setAttempt] = useState(0);
  const retries = useRef(0);
  // Kept in step as the phase is set, not at the next render: the socket can
  // close right after the message that ended it, before React re-renders.
  const phaseRef = useRef<Phase>("connecting");
  const setPhase = useCallback((next: Phase | ((p: Phase) => Phase)) => {
    const v = typeof next === "function" ? next(phaseRef.current) : next;
    phaseRef.current = v;
    setPhaseState(v);
  }, []);

  const send = useCallback((m: unknown) => {
    const s = ws.current;
    if (s && s.readyState === 1) {
      s.send(JSON.stringify(m));
      return true;
    }
    return false;
  }, []);

  useEffect(() => {
    // Mutate the last assistant item in place, then publish a new array.
    let cur: { blocks: Block[] } | null = null;
    const bump = () => setItems((xs) => [...xs]);
    let list: Item[] = [];
    const push = (it: Item) => { list = [...list, it]; setItems(list); };
    const tools = new Map<string, Extract<Block, { type: "tool" }>>();

    const onPi = (ev: Record<string, any>) => {
      switch (ev.type) {
        case "agent_start": setBusy(true); break;
        case "agent_settled": case "agent_end":
          setBusy(false);
          send({ type: "git", op: "status" });
          send({ type: "pi", cmd: { type: "get_session_stats" } });
          break;
        case "message_start": {
          const m = ev.message ?? {};
          if (m.role === "user") push({ kind: "user", text: textOf(m.content) });
          else if (m.role === "assistant") {
            const it: Item = { kind: "assistant", blocks: [], model: m.model };
            cur = it;
            push(it);
          }
          break;
        }
        case "message_update": {
          if (!cur) break;
          const a = ev.assistantMessageEvent ?? {};
          const i: number = a.contentIndex ?? 0;
          if ((a.type === "text_start" || a.type === "text_delta") && !cur.blocks[i]) cur.blocks[i] = { type: "text", text: "" };
          if ((a.type === "thinking_start" || a.type === "thinking_delta") && !cur.blocks[i]) cur.blocks[i] = { type: "thinking", text: "" };
          const b = cur.blocks[i];
          if (b && (b.type === "text" || b.type === "thinking")) {
            if (a.type === "text_delta" || a.type === "thinking_delta") b.text += a.delta ?? "";
            if ((a.type === "text_end" || a.type === "thinking_end") && typeof a.content === "string") b.text = a.content;
          }
          if (a.type === "toolcall_end" && a.toolCall) {
            const t = { type: "tool" as const, id: a.toolCall.id, name: a.toolCall.name, args: a.toolCall.arguments, running: true };
            cur.blocks[i] = t;
            tools.set(t.id, t);
          }
          bump();
          break;
        }
        case "message_end": {
          const m = ev.message ?? {};
          if (m.role === "assistant") {
            const it = list[list.length - 1];
            if (it && it.kind === "assistant") {
              // Only the latest turn says whether the budget still blocks: the
              // replayed history carries old refusals that were since lifted.
              if (m.stopReason === "error" && m.errorMessage) {
                it.error = m.errorMessage;
                setBlocked(BUDGET.test(m.errorMessage) ? m.errorMessage : null);
              } else setBlocked(null);
              // A model can end its turn with nothing to show: no text, no
              // tool call, at most a few tokens of thinking. Say so, or the
              // page just goes quiet.
              const content: any[] = Array.isArray(m.content) ? m.content : [];
              const said = content.some((c) => (c.type === "text" && String(c.text ?? "").trim()) || c.type === "toolCall");
              it.empty = m.stopReason !== "error" && !said;
              const u = m.usage;
              if (u) {
                it.cost = u.cost?.total ?? 0;
                setUsage((p) => ({
                  input: p.input + (u.input ?? 0),
                  output: p.output + (u.output ?? 0),
                  cacheRead: p.cacheRead + (u.cacheRead ?? 0),
                  cacheWrite: p.cacheWrite + (u.cacheWrite ?? 0),
                  cost: p.cost + (u.cost?.total ?? 0),
                  turns: [...p.turns, { at: m.timestamp ?? Date.now(), cost: u.cost?.total ?? 0, input: u.input ?? 0, output: u.output ?? 0 }],
                }));
              }
            }
            cur = null;
            bump();
          }
          break;
        }
        case "tool_execution_end": {
          const t = tools.get(ev.toolCallId);
          if (t) {
            const out = textOf(ev.result?.content);
            t.result = out.length > 20000 ? out.slice(0, 20000) + "\n…" : out;
            t.isError = !!ev.isError;
            t.running = false;
            bump();
          }
          break;
        }
        case "auto_retry_start": push({ kind: "system", text: `Retrying (attempt ${ev.attempt ?? ""})…` }); break;
        case "response":
          if (ev.success === false) { push({ kind: "system", tone: "danger", text: ev.error || `${ev.command} failed` }); break; }
          if (ev.command === "get_session_stats") {
            const c = ev.data?.contextUsage;
            if (c?.contextWindow) setContext({ tokens: c.tokens ?? null, window: c.contextWindow, percent: c.percent ?? null });
          } else if (ev.command === "get_state") {
            if (ev.data?.model?.id) setModel(ev.data.model.id);
            // Pi's own word on whether a turn is running: after a reconnect or
            // a sandbox restart the replayed history can say otherwise.
            if (typeof ev.data?.isStreaming === "boolean") setBusy(ev.data.isStreaming);
          } else if (ev.command === "set_model") {
            if (ev.data?.id) { setModel(ev.data.id); push({ kind: "system", text: `Switched to ${ev.data.name ?? ev.data.id}. The conversation carries on.` }); }
            send({ type: "pi", cmd: { type: "get_session_stats" } });
          } else if (ev.command === "compact") {
            push({ kind: "system", tone: "ok", text: "Earlier conversation summarized to free the context. The agent keeps the gist; the full record stays in the session file." });
            send({ type: "pi", cmd: { type: "get_session_stats" } });
          } else if (ev.command === "new_session" && !ev.data?.cancelled) {
            tools.clear();
            cur = null;
            list = [];
            push({ kind: "system", text: "New conversation. The workspace, the branch and what you’ve committed are unchanged; the agent starts from AGENTS.md and memory again." });
            setContext(null);
            send({ type: "pi", cmd: { type: "get_session_stats" } });
          }
          break;
      }
    };

    // A fresh connection replays the session from the start.
    setItems([]);
    setStartSteps([]);
    setBusy(false);
    setUsage(ZERO);
    setBlocked(null);
    const s = new WebSocket(api.sessionSocketURL(sessionId));
    ws.current = s;
    s.onmessage = (e) => {
      const m = JSON.parse(e.data);
      listeners.current.forEach((l) => l(m));
      if (m.type === "pi") onPi(m.event);
      else if (m.type === "wip") setBackup({ at: m.at, ok: !!m.ok, error: m.error, file: m.file });
      else if (m.type === "git_result") {
        if (m.op === "status" && !m.error) {
          const lines: string[] = (m.status || "").split("\n");
          setGit({
            branchLine: lines[0] ?? "",
            files: lines.slice(1).filter(Boolean).map((l) => ({ code: l.slice(0, 2), path: l.slice(3) })),
            unpushed: Number(m.unpushed || 0),
          });
        }
      } else if (m.type === "toft_result") {
        if (m.op === "status") setToft((t) => ({ ...t, status: m.output || "Not signed in.", viaGarth: !!m.via_garth }));
        else setToft((t) => ({ status: t.status, viaGarth: t.viaGarth, state: m.state, code: m.code, link: m.link, install: m.install, output: m.output }));
      } else if (m.type === "status" && typeof m.step === "string") {
        // A start-up step: the stepper draws it, not the transcript.
        const at = Date.parse(m.at) || Date.now();
        setStartSteps((xs) => {
          const i = xs.findIndex((x) => x.key === m.step);
          if (i < 0) return [...xs, { key: m.step, at, text: m.text }];
          const next = [...xs];
          next[i] = { ...next[i], text: m.text };
          return next;
        });
        setPhase((p) => (p === "ready" || m.step === "sandbox" ? p : "setting-up"));
      } else if (m.type === "status") {
        if (/^Ready/.test(m.text)) {
          // Back off afresh only once the sandbox answers, not on every open:
          // a socket the control plane closes at once would otherwise retry every 2s.
          retries.current = 0;
          setPhase("ready");
          setStartSteps([]); // started: a later error is the session's, not the start-up's
          send({ type: "git", op: "status" });
          send({ type: "toft", op: "status" });
          send({ type: "pi", cmd: { type: "get_state" } });
          send({ type: "pi", cmd: { type: "get_session_stats" } });
        } else if (/^The session paused/.test(m.text)) setPhase("paused");
        else if (/Cloning|Waiting/.test(m.text)) setPhase((p) => (p === "ready" ? p : "setting-up"));
        if (!/^Waiting for the sandbox/.test(m.text)) push({ kind: "system", text: m.text, tone: /^Signed in/.test(m.text) ? "ok" : "neutral" });
      } else if (m.type === "error") {
        setLastError(m.message);
        setPhase(/paused/.test(m.message) ? "paused" : /ended/.test(m.message) ? "ended" : "error");
        push({ kind: "system", tone: "danger", text: m.message });
      }
    };
    let timer: ReturnType<typeof setTimeout> | undefined;
    s.onclose = (e) => {
      if (ws.current !== s) return;
      setBusy(false);
      const p = phaseRef.current;
      if (p === "ended" || p === "paused" || p === "error") return;
      // 4000: the shim took a newer connection — this session is open in another tab.
      if (e.code === 4000) { setPhase("replaced"); return; }
      setPhase("disconnected");
      // Dropped (a network blip, the sandbox restarting): try again, backing off.
      const wait = Math.min(30_000, 2_000 * 2 ** retries.current++);
      timer = setTimeout(() => setAttempt((n) => n + 1), wait);
    };
    return () => {
      clearTimeout(timer);
      ws.current = null;
      s.close();
    };
  }, [sessionId, send, attempt, setPhase]);

  /** Send a message carrying an id and wait for the fs_result with it. */
  const request = useCallback(<T = Record<string, unknown>>(m: Record<string, unknown>, timeoutMs = 60_000): Promise<T> => {
    const id = Math.random().toString(36).slice(2);
    return new Promise<T>((resolve, reject) => {
      const off = (() => {
        const l: Listener = (r) => {
          if (r.id !== id || (r.type !== "fs_result")) return;
          listeners.current.delete(l);
          clearTimeout(timer);
          if (r.ok) resolve(r as T);
          else reject(new Error(String(r.error ?? "the sandbox refused")));
        };
        listeners.current.add(l);
        return () => listeners.current.delete(l);
      })();
      const timer = setTimeout(() => { off(); reject(new Error("the sandbox didn’t answer")); }, timeoutMs);
      if (!send({ ...m, id })) { off(); clearTimeout(timer); reject(new Error("the session isn’t connected")); }
    });
  }, [send]);

  const on = useCallback((l: Listener) => {
    listeners.current.add(l);
    return () => { listeners.current.delete(l); };
  }, []);

  const clearBlocked = useCallback(() => setBlocked(null), []);
  /** Reconnect now, rather than waiting for the next retry. */
  const reconnect = useCallback(() => { retries.current = 0; setAttempt((n) => n + 1); }, []);
  /**
   * Stop the agent. Pi ends the turn at once; if it doesn't say so within a
   * few seconds (it was restarted, or the message was lost), the page stops
   * waiting rather than spinning on.
   */
  const stop = useCallback((): boolean => {
    if (!send({ type: "pi", cmd: { type: "abort" } })) return false;
    send({ type: "pi", cmd: { type: "abort_retry" } });
    setTimeout(() => send({ type: "pi", cmd: { type: "get_state" } }), 4_000);
    return true;
  }, [send]);

  return { items, phase, startSteps, busy, usage, git, toft, setToft, lastError, send, request, on, context, model, blocked, backup, reconnect, stop, clearBlocked };
}
