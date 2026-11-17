import { cn } from "@/lib/utils";

/**
 * Why a session ended, under its row. A failure is an error and reads as one;
 * a stop ("an administrator stopped it") is a fact, so it is muted. The server
 * writes both lowercase to follow a subject; on its own line it starts with a
 * capital.
 */
export function EndReason({ state, text }: { state: string; text?: string }) {
  if (!text) return null;
  return (
    <span className={cn("block truncate text-xs", state === "failed" ? "text-destructive" : "text-muted-foreground")}>
      {text[0].toUpperCase() + text.slice(1)}
    </span>
  );
}
