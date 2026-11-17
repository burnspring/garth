import { useEffect, useMemo, useState, type ReactNode } from "react";
import { useLocation, useNavigate } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import { BarChart3, FolderGit2, KeyRound, Play, Plus, ShieldCheck, Sparkles, UserPlus, UserRound, UsersRound } from "lucide-react";

import {
  Command, CommandDialog, CommandEmpty, CommandGroup, CommandInput, CommandItem, CommandList, CommandSeparator,
} from "@/components/ui/command";
import { ADMIN_NAV } from "@/components/layout/admin-layout";
import { useAuth } from "@/hooks/use-auth";
import { api } from "@/lib/api";

const ICON = "h-4 w-4 text-muted-foreground";

type Row = { key: string; group: string; label: string; hint?: string; icon: ReactNode; go: () => void };

/** Click the control a page marked with `data-page-action`, if it is on screen. */
function pageAction(name: string): HTMLElement | null {
  return document.querySelector<HTMLElement>(`[data-page-action="${name}"]:not([disabled])`);
}

/** Matches what the row says — its label and hint — as written, not as a
 *  scatter of letters: "gar" finds Garth, not "empty" owned by dana. */
function filter(_value: string, search: string, keywords?: string[]): number {
  const q = search.trim().toLowerCase();
  if (!q) return 1;
  const text = (keywords ?? []).join(" ").toLowerCase();
  if (text.startsWith(q)) return 1;
  return text.split(/\s+/).some((w) => w.startsWith(q)) ? 0.8 : text.includes(q) ? 0.5 : 0;
}

function isTypingTarget(t: EventTarget | null): boolean {
  const el = t as HTMLElement | null;
  return !!el && (el.isContentEditable || ["INPUT", "TEXTAREA", "SELECT"].includes(el.tagName));
}

/**
 * ⌘K from anywhere: a project by name, a page, an admin page, or one of the
 * few things people come to do — a new project, a session on the project in
 * front of them, an invitation. Toft's palette, cut to what Garth has, with
 * the admin rail from the list the sidebar draws, so the two can't drift.
 *
 * Two single-key shortcuts ride along, outside a text field: `/` focuses the
 * page's filter (a `SearchInput`), or opens this where the page has none; `c`
 * presses the page's create button (`data-page-action="create"`).
 */
export function CommandPalette() {
  const [open, setOpen] = useState(false);
  const navigate = useNavigate();
  const { me } = useAuth();
  const { pathname } = useLocation();
  // Read when the palette opens: whether this page offers a session to start.
  const [canStart, setCanStart] = useState(false);
  useEffect(() => { if (open) setCanStart(!!pageAction("start-session")); }, [open, pathname]);
  const projects = useQuery({ queryKey: ["projects"], queryFn: api.listProjects, enabled: open });

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "k" && (e.metaKey || e.ctrlKey)) { e.preventDefault(); setOpen((o) => !o); }
      else if (e.metaKey || e.ctrlKey || e.altKey || isTypingTarget(e.target) || document.querySelector("[role=dialog]")) return;
      else if (e.key === "/") {
        e.preventDefault();
        const f = document.querySelector<HTMLInputElement>("[data-page-filter]");
        if (f) f.focus(); else setOpen(true);
      } else if (e.key === "c") {
        const b = pageAction("create");
        if (b) { e.preventDefault(); b.click(); }
      }
    };
    const onEvent = () => setOpen(true);
    document.addEventListener("keydown", onKey);
    window.addEventListener("open-command-palette", onEvent);
    return () => { document.removeEventListener("keydown", onKey); window.removeEventListener("open-command-palette", onEvent); };
  }, []);

  const rows = useMemo(() => {
    const out: Row[] = [];
    const go = (to: string) => () => navigate(to);
    const list = [...(projects.data ?? [])].sort((a, b) => (b.last_opened ?? "").localeCompare(a.last_opened ?? ""));
    const here = /^\/projects\/([^/]+)/.exec(pathname)?.[1];
    const current = here ? list.find((p) => p.id === here) : undefined;
    out.push({ key: "new", group: "Do", label: "New project…", icon: <Plus className={ICON} />, go: go("/?new=1") });
    if (canStart) out.push({ key: "start", group: "Do", label: "Start a session", hint: current?.name, icon: <Play className={ICON} />, go: () => pageAction("start-session")?.click() });
    if (me?.admin) out.push({ key: "invite", group: "Do", label: "Invite people…", icon: <UserPlus className={ICON} />, go: go("/admin/people?invite=1") });
    for (const p of list) out.push({ key: `p-${p.id}`, group: "Projects", label: p.name, hint: p.owner, icon: <FolderGit2 className={ICON} />, go: go(`/projects/${p.id}`) });
    out.push(
      { key: "usage", group: "Go to", label: "Your usage", icon: <BarChart3 className={ICON} />, go: go("/usage") },
      { key: "groups", group: "Go to", label: "Groups", icon: <UsersRound className={ICON} />, go: go("/groups") },
      { key: "me", group: "Go to", label: "Your profile", icon: <UserRound className={ICON} />, go: go("/me") },
      { key: "agent", group: "Go to", label: "Your agent defaults", hint: "Profile", icon: <Sparkles className={ICON} />, go: go("/me/agent") },
      { key: "conn", group: "Go to", label: "Connections", hint: "Profile", icon: <KeyRound className={ICON} />, go: go("/me/connections") },
      { key: "sec", group: "Go to", label: "Where you’re signed in", hint: "Profile", icon: <ShieldCheck className={ICON} />, go: go("/me/security") },
    );
    if (me?.admin) {
      for (const g of ADMIN_NAV) for (const i of g.items) {
        const Icon = i.icon;
        out.push({ key: `a-${i.href}`, group: `Admin · ${g.label}`, label: i.label, hint: "Admin", icon: <Icon className={ICON} />, go: go(i.href) });
      }
    }
    return out;
  }, [projects.data, me?.admin, navigate, pathname, canStart]);

  const groups = rows.reduce<{ group: string; rows: Row[] }[]>((acc, r) => {
    const g = acc.find((x) => x.group === r.group);
    if (g) g.rows.push(r); else acc.push({ group: r.group, rows: [r] });
    return acc;
  }, []);

  return (
    <CommandDialog open={open} onOpenChange={setOpen} title="Command palette" description="Jump to a project or a page">
      <Command filter={filter}>
        <CommandInput placeholder="Search projects and pages…" />
        <CommandList>
          <CommandEmpty>No results found.</CommandEmpty>
          {groups.map((g, i) => (
            <div key={g.group}>
              {i > 0 && <CommandSeparator />}
              <CommandGroup heading={g.group}>
                {g.rows.map((r) => (
                  <CommandItem key={r.key} value={r.key} keywords={[r.label, r.hint ?? ""]} onSelect={() => { setOpen(false); r.go(); }}>
                    {r.icon}
                    <span className="flex min-w-0 flex-1 items-center gap-2">
                      <span className="truncate">{r.label}</span>
                      {r.hint && <span className="truncate text-xs text-muted-foreground">{r.hint}</span>}
                    </span>
                  </CommandItem>
                ))}
              </CommandGroup>
            </div>
          ))}
        </CommandList>
      </Command>
    </CommandDialog>
  );
}
