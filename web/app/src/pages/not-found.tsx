import { Link } from "react-router-dom";
import { EmptyState } from "@/components/empty-state";
import { buttonVariants } from "@/components/ui/button-variants";
import { useDocumentTitle } from "@/hooks/use-document-title";

export function NotFoundPage() {
  useDocumentTitle("Not found");
  return (
    <EmptyState
      as="h1"
      title="Nothing here"
      description="The page may have moved, or the project isn’t shared with you."
      action={<Link to="/" className={buttonVariants({ variant: "outline" })}>Back to projects</Link>}
    />
  );
}
