// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import tailwindcss from '@tailwindcss/vite'
import react from '@vitejs/plugin-react'
import { defineConfig } from 'vite'
import { BASE, BUNDLE, toastsWithNoStyleElement } from './src/bundle.ts'

// The page is served by the Go handler, which writes a fresh nonce over this placeholder on every request.
const NONCE = '__Z0_NONCE__'

// The bundle is a pure function of the sources and the lockfile: names are content hashes, no timestamp is written. `dist/` is what the Go module embeds, and
// its files are served as `/app-assets/<name>`, outside the page prefix. An application that has pages of its own builds with the preset of src/vite.ts.
export default defineConfig({
  base: BASE,
  plugins: [react(), tailwindcss(), toastsWithNoStyleElement],
  // The names the shadcn copies (src/components/ui) import by, so that they stay as the registry gives them (tsconfig.json has the same two): `@/` is
  // src, and `cn`, the class merger they expect as a package, is ours, which does the same with clsx and tailwind-merge.
  resolve: {
    alias: [
      { find: /^@\//, replacement: `${import.meta.dirname}/src/` },
      { find: /^cn$/, replacement: `${import.meta.dirname}/src/lib/cn.ts` },
    ],
  },
  html: { cspNonce: NONCE },
  build: {
    ...BUNDLE,
    outDir: '../dist',
    // Keep the embedded files below the repository size limit and let browsers
    // reuse the runtime when only the application changes.
    rolldownOptions: {
      output: {
        codeSplitting: {
          groups: [
            { name: 'react', test: /node_modules\/(react|react-dom|scheduler)\//, priority: 1 },
            { name: 'vendor', test: /node_modules\// },
            { name: 'locales', test: /src\/locales\// },
          ],
        },
      },
    },
  },
})
