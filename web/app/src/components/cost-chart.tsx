import { useState } from "react";
import { useWidth } from "@/hooks/use-width";
import { niceScale } from "@/lib/chart-scale";
import { formatUTCDay } from "@/lib/time";
import { axisMoney, money, moneyScale } from "@/lib/format";

// Toft's KeyUsageChart shape: gridlines labelled at round numbers, the chart's
// one series in --primary, the bar under the pointer at full opacity and a
// popover above it.
export function CostChart({
  points,
  label,
  formatX = (s) => formatUTCDay(s),
  budgetLine,
}: {
  points: { key: string; cost: number }[];
  label: string;
  formatX?: (key: string) => string;
  /** A horizontal reference, e.g. a daily budget. */
  budgetLine?: number;
}) {
  const [hover, setHover] = useState<number | null>(null);
  const [box, W] = useWidth<HTMLDivElement>();
  const H = 170, PAD_L = 44, PAD_B = 18;
  const plotW = W - PAD_L, plotH = H - PAD_B;
  const max = Math.max(0, budgetLine ?? 0, ...points.map((p) => p.cost));
  const { top, ticks } = moneyScale(max, niceScale);
  const yLabel = axisMoney(ticks);
  const slot = plotW / Math.max(1, points.length);
  const barW = Math.max(2, Math.min(22, slot - 2));
  const yOf = (v: number) => plotH - (v / top) * (plotH - 8);
  const tickEvery = Math.ceil(points.length / 6);
  const hovered = hover !== null ? points[hover] : null;

  return (
    <div ref={box} className="relative">
      {hovered && (
        <div
          className="pointer-events-none absolute -top-2 z-10 -translate-x-1/2 -translate-y-full rounded-md border border-border bg-popover px-2.5 py-1.5 text-xs shadow-md"
          style={{ left: `${((PAD_L + (hover! + 0.5) * slot) / W) * 100}%` }}
        >
          <div className="font-medium">{formatX(hovered.key)}</div>
          <div className="text-muted-foreground tabular-nums">{money(hovered.cost)}</div>
        </div>
      )}
      <svg width={W} height={H} viewBox={`0 0 ${W} ${H}`} className="block w-full" role="group" aria-label={label} onMouseLeave={() => setHover(null)}>
        {ticks.map((t) => (
          <g key={t}>
            <line x1={PAD_L} x2={W} y1={yOf(t)} y2={yOf(t)} stroke="var(--border)" strokeWidth="1" />
            <text x={PAD_L - 6} y={Math.max(9, yOf(t) + 3)} textAnchor="end" className="text-2xs" fill="var(--muted-foreground)">
              {yLabel(t)}
            </text>
          </g>
        ))}
        <line x1={PAD_L} x2={W} y1={plotH} y2={plotH} stroke="var(--border)" strokeWidth="1" />
        {budgetLine !== undefined && budgetLine > 0 && (
          <line x1={PAD_L} x2={W} y1={yOf(budgetLine)} y2={yOf(budgetLine)} stroke="var(--tone-attention-solid)" strokeDasharray="4 3" strokeWidth="1.2" />
        )}
        {points.map((p, i) => {
          const h = (p.cost / top) * (plotH - 8);
          return (
            <g key={p.key}>
              {p.cost > 0 && (
                <rect x={PAD_L + i * slot + (slot - barW) / 2} y={plotH - h} width={barW} height={h} rx="1.5" fill="var(--primary)" fillOpacity={hover === i ? 1 : 0.8} />
              )}
              <rect
                x={PAD_L + i * slot} y={0} width={slot} height={plotH} fill="transparent"
                role="img" tabIndex={0} aria-label={`${formatX(p.key)}: ${money(p.cost)}`}
                onMouseEnter={() => setHover(i)} onFocus={() => setHover(i)} onBlur={() => setHover(null)}
              />
              {i % tickEvery === 0 && (
                <text x={PAD_L + (i + 0.5) * slot} y={H - 4} textAnchor="middle" className="text-2xs" fill="var(--muted-foreground)">
                  {formatX(p.key)}
                </text>
              )}
            </g>
          );
        })}
      </svg>
    </div>
  );
}

/** One row of a breakdown: label, a bar for its share, the figure. */
export function ShareBar({ label, value, total, sub }: { label: React.ReactNode; value: number; total: number; sub?: string }) {
  const pct = total > 0 ? Math.max(1, Math.round((value / total) * 100)) : 0;
  return (
    <div className="py-2">
      <div className="flex items-baseline justify-between gap-3 text-sm">
        <span className="min-w-0 truncate">{label}</span>
        <span className="shrink-0 tabular-nums font-medium">{money(value)}</span>
      </div>
      <div className="mt-1.5 h-1.5 rounded-full bg-muted">
        <div className="h-1.5 rounded-full bg-primary" style={{ width: `${pct}%` }} />
      </div>
      {sub && <p className="mt-1 text-xs text-muted-foreground">{sub}</p>}
    </div>
  );
}

export interface StackSeries {
  key: string;
  label: string;
  /** A CSS colour — a `var(--chart-N)`. */
  color: string;
}

/**
 * The CostChart, with each bar split into its series (projects, people or
 * models), bottom-up in the order given. The popover lists the bar's parts;
 * each bar's accessible name says its total and its biggest part.
 */
export function StackedCostChart({
  points,
  series,
  label,
  formatX = (s) => formatUTCDay(s),
  budgetLine,
  budgetLabel = "Budget",
}: {
  points: { key: string; by: Record<string, number> }[];
  series: StackSeries[];
  label: string;
  formatX?: (key: string) => string;
  budgetLine?: number;
  budgetLabel?: string;
}) {
  const [hover, setHover] = useState<number | null>(null);
  const [box, W] = useWidth<HTMLDivElement>();
  const H = 190, PAD_L = 44, PAD_B = 18;
  const plotW = W - PAD_L, plotH = H - PAD_B;
  const totals = points.map((p) => series.reduce((t, s) => t + (p.by[s.key] ?? 0), 0));
  const max = Math.max(0, budgetLine ?? 0, ...totals);
  const { top, ticks } = moneyScale(max, niceScale);
  const yLabel = axisMoney(ticks);
  const slot = plotW / Math.max(1, points.length);
  const barW = Math.max(1.5, Math.min(22, slot - (slot > 6 ? 2 : 0.5)));
  const yOf = (v: number) => plotH - (v / top) * (plotH - 8);
  const tickEvery = Math.ceil(points.length / 6);
  const hovered = hover !== null ? points[hover] : null;
  const left = hover !== null ? ((PAD_L + (hover + 0.5) * slot) / W) * 100 : 0;

  return (
    <div ref={box} className="relative">
      {hovered && (
        <div
          className="pointer-events-none absolute -top-2 z-10 min-w-40 -translate-y-full rounded-md border border-border bg-popover px-2.5 py-1.5 text-xs shadow-md"
          style={left > 60 ? { right: `${100 - left}%` } : { left: `${left}%` }}
        >
          <div className="flex justify-between gap-4 font-medium"><span>{formatX(hovered.key)}</span><span className="tabular-nums">{money(totals[hover!])}</span></div>
          <ul className="mt-1 space-y-0.5">
            {series.filter((s) => (hovered.by[s.key] ?? 0) > 0).slice().reverse().map((s) => (
              <li key={s.key} className="flex items-center gap-1.5 text-muted-foreground">
                <span className="h-2 w-2 shrink-0 rounded-sm" style={{ background: s.color }} aria-hidden />
                <span className="min-w-0 flex-1 truncate">{s.label}</span>
                <span className="tabular-nums">{money(hovered.by[s.key])}</span>
              </li>
            ))}
          </ul>
        </div>
      )}
      <svg width={W} height={H} viewBox={`0 0 ${W} ${H}`} className="block w-full" role="group" aria-label={label} onMouseLeave={() => setHover(null)}>
        {ticks.map((t) => (
          <g key={t}>
            <line x1={PAD_L} x2={W} y1={yOf(t)} y2={yOf(t)} stroke="var(--border)" strokeWidth="1" />
            <text x={PAD_L - 6} y={Math.max(9, yOf(t) + 3)} textAnchor="end" className="text-2xs" fill="var(--muted-foreground)">{yLabel(t)}</text>
          </g>
        ))}
        <line x1={PAD_L} x2={W} y1={plotH} y2={plotH} stroke="var(--border)" strokeWidth="1" />
        {budgetLine !== undefined && budgetLine > 0 && (
          <line x1={PAD_L} x2={W} y1={yOf(budgetLine)} y2={yOf(budgetLine)} stroke="var(--tone-attention-solid)" strokeDasharray="4 3" strokeWidth="1.2">
            <title>{`${budgetLabel}: ${money(budgetLine)}`}</title>
          </line>
        )}
        {points.map((p, i) => {
          let base = 0;
          const x = PAD_L + i * slot + (slot - barW) / 2;
          const biggest = series.reduce<StackSeries | null>((b, s) => ((p.by[s.key] ?? 0) > (b ? p.by[b.key] ?? 0 : 0) ? s : b), null);
          return (
            <g key={p.key}>
              {series.map((s) => {
                const v = p.by[s.key] ?? 0;
                if (v <= 0) return null;
                const y0 = yOf(base), y1 = yOf(base + v);
                base += v;
                return <rect key={s.key} x={x} y={y1} width={barW} height={Math.max(0.5, y0 - y1)} fill={s.color} fillOpacity={hover === null || hover === i ? 1 : 0.55} />;
              })}
              <rect
                x={PAD_L + i * slot} y={0} width={slot} height={plotH} fill="transparent"
                role="img" tabIndex={0}
                aria-label={`${formatX(p.key)}: ${money(totals[i])}${biggest ? `, most on ${biggest.label}` : ""}`}
                onMouseEnter={() => setHover(i)} onFocus={() => setHover(i)} onBlur={() => setHover(null)}
              />
              {i % tickEvery === 0 && (
                <text x={PAD_L + (i + 0.5) * slot} y={H - 4} textAnchor="middle" className="text-2xs" fill="var(--muted-foreground)">{formatX(p.key)}</text>
              )}
            </g>
          );
        })}
      </svg>
    </div>
  );
}
