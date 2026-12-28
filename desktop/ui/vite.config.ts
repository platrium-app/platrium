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

export default defineConfig({
  plugins: [packagesOfWeb, react(), tailwindcss()],
  resolve: { alias: [{ find: /^web$/, replacement: shared }, { find: /^@\//, replacement: `${path.resolve(shared, "../..")}/` }] },
  // The port is also in src-tauri/tauri.conf.json.
  server: { port: 1420, strictPort: true, fs: { allow: [".", "../../web"] } },
  clearScreen: false,
})
