import { TabsList, TabsTrigger } from "@/components/ui/tabs";
import { cn } from "@/lib/utils";

/**
 * The `line` tabs, drawn the way `FilterBar` draws a list's tabs: a grey
 * baseline the full width of the content, the chosen tab underlined in
 * `--primary` on top of it, the same padding and type. A project's tabs and
 * the Projects list's tabs are one click apart and used to look like two
 * products. Restyled here rather than in `ui/tabs.tsx`, which stays generated.
 */
export function PageTabsList({ className, ...props }: React.ComponentProps<typeof TabsList>) {
  return (
    <TabsList
      variant="line"
      className={cn("w-full gap-1 rounded-none border-b border-border p-0 group-data-horizontal/tabs:h-auto", className)}
      {...props}
    />
  );
}

export function PageTabsTrigger({ className, ...props }: React.ComponentProps<typeof TabsTrigger>) {
  return (
    <TabsTrigger
      className={cn(
        "h-auto flex-none rounded-none px-3 py-2 text-muted-foreground hover:text-foreground data-active:text-foreground",
        "after:bg-primary! group-data-horizontal/tabs:after:bottom-0!",
        className,
      )}
      {...props}
    />
  );
}
