import { BookOpen, ExternalLink, Sparkles } from "lucide-react";

import { PageHeader } from "@/components/page-header";
import { SectionHeading } from "@/components/section";
import { Card, CardContent } from "@/components/ui/card";
import { useAuth } from "@/hooks/use-auth";
import { useDocumentTitle } from "@/hooks/use-document-title";

/** Garth's public guides, one site for every install (burnspring/garth-docs). */
export const DOCS_URL = "https://burnspring.github.io/garth-docs";

/** A release's notes page: 0.10.0 is releases/v0-10-0/. */
export function releaseNotesUrl(version: string): string {
  return `${DOCS_URL}/releases/v${version.replaceAll(".", "-")}/`;
}

const GUIDES = [
  { name: "User guide", href: `${DOCS_URL}/user/`, summary: "Projects, sessions, working with the agent, merging and sharing." },
  { name: "Admin guide", href: `${DOCS_URL}/admin/`, summary: "Installing Garth and running it: sign-in, people, models, budgets, the sandbox." },
  { name: "Release notes", href: `${DOCS_URL}/releases/`, summary: "What changed in each version, newest first." },
];

/** The Documentation tab: links to the guides, and to the notes for the release running here. */
export function DocumentationPage() {
  useDocumentTitle("Documentation");
  const { me } = useAuth();
  const version = me?.version;
  return (
    <div className="max-w-[61.5rem]">
      <PageHeader title="Documentation" description={version ? `Guides for Garth ${version}.` : "Guides for Garth."} />
      {version && (
        <Card className="mb-6">
          <CardContent className="flex items-start gap-3 py-4">
            <Sparkles className="mt-0.5 h-4 w-4 shrink-0 text-primary" aria-hidden />
            <div className="min-w-0">
              <ExternalTitle href={releaseNotesUrl(version)}>What’s new in Garth {version}</ExternalTitle>
              <p className="mt-1 text-sm text-muted-foreground">The release notes for the version this install runs.</p>
            </div>
          </CardContent>
        </Card>
      )}
      <div className="space-y-3">
        <SectionHeading title="Guides" />
        <div className="grid gap-4 sm:grid-cols-3">
          {GUIDES.map((g) => (
            <Card key={g.name} className="h-full">
              <CardContent className="flex h-full items-start gap-3 py-4">
                <BookOpen className="mt-0.5 h-4 w-4 shrink-0 text-muted-foreground" aria-hidden />
                <div className="min-w-0">
                  <ExternalTitle href={g.href}>{g.name}</ExternalTitle>
                  <p className="mt-1 text-sm text-muted-foreground">{g.summary}</p>
                </div>
              </CardContent>
            </Card>
          ))}
        </div>
        <p className="pt-1 text-sm text-muted-foreground">
          Using a coding agent? Every page is also Markdown: start it at{" "}
          <a href={`${DOCS_URL}/llms.txt`} target="_blank" rel="noopener noreferrer" className="font-medium text-primary hover:underline">llms.txt</a>.
        </p>
      </div>
    </div>
  );
}

function ExternalTitle({ href, children }: { href: string; children: React.ReactNode }) {
  return (
    <a href={href} target="_blank" rel="noopener noreferrer" className="group flex items-center gap-1.5">
      <span className="text-sm font-semibold text-foreground transition-colors group-hover:text-primary">{children}</span>
      <ExternalLink className="h-3.5 w-3.5 shrink-0 text-muted-foreground transition-colors group-hover:text-primary" aria-hidden />
    </a>
  );
}
