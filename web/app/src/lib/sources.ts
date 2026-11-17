import type { SourcePolicy } from "@/lib/types";

/** "https://github.com/org/repo.git", "git@github.com:org/repo.git" -> "github.com/org/repo" */
export function normalizeRepo(url: string): string {
  let s = url.trim().replace(/\.git$/, "").replace(/\/+$/, "");
  s = s.replace(/^[a-z+]+:\/\//i, "").replace(/^[^@/]+@/, "");
  return s.replace(/^([^/:]+):(?!\d)/, "$1/").toLowerCase();
}

/**
 * A pattern is a host and path where `*` matches within one path segment, and a
 * trailing `/*` or `/**` everything below. The same rules as the server's
 * matchSource (internal/server/admin_settings.go), which has the final say.
 */
export function matches(pattern: string, repo: string): boolean {
  const p = pattern.trim().replace(/^https?:\/\//i, "").replace(/\/$/, "").toLowerCase();
  const r = repo.toLowerCase();
  if (p.endsWith("/**") || (p.endsWith("/*") && !p.slice(0, -2).includes("*"))) {
    return r.startsWith(p.replace(/\*\*?$/, ""));
  }
  // Go's path.Match: `*` is any run of non-slash characters, `?` one of them.
  const re = new RegExp("^" + [...p].map((c) => (c === "*" ? "[^/]*" : c === "?" ? "[^/]" : c.replace(/[.+?^${}()|[\]\\]/g, "\\$&"))).join("") + "$");
  return re.test(r);
}

/** Why an import URL would be refused, or null when it is allowed. */
export function sourceRefusal(policy: SourcePolicy | undefined, url: string): string | null {
  if (!url.trim() || !policy) return null;
  if (policy.mode === "off") return "Importing is turned off. Start an empty project, or ask an administrator.";
  if (policy.mode === "any") return null;
  const repo = normalizeRepo(url);
  // git collapses . and .., so the server refuses them rather than match a prefix.
  if (repo.split("/").some((seg) => seg === "." || seg === "..")) return "Not a trusted source: the path can’t contain . or .. segments.";
  return policy.patterns.some((p) => matches(p, repo)) ? null : `Not a trusted source. Allowed: ${policy.patterns.join(", ")}.`;
}
