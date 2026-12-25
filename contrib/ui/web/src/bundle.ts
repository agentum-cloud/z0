// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What every bundle that contrib/ui serves has in common: the one it embeds (vite.config.ts) and that of an application (vite.ts).
import type { BuildOptions, Plugin } from 'vite'

/** Where contrib/ui serves the files of a bundle. */
export const BASE = '/app-assets/'

/**
 * A bundle as contrib/ui takes it: flat (no `assets/` folder and no `.vite` dot folder, which go:embed skips), with names that are hashes of the content, a
 * manifest that says which file is which, and no source map, which holds the paths of the machine that built it.
 */
export const BUNDLE = { assetsDir: '', emptyOutDir: true, manifest: 'manifest.json', sourcemap: false, target: 'es2023' } satisfies BuildOptions

/**
 * The package of the toasts writes its stylesheet into a <style> element as it is loaded. The policy of the page refuses one with no nonce, and the package takes
 * none, so the call is taken out here and index.css has the stylesheet of the package instead. A version of the package that says it in another way stops the build.
 */
export const toastsWithNoStyleElement: Plugin = {
  name: 'z0-toasts-with-no-style-element',
  transform(code, id) {
    if (!/\/sonner\/dist\/index\.m?js$/.test(id)) return undefined
    const without = code.replace(/^__insertCSS\(".*"\);?$/m, '')
    if (without === code || /createElement\(['"]style/.test(without.replace(/^function __insertCSS[\s\S]*?^}$/m, ''))) this.error('sonner writes its <style> element in a way this build does not know')
    return { code: without, map: null }
  },
}
