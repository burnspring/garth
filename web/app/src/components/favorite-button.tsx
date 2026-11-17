import { useMutation, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { Star } from "lucide-react";
import { Button } from "@/components/ui/button";
import { api } from "@/lib/api";
import { cn } from "@/lib/utils";

/** The star. Saves on the click; it lives inside clickable rows, so it stops the row's click. */
export function FavoriteButton({ id, name, on, size = "icon-sm" }: { id: string; name: string; on: boolean; size?: "icon-sm" | "icon" }) {
  const qc = useQueryClient();
  const m = useMutation({
    mutationFn: () => api.setFavorite(id, !on),
    onSuccess: (r) => {
      qc.invalidateQueries({ queryKey: ["projects"] });
      qc.invalidateQueries({ queryKey: ["favorite", id] });
      toast.success(r.favorite ? `“${name}” is in your favorites` : `“${name}” is out of your favorites`);
    },
    onError: (e) => toast.error(`Couldn’t change your favorites: ${(e as Error).message}`),
  });
  return (
    <Button
      variant="ghost"
      size={size}
      aria-pressed={on}
      aria-label={on ? `Remove ${name} from favorites` : `Add ${name} to favorites`}
      disabled={m.isPending}
      onClick={(e) => { e.stopPropagation(); m.mutate(); }}
      onKeyDown={(e) => e.stopPropagation()}
    >
      <Star className={cn("h-4 w-4", on ? "fill-tone-attention-solid text-tone-attention-solid" : "text-muted-foreground")} />
    </Button>
  );
}
