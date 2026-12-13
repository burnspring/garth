import { Avatar, AvatarFallback, AvatarImage } from "@/components/ui/avatar";
import { accentHue } from "@/lib/frameworks";
import { initials } from "@/lib/initials";
import { cn } from "@/lib/utils";

const sizes = {
  xs: ["size-5", "text-2xs"],
  sm: ["size-7", "text-2xs"],
  md: ["size-8", "text-xs"],
  lg: ["size-12", "text-sm"],
} as const;

/**
 * A person, as a picture when the provider sent one and otherwise as two
 * letters on a hue derived from their username — the same recipe `AppIcon`
 * uses, so two people whose initials collide still read as two people. The
 * username only: every caller has it, and seeding from an id where one was to
 * hand made one person two colours on two pages.
 */
export function UserAvatar({
  login,
  name,
  avatarUrl,
  size = "sm",
  className,
}: {
  login?: string;
  name?: string;
  avatarUrl?: string;
  size?: keyof typeof sizes;
  className?: string;
}) {
  const hue = accentHue(login || name || "");
  // The picture from their identity provider (GitHub's avatar), when Garth
  // has one; the endpoint answers 404 otherwise and the initials stay.
  const src = avatarUrl || (login ? `/api/users/${encodeURIComponent(login)}/avatar` : undefined);
  return (
    <Avatar className={cn("shrink-0", sizes[size][0], className)}>
      {src ? <AvatarImage src={src} alt="" /> : null}
      <AvatarFallback
        className={cn("font-medium", sizes[size][1])}
        style={{ backgroundColor: `oklch(0.94 0.045 ${hue})`, color: `oklch(0.45 0.16 ${hue})` }}
      >
        {initials(name, login)}
      </AvatarFallback>
    </Avatar>
  );
}
