import { Link } from "react-router-dom";
import { GarthMark } from "@/components/garth-mark";

/** Toft's PublicFrame with Garth's wordmark: the header and white surface of /login. */
export function PublicFrame({ children }: { children: React.ReactNode }) {
  return (
    <div className="flex min-h-screen flex-col bg-card text-foreground">
      <header className="sticky top-0 z-40 border-b border-border/60 bg-card/85 backdrop-blur-md">
        <div className="mx-auto flex h-14 w-full max-w-6xl items-center justify-between px-4 sm:px-6">
          <Link to="/" className="flex items-center gap-2 rounded-sm font-semibold tracking-tight text-foreground">
            <GarthMark className="h-4.5 w-4.5 text-primary" />
            Garth
          </Link>
        </div>
      </header>
      <main id="main" className="flex flex-1 flex-col">{children}</main>
    </div>
  );
}
