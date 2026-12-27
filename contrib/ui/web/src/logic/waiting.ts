// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// How many requests for an approval wait for this person, and how many rules have a version that waits, which the menu says wherever they are. The first costs one read of the open requests in a minute, and only
// where there is one the votes on them and the records they are about: the same reads by which the page of the approvals puts them in order (`standingOf`).
import { use, useEffect, useSyncExternalStore } from 'react'
import { type Hypermedia, type Listing, type Result, link } from '../sdk'
import { type Me, MeContext } from './actors'
import { REQUESTS, VOTES, type Vote, askedOf, createOf, standingOf, voteOf } from './approvals'
import { useHypermedia } from './client'
import { textOf } from './fields'
import { namesOf } from './names'
import { labelOf, namesIn, readLabels } from './refs'
import { RULES, RULE_VERSIONS, TRAIL, pathsOf, recordsOf, waitingRules } from './rule-read'
import { runnerOf } from './run'
import { createStore, perClient } from './store'

/** The most that are counted: behind it stands that there are more. */
export const MOST_WAITING = 20
/** How many requests are read at a time, and how often: as many in all as the page of the approvals reads. */
const PAGE = 50
const PAGES = 4
const FRESH_MS = 60_000

/** The number, one more than `MOST_WAITING` when there are more than that; undefined when it cannot be read. */
async function count(hm: Hypermedia, me: Me): Promise<number | undefined> {
  let found = 0
  let next: string | undefined = `${REQUESTS}?${new URLSearchParams({ status: 'open', sort: '-created_at', limit: String(PAGE) }).toString()}`
  for (let page = 0; page < PAGES && next !== undefined && found <= MOST_WAITING; page++) {
    const read: Result<Listing> = await hm.list(next, { pages: 1 })
    if (!read.ok) return undefined
    next = read.data.more
    const open = read.data.items.map(askedOf)
    if (open.length === 0) break
    const given = await hm.list(`${VOTES}?${new URLSearchParams({ approval_request_id_in: open.map(({ id }) => id).join(','), limit: '200' }).toString()}`, { pages: 5 })
    if (!given.ok) return undefined
    if (createOf(given.data.controls) === undefined) return 0
    const votes = new Map<string, Vote[]>()
    for (const doc of given.data.items) votes.set(textOf(doc, 'approval_request_id'), [...(votes.get(textOf(doc, 'approval_request_id')) ?? []), voteOf(doc)])
    const waits = open.filter((asked) => standingOf(asked, me.id, { votes: votes.get(asked.id) ?? [], mayVote: true, isUnseen: false }) === 'forYou')
    if (waits.length === 0) continue
    // one about a record they may not read is not theirs to approve; when a list could not be read, nobody can say which those are
    const [paths, names] = [await pathsOf(hm).get(), namesOf(hm)]
    let isRead = paths.size > 0
    const fresh = await readLabels(hm, recordsOf(waits, paths, me.lists), namesIn(names.get()), new AbortController().signal, () => {
      isRead = false
    })
    if (!isRead) return undefined
    names.add(fresh)
    found += waits.filter(({ resource, record }) => record === undefined || labelOf(names.get(), paths.get(resource) ?? '', record).state !== 'unavailable').length
  }
  return Math.min(found, MOST_WAITING + 1)
}

/** Something that waits for this person, counted beside whatever page they are on. `about` is of the addresses of what changes it when it is acted on. */
const counterOf = (counted: (hm: Hypermedia, me: Me) => Promise<number | undefined>, about: RegExp) =>
  perClient((hm) => {
    const { get, set, subscribe } = createStore<number | undefined>(undefined)
    const { done } = runnerOf(hm)
    let at = -Infinity
    let last = 0
    // Here, and not where the number is drawn: on a phone nothing draws it while a person votes. What was known, or is on its way, is of before the vote.
    done.subscribe(() => {
      if (!about.test(link(done.get() ?? { _links: {} }, 'self') ?? '')) return
      at = -Infinity
      last++
      set(undefined)
    })
    return {
      get,
      subscribe,
      done,
      /** Reads it when what is known is old, or `now`. */
      ask(me: Me, now = false) {
        if (!now && Date.now() - at < FRESH_MS) return
        at = Date.now()
        const mine = ++last
        counted(hm, me).then(
          (found) => {
            if (mine === last) set(found)
          },
          () => {
            if (mine === last) set(undefined) // the service could not be reached: the page itself says so
          },
        )
      },
    }
  })

const requests = counterOf(count, /\/approval(?:_request)?s\//)
/** The rules that have a version which waits; none for whoever may not read them. */
const rules = counterOf(async (hm, me) => (me.lists.has(RULES) && me.lists.has(RULE_VERSIONS) ? (await waitingRules(hm, me.lists.has(TRAIL)))?.size : 0), /\/decision(?:_version)?s\//)

/** It is read as a page is opened, once in a minute at most, and at once on the page it is of, after something was done to it and when the person comes back to the tab. */
function useCounter(counter: typeof requests, path: string, page: string): number | undefined {
  const hm = useHypermedia()
  const me = use(MeContext)
  const waiting = counter(hm)
  useEffect(() => {
    waiting.ask(me, path === page)
  }, [waiting, me, path, page])
  useEffect(
    () =>
      waiting.done.subscribe(() => {
        waiting.ask(me) // (at once after a vote: what was known is forgotten)
      }),
    [waiting, me],
  )
  useEffect(() => {
    const back = () => {
      if (document.visibilityState === 'visible') waiting.ask(me)
    }
    document.addEventListener('visibilitychange', back)
    return () => {
      document.removeEventListener('visibilitychange', back)
    }
  }, [waiting, me])
  return useSyncExternalStore(waiting.subscribe, waiting.get)
}

/** The number of the requests that wait for this person; undefined while nobody can say. */
export const useWaiting = (path: string): number | undefined => useCounter(requests, path, REQUESTS)
/** The number of the rules that have a version which nobody has put in force yet; undefined while nobody can say. */
export const useWaitingRules = (path: string): number | undefined => useCounter(rules, path, RULES)
