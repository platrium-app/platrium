import path from "path"
import tailwindcss from "@tailwindcss/vite"
import react from "@vitejs/plugin-react"
import { VitePWA } from "vite-plugin-pwa"
import { defineConfig, type Plugin } from "vite"

/**
 * Browsers get the built service worker as a classic script, where `import.meta`
 * is a syntax error that stops the worker from starting. The SDK uses it to find
 * its WASM file, and the worker's own address does the same job.
 */
const classicServiceWorker: Plugin = {
  name: "classic-service-worker",
  renderChunk: (code) =>
    code.replaceAll("import.meta.url", "self.location.href"),
}

// https://vite.dev/config/
export default defineConfig({
  server: {
    headers: {
      "Service-Worker-Allowed": "/",
    },
    fs: {
      allow: ["../sdk", "./"],
    },
  },
  plugins: [
    react(),
    tailwindcss(),
    VitePWA({
      strategies: 'injectManifest',
      srcDir: 'src/serviceworker',
      filename: 'index.ts',
      injectManifest: {
        injectionPoint: undefined, // We don't precache anything yet
        buildPlugins: { vite: [classicServiceWorker] },
      },
      devOptions: {
        enabled: true,
        type: 'module',
      }
    })
  ],
  resolve: {
    alias: {
      // What this edition adds. Nothing else may import from src/ee.
      "@edition": path.resolve(
        __dirname,
        process.env.VITE_EDITION === "EE" ? "./src/ee/index.tsx" : "./src/edition/community.ts"
      ),
      "@": path.resolve(__dirname, "./src"),
    },
  },
})
