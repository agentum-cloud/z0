// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { useEffect, useState } from 'react'
import { t } from '../i18n'
import { useLater } from '../lib/use-later'
import { useHypermedia } from '../logic/client'
import { idOf, isBlank, nameText, recordName } from '../logic/fields'
import { unreachable } from '../logic/load'
import { namesOf } from '../logic/names'
import type { Hypermedia, Listing, Problem, RefOptions, Result } from '../sdk'
import { type Option, OptionList } from './option-list'
import { ProblemPanel } from './problem'

interface Found {
  /** The text these records were asked for. */
  readonly text: string
  readonly options: readonly Option[]
  /** The link of the next page of them. */
  readonly next?: string | undefined
  readonly problem?: Problem
}

/** The choices of one page. Their names go to the memory of the page, so that the chip of the filter has the name of what is chosen here at once. */
function choicesOf(hm: Hypermedia, href: string, text: string, result: Result<Listing> | undefined): Found {
  if (result?.ok !== true) return { text, options: [], problem: result?.problem ?? unreachable() }
  const { items, fields, more } = result.data
  const records = items.flatMap((item) => {
    const id = idOf(item)
    return id === undefined ? [] : [{ id, item }]
  })
  namesOf(hm).add(new Map([[href, new Map(records.map(({ id, item }) => [id, nameText(fields, item)]))]]))
  const options = records.map(({ id, item }) => {
    const { text: name, short } = recordName(fields, item)
    return { value: id, label: short === undefined ? name : `${name} ${short}` }
  })
  return { text, options, next: more }
}

/** The choices with those of the next page after them. A page that brings none that is new is a loop of the service, and ends the paging. */
function join(before: Found, page: Found): Found {
  if (page.problem !== undefined) return { ...before, problem: page.problem }
  const known = new Set(before.options.map((option) => option.value))
  const fresh = page.options.filter((option) => !known.has(option.value))
  return { text: before.text, options: [...before.options, ...fresh], next: fresh.length === 0 ? undefined : page.next }
}

interface RefListProps {
  /** What the field is called. */
  label: string
  /** Where the choices are. */
  from: RefOptions
  chosen: readonly string[]
  onChoose: (chosen: readonly string[]) => void
  /** The name of a record that is chosen already. */
  nameOf: (id: string) => string
}

/** The records a Ref may name, found by the first letters of their name on the server when it offers that, and a page at a time either way. */
export function RefList({ label, from, chosen, onChoose, nameOf }: RefListProps) {
  const hm = useHypermedia()
  const later = useLater()
  const [text, setText] = useState('')
  const [asked, setAsked] = useState('')
  const [found, setFound] = useState<Found>()
  const [paging, setPaging] = useState(false)
  const [pinned] = useState(chosen)
  const { href, search } = from

  useEffect(() => {
    const control = new AbortController()
    const settle = (result?: Result<Listing>) => {
      if (!control.signal.aborted) setFound(choicesOf(hm, href, asked, result))
    }
    const query = search === undefined || asked === '' ? '' : `?${new URLSearchParams({ [search]: asked }).toString()}`
    // `async`: an href the SDK refuses rejects, and does not throw in the effect
    const read = async () => hm.list(href + query, { pages: 1, signal: control.signal })
    read().then(settle, () => {
      settle()
    })
    return () => {
      control.abort()
    }
  }, [hm, href, search, asked])

  async function loadMore() {
    const next = found?.next
    if (next === undefined || paging) return
    setPaging(true)
    const page = choicesOf(hm, href, asked, await hm.list(next, { pages: 1 }).catch(() => undefined))
    setFound((now) => (now?.next === next ? join(now, page) : now)) // another text was typed meanwhile: this page is not of its list
    setPaging(false)
  }

  const wanted = (typed: string) => (isBlank(typed) ? '' : typed)
  const type = (typed: string) => {
    setText(typed)
    later(() => {
      setAsked(wanted(typed))
    }, typed === '')
  }
  const busy = found?.text !== wanted(text) // from the first letter on, not from the moment it is asked for
  return (
    <>
      <OptionList
        label={label}
        placeholder={t(search === undefined ? 'filter.find-shown' : 'filter.find')}
        options={found?.options ?? []}
        chosen={chosen}
        onChoose={onChoose}
        empty={t(found?.problem === undefined ? 'filter.none-found' : 'filter.none-read')}
        pinned={asked === '' ? pinned.map((id) => ({ value: id, label: nameOf(id) })) : []}
        search={search === undefined ? undefined : { text, onType: type }}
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
