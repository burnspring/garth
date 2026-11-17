/** Garth's mark, in `currentColor`: a cloister seen from above — the walk, the
 *  garth in the middle, a gate in the wall. index.html's favicon is the same
 *  drawing, white on the primary colour. */
export function GarthMark({ className }: { className?: string }) {
  return (
    <svg viewBox="0 0 32 32" className={className} aria-hidden="true">
      <path
        d="M13 27H8.5A3.5 3.5 0 0 1 5 23.5v-15A3.5 3.5 0 0 1 8.5 5h15A3.5 3.5 0 0 1 27 8.5v15a3.5 3.5 0 0 1-3.5 3.5H19"
        fill="none" stroke="currentColor" strokeWidth="3.2" strokeLinecap="round" strokeLinejoin="round"
      />
      <rect x="11.5" y="11.5" width="9" height="9" rx="1.6" fill="currentColor" />
    </svg>
  );
}
