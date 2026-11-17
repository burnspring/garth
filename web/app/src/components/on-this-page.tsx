/**
 * The sections of a long settings page, beside it on a wide screen. Each entry
 * is `[id, label]`, and each id is a `Section`'s `id`.
 */
export function OnThisPage({ label, sections }: { label: string; sections: readonly (readonly [string, string])[] }) {
  return (
    <nav aria-label={label} className="sticky top-20 order-last hidden lg:block">
      <p className="mb-2 text-xs font-medium text-muted-foreground">On this page</p>
      <ul className="space-y-0.5 border-l border-border/60">
        {sections.map(([id, text]) => (
          <li key={id}><a href={`#${id}`} className="-ml-px block border-l border-transparent py-1 pl-3 text-sm text-muted-foreground hover:border-border hover:text-foreground">{text}</a></li>
        ))}
      </ul>
    </nav>
  );
}
