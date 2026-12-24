import { useQuery } from "@apollo/client/react"
import { ShieldAlert } from "lucide-react"
import { ConfidentialityBadge, type Tag } from "@/components/custom/ConfidentialityBadge"
import { Button } from "@/components/ui/button"
import { CONFIDENTIALITY_TAGS } from "@/lib/confidentiality"

/** How confidential the open folder is, and the way to change it for those who may. */
export function FolderConfidentiality({ tag, onChange }: { tag?: Tag | null; onChange?: () => void }) {
  const { data } = useQuery(CONFIDENTIALITY_TAGS, { skip: !onChange })
  if (!onChange || !data?.confidentialityTags.length) return <ConfidentialityBadge tag={tag} />
  return (
    <Button variant={tag ? "ghost" : "outline"} className="gap-1.5" title="Change how confidential this is" onClick={onChange}>
      {tag ? (
        <ConfidentialityBadge tag={tag} />
      ) : (
        <>
          <ShieldAlert className="size-4" />
          <span className="hidden sm:inline">Confidentiality</span>
        </>
      )}
    </Button>
  )
}
