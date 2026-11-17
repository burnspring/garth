import { useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import ReactMarkdown from "react-markdown";
import remarkGfm from "remark-gfm";
import { toast } from "sonner";
import {
  ChevronRight, File, FileCode2, FileText, Folder, FolderOpen, Loader2, Upload,
} from "lucide-react";

import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { EmptyState } from "@/components/empty-state";
import { QueryError } from "@/components/query-error";
import { TableCard } from "@/components/table-card";
import { formatBytes } from "@/lib/bytes";
import { toneSurface, type Tone } from "@/lib/tone";
import type { FileContent, FileEntry } from "@/lib/types";
import { cn } from "@/lib/utils";

export interface FileSource {
  /** Distinguishes cache entries: a project ref, or a session id. */
  key: string[];
  list: (path: string) => Promise<FileEntry[]>;
  read: (path: string) => Promise<FileContent>;
  /** Present where uploading is allowed (a live session's workspace). */
  upload?: (dir: string, files: File[]) => Promise<unknown>;
}

const CHANGE: Record<NonNullable<FileEntry["change"]>, { label: string; tone: Tone }> = {
  modified: { label: "M", tone: "attention" },
  added: { label: "A", tone: "ok" },
  untracked: { label: "U", tone: "ok" },
  deleted: { label: "D", tone: "danger" },
};
const CHANGE_WORD: Record<NonNullable<FileEntry["change"]>, string> = {
  modified: "Modified", added: "Added", untracked: "New, not committed", deleted: "Deleted",
};

function iconFor(e: FileEntry, open = false) {
  if (e.type === "dir") return open ? FolderOpen : Folder;
  if (/\.(md|txt|rst)$/i.test(e.name)) return FileText;
  if (/\.(py|ts|tsx|js|go|rs|r|sql|sh|toml|ya?ml|json|html|css)$/i.test(e.name)) return FileCode2;
  return File;
}

export function FileBrowser({
  source,
  initialPath = "",
  emptyHint,
  height = "h-[calc(100vh-18rem)]",
}: {
  source: FileSource;
  initialPath?: string;
  emptyHint?: string;
  height?: string;
}) {
  const [dir, setDir] = useState(initialPath);
  const [file, setFile] = useState<string | null>(null);
  const [dragging, setDragging] = useState(false);
  const input = useRef<HTMLInputElement>(null);
  const qc = useQueryClient();

  const listing = useQuery({ queryKey: [...source.key, "tree", dir], queryFn: () => source.list(dir) });
  const content = useQuery({
    queryKey: [...source.key, "blob", file],
    queryFn: () => source.read(file!),
    enabled: !!file,
  });

  const upload = useMutation({
    mutationFn: (files: File[]) => source.upload!(dir, files),
    onSuccess: (_d, files) => {
      toast.success(files.length === 1 ? `Uploaded “${files[0].name}”` : `Uploaded ${files.length} files`, {
        description: `Into ${dir || "the project root"} — new files, not yet committed.`,
      });
      qc.invalidateQueries({ queryKey: [...source.key, "tree"] });
    },
    onError: (e) => toast.error(`Couldn’t upload: ${(e as Error).message}`),
  });
  const send = (list: FileList | null) => {
    const files = list ? [...list] : [];
    if (files.length && source.upload) upload.mutate(files);
  };

  const crumbs = dir ? dir.split("/") : [];

  return (
    <TableCard className={cn("relative flex flex-col overflow-hidden", height)}>
      <div
        className="@container flex min-h-0 flex-1 flex-col"
        onDragOver={source.upload ? (e) => { e.preventDefault(); setDragging(true); } : undefined}
        onDragLeave={source.upload ? (e) => { if (e.currentTarget === e.target) setDragging(false); } : undefined}
        onDrop={source.upload ? (e) => { e.preventDefault(); setDragging(false); send(e.dataTransfer.files); } : undefined}
      >
        {/* Toolbar: the path as crumbs, upload at the right. */}
        <div className="flex items-center gap-2 border-b border-border/60 px-3 py-2">
          <nav aria-label="Folder" className="flex min-w-0 flex-1 items-center gap-0.5 text-sm">
            <button type="button" onClick={() => { setDir(""); setFile(null); }} className="rounded px-1.5 py-0.5 font-medium hover:bg-muted">
              root
            </button>
            {crumbs.map((c, i) => (
              <span key={i} className="flex min-w-0 items-center gap-0.5">
                <ChevronRight className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden />
                <button
                  type="button"
                  onClick={() => { setDir(crumbs.slice(0, i + 1).join("/")); setFile(null); }}
                  className="truncate rounded px-1.5 py-0.5 font-mono text-xs hover:bg-muted"
                >
                  {c}
                </button>
              </span>
            ))}
          </nav>
          {source.upload && (
            <>
              <input ref={input} type="file" multiple className="hidden" onChange={(e) => { send(e.target.files); e.target.value = ""; }} />
              <Button variant="outline" size="sm" onClick={() => input.current?.click()} disabled={upload.isPending}>
                {upload.isPending ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Upload className="h-3.5 w-3.5" />}
                {upload.isPending ? "Uploading…" : "Upload"}
              </Button>
            </>
          )}
        </div>

        {/* Folder and file side by side once the browser itself is wide enough
            (its own width, not the window's), so a narrow side panel shows one. */}
        <div className="grid min-h-0 flex-1 grid-cols-1 @2xl:grid-cols-[minmax(14rem,18rem)_minmax(0,1fr)]">
          {/* The folder */}
          <div className={cn("min-h-0 overflow-y-auto border-border/60 @2xl:border-r", file && "hidden @2xl:block")}>
            {listing.isLoading ? (
              <div className="space-y-2 p-3">{[0, 1, 2, 3, 4].map((i) => <Skeleton key={i} className="h-6 w-full" />)}</div>
            ) : listing.error ? (
              <div className="p-3"><QueryError title="The folder could not be read" error={listing.error} fallback="You may not have access to this project." onRetry={() => listing.refetch()} /></div>
            ) : !listing.data?.length ? (
              <EmptyState size="inline" title="Empty folder" description={emptyHint} />
            ) : (
              <ul className="py-1">
                {dir && (
                  <li>
                    <button type="button" onClick={() => { setDir(crumbs.slice(0, -1).join("/")); setFile(null); }} className="flex w-full items-center gap-2 px-3 py-1.5 text-left text-sm text-muted-foreground hover:bg-muted/60">
                      <Folder className="h-4 w-4" aria-hidden /> ..
                    </button>
                  </li>
                )}
                {listing.data.map((e) => {
                  const Icon = iconFor(e);
                  const selected = file === e.path;
                  return (
                    <li key={e.path}>
                      <button
                        type="button"
                        aria-current={selected ? "true" : undefined}
                        onClick={() => (e.type === "dir" ? (setDir(e.path), setFile(null)) : setFile(e.path))}
                        className={cn(
                          "flex w-full items-center gap-2 px-3 py-1.5 text-left text-sm transition-colors",
                          selected ? "bg-accent text-accent-foreground" : "hover:bg-muted/60",
                        )}
                      >
                        <Icon className={cn("h-4 w-4 shrink-0", e.type === "dir" ? "text-primary" : "text-muted-foreground")} aria-hidden />
                        <span className="min-w-0 flex-1 truncate">{e.name}</span>
                        {e.change && (
                          <span
                            title={CHANGE_WORD[e.change]}
                            className={cn("inline-flex h-4 min-w-4 items-center justify-center rounded border px-1 font-mono text-2xs font-semibold", toneSurface[CHANGE[e.change].tone])}
                          >
                            {CHANGE[e.change].label}
                            <span className="sr-only"> — {CHANGE_WORD[e.change]}</span>
                          </span>
                        )}
                        {e.type === "file" && e.size != null && <span className="shrink-0 text-2xs text-muted-foreground tabular-nums">{formatBytes(e.size)}</span>}
                      </button>
                    </li>
                  );
                })}
              </ul>
            )}
          </div>

          {/* The file */}
          <div className={cn("min-h-0 min-w-0 overflow-auto", !file && "hidden @2xl:block")}>
            {!file ? (
              <EmptyState size="inline" icon={<FileText className="h-8 w-8" />} title="Pick a file" description={source.upload ? "Or drop files here to upload them into this folder." : "Choose a file on the left to read it."} />
            ) : content.isLoading ? (
              <div className="space-y-2 p-4">{[0, 1, 2, 3, 4, 5].map((i) => <Skeleton key={i} className="h-4 w-full" />)}</div>
            ) : content.error ? (
              <div className="p-4"><QueryError title="The file could not be read" error={content.error} fallback="It may have been removed." onRetry={() => content.refetch()} /></div>
            ) : content.data ? (
              <FileView f={content.data} onBack={() => setFile(null)} />
            ) : null}
          </div>
        </div>
      </div>

      {dragging && (
        <div className="pointer-events-none absolute inset-0 z-10 flex items-center justify-center rounded-lg border-2 border-dashed border-primary bg-accent/80">
          <div className="text-center">
            <Upload className="mx-auto h-6 w-6 text-primary" aria-hidden />
            <p className="mt-2 text-sm font-medium text-accent-foreground">Drop to upload into {dir || "the project root"}</p>
          </div>
        </div>
      )}
    </TableCard>
  );
}

function FileView({ f, onBack }: { f: FileContent; onBack: () => void }) {
  const [raw, setRaw] = useState(false);
  const md = /\.md$/i.test(f.path);
  const listing = f.text?.replace(/\n$/, "").split("\n") ?? [];
  return (
    <div>
      <div className="sticky top-0 z-[1] flex items-center gap-2 border-b border-border/60 bg-card px-4 py-2">
        <Button variant="ghost" size="xs" className="@2xl:hidden" onClick={onBack}>Back</Button>
        <span className="min-w-0 flex-1 truncate font-mono text-xs">{f.path}</span>
        <span className="text-xs text-muted-foreground tabular-nums">{formatBytes(f.size)}</span>
        {md && !f.binary && (
          <Button variant="ghost" size="xs" onClick={() => setRaw((r) => !r)}>{raw ? "Rendered" : "Source"}</Button>
        )}
      </div>
      {f.binary ? (
        <EmptyState size="inline" title="Binary file" description="Not shown here. The agent can read it in the session." />
      ) : md && !raw ? (
        <div className="prose-wb max-w-3xl px-6 py-5 text-sm"><ReactMarkdown remarkPlugins={[remarkGfm]}>{f.text ?? ""}</ReactMarkdown></div>
      ) : (
        <table className="w-full font-mono text-xs leading-5">
          <tbody>
            {listing.map((line, i) => (
              <tr key={i}>
                <td className="w-12 select-none pr-3 pl-4 text-right align-top text-muted-foreground tabular-nums">{i + 1}</td>
                <td className="pr-4 whitespace-pre-wrap break-all">{line || " "}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </div>
  );
}

