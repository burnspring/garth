import { Link } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Bell } from "lucide-react";

import { AlertEventList } from "@/components/alert-event-list";
import { Button } from "@/components/ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { api } from "@/lib/api";

/** The header's bell: alerts that fired for you, and for an administrator the ones sent to administrators and notices (access requests, model requests). */
export function NotificationBell({ admin }: { admin: boolean }) {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["notifications"], queryFn: api.notifications, refetchInterval: 30_000 });
  const unread = (q.data ?? []).filter((e) => !e.read).length;
  const read = useMutation({
    mutationFn: api.markNotificationsRead,
    onSuccess: () => qc.invalidateQueries({ queryKey: ["notifications"] }),
  });
  return (
    <Popover>
      <PopoverTrigger render={<Button variant="ghost" size="icon-sm" aria-label={unread ? `Notifications, ${unread} unread` : "Notifications"} className="relative" />}>
        <Bell className="h-4 w-4" />
        {unread > 0 && (
          <span className="absolute -top-0.5 -right-0.5 flex h-4 min-w-4 items-center justify-center rounded-full bg-primary px-1 text-2xs font-semibold text-primary-foreground tabular-nums">{unread}</span>
        )}
      </PopoverTrigger>
      <PopoverContent align="end" className="w-96 p-0">
        <div className="flex items-center justify-between border-b border-border/60 px-3 py-2">
          <p className="text-sm font-semibold">Notifications</p>
          {unread > 0 && <Button variant="ghost" size="xs" onClick={() => read.mutate()} disabled={read.isPending}>Mark all read</Button>}
        </div>
        <div className="max-h-96 overflow-y-auto">
          <AlertEventList events={q.data} loading={q.isLoading} compact />
        </div>
        <div className="flex justify-between border-t border-border/60 px-3 py-2 text-xs">
          <Link to="/usage#alerts" className="text-primary hover:underline">Your alerts</Link>
          {admin && <Link to="/admin/alerts" className="text-primary hover:underline">All alerts</Link>}
        </div>
      </PopoverContent>
    </Popover>
  );
}
