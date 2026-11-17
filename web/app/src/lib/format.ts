// Garth's own formatters. Dates and times go through lib/time.ts (Toft's).

export function money(v: number | undefined | null): string {
  if (v == null || Number.isNaN(v)) return "—";
  // Always cents, so a column of figures lines up; a sliver of a cent is
  // "<$0.01" rather than "$0.0036" beside "$1.20", or "$0.00" pretending it is nothing.
  if (v > 0 && v < 0.01) return "<$0.01";
  return v.toLocaleString("en-US", {
    style: "currency",
    currency: "USD",
    minimumFractionDigits: 2,
    maximumFractionDigits: 2,
  });
}

export function tokens(n: number | undefined | null): string {
  if (n == null) return "—";
  if (n >= 1_000_000) return (n / 1_000_000).toFixed(n >= 10_000_000 ? 0 : 1) + "M";
  if (n >= 1_000) return (n / 1_000).toFixed(n >= 10_000 ? 0 : 1) + "k";
  return String(n);
}

/** "us.anthropic.claude-haiku-4-5-20251001-v1:0" -> "Claude Haiku 4.5" */
export function modelLabel(id: string | undefined): string {
  if (!id) return "—";
  const m = id.match(/claude-([a-z]+)-(\d+)(?:-(\d))?(?:-\d{8})?/);
  if (m) return `Claude ${m[1][0].toUpperCase()}${m[1].slice(1)} ${m[2]}${m[3] ? "." + m[3] : ""}`;
  const old = id.match(/claude-(\d)-(\d)-([a-z]+)/);
  if (old) return `Claude ${old[3][0].toUpperCase()}${old[3].slice(1)} ${old[1]}.${old[2]}`;
  return id;
}

export function percent(part: number, whole: number | undefined): number | undefined {
  if (!whole) return undefined;
  return Math.min(100, Math.round((part / whole) * 100));
}

/** niceScale is for counts; money scales in cents, so a $0.12 series gets a $0.20 ceiling rather than $2. */
export function moneyScale(max: number, scale: (m: number) => { top: number; ticks: number[] }) {
  const s = scale(Math.max(1, max * 100));
  return { top: s.top / 100, ticks: s.ticks.map((t) => t / 100) };
}

/** Labels for one axis, with one decimal rule for all of them: "$0.75, $1.50",
 *  never "$0.75, $1.5". Cents only when some tick needs them. */
export function axisMoney(ticks: number[]): (t: number) => string {
  const cents = ticks.some((t) => Math.round(t * 100) % 100 !== 0);
  const digits = cents ? 2 : 0;
  return (t) => "$" + t.toLocaleString("en-US", { minimumFractionDigits: digits, maximumFractionDigits: digits });
}

/** "1 person", "2 people"; `many` defaults to `one` + "s". The count is included. */
export function plural(n: number, one: string, many = one + "s"): string {
  return `${n.toLocaleString("en-US")} ${n === 1 ? one : many}`;
}

/** Parts of a facts line joined with " · ", dropping the empty ones, so a
 *  missing value never leaves "— · —" or a stray "· ·". */
export function facts(...parts: (string | number | false | null | undefined)[]): string {
  return parts.filter((p) => p !== "" && p != null && p !== false && p !== "—").join(" · ");
}
