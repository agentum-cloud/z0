// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { FileQuestion, LayoutList, Lock, type LucideIcon } from 'lucide-react'
import { type ComponentType, use, useEffect } from 'react'
import { Guarded } from '../components/guarded'
import { Link } from '../components/link'
import { Heading } from '../components/heading'
import { NotOpen } from '../components/not-open'
import { Notice } from '../components/notice'
import { ReloadButton } from '../components/reload-button'
import { Button } from '../components/ui/button'
import type { MenuConfig, UIConfig } from '../config'
import { t } from '../i18n'
import { OVER, viewsOf } from '../registry'
import { PrefixContext, type Route, navigate, toHref } from '../router'
import { List } from '../views/List'
import { Record } from '../views/Record'
import { Edit, New } from '../views/record-form'

interface RoutePageProps {
  route: Route
  config: UIConfig
  /** The screens of the application's own pages, by their paths. */
  pages: Readonly<Record<string, ComponentType>>
  menus: readonly MenuConfig[]
  /** The paths of the application's own lists. */
  own: ReadonlySet<string>
  listTitle: (plural: string) => string
  /** What one record of a list is called in a sentence. */
  oneOf: (plural: string) => string
}

/** The screen of a route. */
export function RoutePage({ route, config, pages, menus, own, listTitle, oneOf }: RoutePageProps) {
  const { under: instead, only } = route.kind === 'list' || route.kind === 'new' || route.kind === 'edit' ? viewsOf(route.plural, own) : {}
  if (only === true && (route.kind !== 'list' || instead !== undefined)) {
    const other: Route = route.kind === 'edit' ? { kind: 'record', plural: route.plural, id: route.id } : { kind: 'list', plural: instead ?? ('plural' in route ? route.plural : '') }
    return <RoutePage route={other} config={config} pages={pages} menus={menus} own={own} listTitle={listTitle} oneOf={oneOf} />
  }
  switch (route.kind) {
    case 'home':
      return <Home config={config} menus={menus} />
    case 'list': {
      const closed = Object.values(config.closed ?? {}).find(({ path }) => path === `/${route.plural}`)
      if (closed !== undefined) return (
        <section data-list className="flex min-w-0 flex-1 flex-col gap-4">
          <Heading title={closed.label} level={1} />
          <NotOpen list={{ path: closed.path, title: closed.label }} byRule={false} level={2} />
        </section>
      )
      const { list: Own } = viewsOf(route.plural, own)
      if (Own !== undefined) return <Own plural={route.plural} title={listTitle(route.plural)} />
      const Over = Object.hasOwn(OVER, route.plural) ? OVER[route.plural] : undefined
      return <List key={route.plural} plural={route.plural} title={listTitle(route.plural)} one={oneOf(route.plural)} noNew={only === true} over={Over === undefined ? undefined : <Over />} />
    }
    case 'record': {
      const { record: Own = Record, under = route.plural } = viewsOf(route.plural, own)
      return <Own key={route.plural} plural={route.plural} id={route.id} title={listTitle(under)} />
    }
    case 'new': {
      const { fresh: Own = New } = viewsOf(route.plural, own)
      return <Own key={route.plural} plural={route.plural} title={listTitle(route.plural)} one={oneOf(route.plural)} />
    }
    case 'edit':
      return <Edit key={route.id} plural={route.plural} id={route.id} title={listTitle(route.plural)} />
    case 'try': {
      const { trial: Own } = viewsOf(route.plural, own)
      return Own === undefined ? <Missing /> : <Own key={route.id} {...(route.id === undefined ? {} : { id: route.id })} />
    }
    case 'page': {
      const Own = Object.hasOwn(pages, route.path) ? pages[route.path] : undefined
      if (Own === undefined) return <Missing /> // (`start` has looked: no app is drawn with a page that has no screen)
      return (
        // (it has the focus when the button of an action went with the action)
        <article key={route.path} data-home tabIndex={-1} className="flex min-w-0 flex-1 flex-col gap-4 outline-none">
          <Guarded>
            <Own />
          </Guarded>
        </article>
      )
    }
    case 'refused':
      return <NoPage icon={Lock} title={t('page.refused')} hint={t('page.refused-hint')} />
    default:
      return <Missing />
  }
}

const Missing = () => <NoPage icon={FileQuestion} title={t('page.missing')} hint={t('page.missing-hint')} />

function NoPage({ icon, title, hint }: { icon: LucideIcon; title: string; hint: string }) {
  return (
    <Notice
      icon={icon}
      title={title}
      action={
        <Button asChild variant="outline">
          <Link to="/">{t('page.first')}</Link>
        </Button>
      }
    >
      {hint}
    </Notice>
  )
}

/** The first page: the first list of the person's menu, the application's own before the system's, or one that the application hides from its menu when it has none. What the server leaves out of a person's menu (`lists`) is no first page. With no list to open it says why, and what to do. */
function Home({ config, menus }: { config: UIConfig; menus: readonly MenuConfig[] }) {
  const prefix = use(PrefixContext)
  const first = (menus.find((menu) => !menu.system) ?? menus[0])?.links[0] ?? Object.values(config.resources).find(({ link }) => !config.lists?.some(({ path }) => path === link.path))?.link
  const href = first === undefined ? undefined : toHref(prefix, first.path)
  useEffect(() => {
    if (href !== undefined) navigate(href, { replace: true })
  }, [href])
  if (href !== undefined) return null
  if (config.empty) {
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
      action={<ReloadButton />}
    >
      {t('home.no-access-hint', { app: config.name })}
    </Notice>
  )
}
