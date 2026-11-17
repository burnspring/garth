import { useEffect, useState } from "react";
import { Check, Loader2, X } from "lucide-react";
import { formatElapsed, formatStepMs } from "@/lib/time";
import { cn } from "@/lib/utils";
import type { StartStep } from "./use-session-socket";

/**
 * What a starting session is doing, step by step — drawn as Toft draws a
 * deploy's steps: a tick and a duration for what is done, a spinner and a
 * counter on the one step running, and the steps still to come. The sandbox
 * step says whether a warm one was there to take and what a new one is
 * waiting on; the rest come from the sandbox itself.
 *
 * "Saved work" is drawn only once a restore begins: most starts have none.
 */
const STEPS: { key: string; label: string; optional?: boolean }[] = [
  { key: "sandbox", label: "Sandbox" },
  { key: "project", label: "Project" },
  { key: "restore", label: "Saved work", optional: true },
  { key: "agent", label: "Agent" },
];

type State = "done" | "active" | "failed" | "pending";

const DOT: Record<State, string> = {
  done: "border-tone-ok-border bg-tone-ok-surface text-tone-ok-fg",
  active: "border-primary/30 bg-primary/10 text-primary",
  failed: "border-tone-danger-border bg-tone-danger-surface text-tone-danger-fg",
  pending: "border-border bg-muted text-muted-foreground",
};

const SPOKEN: Record<State, string> = { done: "done", active: "in progress", failed: "failed", pending: "not started" };

export function StartProgress({ steps, failed }: { steps: StartStep[]; failed?: string }) {
  const seen = new Map(steps.map((s) => [s.key, s]));
  const order = STEPS.filter((d) => !d.optional || seen.has(d.key));
  // The furthest step reached is the one running; everything before it is done.
  const reached = order.reduce((n, d, i) => (seen.has(d.key) ? i : n), -1);
  const first = steps[0];
  return (
    <div className="w-full max-w-md space-y-3 py-6">
      <div className="flex items-baseline gap-2 text-sm">
        <span className="font-medium text-foreground">{failed ? "The session didn’t start" : "Starting the session"}</span>
        {first && !failed && <span className="ml-auto font-mono text-2xs text-muted-foreground"><Elapsed since={first.at} /></span>}
      </div>
      <ol className="space-y-2.5">
        {order.map((d, i) => {
          const step = seen.get(d.key);
          const state: State = i < reached ? "done" : i === reached ? (failed ? "failed" : "active") : "pending";
          // The next step's first note is when this one ended.
          const next = order.slice(i + 1).map((n) => seen.get(n.key)).find(Boolean);
          const text = state === "done" ? step?.text.replace(/…$/, "") : state === "failed" ? failed : step?.text;
          return (
            <li key={d.key} className="flex gap-2.5 text-xs">
              <span className={cn("mt-px flex h-4 w-4 shrink-0 items-center justify-center rounded-full border", DOT[state])} aria-hidden>
                {state === "done" && <Check className="h-2.5 w-2.5" />}
                {state === "active" && <Loader2 className="h-2.5 w-2.5 motion-safe:animate-spin" />}
                {state === "failed" && <X className="h-2.5 w-2.5" />}
                {state === "pending" && <span className="h-1 w-1 rounded-full bg-current" />}
              </span>
              <div className="min-w-0 flex-1">
                <div className="flex items-baseline gap-2">
                  <span className={cn("font-medium", state === "pending" ? "text-muted-foreground" : "text-foreground")}>{d.label}</span>
                  <span className="sr-only">{SPOKEN[state]}</span>
                  <span className="ml-auto shrink-0 font-mono text-2xs text-muted-foreground">
                    {state === "done" && step && next ? formatStepMs(next.at - step.at) : state === "active" && step ? <Elapsed since={step.at} /> : null}
                  </span>
                </div>
                {text && <p className={cn("mt-0.5 break-words", state === "failed" ? "text-tone-danger-fg" : "text-muted-foreground")}>{text}</p>}
              </div>
            </li>
          );
        })}
      </ol>
    </div>
  );
}

/** A counter for the step that is running: one interval, for the one live row. */
function Elapsed({ since }: { since: number }) {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const t = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(t);
  }, []);
  return <>{formatElapsed(new Date(Math.min(since, now)).toISOString())}</>;
}
