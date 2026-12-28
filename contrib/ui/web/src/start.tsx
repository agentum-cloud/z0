// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { type ComponentType, StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { App } from './app'
import { ConfigFault, PagesFault } from './components/config-fault'
import { Guarded } from './components/guarded'
import { ConfigError, readConfig } from './config'
import './index.css'
import { shareNonce } from './lib/nonce'

/** The screens of the pages of an application, by their paths: those it gives `ui.Page` in Go. */
export type Pages = Readonly<Record<`/${string}`, ComponentType>>

/** The app of the config, or the screen that says why there is none: a config of another version, or a page nobody drew, must not be a blank page. */
function screenOf(pages: Pages) {
  try {
    const config = readConfig(document)
    const missing = config.pages.map(({ path }) => path).filter((path) => !Object.hasOwn(pages, path))
    return missing.length > 0 ? <PagesFault paths={missing} /> : <App config={config} pages={pages} />
  } catch (error) {
    if (error instanceof ConfigError) return <ConfigFault error={error} />
    throw error
  }
}

/** Starts the interface in the page that z0 serves, with the screens of the application's own pages. The one call of an entry, `src/main.tsx`. */
export function start({ pages = {} }: { readonly pages?: Pages } = {}): void {
  const container = document.getElementById('root')
  if (container === null) throw new Error('the page has no #root')
  const draw = () => {
    shareNonce(document)
    createRoot(container).render(
      <StrictMode>
        <Guarded>{screenOf(pages)}</Guarded>
      </StrictMode>,
    )
  }
  // WebKit may run the page before it has its stylesheets. What is measured, and what is brought into sight, would be of a page that nobody sees: the menu
  // stands over the content there, and the window, scrolled to an entry of it, stays so.
  const late = document.readyState === 'complete' ? [] : [...document.querySelectorAll<HTMLLinkElement>('link[rel="stylesheet"]')].filter(({ sheet }) => sheet === null)
  if (late.length === 0) {
    draw()
    return
  }
  // (one that failed before this ran says nothing any more: then it is the `load` of the window, which nothing else waits for)
  void Promise.race([over(window, 'load'), Promise.all(late.map((link) => over(link, 'load', 'error')))]).then(draw)
}

/** Once one of these events has come. */
const over = (of: EventTarget, ...events: readonly string[]) =>
  new Promise<void>((resolve) => {
    for (const event of events) of.addEventListener(event, () => { resolve() }, { once: true })
  })
