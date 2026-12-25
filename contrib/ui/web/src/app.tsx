// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { useEffect, useMemo, useState } from 'react'
import { ActionOutcomes } from './components/action-dialog'
import type { UIConfig } from './config'
import { t } from './i18n'
import { passHeldKeysOver } from './lib/held-keys'
import { passSecondPressOver } from './lib/second-press'
import { HypermediaContext, markedAs } from './logic/client'
import { PersonContext, dropDraftOfOthers } from './logic/drafts'
import { words } from './logic/fields'
import { LoginContext } from './logic/step-up'
import { type Said, TitleContext } from './logic/title'
import { type Visit, visitOf } from './logic/visit'
import { RoutePage } from './pages/route-page'
import { PrefixContext, type Route, appPath, matchRoute, onPersonsStep, useLocation } from './router'
import { type Transport, createHypermedia, createTransport } from './sdk'
import type { Trail } from './shell/content'
import { cleanMenu } from './shell/menu'
import { Shell } from './shell/shell'

/**
 * The root of the app: the router reads the address, the shell draws the frame and the menu, the page of the route fills it. The client of the API
 * is made here, once, from `config.api`; a test gives the `transport` it wants.
 */
export function App({ config, transport }: { config: UIConfig; transport?: Transport | undefined }) {
  const hm = useMemo(() => createHypermedia(markedAs(config.user.mark, transport ?? createTransport({ baseUrl: config.api }))), [config.api, config.user.mark, transport])
  const menus = useMemo(() => cleanMenu(config.prefix, config.menus), [config.prefix, config.menus])
  const address = useLocation().split('?', 1)[0] ?? ''
  const path = appPath(address, config.prefix)
  const route = path === undefined ? ({ kind: 'missing' } as const) : matchRoute(path, config.pages.map((page) => page.path))
  const [said, setSaid] = useState<Said>()
  const linkOf = (plural: string) => menus.flatMap((menu) => menu.links).find((link) => link.path === `/${plural}`)
  /** What the menu calls a list, else its plural in words. */
  const listTitle = (plural: string): string => linkOf(plural)?.label ?? words(plural)
  const oneOf = (plural: string): string => linkOf(plural)?.one ?? t('form.one')
  const trail = trailOf(route, listTitle, said?.at === address ? said.title : undefined, visitOf(hm).last)
  useEffect(() => {
    document.title = `${trail.title} · ${config.name}`
  }, [trail.title, config.name])
  useEffect(() => passHeldKeysOver(document), [])
  useEffect(() => passSecondPressOver(document, onPersonsStep), [])
  useEffect(() => {
    dropDraftOfOthers(config.user.mark)
  }, [config.user.mark])

  return (
    <PrefixContext value={config.prefix}>
      <HypermediaContext value={hm}>
        <PersonContext value={config.user.mark}>
          <LoginContext value={config.login}>
            <TitleContext value={setSaid}>
              <Shell config={config} menus={menus} path={path ?? ''} trail={trail}>
                <RoutePage route={route} config={config} menus={menus} listTitle={listTitle} oneOf={oneOf} />
                <ActionOutcomes />
              </Shell>
            </TitleContext>
          </LoginContext>
        </PersonContext>
      </HypermediaContext>
    </PrefixContext>
  )
}

function trailOf(route: Route, listTitle: (plural: string) => string, record: string | undefined, last: Visit['last']): Trail {
  switch (route.kind) {
    case 'home':
      return { title: t('page.home') }
    case 'list':
      return { title: listTitle(route.plural) }
    case 'record':
    case 'new':
    case 'edit':
      return { title: record ?? t(route.kind === 'new' ? 'form.new-short' : 'record.untitled'), parent: { path: `/${route.plural}`, ...last.get(`/${route.plural}`), title: listTitle(route.plural) } }
    default:
      return { title: t('page.missing') }
  }
}
