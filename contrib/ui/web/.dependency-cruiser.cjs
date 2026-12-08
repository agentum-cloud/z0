// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The layers of the web package (CONVENTIONS.md): sdk < logic < components < pages. A layer imports itself and the layers below it.
const TESTS = '\\.test\\.tsx?$|/__fixtures__/'

/** @type {import('dependency-cruiser').IConfiguration} */
module.exports = {
  forbidden: [
    {
      name: 'sdk-imports-nothing-of-ours',
      comment: 'The SDK is the bottom layer: it imports no other folder of src.',
      severity: 'error',
      from: { path: '^src/sdk/', pathNot: TESTS },
      to: { path: '^src/', pathNot: '^src/sdk/' },
    },
    {
      name: 'transport-only-in-sdk',
      comment: 'The HTTP client package is imported by the SDK alone: a second client elsewhere skips its base, headers and rules.',
      severity: 'error',
      from: { path: '^src/', pathNot: '^src/sdk/' },
      to: { path: 'node_modules/openapi-fetch/' },
    },
    {
      name: 'logic-imports-only-sdk',
      severity: 'error',
      from: { path: '^src/logic/', pathNot: TESTS },
      to: { path: '^src/(components|pages)/' },
    },
    {
      name: 'components-do-not-import-pages',
      severity: 'error',
      from: { path: '^src/components/', pathNot: TESTS },
      to: { path: '^src/pages/' },
    },
    {
      name: 'nothing-imports-pages',
      comment: 'A page is reached by name through the registry; only the entry files assemble it.',
      severity: 'error',
      from: { path: '^src/', pathNot: ['^src/pages/', '^src/(main\\.tsx|lib\\.ts)$'] },
      to: { path: '^src/pages/' },
    },
    {
      name: 'no-node-builtin-in-src',
      comment: 'The bundle runs in a browser; only tests and fixtures read files.',
      severity: 'error',
      from: { path: '^src/', pathNot: TESTS },
      to: { dependencyTypes: ['core'] },
    },
    {
      name: 'no-dev-dependency-in-shipped-code',
      severity: 'error',
      from: { path: '^src/', pathNot: TESTS },
      to: { dependencyTypes: ['npm-dev'] },
    },
    {
      name: 'no-undeclared-package',
      comment: 'Every package imported is in package.json.',
      severity: 'error',
      from: {},
      to: { dependencyTypes: ['npm-no-pkg', 'npm-unknown'] },
    },
    { name: 'no-circular', severity: 'error', from: {}, to: { circular: true } },
    { name: 'no-unresolvable', severity: 'error', from: {}, to: { couldNotResolve: true } },
  ],
  options: {
    doNotFollow: { path: 'node_modules' },
    tsPreCompilationDeps: true,
    tsConfig: { fileName: 'tsconfig.json' },
    enhancedResolveOptions: { exportsFields: ['exports'], conditionNames: ['import', 'require', 'node', 'default', 'types'] },
  },
}
