import { useMemo, useState } from "react";
import { nextSort, type SortState } from "@/lib/sort";

/**
 * Sorting and paging for a table whose rows are already in hand. The caller
 * filters; this sorts the result and slices out one page, and goes back to
 * page one whenever the sort or the page size changes.
 */
export function useTable<T, K extends string>(
  rows: T[],
  value: Record<K, (row: T) => string | number | undefined>,
  initial: SortState<NoInfer<K>>,
) {
  const [sort, setSort] = useState<SortState<K>>(initial);
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(25);
  const sorted = useMemo(() => {
    const f = value[sort.key];
    return [...rows].sort((a, b) => {
      const x = f(a) ?? "", y = f(b) ?? "";
      const c = x < y ? -1 : x > y ? 1 : 0;
      return sort.dir === "asc" ? c : -c;
    });
    // `value` is a literal at each call site; the sort key is what changes.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [rows, sort]);
  const pages = Math.max(1, Math.ceil(sorted.length / pageSize));
  const current = Math.min(page, pages);
  return {
    sort,
    onSort: (k: K) => { setSort(nextSort(sort, k)); setPage(1); },
    rows: sorted.slice((current - 1) * pageSize, current * pageSize),
    all: sorted,
    pager: {
      total: sorted.length,
      page: current,
      pageSize,
      onPage: setPage,
      onPageSize: (n: number) => { setPageSize(n); setPage(1); },
    },
  };
}

/** A CSV download of rows already on screen. */
export function downloadCsv(name: string, header: string[], rows: (string | number | undefined)[][]) {
  const q = (v: string | number | undefined) => {
    const s = v == null ? "" : String(v);
    return /[",\n]/.test(s) ? `"${s.replace(/"/g, '""')}"` : s;
  };
  const text = [header, ...rows].map((r) => r.map(q).join(",")).join("\n") + "\n";
  const url = URL.createObjectURL(new Blob([text], { type: "text/csv" }));
  const a = document.createElement("a");
  a.href = url;
  a.download = name;
  a.click();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}
