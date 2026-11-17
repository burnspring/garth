import { Link } from "react-router-dom";
import { BellRing } from "lucide-react";
import { EmptyState } from "@/components/empty-state";
import { RelativeTime } from "@/components/relative-time";
import { Skeleton } from "@/components/ui/skeleton";
import { METRIC } from "@/lib/alerts";
import { money } from "@/lib/format";
import { toneText } from "@/lib/tone";
import type { AlertEvent } from "@/lib/types";
import { cn } from "@/lib/utils";

/** "chen’s spending today passed $6.00 — $6.02" */
export function eventSentence(e: AlertEvent): string {
  if (e.text) return e.text;
  const who = e.scope === "org" ? "The organization’s" : e.scope === "self" ? "Your" : e.scope === "project" ? `“${e.subject}”’s` : `${e.subject}’s`;
  const unit = METRIC[e.metric].unit;
  return `${who} ${METRIC[e.metric].noun} passed ${money(e.limit_usd)}${unit} — ${money(e.value)}${unit}`;
}

export function AlertEventList({ events, loading, compact = false }: { events?: AlertEvent[]; loading?: boolean; compact?: boolean }) {
  if (loading) return <div className="space-y-2 p-4">{[0, 1, 2].map((i) => <Skeleton key={i} className="h-6 w-full" />)}</div>;
  if (!events?.length) return <EmptyState size="inline" icon={<BellRing className="h-6 w-6" />} title="Nothing has fired" />;
  return (
    <ul className="divide-y divide-border/60">
      {events.map((e) => (
        <li key={e.id} className={cn("flex items-start gap-3", compact ? "px-3 py-2" : "px-4 py-2.5")}>
          <BellRing className={cn("mt-0.5 h-4 w-4 shrink-0", e.read ? "text-muted-foreground" : toneText.attention)} aria-hidden />
          <div className="min-w-0 flex-1">
            <p className={cn("text-sm", !e.read && "font-medium")}>{e.link ? <Link to={e.link} className="hover:underline">{eventSentence(e)}</Link> : eventSentence(e)}</p>
            <p className="text-xs text-muted-foreground"><RelativeTime iso={e.at} /></p>
          </div>
          {!e.read && <span className="mt-1.5 h-2 w-2 shrink-0 rounded-full bg-primary" aria-label="Unread" />}
        </li>
      ))}
    </ul>
  );
}
