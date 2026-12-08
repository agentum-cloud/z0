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

const source = ['src/**/*.{ts,tsx}']

export default defineConfig(
  globalIgnores(['dist/**', 'lib/**', 'node_modules/**', 'src/sdk/__fixtures__/**', 'eslint-rules/fixtures/**']),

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
    files: [...source, 'vite.config.ts'],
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
      // The HTTP client package is the SDK's alone (the dependency-cruiser rule `transport-only-in-sdk` says the same for the module graph).
      'no-restricted-imports': [
        'error',
        {
          paths: [
            { name: 'openapi-fetch', message: 'Call the SDK (src/sdk): it owns the HTTP client.' },
            { name: 'react', importNames: ['forwardRef'], message: 'The ref is a prop in React 19: take `ref` in the props.' },
          ],
          patterns: ['openapi-fetch/*'],
        },
      ],
      'no-restricted-syntax': [
        'error',
        { selector: "MemberExpression[property.name='forwardRef']", message: 'The ref is a prop in React 19: take `ref` in the props.' },
      ],
    },
  },

  // The SDK holds every request and every Response; its tests read recorded exchanges.
  {
    files: ['src/sdk/**'],
    rules: { 'z0/no-raw-network': 'off', 'z0/no-response-promise-outside-sdk': 'off', 'no-restricted-imports': 'off' },
  },
)
