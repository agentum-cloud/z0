// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The options of ESLint's own `no-restricted-imports` and `no-restricted-syntax` (eslint.config.js reads them; restrictions.test.js runs them
// on code that must pass and code that must fail, so the config and its tests cannot drift apart).

// The HTTP client package is the SDK's alone (the dependency-cruiser rule `transport-only-in-sdk` says the same for the module graph).
export const restrictedImports = {
  paths: [{ name: 'openapi-fetch', message: 'Call the SDK (@agentum-cloud/z0-sdk): it owns the HTTP client.' }],
  patterns: ['openapi-fetch/*'],
}

// `new Function(s)` and `Function(s)` are `no-implied-eval`'s (type-aware); the name itself is refused, so an alias (`const F = Function`) is too.
export const restrictedGlobals = [{ name: 'Function', message: 'Do not build code from a string: Function is the constructor of eval.' }]

export const REF = 'The ref is a prop in React 19: take `ref` in the props.'

// `forwardRef` is refused by name, wherever it comes from: a named import or re-export, a member (`React.forwardRef`, `React['forwardRef']`)
// and a destructuring (`const { forwardRef } = React`). A namespace import (`import * as React from 'react'`, how every registry copy starts)
// is not refused.
export const restrictedSyntax = [
  "ImportSpecifier[imported.name='forwardRef']",
  "ExportSpecifier[local.name='forwardRef']",
  "MemberExpression[property.name='forwardRef']",
  "MemberExpression[property.value='forwardRef']",
  "ObjectPattern > Property[key.name='forwardRef']",
  "ObjectPattern > Property[key.value='forwardRef']",
].map((selector) => ({ selector, message: REF }))
