import js from '@eslint/js'
import globals from 'globals'
import reactHooks from 'eslint-plugin-react-hooks'
import reactRefresh from 'eslint-plugin-react-refresh'
import tseslint from 'typescript-eslint'
import { defineConfig, globalIgnores } from 'eslint/config'

export default defineConfig([
  globalIgnores(['dist']),
  {
    files: ['**/*.{ts,tsx}'],
    extends: [
      js.configs.recommended,
      tseslint.configs.recommended,
      reactHooks.configs.flat.recommended,
      reactRefresh.configs.vite,
    ],
    languageOptions: {
      globals: globals.browser,
    },
  },
  {
    // The community edition is built without src/ee. What it adds comes in as "@edition".
    files: ['src/**/*.{ts,tsx}'],
    ignores: ['src/ee/**'],
    rules: {
      'no-restricted-imports': ['error', { patterns: [{ regex: '(^|/)ee(/|$)', message: 'Import "@edition" instead.' }] }],
      'no-restricted-syntax': ['error', {
        selector: 'ImportExpression[source.value=/(^|\\u002F)ee(\\u002F|$)/]',
        message: 'Import "@edition" instead.',
      }],
    },
  },
])
