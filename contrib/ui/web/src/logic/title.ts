// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The name of the record on screen, for the places outside its page that say it: the breadcrumb and the title of the tab. Only the page knows it,
// once its document is read, so the page says it and `<App>` keeps it with the address it was said at: another record has no name until its page
// says one.
import { createContext, use, useEffect } from 'react'

export interface Said {
  /** The path of the browser's address. */
  readonly at: string
  readonly title: string
}

export const TitleContext = createContext<(said: Said) => void>(() => undefined)

export function useTitle(title: string): void {
  const say = use(TitleContext)
  useEffect(() => {
    say({ at: window.location.pathname, title })
  }, [say, title])
}
