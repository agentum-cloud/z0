// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import tailwindcss from '@tailwindcss/vite'
import react from '@vitejs/plugin-react'
import { defineConfig } from 'vite'

// The page is served by the Go handler, which writes a fresh nonce over this placeholder on every request.
const NONCE = '__Z0_NONCE__'

// The bundle is a pure function of the sources and the lockfile: names are content hashes, no timestamp is written, the manifest says
// which file is which. `dist/` is what the Go module embeds; the files are served from `/app-assets/`, outside the page prefix.
export default defineConfig({
  base: '/app-assets/',
  plugins: [react(), tailwindcss()],
  html: { cspNonce: NONCE },
  build: {
    outDir: '../dist',
    emptyOutDir: true,
    manifest: true,
    sourcemap: false,
    target: 'es2023',
  },
})
