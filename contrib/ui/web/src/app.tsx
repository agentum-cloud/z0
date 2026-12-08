// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import type { UIConfig } from './config'
import { cn } from './lib/cn'

/** The root of the app. It holds the page config and draws nothing yet: the shell and the screens come next. */
export function App({ config }: { config: UIConfig }) {
  return <main className={cn('min-h-screen', 'bg-background text-foreground')} data-api={config.api} />
}
