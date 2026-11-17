import type { Tone } from "@/lib/tone";

/** A budget meter's tone: attention from 80%, danger at the limit. */
export function budgetTone(pct: number | undefined): Tone | undefined {
  if (pct === undefined) return undefined;
  return pct >= 100 ? "danger" : pct >= 80 ? "attention" : undefined;
}
