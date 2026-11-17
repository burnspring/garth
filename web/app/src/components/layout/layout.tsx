import { Suspense } from "react";
import { Link, Outlet, useLocation, useNavigate } from "react-router-dom";
import { LogOut, Menu, Search, UserRound } from "lucide-react";

import { Button } from "@/components/ui/button";
import {
  DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Skeleton } from "@/components/ui/skeleton";
import { ErrorBoundary } from "@/components/error-boundary";
import { UserAvatar } from "@/components/user-avatar";
import { GarthMark } from "@/components/garth-mark";
import { NotificationBell } from "@/components/notification-bell";
import { AnnouncementBanner } from "@/components/announcement-banner";
import { ConnectionBanner } from "@/components/connection-banner";
import { CommandPalette } from "@/components/command-palette";
import { useAuth } from "@/hooks/use-auth";
import { cn } from "@/lib/utils";

// Toft's header, item for item: wordmark, a text nav with an underline on the
// current page, the account menu at the right. Below lg the nav is a menu.
type NavItem = { label: string; href: string; match: (p: string) => boolean; adminOnly?: boolean };
const navItems: NavItem[] = [
  { label: "Projects", href: "/", match: (p) => p === "/" || p.startsWith("/projects") },
  { label: "Sessions", href: "/sessions", match: (p) => p.startsWith("/sessions") },
  { label: "Groups", href: "/groups", match: (p) => p.startsWith("/groups") },
  { label: "Usage", href: "/usage", match: (p) => p.startsWith("/usage") },
  { label: "Admin", href: "/admin", match: (p) => p.startsWith("/admin"), adminOnly: true },
  { label: "Documentation", href: "/docs", match: (p) => p.startsWith("/docs") },
];

const MAC = typeof navigator !== "undefined" && /mac/i.test(navigator.platform);

export function Layout() {
  const { me, logout } = useAuth();
  const location = useLocation();
  const navigate = useNavigate();
  const visible = navItems.filter((i) => !i.adminOnly || me?.admin);
  const signOut = async () => {
    await logout();
    navigate("/login?signed_out=1");
  };
  // The session page is a workspace, not a report: it takes the full width.
  const wide = location.pathname.startsWith("/sessions/");
  // One measure for the header and the page under it, so the wordmark sits
  // over the page's left edge on every route (Admin is wider for its rail).
  const measure = wide ? "max-w-none" : location.pathname.startsWith("/admin") ? "max-w-[94.5rem]" : "max-w-7xl";

  return (
    <div className="min-h-screen bg-background">
      <a
        href="#main"
        className="sr-only rounded-md bg-primary px-3 py-2 text-sm font-medium text-primary-foreground focus:not-sr-only focus:absolute focus:top-2 focus:left-2 focus:z-[60]"
      >
        Skip to content
      </a>
      <div className="sticky top-0 z-50">
        <ConnectionBanner />
        <AnnouncementBanner />
        <header className="border-b border-border/60 bg-card shadow-[0_1px_2px_0_rgba(0,0,0,0.03)]">
          <div className={cn("mx-auto flex h-14 items-center gap-4 px-4 sm:px-6 md:gap-8", measure)}>
            <Link to="/" className="flex items-center gap-2 font-semibold tracking-tight text-foreground">
              <GarthMark className="h-5 w-5 text-primary" />
              <span>Garth</span>
            </Link>
            <nav aria-label="Main" className="hidden items-center gap-0.5 lg:flex">
              {visible.map((item) => {
                const active = item.match(location.pathname);
                return (
                  <Link
                    key={item.href}
                    to={item.href}
                    aria-current={active ? "page" : undefined}
                    className={cn(
                      "relative px-3 py-4 text-sm font-medium transition-colors focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-ring",
                      active ? "text-foreground" : "text-muted-foreground hover:text-foreground",
                    )}
                  >
                    {item.label}
                    {active && <span className="absolute inset-x-3 -bottom-px h-0.5 rounded-full bg-primary" />}
                  </Link>
                );
              })}
            </nav>
            <div className="ml-auto flex items-center gap-2 sm:gap-3">
              <button
                type="button"
                onClick={() => window.dispatchEvent(new CustomEvent("open-command-palette"))}
                className="flex items-center gap-2 rounded-md border border-border/60 bg-muted/40 px-2.5 py-1.5 text-xs text-muted-foreground transition-colors hover:bg-muted hover:text-foreground"
                aria-label={`Search (${MAC ? "⌘K" : "Ctrl K"})`}
              >
                <Search className="h-3.5 w-3.5" />
                <span className="hidden sm:inline">Search</span>
                <kbd className="hidden rounded border border-border bg-card px-1 font-mono text-2xs sm:inline">{MAC ? "⌘K" : "Ctrl K"}</kbd>
              </button>
              <NotificationBell admin={!!me?.admin} />
              <DropdownMenu>
                <DropdownMenuTrigger render={<Button variant="ghost" size="icon-sm" aria-label="Navigation" className="lg:hidden" />}>
                  <Menu className="h-4 w-4" />
                </DropdownMenuTrigger>
                <DropdownMenuContent align="end" className="w-48">
                  {visible.map((item) => (
                    <DropdownMenuItem
                      key={item.href}
                      render={<Link to={item.href} />}
                      aria-current={item.match(location.pathname) ? "page" : undefined}
                      className={cn("cursor-pointer", item.match(location.pathname) && "bg-accent font-medium text-accent-foreground")}
                    >
                      {item.label}
                    </DropdownMenuItem>
                  ))}
                </DropdownMenuContent>
              </DropdownMenu>
              <DropdownMenu>
                <DropdownMenuTrigger
                  aria-label={me ? `Account menu for ${me.user.username}` : "Account menu"}
                  className="rounded-full outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2"
                >
                  <UserAvatar login={me?.user.username} size="md" className="cursor-pointer" />
                </DropdownMenuTrigger>
                <DropdownMenuContent align="end" className="w-52">
                  <div className="px-2 py-1.5">
                    <p className="text-sm font-medium">{me?.user.username}</p>
                    <p className="text-xs text-muted-foreground">{me?.admin ? "Administrator" : "Member"}</p>
                  </div>
                  <DropdownMenuSeparator />
                  <DropdownMenuItem render={<Link to="/me" />} className="cursor-pointer">
                    <UserRound className="mr-2 h-4 w-4" />
                    Your profile
                  </DropdownMenuItem>
                  <DropdownMenuSeparator />
                  <DropdownMenuItem onClick={signOut} className="cursor-pointer">
                    <LogOut className="mr-2 h-4 w-4" />
                    Sign out
                  </DropdownMenuItem>
                </DropdownMenuContent>
              </DropdownMenu>
            </div>
          </div>
        </header>
      </div>
      <main
        id="main"
        className={cn(
          "mx-auto",
          wide ? "max-w-none px-4 py-4 sm:px-6" : "px-4 py-6 sm:px-6 sm:py-8",
          !wide && measure,
        )}
      >
        <ErrorBoundary>
          <Suspense fallback={<div className="space-y-4"><Skeleton className="h-8 w-64" /><Skeleton className="h-64 w-full" /></div>}>
            <Outlet />
          </Suspense>
        </ErrorBoundary>
      </main>
      <CommandPalette />
    </div>
  );
}
