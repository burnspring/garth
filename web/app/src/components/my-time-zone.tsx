import { useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";

import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { FieldRow } from "@/components/field-row";
import { FieldError } from "@/components/field-help";
import { Section } from "@/components/section";
import { useAuth } from "@/hooks/use-auth";
import { api } from "@/lib/api";
import { browserTimeZone, formatExactTime, knownTimeZones, zoneFormattable } from "@/lib/time";
import { fieldErrorId } from "@/lib/utils";
import { SaveBar } from "@/components/save-bar";

const ZONES = ["UTC", ...knownTimeZones().filter((z) => z !== "UTC")];

/** The picker's values. "other" is not stored: it opens the zone field. */
type Mode = "" | "browser" | "UTC" | "other";
const modeOf = (user: string): Mode => (user === "" || user === "browser" || user === "UTC" ? user : "other");

/**
 * The zone this person reads every time in, as Toft does it: their own
 * choice, else the install's default, else this browser's. Each option says
 * what it resolves to here, so nobody has to know what "install default" is.
 */
export function MyTimeZone({ user }: { user: string }) {
  const qc = useQueryClient();
  const { me } = useAuth();
  const install = me?.time_zone?.install ?? "";
  const [mode, setMode] = useState<Mode>(modeOf(user));
  const [zone, setZone] = useState(modeOf(user) === "other" ? user : "");
  const [saving, setSaving] = useState(false);

  const browser = browserTimeZone();
  const LABEL: Record<Mode, string> = {
    "": install ? `Garth’s default (${install})` : `Garth’s default (this browser, ${browser})`,
    browser: `This browser (${browser})`,
    UTC: "UTC",
    other: "Another zone…",
  };
  const typed = zone.trim();
  const zoneError = mode === "other" && typed !== "" && !zoneFormattable(typed) ? "Not a time zone name — try one like Europe/London." : null;

  async function save(value: string) {
    setSaving(true);
    try {
      const p = await api.saveProfile({ time_zone: value });
      qc.setQueryData(["profile"], p);
      toast.success("Saved");
      // Re-reads /api/me; the page redraws every time in the new zone.
      await qc.invalidateQueries({ queryKey: ["me"] });
    } catch (e) {
      toast.error(`Couldn’t save: ${(e as Error).message}`);
    } finally {
      setSaving(false);
    }
  }
  const pick = (next: Mode) => { setMode(next); if (next !== "other") void save(next); };

  return (
    <Section title="Time zone" description="Every date and time in Garth is shown in this zone. Exports stay in UTC.">
      <div className="divide-y divide-border/60 px-4 [&>*]:py-3.5">
        <FieldRow htmlFor="me-time-zone" label="Show times in" help={`Now: ${formatExactTime(new Date().toISOString())}`}>
          <Select value={mode} onValueChange={(v) => pick((v ?? "") as Mode)} disabled={saving}>
            <SelectTrigger id="me-time-zone" className="w-full"><SelectValue>{(v) => LABEL[(v ?? "") as Mode]}</SelectValue></SelectTrigger>
            <SelectContent>
              {(["", "browser", "UTC", "other"] as Mode[]).map((m) => <SelectItem key={m || "install"} value={m}>{LABEL[m]}</SelectItem>)}
            </SelectContent>
          </Select>
        </FieldRow>
        {mode === "other" && (
          <FieldRow htmlFor="me-time-zone-name" label="Zone" help={zoneError ? <FieldError field="me-time-zone-name">{zoneError}</FieldError> : "Type a few letters of a city and pick."}>
            <Input id="me-time-zone-name" value={zone} placeholder="Europe/London" list="me-time-zone-names" disabled={saving}
              aria-invalid={!!zoneError} aria-describedby={zoneError ? fieldErrorId("me-time-zone-name") : undefined}
              onChange={(e) => setZone(e.target.value)}
              onKeyDown={(e) => { if (e.key === "Enter" && typed && !zoneError) void save(typed); }} />
            <datalist id="me-time-zone-names">{ZONES.map((z) => <option key={z} value={z} />)}</datalist>
          </FieldRow>
        )}
      </div>
      {/* The menu applies at once; only a typed zone waits to be saved. */}
      <SaveBar dirty={mode === "other" && !!typed && typed !== user} pending={saving} invalid={!!zoneError} onSave={() => void save(typed)}
        onDiscard={() => { setMode(modeOf(user)); setZone(modeOf(user) === "other" ? user : ""); }} />
    </Section>
  );
}
