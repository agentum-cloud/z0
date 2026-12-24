// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import tailwindcss from '@tailwindcss/vite'
import react from '@vitejs/plugin-react'
import { type Plugin, defineConfig } from 'vite'

// The page is served by the Go handler, which writes a fresh nonce over this placeholder on every request.
const NONCE = '__Z0_NONCE__'

// The package of the toasts writes its stylesheet into a <style> element as it is loaded. The policy of the page refuses one with no nonce, and the
// package takes none, so the call is taken out here and src/index.css has the stylesheet of the package instead. A version of the package that says it
// in another way stops the build.
const toastsWithNoStyleElement: Plugin = {
  name: 'z0-toasts-with-no-style-element',
  transform(code, id) {
    if (!/\/sonner\/dist\/index\.m?js$/.test(id)) return undefined
    const without = code.replace(/^__insertCSS\(".*"\);?$/m, '')
    if (without === code || /createElement\(['"]style/.test(without.replace(/^function __insertCSS[\s\S]*?^}$/m, ''))) this.error('sonner writes its <style> element in a way this build does not know')
    return { code: without, map: null }
  },
}

// The bundle is a pure function of the sources and the lockfile: names are content hashes, no timestamp is written, the manifest says
// which file is which. `dist/` is what the Go module embeds, flat (no `assets/` folder and no `.vite` dot folder, which go:embed skips), and
// its files are served as `/app-assets/<name>`, outside the page prefix.
export default defineConfig({
  base: '/app-assets/',
  plugins: [react(), tailwindcss(), toastsWithNoStyleElement],
  // The names the shadcn copies (src/components/ui) import by, so that they stay as the registry gives them (tsconfig.json has the same two): `@/` is
  // src, and `cn`, the class merger they expect as a package, is ours, which does the same with clsx and tailwind-merge.
  resolve: {
    alias: [
      { find: /^@\//, replacement: `${import.meta.dirname}/src/` },
      { find: /^cn$/, replacement: `${import.meta.dirname}/src/lib/cn.ts` },    ],
  },
  html: { cspNonce: NONCE },
  build: {
    outDir: '../dist',
    assetsDir: '',
    emptyOutDir: true,
    manifest: 'manifest.json',
    sourcemap: false,
    target: 'es2023',
  },
})
