import { Plus, X } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { SHARE_FOR, expiresIn, untilText } from "@/lib/share";
import type { Member } from "@/lib/types";
import { toneText } from "@/lib/tone";
import { cn } from "@/lib/utils";

// No roles: anyone with access can do what a session can, and the git host's
// own rules (branch protection, reviews) decide what reaches main. The API
// still takes a role; the UI always sends "editor".
export type DraftMember = { username: string; role: Member["role"]; expires_at?: string };

/**
 * A row per person or group: who, and for how long. A share with
 * an end date is temporary — access, and any live session, ends with it.
 */
export function MembersEditor({
  value,
  onChange,
  disabled,
  placeholder = "username",
  addLabel = "Add person",
  options,
}: {
  value: DraftMember[];
  onChange: (v: DraftMember[]) => void;
  disabled?: boolean;
  placeholder?: string;
  addLabel?: string;
  /** When given, the name is picked from these instead of typed. */
  options?: { value: string; label: string }[];
}) {
  const set = (i: number, p: Partial<DraftMember>) => onChange(value.map((m, j) => (j === i ? { ...m, ...p } : m)));
  return (
    <div className="space-y-2">
      {value.map((m, i) => {
        const until = untilText(m.expires_at);
        const name = options?.find((o) => o.value === m.username)?.label ?? m.username;
        return (
          <div key={i} className="flex flex-wrap items-center gap-2 sm:flex-nowrap">
            {options ? (
              <Select value={m.username || null} onValueChange={(v) => set(i, { username: v as string })} disabled={disabled}>
                <SelectTrigger className="min-w-0 flex-1" aria-label={`Group ${i + 1}`}><SelectValue>{(v) => (v ? options.find((o) => o.value === v)?.label ?? (v as string) : "Choose a group…")}</SelectValue></SelectTrigger>
                <SelectContent>{options.map((o) => <SelectItem key={o.value} value={o.value} disabled={value.some((x, j) => j !== i && x.username === o.value)}>{o.label}</SelectItem>)}</SelectContent>
              </Select>
            ) : (
              <Input aria-label={`Person ${i + 1}`} placeholder={placeholder} value={m.username} onChange={(e) => set(i, { username: e.target.value.toLowerCase() })} disabled={disabled} className="min-w-0 flex-1" />
            )}
            <Select
              value={m.expires_at ? "keep" : "none"}
              onValueChange={(v) => { const opt = SHARE_FOR.find((o) => o.value === v); if (opt) set(i, { expires_at: expiresIn(opt.days) }); }}
              disabled={disabled}
            >
              <SelectTrigger className={cn("w-36", until?.tone && toneText[until.tone])} aria-label={`How long for ${name || `row ${i + 1}`}`}>
                <SelectValue>{() => (until ? until.text : "No end date")}</SelectValue>
              </SelectTrigger>
              <SelectContent>
                {m.expires_at && <SelectItem value="keep">{until?.text}</SelectItem>}
                {SHARE_FOR.map((o) => <SelectItem key={o.value} value={o.value}>{o.days ? `For ${o.label}` : o.label}</SelectItem>)}
              </SelectContent>
            </Select>
            <Button variant="ghost" size="icon-sm" aria-label={`Remove ${name || `row ${i + 1}`}`} onClick={() => onChange(value.filter((_, j) => j !== i))} disabled={disabled}>
              <X className="h-4 w-4" />
            </Button>
          </div>
        );
      })}
      <Button variant="outline" size="sm" onClick={() => onChange([...value, { username: "", role: "editor" }])} disabled={disabled}>
        <Plus className="h-3.5 w-3.5" /> {addLabel}
      </Button>
    </div>
  );
}
