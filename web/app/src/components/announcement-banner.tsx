import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { X } from "lucide-react";
import { api } from "@/lib/api";
import { toneSurface } from "@/lib/tone";
import { cn } from "@/lib/utils";

/** The administrator's announcement, above the header on every page; dismissible for this visit. */
export function AnnouncementBanner() {
  const q = useQuery({ queryKey: ["messages"], queryFn: api.messages, staleTime: 60_000 });
  const [hidden, setHidden] = useState(false);
  const a = q.data?.announcement;
  if (!a?.enabled || !a.text || hidden || (a.ends_at && new Date(a.ends_at).getTime() < Date.now())) return null;
  return (
    <div role="status" className={cn("flex items-center gap-3 border-b px-4 py-2 text-sm sm:px-6", toneSurface[a.tone])}>
      <p className="min-w-0 flex-1 text-foreground">{a.text}</p>
      <button type="button" aria-label="Hide the announcement" onClick={() => setHidden(true)} className="shrink-0 rounded p-1 hover:bg-black/5"><X className="h-4 w-4" /></button>
    </div>
  );
}
