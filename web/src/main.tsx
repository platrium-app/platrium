import { StrictMode } from "react"
import { createRoot } from "react-dom/client"

import "./index.css"
import App from "./App.tsx"
import { ThemeProvider } from "@/components/theme-provider.tsx"
import { TooltipProvider } from "@/components/ui/tooltip"

import { registerSW } from 'virtual:pwa-register'

// Downloads and previews need the service worker, the first paint does not:
// this registers it once the page has loaded.
if ('serviceWorker' in navigator) {
  registerSW()
}

// A page opened before an update asks for code the new version no longer has.
// Reloading gets the new version; the time check stops it from looping.
window.addEventListener("vite:preloadError", (event) => {
  const last = Number(sessionStorage.getItem("reloadedForUpdate"))
  if (Date.now() - last < 10_000) return
  sessionStorage.setItem("reloadedForUpdate", String(Date.now()))
  event.preventDefault()
  window.location.reload()
})

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <ThemeProvider>
      <TooltipProvider>
        <App />
      </TooltipProvider>
    </ThemeProvider>
  </StrictMode>
)
