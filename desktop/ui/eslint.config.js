import web from "../../web/eslint.config.js"

export default [
  { ignores: ["src-tauri"] },
  ...web,
  {
    files: ["src/**/*.{ts,tsx}"],
    rules: {
      "no-restricted-imports": [
        "error",
        { patterns: [{ regex: "^@/|/web/", message: 'Add it to web/src/universal/index.ts and import it from "web".' }] },
      ],
    },
  },
]
