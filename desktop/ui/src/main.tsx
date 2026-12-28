// First, so that it is there when the connection for live updates is made.
import "./socket"
import { StrictMode } from "react"
import { createRoot } from "react-dom/client"
import { ThemeProvider } from "web"
import { App } from "./App"
import "./index.css"

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <ThemeProvider>
      <App />
    </ThemeProvider>
  </StrictMode>
)
