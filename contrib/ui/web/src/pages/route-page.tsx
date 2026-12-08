// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { t } from '../i18n'
import type { Route } from '../router'

function title(route: Route): string {
  switch (route.kind) {
    case 'home':
      return t('page.home')
    case 'list':
      return t('page.list', { plural: route.plural })
    case 'new':
      return t('page.new', { plural: route.plural })
    case 'record':
      return t('page.record', { id: route.id, plural: route.plural })
    case 'edit':
      return t('page.edit', { id: route.id, plural: route.plural })
    case 'page':
      return t('page.custom', { path: route.path })
    case 'missing':
      return t('page.missing')
  }
}

/** The screen of a route until the real ones exist: its title and nothing else. The list, the record and the form take its place. */
export function RoutePage({ route }: { route: Route }) {
  return <h1 className="text-xl font-semibold">{title(route)}</h1>
}
