// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Who did or may do something, and which record, by name. A screen says once which ids it speaks of, and the names of all of them are read together.
import { Fragment, type ReactNode, createContext, use } from 'react'
import { t } from '../i18n'
import { cn } from '../lib/cn'
import { type Names, isAgent, makerOf, throughOf, useNames, who } from '../logic/actors'
import type { IdPart } from '../logic/words'
import type { Doc } from '../sdk'

const NamesContext = createContext<Names>(() => ({ state: 'pending', text: t('actor.pending'), start: t('actor.pending') }))

/** The names a part of the screen says its ids by. */
export const Named = ({ by, children }: { by: Names; children: ReactNode }) => <NamesContext value={by}>{children}</NamesContext>

export function Actors({ ids, children }: { ids: readonly IdPart[]; children: ReactNode }) {
  return <Named by={useNames(ids)}>{children}</Named>
}

/** What an id is called. `start` begins a sentence. */
export function Id({ part, start = false }: { part: IdPart; start?: boolean }) {
  const called = use(NamesContext)(part)
  return <bdi className={cn('wrap-anywhere', called.isName === true && 'font-medium')}>{start ? called.start : called.text}</bdi>
}

/** Whoever made a record, and that they did it through an agent, or are one: "Kim, through the agent Helper". `always`: one of this kind is always somebody's. */
export function Maker({ of, start = false, always = false }: { of: Doc; start?: boolean; always?: boolean }) {
  const names = use(NamesContext)
  const through = throughOf(of)
  return (
    <>
      <Id part={makerOf(of, always)} start={start} />
      {through.map((id) => (
        <Fragment key={id}>
          {', '}
          {names(who(id)).state === 'known' ? (
            <>
              {t('actor.through')} <Id part={who(id)} />
            </>
          ) : (
            t('actor.through-some')
          )}
        </Fragment>
      ))}
      {through.length === 0 && isAgent(of) && `, ${t('actor.an-ai')}`}
    </>
  )
}
