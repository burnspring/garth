import { Link, Outlet, useLocation, useNavigate } from "react-router-dom";
import { Activity, BellRing, Server, GitBranch, HardDrive, Mail, MessageSquareText, Boxes, Cpu, FolderGit2, GitFork, Gauge, KeyRound, Rocket, Layers, LayoutDashboard, ScrollText, Users, UsersRound, Tag, Settings } from "lucide-react";
import {
  Select, SelectContent, SelectGroup, SelectItem, SelectLabel, SelectTrigger, SelectValue,
} from "@/components/ui/select";

// Toft's admin rail: groups named for what you are doing, a destination is
// full-contrast with an icon, a group's name is muted with none.
export const ADMIN_NAV = [
  {
    label: "Garth",
    items: [
      { label: "Overview", href: "/admin", icon: LayoutDashboard },
      { label: "Settings", href: "/admin/settings", icon: Settings },
    ],
  },
  {
    label: "Monitor",
    items: [
      { label: "Live sessions", href: "/admin/sessions", icon: Activity },
      { label: "Costs", href: "/admin/costs", icon: Gauge },
      { label: "Spending alerts", href: "/admin/alerts", icon: BellRing },
      { label: "Activity", href: "/admin/activity", icon: ScrollText },
      { label: "System", href: "/admin/system", icon: Server },
    ],
  },
  {
    label: "Workspace",
    items: [
      { label: "Projects", href: "/admin/projects", icon: FolderGit2 },
      { label: "People", href: "/admin/people", icon: Users },
      { label: "Groups", href: "/admin/groups", icon: UsersRound },
      { label: "Tags", href: "/admin/tags", icon: Tag },
    ],
  },
  {
    label: "Sessions",
    items: [
      { label: "Models", href: "/admin/models", icon: Cpu },
      { label: "Templates", href: "/admin/templates", icon: Layers },
      { label: "Sandbox", href: "/admin/sandbox", icon: Boxes },
      { label: "Trusted sources", href: "/admin/sources", icon: GitFork },
    ],
  },
  {
    label: "Integrations",
    items: [
      { label: "Sign-in", href: "/admin/sign-in", icon: KeyRound },
      { label: "Git hosts", href: "/admin/git-hosts", icon: GitBranch },
      { label: "Toft installs", href: "/admin/toft", icon: Rocket },
      { label: "Email and Slack", href: "/admin/notifications", icon: Mail },
    ],
  },
  {
    label: "Install",
    items: [
      { label: "Messages", href: "/admin/messages", icon: MessageSquareText },
      { label: "Storage", href: "/admin/storage", icon: HardDrive },
    ],
  },
];

export function AdminLayout() {
  const location = useLocation();
  const navigate = useNavigate();
  const items = ADMIN_NAV.flatMap((g) => g.items);
  const active = items
    .filter((i) => (i.href === "/admin" ? location.pathname === "/admin" : location.pathname.startsWith(i.href)))
    .sort((a, b) => b.href.length - a.href.length)[0] ?? items[0];

  return (
    <div className="flex flex-col gap-6 md:flex-row md:gap-10">
      <div className="md:hidden">
        <Select value={active.href} onValueChange={(v) => navigate(v as string)}>
          <SelectTrigger className="w-full" aria-label="Admin section">
            <SelectValue>{(v) => items.find((i) => i.href === v)?.label ?? "Admin"}</SelectValue>
          </SelectTrigger>
          <SelectContent>
            {ADMIN_NAV.map((g) => (
              <SelectGroup key={g.label}>
                <SelectLabel>{g.label}</SelectLabel>
                {g.items.map((i) => (
                  <SelectItem key={i.href} value={i.href}>{i.label}</SelectItem>
                ))}
              </SelectGroup>
            ))}
          </SelectContent>
        </Select>
      </div>
      <nav aria-label="Admin sections" className="hidden shrink-0 md:block md:w-48">
        <div className="flex flex-col gap-4 md:sticky md:top-20">
          {ADMIN_NAV.map((group, i) => (
            <div key={group.label} className={i > 0 ? "border-t border-border/60 pt-4" : undefined}>
              <p className="mb-1 px-2.5 text-xs font-medium text-muted-foreground">{group.label}</p>
              <ul className="flex flex-col gap-0.5">
                {group.items.map((item) => {
                  const Icon = item.icon;
                  const current = item.href === active.href;
                  return (
                    <li key={item.href}>
                      <Link
                        to={item.href}
                        aria-current={current ? "page" : undefined}
                        className={`flex items-center gap-2 rounded-md px-2.5 py-1.5 text-sm transition-colors ${
                          current ? "bg-accent font-medium text-accent-foreground" : "text-foreground hover:bg-muted/60"
                        }`}
                      >
                        <Icon aria-hidden className={`h-4 w-4 shrink-0 ${current ? "text-primary" : "text-muted-foreground"}`} />
                        {item.label}
                      </Link>
                    </li>
                  );
                })}
              </ul>
            </div>
          ))}
        </div>
      </nav>
      <div className="min-w-0 flex-1">
        <Outlet />
      </div>
    </div>
  );
}
