import { useCallback, useEffect, useRef, useState } from "react";

// The session's side panel (Changes, Files, Preview, …) is dragged wider by
// its left edge, so a file or a diff can be read at a useful width. Only on
// wide screens, where the panel sits beside the conversation; below that it
// stacks under it at full width already.

const MIN = 352; // 22rem
const DEFAULT = 448; // 28rem
/** What the conversation keeps beside the panel at its widest. */
const KEEP = 360;
const STORE = "wb.side.width";
const saved = (): number => {
  try { return Number(localStorage.getItem(STORE)) || DEFAULT; } catch { return DEFAULT; }
};

/**
 * The panel's width, in px: dragged, arrow keys on the handle, or a
 * double-click to widen as far as the conversation allows and back.
 * Remembered per browser; clamped to the row it sits in.
 */
export function useSidePanelWidth() {
  const row = useRef<HTMLDivElement>(null);
  const [width, setWidth] = useState(saved);
  const [max, setMax] = useState(false);
  const [, setRowWidth] = useState(0); // re-render when the row resizes
  const room = useCallback(() => Math.max(MIN, (row.current?.clientWidth ?? 1200) - KEEP), []);
  const clamp = useCallback((w: number) => Math.min(room(), Math.max(MIN, w)), [room]);
  const commit = (w: number) => {
    const v = clamp(w);
    setWidth(v);
    setMax(false);
    try { localStorage.setItem(STORE, String(Math.round(v))); } catch { /* private window */ }
  };
  const current = max ? room() : clamp(width);

  const onPointerDown = (e: React.PointerEvent) => {
    e.preventDefault();
    const startX = e.clientX;
    const start = current;
    const move = (ev: PointerEvent) => { setMax(false); setWidth(clamp(start + (startX - ev.clientX))); };
    const up = (ev: PointerEvent) => {
      window.removeEventListener("pointermove", move);
      window.removeEventListener("pointerup", up);
      commit(start + (startX - ev.clientX));
      document.body.style.cursor = "";
      document.body.style.userSelect = "";
    };
    document.body.style.cursor = "col-resize";
    document.body.style.userSelect = "none";
    window.addEventListener("pointermove", move);
    window.addEventListener("pointerup", up);
  };
  const onKeyDown = (e: React.KeyboardEvent) => {
    const step = e.shiftKey ? 120 : 40;
    if (e.key === "ArrowLeft") { e.preventDefault(); commit(current + step); }
    else if (e.key === "ArrowRight") { e.preventDefault(); commit(current - step); }
    else if (e.key === "Home") { e.preventDefault(); commit(MIN); }
    else if (e.key === "End") { e.preventDefault(); setMax(true); }
  };

  // Follow the row: a narrower window narrows the panel; a widened one
  // re-measures what "widest" is.
  useEffect(() => {
    if (!row.current) return;
    const ro = new ResizeObserver(([e]) => setRowWidth(e.contentRect.width));
    ro.observe(row.current);
    return () => ro.disconnect();
  }, []);

  return { row, width: current, max, toggleMax: () => setMax((m) => !m), onPointerDown, onKeyDown };
}

/** The drag handle on the panel's left edge, in the gap beside it. */
export function SidePanelHandle({ size }: { size: ReturnType<typeof useSidePanelWidth> }) {
  return (
    <div
      role="separator"
      aria-orientation="vertical"
      aria-label="Resize the side panel"
      aria-valuenow={Math.round(size.width)}
      aria-valuemin={MIN}
      tabIndex={0}
      onPointerDown={size.onPointerDown}
      onKeyDown={size.onKeyDown}
      onDoubleClick={size.toggleMax}
      title="Drag to resize · double-click to widen"
      className="group absolute inset-y-0 -left-3 z-10 hidden w-3 cursor-col-resize touch-none items-center justify-center outline-none lg:flex"
    >
      <span className="h-10 w-1 rounded-full bg-border transition-colors group-hover:bg-primary/60 group-focus-visible:bg-primary" aria-hidden />
    </div>
  );
}
