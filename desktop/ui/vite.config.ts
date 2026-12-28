import path from "path"
import tailwindcss from "@tailwindcss/vite"
import react from "@vitejs/plugin-react"
import { defineConfig, type Plugin } from "vite"

const shared = path.resolve(import.meta.dirname, "../../web/src/universal/index.ts")

/** Packages that aren't installed here, such as React, are the ones of web, so there is only one of each. */
const packagesOfWeb: Plugin = {
  name: "packages-of-web",
  async resolveId(id) {
    return /^[@a-z]/.test(id) ? this.resolve(id, shared, { skipSelf: true }) : null
  },
}

/** What web has for browsers. The Rust part does all of this in the app. */
const BROWSER_ONLY = /^platrium-sdk($|\/)|^virtual:pwa|\/sdk\/_ffi\/|\/serviceworker\/|\.wasm($|\?)/

/** Fails the build if any of it gets in, also through a page of web that imports it. */
const nothingForBrowsers: Plugin = {
  name: "nothing-for-browsers",
  enforce: "pre",
  resolveId(id, importer) {
    if (BROWSER_ONLY.test(id)) this.error(`The desktop app must not have ${id}, which ${importer} imports.`)
  },
  // Whatever got in another way, such as from a package.
  generateBundle(_, bundle) {
    for (const [name, file] of Object.entries(bundle)) {
      const isWorker = file.type === "chunk" && /serviceWorker\s*\.\s*register\(/.test(file.code)
      const module = file.type === "chunk" && Object.keys(file.modules).find((id) => BROWSER_ONLY.test(id))
      if (name.endsWith(".wasm") || isWorker || module) {
        this.error(`The desktop app must have no WebAssembly and no service worker, but ${module || name} is in it.`)
      }
    }
  },
}

export default defineConfig({
  plugins: [nothingForBrowsers, packagesOfWeb, react(), tailwindcss()],
  resolve: {
    alias: [
      { find: /^web$/, replacement: shared },
      // There is no admin console, which is all that the editions differ in.
      { find: /^@edition$/, replacement: path.resolve(shared, "../../edition/community.ts") },
      { find: /^@\//, replacement: `${path.resolve(shared, "../..")}/` },
    ],
  },
  // The page is a part of the program, so nothing is downloaded.
  build: { chunkSizeWarningLimit: 5000 },
})
