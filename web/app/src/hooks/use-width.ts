import { useLayoutEffect, useRef, useState } from "react";

/**
 * An element's rendered width in CSS pixels, kept current. Charts draw at this
 * width instead of scaling a fixed viewBox, so their axis text stays at
 * `text-2xs` on a wide card rather than growing with it.
 */
export function useWidth<T extends HTMLElement>(fallback = 640) {
  const ref = useRef<T>(null);
  const [width, setWidth] = useState(fallback);
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el) return;
    const measure = () => { if (el.clientWidth > 0) setWidth(el.clientWidth); };
    measure();
    const ro = new ResizeObserver(measure);
    ro.observe(el);
    return () => ro.disconnect();
  }, []);
  return [ref, width] as const;
}
