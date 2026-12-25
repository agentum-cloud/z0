// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Who did or may do something, by name. A screen says once which ids it speaks of, and the names of all of them are read together.
import { type ReactNode, createContext, use } from 'react'
import { t } from '../i18n'
import { type Actor, useActors } from '../logic/actors'

const ActorsContext = createContext<(id: string) => Actor>(() => ({ state: 'unavailable' }))

export function Actors({ ids, children }: { ids: ReadonlySet<string>; children: ReactNode }) {
  return <ActorsContext value={useActors(ids)}>{children}</ActorsContext>
}

/** The name of whoever has this id: "you", their name, the flow of that name, or that they are somebody this person may not see. Never the id. `start` begins a sentence. */
export function Who({ id, start = false }: { id: string; start?: boolean }) {
  const actor = use(ActorsContext)(id)
  if (id === '') return t(start ? 'actor.app-start' : 'actor.app')
  switch (actor.state) {
    case 'me':
      return t(start ? 'actor.me-start' : 'actor.me')
    case 'pending':
      return t('actor.pending')
    case 'known':
      return <bdi className="font-medium">{actor.to?.startsWith('/flows/') === true ? t(start ? 'actor.flow-start' : 'actor.flow', { name: actor.text }) : actor.text}</bdi>
    case 'unavailable':
      return t(start ? 'actor.unseen-start' : 'actor.unseen')
  }
}
