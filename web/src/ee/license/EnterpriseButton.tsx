import { useState, type ComponentProps } from "react"
import { Link } from "react-router-dom"
import { Button, buttonVariants } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { LICENSE_PATH } from "./licenseQueries"
import { useLicenseNotice } from "./notice"

/**
 * The button that starts to set up an Enterprise feature. While these are
 * locked, it says so instead.
 */
export function EnterpriseButton({
  onClick,
  ...props
}: Omit<ComponentProps<typeof Button>, "onClick"> & { onClick: () => void }) {
  const notice = useLicenseNotice()
  const [open, setOpen] = useState(false)
  return (
    <>
      <Button
        {...props}
        onClick={() => (notice?.locked ? setOpen(true) : onClick())}
      />
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle>Platrium Enterprise Edition</DialogTitle>
            <DialogDescription>{notice?.text}</DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button variant="outline" onClick={() => setOpen(false)}>
              Close
            </Button>
            {notice?.action && (
              <Link to={LICENSE_PATH} className={buttonVariants()}>
                {notice.action}
              </Link>
            )}
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  )
}
