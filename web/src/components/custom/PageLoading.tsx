import { Spinner } from "@/components/ui/spinner"

/** Fills the space of a page while its code loads. */
export function PageLoading({ fullScreen }: { fullScreen?: boolean }) {
  return (
    <div
      className={`flex items-center justify-center ${fullScreen ? "h-screen w-screen" : "flex-1"}`}
    >
      <Spinner className="size-6 text-muted-foreground" />
    </div>
  )
}
