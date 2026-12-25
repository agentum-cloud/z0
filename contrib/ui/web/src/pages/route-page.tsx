// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { FileQuestion, LayoutList } from 'lucide-react'
import { use, useEffect } from 'react'
import { Link } from '../components/link'
import { Notice } from '../components/notice'
import { Button } from '../components/ui/button'
import type { MenuConfig, UIConfig } from '../config'
import { t } from '../i18n'
import { viewsOf } from '../registry'
import { PrefixContext, type Route, navigate, toHref } from '../router'
import { List } from '../views/List'
import { Record } from '../views/Record'
import { Edit, New } from '../views/record-form'

interface RoutePageProps {
  route: Route
  config: UIConfig
  menus: readonly MenuConfig[]
  listTitle: (plural: string) => string
  /** What one record of a list is called in a sentence. */
  oneOf: (plural: string) => string
}

/** The screen of a route. The pages an application declares have none yet, and nothing links to them: their address is one that does not exist. */
export function RoutePage({ route, config, menus, listTitle, oneOf }: RoutePageProps) {
  const { under: instead, only } = route.kind === 'list' || route.kind === 'new' || route.kind === 'edit' ? viewsOf(route.plural, menus) : {}
  if (only === true && (route.kind !== 'list' || instead !== undefined)) {
    const other: Route = route.kind === 'edit' ? { kind: 'record', plural: route.plural, id: route.id } : { kind: 'list', plural: instead ?? ('plural' in route ? route.plural : '') }
    return <RoutePage route={other} config={config} menus={menus} listTitle={listTitle} oneOf={oneOf} />
  }
  switch (route.kind) {
    case 'home':
      return <Home config={config} menus={menus} />
    case 'list': {
      const { list: Own } = viewsOf(route.plural, menus)
      if (Own !== undefined) return <Own plural={route.plural} title={listTitle(route.plural)} />
      return <List key={route.plural} plural={route.plural} title={listTitle(route.plural)} one={oneOf(route.plural)} />
    }
    case 'record': {
      const { record: Own = Record, under = route.plural } = viewsOf(route.plural, menus)
      return <Own key={route.plural} plural={route.plural} id={route.id} title={listTitle(under)} />
    }
    case 'new':
      return <New key={route.plural} plural={route.plural} title={listTitle(route.plural)} one={oneOf(route.plural)} />
    case 'edit':
      return <Edit key={route.id} plural={route.plural} id={route.id} title={listTitle(route.plural)} />
    default:
      return (
        <Notice
          icon={FileQuestion}
          title={t('page.missing')}
          action={
            <Button asChild variant="outline">
              <Link to="/">{t('page.first')}</Link>
            </Button>
          }
        >
          {t('page.missing-hint')}
        </Notice>
      )
  }
}

/** The first page: the first list of the person's menu, the application's own before the system's. With no list to open it says why, and what to do. */
function Home({ config, menus }: { config: UIConfig; menus: readonly MenuConfig[] }) {
  const prefix = use(PrefixContext)
  const first = (menus.find((menu) => !menu.system) ?? menus[0])?.links[0]
  const href = first === undefined ? undefined : toHref(prefix, first.path)
  useEffect(() => {
    if (href !== undefined) navigate(href, { replace: true })
  }, [href])
  if (href !== undefined) return null
  if (Object.keys(config.resources).length === 0) {
    return (
      <Notice icon={LayoutList} title={t('home.no-resources')}>
        {t('home.no-resources-hint')}
      </Notice>
    )
  }
  return (
    <Notice
      icon={LayoutList}
      title={t('home.no-access')}
      action={
        <Button
          variant="outline"
          onClick={() => {
            window.location.reload()
          }}
        >
          {t('fault.reload')}
        </Button>
      }
    >
      {t('home.no-access-hint', { app: config.name })}
    </Notice>
  )
}
