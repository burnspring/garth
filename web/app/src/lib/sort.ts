/** Shared table-sorting state. The header component lives in
 * `components/sortable-head.tsx`; the state and its reducer live here so a
 * component file exports only components (Fast Refresh). */
export interface SortState<K extends string> {
  key: K;
  dir: "asc" | "desc";
}

/** Same column flips direction, a new column starts descending — which is
 * what "sort by requests" or "sort by last seen" nearly always means. */
export function nextSort<K extends string>(current: SortState<K>, key: K): SortState<K> {
  return current.key === key
    ? { key, dir: current.dir === "asc" ? "desc" : "asc" }
    : { key, dir: "desc" };
}
