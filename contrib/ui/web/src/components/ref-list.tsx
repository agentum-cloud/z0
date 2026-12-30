// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { useEffect, useState } from 'react'
import { t } from '../i18n'
import { useLater } from '../lib/use-later'
import { useHypermedia } from '../logic/client'
import { idOf, isBlank, textOfName, titleField } from '../logic/fields'
import { displayProblem, unreachable } from '../logic/load'
import { nameOfReference, namesOf } from '../logic/names'
import { wayOut } from '../logic/problem'
import type { Hypermedia, Listing, Problem, RefOptions, Result } from '../sdk'
import { type Option, OptionList } from './option-list'
import { ProblemPanel } from './problem'

interface Found {
  /** What the list was asked for them, and which time it was. */
  readonly query?: string
  readonly turn?: number
  readonly options: readonly Option[]
  /** The parameter that finds one by a part of its name, as the list itself says it. */
  readonly search?: string | undefined
  /** The link of the next page of them. */
  readonly next?: string | undefined
  readonly problem?: Problem
}

/** The parameter of a list that finds a record by a part of the field that names it, when there is one for this person. */
function searchOf({ fields, controls }: Listing): string | undefined {
  const title = titleField(fields)
  return controls['search']?.fields?.map(({ name }) => name).find((name) => name === `${title?.name ?? ''}_contains`)
}

/** The choices of one page. Their names go to the memory of the page, so that the chip of the filter has the name of what is chosen here at once. */
function choicesOf(hm: Hypermedia, href: string, result: Result<Listing> | undefined): Found {
  if (result?.ok !== true) return { options: [], problem: result === undefined ? unreachable() : displayProblem(result) }
  const { items, fields, more } = result.data
  const records = items.flatMap((item) => {
    const id = idOf(item)
    const name = nameOfReference(hm, fields, item, href.split('?')[0])
    return id === undefined ? [] : [{ id, label: name === undefined ? undefined : textOfName(name) }]
  })
  namesOf(hm).add(new Map([[href, new Map(records.map(({ id, label }) => [id, label]))]]))
  const options = records.map(({ id, label }) => ({ value: id, label: label ?? t('ref.unavailable') }))
  return { options, search: searchOf(result.data), next: more }
}

/** The choices with those of the next page after them. A page that brings none that is new is a loop of the service, and ends the paging. */
function join(before: Found, page: Found): Found {
  if (page.problem !== undefined) return { ...before, problem: page.problem }
  const known = new Set(before.options.map((option) => option.value))
  const fresh = page.options.filter((option) => !known.has(option.value))
  return { ...before, options: [...before.options, ...fresh], next: fresh.length === 0 ? undefined : page.next }
}

interface RefListProps {
  /** What the field is called. */
  label: string
  /** Where the choices are. A filter says too how one is found by its name; a field of a form does not, and then the list of the choices says it itself. */
  from: RefOptions
  /** What was typed already. */
  typed?: string
  chosen: readonly string[]
  onChoose: (chosen: readonly string[]) => void
  /** One is chosen, and not any number. */
  one?: boolean
  /** The name of a record that is chosen already. */
  nameOf: (id: string) => string
}

/** The records a Ref may name, found by any part of their name on the server when it offers that, and a page at a time either way. */
export function RefList({ label, from, typed = '', chosen, onChoose, one, nameOf }: RefListProps) {
  const hm = useHypermedia()
  const later = useLater()
  const [text, setText] = useState(typed)
  const [asked, setAsked] = useState(typed)
  const [found, setFound] = useState<Found>()
  const [paging, setPaging] = useState(false)
  const [pinned] = useState(chosen)
  const [own, setOwn] = useState<string>()
  const [again, setAgain] = useState(0)
  const { href } = from
  const search = from.search ?? own
  const query = search === undefined || asked === '' ? '' : `?${new URLSearchParams({ [search]: asked }).toString()}`

  useEffect(() => {
    const control = new AbortController()
    const settle = (result?: Result<Listing>) => {
      if (control.signal.aborted) return
      const next = choicesOf(hm, href, result)
      setOwn((before) => before ?? next.search)
      setFound({ ...next, query, turn: again })
    }
    // `async`: an href the SDK refuses rejects, and does not throw in the effect
    const read = async () => hm.list(href + query, { pages: 1, signal: control.signal })
    read().then(settle, () => {
      settle()
    })
    return () => {
      control.abort()
    }
  }, [hm, href, query, again])

  async function loadMore() {
    const next = found?.next
    if (next === undefined || paging) return
    setPaging(true)
    const page = choicesOf(hm, href, await hm.list(next, { pages: 1 }).catch(() => undefined))
    setFound((now) => (now?.next === next ? join(now, page) : now)) // another text was typed meanwhile: this page is not of its list
    setPaging(false)
  }

  const wanted = (words: string) => (isBlank(words) ? '' : words)
  /** It failed, and may not fail again: what is typed next asks once more. */
  const passing = found?.problem !== undefined && wayOut(found.problem) === 'again'
  const type = (next: string) => {
    setText(next)
    later(() => {
      setAsked(wanted(next))
      if (passing) setAgain((n) => n + 1)
    }, next === '')
  }
  const finds = search !== undefined || found === undefined || passing // before the first answer nobody knows, and what is typed is kept
  const busy = finds && (asked !== wanted(text) || found?.query !== query || found.turn !== again) // from the first letter on, not from the moment it is asked for
  return (
    <>
      <OptionList
        label={label}
        placeholder={t(finds ? 'filter.find' : 'filter.find-shown')}
        options={found?.options ?? []}
        chosen={chosen}
        onChoose={onChoose}
        one={one}
        empty={t(found?.problem === undefined ? 'filter.none-found' : 'filter.none-read')}
        pinned={asked === '' ? pinned.map((id) => ({ value: id, label: nameOf(id) })) : []}
        search={finds ? { text, onType: type } : undefined}
        busy={busy}
        more={found?.next === undefined ? undefined : { busy: paging, onMore: () => void loadMore() }}
      />
      {found === undefined && <output className="block px-3 pb-3 text-sm text-muted-foreground">{t('list.loading')}</output>}
      {found?.problem !== undefined && (
        <div className="p-2">
          <ProblemPanel problem={found.problem} />
        </div>
      )}
    </>
  )
}
