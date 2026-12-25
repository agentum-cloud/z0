// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The layers of the web package (CONVENTIONS.md): sdk < logic < components < views < pages. A layer imports itself and the layers below it.
// `lib` and `config` are the base under all of them and import nothing of ours; `app` and `main` assemble the page and nothing but `main`
// imports them. `registry` is the one place that wires pages (it imports them by name, so a page is reached through it); `sdk`, `logic`,
// `lib` and `config` never import it. Every file of `src` is in one of these places, so a new place is named here and in CONVENTIONS.md
// before it is used. The sdk layer is the package `@agentum-cloud/z0-sdk` (`packages/sdk`), and `src/sdk.ts`, which only gives it on.
const TESTS = '\\.test\\.tsx?$|/__fixtures__/'
// The build of an application that has pages of its own: it runs in Node, and nothing of the interface imports it.
const BUILD = '^src/(bundle|vite|notices)\\.ts$'
const SHIPPED = '^(src|packages/sdk)/'
const BASE = '^src/(lib/|locales/|config\\.ts$|i18n\\.ts$|router\\.ts$)'
const PLACES = [BASE, '^src/(logic|components|views|shell|pages|__fixtures__)/', '^src/(app|main|registry|sdk|start|parts|index|bundle|vite|notices)\\.tsx?$', '^src/[^/]+\\.test\\.tsx?$', '^src/(index|theme)\\.css$']

/** @type {import('dependency-cruiser').IConfiguration} */
module.exports = {
  forbidden: [
    {
      name: 'sdk-imports-nothing-of-ours',
      comment: 'The SDK is the bottom layer, and the package runs with no @agentum-cloud/z0-ui and no React, its tests too.',
      severity: 'error',
      from: { path: '^(packages/sdk/|src/sdk\\.ts$)' },
      to: { path: ['^src/', 'node_modules/(@types/)?react(-dom)?/'] },
    },
    {
      name: 'sdk-by-its-name',
      comment: 'The UI imports the SDK as `@agentum-cloud/z0-sdk`, never by a path: a path would break where the SDK is an installed archive. A test reads its recorded answers.',
      severity: 'error',
      from: { path: '^src/', pathNot: TESTS },
      to: { path: '^packages/', dependencyTypes: ['local'] },
    },
    {
      name: 'sdk-is-its-src',
      comment: 'A source of the SDK is under packages/sdk/src: what is outside is not built into the package and not in the hash of the sources.',
      severity: 'error',
      from: { path: '^packages/sdk/src/' },
      to: { path: '^packages/', pathNot: '^packages/sdk/src/' },
    },
    {
      name: 'transport-only-in-sdk',
      comment: 'The HTTP client package is imported by the SDK alone: a second client elsewhere skips its base, headers and rules.',
      severity: 'error',
      from: { path: '^src/' },
      to: { path: 'node_modules/openapi-fetch/' },
    },
    {
      name: 'logic-imports-only-sdk',
      severity: 'error',
      from: { path: '^src/logic/', pathNot: TESTS },
      to: { path: '^src/(components|pages)/' },
    },
    {
      name: 'shell-is-above-the-components',
      comment: 'The shell (menu, layouts) draws the pages and the components; none of them imports it. app.tsx mounts it.',
      severity: 'error',
      from: { path: '^src/(logic|components|lib)/', pathNot: TESTS },
      to: { path: '^src/shell/' },
    },
    {
      name: 'views-are-above-the-components',
      comment: 'A view (the list, the record) draws the components and the logic; none of them, nor the shell, imports a view. Pages import them.',
      severity: 'error',
      from: { path: '^src/(logic|components|lib|shell)/', pathNot: TESTS },
      to: { path: '^src/views/' },
    },
    {
      name: 'views-do-not-import-the-shell',
      severity: 'error',
      from: { path: '^src/views/', pathNot: TESTS },
      to: { path: '^src/shell/' },
    },
    {
      name: 'components-do-not-import-pages',
      severity: 'error',
      from: { path: '^src/components/', pathNot: TESTS },
      to: { path: '^src/pages/' },
    },
    {
      name: 'nothing-imports-pages',
      comment: 'A page is reached by name through the registry, the one place that imports pages; the entry files assemble the app.',
      severity: 'error',
      from: { path: '^src/', pathNot: ['^src/pages/', '^src/(main|app|registry)\\.tsx?$'] },
      to: { path: '^src/pages/' },
    },
    {
      name: 'registry-is-above-the-base-and-the-logic',
      comment: 'The registry imports pages, so what a page may not reach must not import the registry: sdk, logic, lib and config.',
      severity: 'error',
      from: { path: '^src/(logic/|lib/|config\\.ts$)', pathNot: TESTS },
      to: { path: '^src/registry\\.ts$' },
    },
    {
      name: 'base-imports-nothing-of-ours',
      comment: 'lib and config are under every layer: they import no other file of src, and not the SDK.',
      severity: 'error',
      from: { path: BASE, pathNot: TESTS },
      to: { path: SHIPPED, pathNot: BASE },
    },
    {
      name: 'only-start-imports-app',
      comment: 'app.tsx is the root component: start.tsx mounts it, for main.tsx and for an application with pages of its own; nothing else reaches up to it.',
      severity: 'error',
      from: { path: '^src/', pathNot: ['^src/start\\.tsx$', TESTS] },
      to: { path: '^src/app\\.tsx$' },
    },
    {
      name: 'the-public-face-is-imported-by-nothing',
      comment: 'index.ts is what an application imports; inside, a part is imported from where it is. parts.tsx wraps the views for it, and is above them.',
      severity: 'error',
      from: { path: '^src/', pathNot: ['^src/index\\.ts$', TESTS] },
      to: { path: '^src/(index\\.ts|parts\\.tsx)$' },
    },
    {
      name: 'the-build-is-apart',
      comment: 'bundle.ts, vite.ts and notices.ts run in Node, in the build of an application; nothing that runs in a browser imports them, nor they it.',
      severity: 'error',
      from: { path: '^src/', pathNot: [BUILD, TESTS] },
      to: { path: BUILD },
    },
    {
      name: 'nothing-imports-main',
      comment: 'main.tsx is the entry of the bundle.',
      severity: 'error',
      from: { path: '^src/' },
      to: { path: '^src/main\\.tsx$' },
    },
    {
      name: 'importer-is-in-a-place',
      comment: 'Every file of src that imports is in a layer or one of the named places (PLACES).',
      severity: 'error',
      from: { path: '^src/', pathNot: PLACES },
      to: {},
    },
    {
      name: 'imported-file-is-in-a-place',
      comment: 'Every file of src that is imported is in a layer or one of the named places (PLACES).',
      severity: 'error',
      from: { path: '^src/' },
      to: { path: '^src/', pathNot: PLACES },
    },
    {
      name: 'no-node-builtin-in-src',
      comment: 'The bundle runs in a browser; only tests, fixtures and the build read files.',
      severity: 'error',
      from: { path: SHIPPED, pathNot: [TESTS, BUILD] },
      to: { dependencyTypes: ['core'] },
    },
    {
      name: 'no-dev-dependency-in-shipped-code',
      comment: 'What the build needs (Vite, Tailwind) is a peer of the package, and a development dependency here.',
      severity: 'error',
      from: { path: SHIPPED, pathNot: [TESTS, BUILD] },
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
