import { useState } from "react";
import { useWidth } from "@/hooks/use-width";
import { niceScale } from "@/lib/chart-scale";
import { formatHourMinute } from "@/lib/time";
import { axisMoney, money, moneyScale } from "@/lib/format";

/** The last hour as an area: one point a minute, in --primary. */
export function LiveSpendChart({ points }: { points: { t: string; cost: number }[] }) {
  const [hover, setHover] = useState<number | null>(null);
  const [box, W] = useWidth<HTMLDivElement>();
  const H = 160, PAD_L = 48, PAD_B = 18;
  const plotW = W - PAD_L, plotH = H - PAD_B;
  const { top, ticks } = moneyScale(Math.max(0, ...points.map((p) => p.cost)), niceScale);
  const yLabel = axisMoney(ticks);
  const x = (i: number) => PAD_L + (i / Math.max(1, points.length - 1)) * plotW;
  const y = (v: number) => plotH - (v / top) * (plotH - 8);
  const line = points.map((p, i) => `${i ? "L" : "M"}${x(i).toFixed(1)},${y(p.cost).toFixed(1)}`).join(" ");
  const area = `${line} L${x(points.length - 1)},${plotH} L${PAD_L},${plotH} Z`;
  const h = hover !== null ? points[hover] : null;
  return (
    <div ref={box} className="relative">
      {h && (
        <div className="pointer-events-none absolute -top-2 z-10 -translate-x-1/2 -translate-y-full rounded-md border border-border bg-popover px-2.5 py-1.5 text-xs shadow-md" style={{ left: `${(x(hover!) / W) * 100}%` }}>
          <div className="font-medium">{formatHourMinute(h.t)}</div>
          <div className="text-muted-foreground tabular-nums">{money(h.cost)} that minute</div>
        </div>
      )}
      <svg width={W} height={H} viewBox={`0 0 ${W} ${H}`} className="block w-full" role="img" aria-label="Model spend per minute over the last hour" onMouseLeave={() => setHover(null)}
        onMouseMove={(e) => {
          const r = e.currentTarget.getBoundingClientRect();
          const px = ((e.clientX - r.left) / r.width) * W;
          setHover(Math.max(0, Math.min(points.length - 1, Math.round(((px - PAD_L) / plotW) * (points.length - 1)))));
        }}>
        {ticks.map((t) => (
          <g key={t}>
            <line x1={PAD_L} x2={W} y1={y(t)} y2={y(t)} stroke="var(--border)" />
            <text x={PAD_L - 6} y={Math.max(9, y(t) + 3)} textAnchor="end" className="text-2xs" fill="var(--muted-foreground)">{yLabel(t)}</text>
          </g>
        ))}
        <path d={area} fill="var(--primary)" fillOpacity="0.12" />
        <path d={line} fill="none" stroke="var(--primary)" strokeWidth="1.75" />
        {hover !== null && <circle cx={x(hover)} cy={y(points[hover].cost)} r="3.5" fill="var(--primary)" />}
        {[0, 15, 30, 45, 59].map((i) => points[i] && (
          <text key={i} x={x(i)} y={H - 4} textAnchor={i === 59 ? "end" : "middle"} className="text-2xs" fill="var(--muted-foreground)">{i === 59 ? "now" : `−${59 - i} min`}</text>
        ))}
      </svg>
    </div>
  );
}
