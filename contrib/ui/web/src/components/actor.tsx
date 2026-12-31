// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Who did or may do something, and which record, by name. A screen says once which ids it speaks of, and the names of all of them are read together.
import { Fragment, type ReactNode, createContext, use } from 'react'
import { t } from '../i18n'
import { cn } from '../lib/cn'
import { type Names, isAgent, isOfAService, makerOf, throughOf, useNames, who } from '../logic/actors'
import type { IdPart } from '../logic/words'
import type { Doc } from '../sdk'
import { useComing } from './coming'

const NamesContext = createContext<Names>(() => ({ state: 'pending', text: t('actor.pending'), start: t('actor.pending') }))

/** The names a part of the screen says its ids by. */
export const Named = ({ by, children }: { by: Names; children: ReactNode }) => <NamesContext value={by}>{children}</NamesContext>

export function Actors({ ids, children }: { ids: readonly IdPart[]; children: ReactNode }) {
  const names = useNames(ids)
  useComing(ids.some((id) => names(id).state === 'pending'))
  return <Named by={names}>{children}</Named>
}

/** What an id is called here, for a sentence that hangs on it. */
export const useNamed = (): Names => use(NamesContext)

/** What an id is called. `start` begins a sentence. */
export function Id({ part, start = false }: { part: IdPart; start?: boolean }) {
  const called = use(NamesContext)(part)
  return <bdi className={cn('wrap-anywhere', called.isName === true && 'font-medium')}>{start ? called.start : called.text}</bdi>
}

/**
 * What whoever did something acted through, behind their name, where nothing tells an agent from another program: none is called one. Before a flow stands whoever
 * began it, and before them what they acted through: "begun by Kim, through Helper". `flow`: what is not to be seen in the chain may be a flow, so nobody
 * behind it is said to be what it was done through.
 */
export function Chain({ by, through, flow = false }: { by: IdPart; through: readonly string[]; flow?: boolean }) {
  const names = use(NamesContext)
  const chain = [by, ...[...through].reverse().map(who)]
  return chain.slice(1).map((part, i) => {
    const before = names(chain[i] ?? by)
    const isSeen = names(part).state === 'known'
    const unsure = flow && before.state === 'unseen'
    if (unsure && i > 0 && !isSeen) return null // (somebody's program, or whoever began the flow: that they are there is said already)
    return (
      <Fragment key={part.text}>
        {', '}
        {before.isFlow === true || unsure ? (
          <>
            {t('actor.begun')} <Id part={part} />
          </>
        ) : isSeen ? (
          <>
            {t('actor.through-bare')} <Id part={part} />
          </>
        ) : (
          t('actor.through-program')
        )}
      </Fragment>
    )
  })
}

/** Whoever made a record, and what they did it through, or that they are an AI: "Kim, through the agent Helper". `always`: one of this kind is always somebody's. */
export function Maker({ of, start = false, always = false }: { of: Doc; start?: boolean; always?: boolean }) {
  const names = use(NamesContext)
  const [by, through, service] = [makerOf(of, always), throughOf(of), isOfAService(of)]
  if (!isAgent(of))
    return (
      <>
        {service && names(by).state === 'unseen' ? t(start ? 'actor.unseen-thing-start' : 'actor.unseen-thing') : <Id part={by} start={start} />}
        <Chain by={by} through={through} flow={service} />
      </>
    )
  return (
    <>
      <Id part={by} start={start} />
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
      {through.length === 0 && `, ${t('actor.an-ai')}`}
    </>
  )
}
