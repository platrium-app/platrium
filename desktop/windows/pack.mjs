// Puts the programs in a package for the Microsoft Store: node pack.mjs FOLDER...
// The folders are those with the programs. Without Windows, it only collects the files.

import { execFileSync } from "node:child_process"
import { copyFileSync, cpSync, existsSync, mkdirSync, readFileSync, readdirSync, rmSync, writeFileSync } from "node:fs"
import { join } from "node:path"

const here = import.meta.dirname
const out = join(here, "../target/windows")
const files = join(out, "Platrium")

const [, major, minor, patch] = readFileSync(join(here, "../ui/src-tauri/Cargo.toml"), "utf8").match(/^version = "(\d+)\.(\d+)\.(\d+)/m)
// Partner Center says what the first three have to be.
const values = {
  name: process.env.WINDOWS_PACKAGE_NAME || "Platrium.Test",
  publisher: process.env.WINDOWS_PUBLISHER || "CN=Platrium Test",
  publisherName: process.env.WINDOWS_PUBLISHER_NAME || "Platrium",
  // The Store wants the first number to be at least 1, and the last one for itself.
  version: `${Number(major) + 1}.${minor}.${patch}.0`,
}
const escape = (text) => text.replace(/[&<>"]/g, (c) => `&#${c.charCodeAt(0)};`)
const manifest = readFileSync(join(here, "AppxManifest.xml"), "utf8").replace(/="\{(\w+)\}"|>\{(\w+)\}</g, (all, a, b) => all.replace(`{${a ?? b}}`, () => escape(values[a ?? b])))

rmSync(out, { recursive: true, force: true })
mkdirSync(files, { recursive: true })
cpSync(join(here, "images"), join(files, "images"), { recursive: true })
writeFileSync(join(files, "AppxManifest.xml"), manifest)
for (const program of ["platrium-desktop.exe", "platrium-agent.exe", "platrium.exe"]) {
  const folder = process.argv.slice(2).find((folder) => existsSync(join(folder, program)))
  if (!folder) throw new Error(`${program} is in none of the folders`)
  copyFileSync(join(folder, program), join(files, program))
}

if (process.platform === "win32") {
  const kits = "C:/Program Files (x86)/Windows Kits/10/bin"
  const kit = readdirSync(kits).filter((version) => existsSync(join(kits, version, "x64/makeappx.exe"))).sort().at(-1)
  if (!kit) throw new Error("the Windows SDK is not installed")
  const target = join(out, "Platrium.msix")
  execFileSync(join(kits, kit, "x64/makeappx.exe"), ["pack", "/o", "/d", files, "/p", target], { stdio: "inherit" })
  console.log(`${target} has version ${values.version} of ${values.name}`)
}
