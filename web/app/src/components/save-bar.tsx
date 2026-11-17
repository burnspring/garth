import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

/**
 * How a form that is edited and then saved says so: nothing until something
 * has changed, then "Discard" and "Save changes". One behaviour and one label
 * for every such form. There were three: a bar that appeared when dirty, an
 * always-visible disabled Save, and labels that said "Save", "Save changes" or
 * "Save budgets" for the same act. Controls that apply the moment they are
 * thrown (switches, `ChoiceButtons`) have no Save at all and stay that way.
 *
 * `card` sits at the foot of the `Section` it saves; `page` stands below the
 * last card it saves; `sticky` follows the reader down a long page and says
 * how many changes are waiting.
 */
export function SaveBar({
  dirty,
  pending,
  onSave,
  onDiscard,
  invalid = false,
  placement = "card",
  summary,
}: {
  dirty: boolean;
  pending: boolean;
  onSave: () => void;
  onDiscard: () => void;
  /** Something typed can’t be saved; the field says why. */
  invalid?: boolean;
  placement?: "card" | "page" | "sticky";
  /** For `sticky`: what is waiting, e.g. "2 unsaved changes". */
  summary?: React.ReactNode;
}) {
  if (!dirty) return null;
  return (
    <div
      className={cn(
        "flex flex-wrap items-center justify-end gap-2",
        placement === "card" && "border-t border-border/60 px-4 py-3",
        placement === "sticky" && "sticky bottom-4 mt-6 justify-between gap-3 rounded-lg border border-border/60 bg-card px-4 py-3 shadow-md",
      )}
    >
      {summary && <span className="text-sm">{summary}</span>}
      <div className="flex gap-2">
        <Button variant="outline" onClick={onDiscard} disabled={pending}>Discard</Button>
        <Button onClick={onSave} disabled={pending || invalid}>{pending ? "Saving…" : "Save changes"}</Button>
      </div>
    </div>
  );
}
