// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What a page of an application is made of, where z0's own screens are not enough as they are: the same list, record, form and actions, asked for by the paths
// of the API. A path that is none of these is a mistake in the page, and it throws.
import { type ComponentProps, type ReactNode, use, useSyncExternalStore } from 'react'
import { CardActions, RecordActions as ActionsOfRecord } from './components/actions'
import { Link as AnyLink } from './components/link'
import { FieldValue } from './components/field-value'
import { t } from './i18n'
import { useHypermedia } from './logic/client'
import { fieldOf, hasMember, words } from './logic/fields'
import type { Item } from './logic/items'
import { namesOf, onesOf, titlesOf } from './logic/names'
import { PrefixContext, appPath, useLocation } from './router'
import type { Doc } from './sdk'
import { List } from './views/List'
import { Record } from './views/Record'
import { Edit, New } from './views/record-form'

function parts(path: string, what: 'list' | 'record'): { readonly plural: string; readonly id: string } {
  const found = /^\/([\w-]+)(?:\/([\w-]+))?$/.exec(path)
  const [, plural = '', id = ''] = found ?? []
  if (plural === '' || (id === '') !== (what === 'list')) throw new Error(`"${path}" is no path of a ${what}: it is ${what === 'list' ? '/orders' : '/orders/<id>'}`)
  return { plural, id }
}

/**
 * A link to a page of the app, `to="/orders/<id>"`, with no load of the page: the prefix is put before it, and a form with something typed in it asks first. It
 * is a real anchor, so it opens in a new tab as any other.
 */
export const Link: (props: Omit<ComponentProps<typeof AnyLink>, 'step' | 'onNavigate'>) => ReactNode = AnyLink

/** What the menu calls a list and one record of it, else the words of its path. */
function useWords(plural: string) {
  const hm = useHypermedia()
  return { title: titlesOf(hm).get(`/${plural}`) ?? words(plural), one: onesOf(hm).get(`/${plural}`) ?? t('form.one') }
}

/** The path of the page these parts stand on. */
function usePage(): string {
  const prefix = use(PrefixContext)
  return appPath(useLocation().split('?', 1)[0] ?? '', prefix) ?? '/'
}

/**
 * The list of a resource, `list="/orders"`, with its search, filters, order, columns and the actions of each row. What it shows is in the address of the page, so
 * a page has one at most.
 */
export function RecordList({ list }: { list: string }) {
  const { plural } = parts(list, 'list')
  return <List key={plural} plural={plural} {...useWords(plural)} at={usePage()} />
}

/** One record, `record="/orders/<id>"`: its actions, its fields and the lists it leads to. */
export function RecordDetails({ record }: { record: string }) {
  const { plural, id } = parts(record, 'record')
  return <Record key={record} plural={plural} id={id} title={useWords(plural).title} level={2} />
}

export type RecordFormProps = ({ list: string; record?: never } | { record: string; list?: never }) & {
  /** It was saved: the record as it is now, when the answer said it. The form then begins anew. Without this the person is led to the record. */
  onDone?: (now: Doc | undefined) => void
  /** The person puts it away. Without this they are led back to where they came from. */
  onAway?: () => void
}

/**
 * The form of a new record of `list="/orders"`, or of the edit of `record="/orders/<id>"`. What is typed is kept while the person signs in again, one send makes
 * one record, and what somebody else has changed meanwhile is shown beside it. A page has one form at a time.
 */
export function RecordForm({ list, record, onDone, onAway }: RecordFormProps) {
  const { plural, id } = record === undefined ? parts(list, 'list') : parts(record, 'record')
  const { title, one } = useWords(plural)
  const within = { at: usePage(), onDone, onAway }
  return id === '' ? <New key={plural} plural={plural} title={title} one={one} within={within} /> : <Edit key={id} plural={plural} id={id} title={title} within={within} />
}

/** What this person may do to a record now, as its document offers it. `card`: in the small place a record has among others, the first as a button and the rest in a menu. */
export function RecordActions({ item, card = false }: { item: Item; card?: boolean }) {
  return card ? <CardActions target={item} name={item.name} path={item.path} /> : <ActionsOfRecord target={item} bar={false} />
}

/**
 * The value of a field of a record, as z0 draws it: a day in the language of the person, a word of a closed list as a badge, another record by its name, which is
 * a link to it. Nothing when there is none, or this person may not see it. The item is one of `useList` or `useRecord`, which read the names.
 */
export function RecordValue({ item, field }: { item: Item; field: string }) {
  const names = namesOf(useHypermedia())
  const labels = useSyncExternalStore(names.subscribe, names.get)
  return hasMember(item.doc, field) ? <FieldValue field={fieldOf(item.fields, field)} doc={item.doc} labels={labels} /> : null
}
