import { Avatar, AvatarFallback } from "web"

/** Somebody's initials. */
export function Picture({ name, className = "size-8" }: { name: string; className?: string }) {
  const words = name.split(/[\s@]+/).filter(Boolean)
  const initials = words.length > 1 ? words[0][0] + words[1][0] : name.slice(0, 2)
  return (
    <Avatar className={className}>
      <AvatarFallback className="text-[length:inherit]">{initials.toUpperCase()}</AvatarFallback>
    </Avatar>
  )
}
