// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import type { UIConfig } from './config'
import { cn } from './lib/cn'
import { RoutePage } from './pages/route-page'
import { PrefixContext, appPath, matchRoute, useLocation } from './router'
import { useLayout } from './shell/layout'
import { Shell } from './shell/shell'

/** The root of the app: the router reads the address, the shell draws the frame and the menu, the page of the route fills the `main`. */
export function App({ config }: { config: UIConfig }) {
  const layout = useLayout()
  const path = appPath(useLocation().split('?', 1)[0] ?? '', config.prefix)
  const route = path === undefined ? ({ kind: 'missing' } as const) : matchRoute(path, config.pages.map((page) => page.path))
  return (
    <PrefixContext value={config.prefix}>
      <div className={cn('min-h-screen', 'bg-background text-foreground')} data-api={config.api}>
        <Shell layout={layout} groups={config.menus} path={path ?? ''} logout={config.logout}>
          <RoutePage route={route} />
        </Shell>
      </div>
    </PrefixContext>
  )
}
