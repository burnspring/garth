import type { GitHostKind } from "@/lib/types";
import { normalizeRepo } from "@/lib/sources";

export const HOST_LABEL: Record<GitHostKind, string> = { github: "GitHub", gitlab: "GitLab", bitbucket: "Bitbucket", azure: "Azure DevOps" };

/** Which host a project's upstream is on, and its repository path; null for a project hosted here. */
export function hostOf(upstream: string | undefined): { kind: GitHostKind; host_id: string; repo: string; label: string } | null {
  if (!upstream) return null;
  const repo = normalizeRepo(upstream);
  if (repo.startsWith("github.com/")) return { kind: "github", host_id: "github", repo, label: "GitHub" };
  if (repo.includes("gitlab")) return { kind: "gitlab", host_id: "gitlab", repo, label: "GitLab" };
  if (repo.startsWith("bitbucket.org/")) return { kind: "bitbucket", host_id: "bitbucket", repo, label: "Bitbucket" };
  if (repo.startsWith("dev.azure.com/")) return { kind: "azure", host_id: "azure", repo, label: "Azure DevOps" };
  return { kind: "gitlab", host_id: "gitlab", repo, label: repo.split("/")[0] };
}
