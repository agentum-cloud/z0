// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The lint gate of the web package (CONVENTIONS.md): strict type-checked TypeScript, the hooks and accessibility rules, no literal text,
// and the local plugin `z0` for what the conventions forbid and a generic rule cannot say. The SDK is the one place that touches the network.
import js from '@eslint/js'
import { defineConfig, globalIgnores } from 'eslint/config'
import i18next from 'eslint-plugin-i18next'
import jsxA11y from 'eslint-plugin-jsx-a11y'
import reactHooks from 'eslint-plugin-react-hooks'
import tseslint from 'typescript-eslint'
import z0 from './eslint-rules/index.js'
import { restrictedGlobals, restrictedImports, restrictedSyntax } from './eslint-rules/restrictions.js'

const source = ['src/**/*.{ts,tsx}', 'packages/sdk/src/**/*.{ts,tsx}']

export default defineConfig(
  // (packages/sdk/headless is compiled where the package is installed: scripts/headless.sh)
  globalIgnores(['dist/**', 'lib/**', 'packages/sdk/lib/**', 'packages/sdk/headless/**', 'node_modules/**', 'packages/sdk/src/__fixtures__/**', 'eslint-rules/fixtures/**']),

  // A disable directive that matches nothing is an error, and one that matches needs its reason (`-- why`), in every file.
  {
    files: ['**/*.{js,mjs,cjs,ts,tsx}'],
    plugins: { z0 },
    linterOptions: { reportUnusedDisableDirectives: 'error' },
    rules: { 'z0/disable-needs-reason': 'error' },
  },

  // The plugin and this file: plain JavaScript, its own rules tested by Vitest.
  {
    files: ['eslint-rules/**/*.js', 'eslint.config.js'],
    extends: [js.configs.recommended],
    languageOptions: { sourceType: 'module', ecmaVersion: 'latest' },
  },

  // TypeScript and TSX: strict, type-checked, then the React and accessibility rules.
  {
    files: [...source, 'vite.config.ts', 'playwright.config.ts', 'e2e/**/*.ts'],
    extends: [js.configs.recommended, tseslint.configs.strictTypeChecked, reactHooks.configs.flat['recommended-latest'], jsxA11y.flatConfigs.strict],
    languageOptions: { parserOptions: { projectService: true, tsconfigRootDir: import.meta.dirname } },
    rules: {
      // The preset only warns on these three; a warning is never read, so they are errors (and `lint` runs with `--max-warnings 0`).
      'react-hooks/exhaustive-deps': 'error',
      'react-hooks/incompatible-library': 'error',
      'react-hooks/unsupported-syntax': 'error',
    },
  },

  // No literal text a person reads: it goes through the catalogue.
  {
    files: source,
    ignores: ['**/*.test.{ts,tsx}'],
    extends: [i18next.configs['flat/recommended']],
    rules: {
      'i18next/no-literal-string': ['error', { mode: 'jsx-only', 'jsx-attributes': { include: ['aria-label', 'title', 'placeholder', 'alt'] } }],
    },
  },

  // The conventions of the app (CONVENTIONS.md).
  {
    files: source,
    plugins: { z0 },
    rules: {
      'z0/masked-field-needs-undefined': 'error',
      'z0/no-colour-literal': 'error',
      'z0/no-dangerous-html': 'error',
      'z0/no-inline-style': 'error',
      'z0/no-raw-network': 'error',
      'z0/no-response-promise-outside-sdk': 'error',
      'z0/no-web-storage': 'error',
      // What is refused by name: the HTTP client package outside the SDK, and forwardRef (eslint-rules/restrictions.js).
      'no-restricted-imports': ['error', restrictedImports],
      'no-restricted-syntax': ['error', ...restrictedSyntax],
      'no-restricted-globals': ['error', ...restrictedGlobals],
    },
  },

  // The copies of the shadcn registry (src/components/ui) are kept as the registry gives them, so that a newer one is taken by copying it. These are
  // the rules they break: a few English words for a screen reader (the app gives its own `aria-label` where the part takes one), the cookie in which
  // the sidebar keeps whether it is open (a preference, never a credential), the style of their TypeScript, a random width in a skeleton nobody uses.
  {
    files: ['src/components/ui/**'],
    rules: {
      '@typescript-eslint/no-confusing-void-expression': 'off',
      '@typescript-eslint/no-unnecessary-condition': 'off',
      '@typescript-eslint/restrict-template-expressions': 'off',
      'i18next/no-literal-string': 'off',
      'react-hooks/purity': 'off',
      'z0/no-web-storage': 'off',
    },
  },

  // The three of our files that keep something in the browser, and their tests: the time of the last page load to the sign-in, so that a service that
  // keeps answering 401 cannot load the page in a loop (reload.ts), the cookies of the colour mode, which the server reads, and of the menu (mode.ts), and what was typed in
  // a form while the page is away, in the storage of the one tab (drafts.ts).
  {
    files: ['src/logic/{reload,mode,drafts}.ts', 'src/logic/{reload,mode}.test.ts', 'src/shell/shell.test.tsx', 'src/form.test.tsx', 'src/own-page.test.tsx'],
    rules: { 'z0/no-web-storage': 'off' },
  },

  // The one file of ours that a Response goes through: it adds a header to each call of the SDK and hands the answer back to the SDK as it came.
  {
    files: ['src/logic/client.ts'],
    rules: { 'z0/no-response-promise-outside-sdk': 'off' },
  },

  // The SDK holds every request and every Response; its tests read recorded exchanges.
  {
    files: ['packages/sdk/src/**'],
    rules: { 'z0/no-raw-network': 'off', 'z0/no-response-promise-outside-sdk': 'off', 'no-restricted-imports': 'off' },
  },
)
