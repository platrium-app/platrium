import { useQuery } from "@apollo/client/react"
import { ShieldAlert } from "lucide-react"
import { ContextMenuItem } from "@/components/ui/context-menu"
import { CONFIDENTIALITY_TAGS } from "@/lib/confidentiality"

/** Only there if the organization has tags. */
export function ConfidentialityMenuItem({ onClick }: { onClick: () => void }) {
  const { data } = useQuery(CONFIDENTIALITY_TAGS)
  if (!data?.confidentialityTags.length) return null
  return (
    <ContextMenuItem onClick={onClick}>
      <ShieldAlert className="size-4 text-muted-foreground" />
      <span>Confidentiality</span>
    </ContextMenuItem>
  )
}
