import { useState } from "react"
import { QRCodeSVG } from "qrcode.react"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { ItemName } from "@/components/custom/ItemName"
import { useServer } from "@/universal/server"
import { itemLink } from "./share/shareUtils"

/** The item's link as a QR code. Opening it still needs access to the item. */
export default function QrCodeModal({
  item,
  onClose,
}: {
  item: { id: string; name: string; type: "FILE" | "FOLDER" }
  onClose: () => void
}) {
  const [copyState, setCopyState] = useState<"idle" | "copied" | "failed">(
    "idle"
  )
  const link = itemLink(useServer().address, item.id, item.type)

  const copy = async () => {
    try {
      await navigator.clipboard.writeText(link)
      setCopyState("copied")
    } catch {
      setCopyState("failed")
    }
  }

  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="sm:max-w-sm">
        <DialogHeader>
          <DialogTitle className="truncate pr-8" title={item.name}>
            <ItemName name={item.name} type={item.type} />
          </DialogTitle>
          <DialogDescription>
            Scan to open it. Only people with access can.
          </DialogDescription>
        </DialogHeader>
        {/* Always dark on white: many scanners can't read an inverted code. */}
        <div className="mx-auto rounded-2xl bg-white p-2">
          <QRCodeSVG
            value={link}
            size={224}
            marginSize={4}
            title={`QR code for ${link}`}
          />
        </div>
        <p className="text-center text-xs break-all text-muted-foreground select-all">
          {link}
        </p>
        <Button variant="outline" onClick={copy}>
          {copyState === "copied"
            ? "Copied"
            : copyState === "failed"
              ? "Couldn't copy the link"
              : "Copy link"}
        </Button>
      </DialogContent>
    </Dialog>
  )
}
