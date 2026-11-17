import { useCallback, useEffect, useRef, useState } from "react";
import { Maximize2, Minimize2, X } from "lucide-react";

import { Terminal as XTerm } from "@xterm/xterm";
import { FitAddon } from "@xterm/addon-fit";
import "@xterm/xterm/css/xterm.css";

import { Button } from "@/components/ui/button";

// A shell in the session's sandbox — same working copy as the agent, same
// network, same session-only credentials. A real pty in the pod (the shim's
// term_pty.py), drawn by xterm.js: keystrokes go as they are typed, and the
// box's size follows it, so full-screen programs (vim, top, less) work.

const MIN = 140;
/** What the conversation keeps above the terminal at its biggest. */
const KEEP = 140;
const STORE = "wb.terminal.height";
const saved = (): number => {
  try { return Number(localStorage.getItem(STORE)) || 288; } catch { return 288; }
};

/**
 * The terminal's height: dragged by its top edge (or arrow keys on it), a
 * double-click or the button to fill the column and back. Remembered per
 * browser; clamped to the column, so the conversation always keeps a strip.
 */
function useResizable(root: React.RefObject<HTMLDivElement | null>) {
  const [height, setHeight] = useState(saved);
  const [max, setMax] = useState(false);
  const room = useCallback(() => Math.max(MIN, (root.current?.parentElement?.clientHeight ?? 800) - KEEP), [root]);
  const clamp = useCallback((h: number) => Math.min(room(), Math.max(MIN, h)), [room]);
  const commit = (h: number) => {
    const v = clamp(h);
    setHeight(v);
    setMax(false);
    try { localStorage.setItem(STORE, String(Math.round(v))); } catch { /* private window */ }
  };
  const onPointerDown = (e: React.PointerEvent) => {
    e.preventDefault();
    const startY = e.clientY;
    const start = max ? room() : height;
    const move = (ev: PointerEvent) => { setMax(false); setHeight(clamp(start + (startY - ev.clientY))); };
    const up = (ev: PointerEvent) => {
      window.removeEventListener("pointermove", move);
      window.removeEventListener("pointerup", up);
      commit(start + (startY - ev.clientY));
      document.body.style.cursor = "";
    };
    document.body.style.cursor = "row-resize";
    window.addEventListener("pointermove", move);
    window.addEventListener("pointerup", up);
  };
  const onKeyDown = (e: React.KeyboardEvent) => {
    const step = e.shiftKey ? 80 : 20;
    if (e.key === "ArrowUp") { e.preventDefault(); commit((max ? room() : height) + step); }
    else if (e.key === "ArrowDown") { e.preventDefault(); commit((max ? room() : height) - step); }
    else if (e.key === "Home") { e.preventDefault(); commit(MIN); }
    else if (e.key === "End") { e.preventDefault(); setMax(true); }
  };
  // Keep inside the column when the window shrinks.
  useEffect(() => {
    const fit = () => setHeight((h) => clamp(h));
    window.addEventListener("resize", fit);
    return () => window.removeEventListener("resize", fit);
  }, [clamp]);
  return { height: max ? room() : clamp(height), max, toggleMax: () => setMax((m) => !m), onPointerDown, onKeyDown };
}

export function Terminal({ s, live, onClose }: { s: TerminalSocket; live: boolean; onClose: () => void }) {
  const root = useRef<HTMLDivElement>(null);
  const size = useResizable(root);
  const screen = useRef<HTMLDivElement>(null);
  const [exited, setExited] = useState<number | null>(null);
  const id = useRef(Math.random().toString(36).slice(2));

  // On the socket's stable callbacks, not the socket object, which is new on
  // every render: depending on it would close and reopen the shell each time.
  const { send, on } = s;
  useEffect(() => {
    if (!live || !screen.current) return;
    const me = id.current;
    const term = new XTerm({
      cursorBlink: true,
      fontFamily: "ui-monospace, SFMono-Regular, Menlo, monospace",
      fontSize: 12,
      scrollback: 5000,
      theme: { background: "#00000000" },
      allowTransparency: true,
    });
    const fit = new FitAddon();
    term.loadAddon(fit);
    term.open(screen.current);
    fit.fit();
    term.focus();
    const off = on((m) => {
      if (m.id !== me) return;
      if (m.type === "term_out") term.write(String(m.data ?? ""));
      if (m.type === "term_exit") setExited(Number(m.code ?? 0));
    });
    send({ type: "term", op: "open", id: me, cols: term.cols, rows: term.rows });
    const typed = term.onData((data) => send({ type: "term", op: "input", id: me, data }));
    // The pty follows the box: a new size reaches whatever runs in the shell.
    const resized = term.onResize(({ cols, rows }) => send({ type: "term", op: "resize", id: me, cols, rows }));
    const ro = new ResizeObserver(() => { try { fit.fit(); } catch { /* not laid out yet */ } });
    ro.observe(screen.current);
    return () => {
      ro.disconnect();
      typed.dispose();
      resized.dispose();
      off();
      send({ type: "term", op: "close", id: me });
      term.dispose();
    };
  }, [send, on, live]);

  return (
    <div ref={root} style={{ height: size.height }} className="relative flex shrink-0 flex-col overflow-hidden rounded-lg border border-border/60 bg-terminal text-terminal-foreground shadow-sm">
      <div
        role="separator"
        aria-orientation="horizontal"
        aria-label="Resize the terminal"
        aria-valuenow={Math.round(size.height)}
        aria-valuemin={MIN}
        tabIndex={0}
        onPointerDown={size.onPointerDown}
        onKeyDown={size.onKeyDown}
        onDoubleClick={size.toggleMax}
        title="Drag to resize · double-click to fill"
        className="group absolute inset-x-0 top-0 z-10 flex h-2 cursor-row-resize touch-none justify-center outline-none focus-visible:bg-white/20"
      >
        <span className="mt-0.5 h-1 w-10 rounded-full bg-white/20 transition-colors group-hover:bg-white/50" aria-hidden />
      </div>
      <div className="flex items-center gap-2 border-b border-white/10 px-3 pt-2.5 pb-1.5 text-xs">
        <span className="font-medium">Terminal</span>
        <span className="truncate text-white/50">· /workspace/repo · shared with the agent</span>
        <Button variant="ghost" size="icon-xs" className="ml-auto text-white/70 hover:bg-white/10 hover:text-white" aria-label={size.max ? "Restore the terminal’s size" : "Make the terminal fill the column"} aria-pressed={size.max} onClick={size.toggleMax}>
          {size.max ? <Minimize2 /> : <Maximize2 />}
        </Button>
        <Button variant="ghost" size="icon-xs" className="text-white/70 hover:bg-white/10 hover:text-white" aria-label="Close terminal" onClick={onClose}><X /></Button>
      </div>
      {!live && <p className="px-3 py-2 font-mono text-xs text-white/50">The terminal opens while the session runs.</p>}
      <div ref={screen} className="min-h-0 flex-1 px-2 py-1" aria-label="Terminal" />
      {exited !== null && <p className="border-t border-white/10 px-3 py-1.5 font-mono text-xs text-white/50">The shell exited ({exited}). Close the terminal and open it again for a new one.</p>}
    </div>
  );
}

/** The part of the session socket the terminal uses. */
export interface TerminalSocket {
  send: (m: unknown) => boolean;
  on: (l: (m: Record<string, unknown>) => void) => () => void;
}
