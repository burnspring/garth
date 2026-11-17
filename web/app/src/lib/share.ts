import type { Tone } from "@/lib/tone";
import { formatDay } from "@/lib/time";

/** A temporary share's end, said the way a person reads it, and whether it is close. */
export function untilText(iso: string | undefined): { text: string; tone?: Tone } | null {
  if (!iso) return null;
  const ms = new Date(iso).getTime() - Date.now();
  if (ms <= 0) return { text: "Ended", tone: "neutral" };
  const h = ms / 3_600_000;
  if (h < 24) return { text: h < 1 ? "Ends within the hour" : `Ends in ${Math.round(h)} h`, tone: "attention" };
  if (h < 48) return { text: "Ends tomorrow", tone: "attention" };
  return { text: `Until ${formatDay(iso)}` };
}

export const SHARE_FOR = [
  { value: "none", label: "No end date", days: 0 },
  { value: "1", label: "1 day", days: 1 },
  { value: "7", label: "1 week", days: 7 },
  { value: "30", label: "1 month", days: 30 },
] as const;

export function expiresIn(days: number): string | undefined {
  return days ? new Date(Date.now() + days * 86_400_000).toISOString() : undefined;
}

/** "Until Nov 14, 2026" -> "until Nov 14, 2026", for the middle of a sentence. */
export function lowerFirst(s: string | undefined): string {
  return s ? s.charAt(0).toLowerCase() + s.slice(1) : "";
}
