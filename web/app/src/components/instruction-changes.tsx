import { useState } from "react";
import { ChevronRight } from "lucide-react";

import { StatusBadge } from "@/components/status-badge";
import type { InstructionChange } from "@/lib/types";
import { cn } from "@/lib/utils";

const CHANGE: Record<InstructionChange["change"], { label: string; tone: "ok" | "attention" | "danger" }> = {
  added: { label: "Added", tone: "ok" },
  modified: { label: "Changed", tone: "attention" },
  deleted: { label: "Removed", tone: "danger" },
};

/**
 * AGENTS.md, memory/ and .pi/ files a branch changes. Each opens to its diff:
 * these are instructions every teammate's agent follows once merged, so they
 * are read, not skimmed past in a file count.
 */
export function InstructionChanges({ changes }: { changes: InstructionChange[] }) {
  const [open, setOpen] = useState<string | null>(changes[0]?.path ?? null);
  return (
    <ul className="divide-y divide-border/60 rounded-md border border-border/60">
      {changes.map((c) => {
        const expanded = open === c.path;
        return (
          <li key={c.path}>
            <button
              type="button"
              aria-expanded={expanded}
              onClick={() => setOpen(expanded ? null : c.path)}
              className="flex w-full items-center gap-2 px-3 py-2 text-left hover:bg-muted/60"
            >
              <ChevronRight className={cn("h-3.5 w-3.5 shrink-0 text-muted-foreground transition-transform", expanded && "rotate-90")} aria-hidden />
              <span className="min-w-0 flex-1 truncate font-mono text-xs">{c.path}</span>
              <StatusBadge status={c.change} label={CHANGE[c.change].label} tone={CHANGE[c.change].tone} />
            </button>
            {expanded && (
              <pre className="max-h-48 overflow-auto border-t border-border/60 bg-muted/40 px-3 py-2 font-mono text-xs whitespace-pre-wrap">
                {c.diff.split("\n").map((l, i) => (
                  <span key={i} className={cn("block", l.startsWith("+") && "text-tone-ok-fg", l.startsWith("-") && "text-tone-danger-fg")}>{l || " "}</span>
                ))}
              </pre>
            )}
          </li>
        );
      })}
    </ul>
  );
}
