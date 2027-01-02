// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What the service says of itself (`/catalogue.json`, docs/schema.md): its resources and what can be done with each. A record that speaks of an operation or of
// a resource by its name (a request for an approval, a rule) is put in words with it. It is read once in a visit, when a screen first needs it.
import { useEffect, useMemo, useSyncExternalStore } from 'react'
import type { FieldDoc, Hypermedia } from '../sdk'
import { useHypermedia } from './client'
import { spaced } from './fields'
import { createStore, perClient } from './store'

/** What a rule may let somebody do to a record. */
export interface Ruled {
  readonly has: ReadonlySet<string>
  readonly steps: readonly { name: string }[]
  readonly parts: readonly string[]
  /** The fields that a line may give or keep back: all that some answer shows, but the stamps that every answer has. */
  readonly fields: readonly string[]
}

/** One thing that can be done, by the `operation` a request names. */
export interface Operation {
  readonly id: string
  readonly name: string
  readonly resource: string
  readonly path: string
  /** Its form, and what else is said of it: in the page of its resource alone. */
  readonly fields: readonly FieldDoc[]
  readonly scope?: string
  readonly comment?: string
  /** The names of the fields it takes, which the page of all resources has too. */
  readonly takes: readonly string[]
  /** What it does to a record, as the service names it: `get`, `patch`. */
  readonly op?: string
  /** What a flow may do with it, by the check that the save of one makes: `start` from it, call it in a `step`. */
  readonly flow: readonly string[]
  /** Of an action: the field it changes, and what to. */
  readonly sets?: string
  readonly to?: string
  /** The values of it that the action begins from; none where that is any. */
  readonly from?: readonly string[]
}

interface ResourceInfo {
  /** The path of its list: `/orders`. */
  readonly path: string
  /** Its records act: their ids are those of `created_by` and of the authors of a request. */
  readonly actor: boolean
}

export interface Catalogue {
  readonly resources: ReadonlyMap<string, ResourceInfo>
  readonly operations: ReadonlyMap<string, Operation>
  /** Of the page of one resource: what a rule of it can speak of. */
  readonly ruled: Ruled
}

/** What is said of one resource, with the forms of its operations. */
export interface ResourcePage {
  readonly fields: readonly FieldDoc[]
  readonly operations: Catalogue['operations']
  readonly ruled: Ruled
}

/** What has been read: absent while it is on its way, `failed` when it could not be read. */
type Read<T> = T | 'failed' | undefined

const isObject = (value: unknown): value is Readonly<Record<string, unknown>> => typeof value === 'object' && value !== null && !Array.isArray(value)
const listOf = (value: unknown, name: string): readonly Readonly<Record<string, unknown>>[] => (isObject(value) && Array.isArray(value[name]) ? value[name].filter(isObject) : [])
const text = (value: unknown): string => (typeof value === 'string' ? value : '')
const textsIn = (value: unknown): readonly string[] => (Array.isArray(value) ? value.filter((one) => typeof one === 'string') : [])
/** An entry of the forms of the catalogue, which is one of `_fields` (docs/hypermedia.md section 5); one with no name and no type is none. */
const fieldsIn = (row: unknown): readonly FieldDoc[] => (isObject(row) && Array.isArray(row['fields']) ? (row['fields'] as unknown[]) : []).filter((value): value is FieldDoc => isObject(value) && typeof value['name'] === 'string' && typeof value['type'] === 'string')

function operationOf(row: Readonly<Record<string, unknown>>): Operation {
  const [comment, sets, to] = [text(row['description']), text(row['sets']), text(row['to'])]
  return {
    id: text(row['id']),
    ...(text(row['scope']) === '' ? {} : { scope: text(row['scope']) }),
    name: text(row['name']),
    resource: text(row['resource']),
    path: text(row['path']),
    ...(text(row['op']) === '' ? {} : { op: text(row['op']) }),
    fields: fieldsIn(row),
    takes: textsIn(row['input']),
    flow: textsIn(row['flow']),
    ...(comment === '' ? {} : { comment }),
    ...(sets === '' ? {} : { sets }),
    ...(to === '' ? {} : { to }),
    ...(Array.isArray(row['from']) && row['from'].length > 0 ? { from: row['from'].filter((one) => typeof one === 'string') } : {}),
  }
}

/** What every answer shows of a record, whatever a line gives. */
const ALWAYS: ReadonlySet<string> = new Set(['id', 'version', 'created_at', 'updated_at', 'created_kind', 'created_via'])

/** The names a condition may have, and those of the forms, where a file is and no secret. (The kind of what only a count reads, who wrote a record, is a list.) */
function maskedIn(page: unknown, operations: readonly Operation[]): readonly string[] {
  const read = listOf(listOf(page, 'resources')[0], 'fields').filter((field) => !text(field['kind']).startsWith('[]')).map((field) => text(field['name']))
  const typed = operations.filter(({ name }) => name === 'create' || name === 'update' || name === 'patch').flatMap(({ fields }) => fields.filter(({ writeOnly }) => writeOnly !== true).map(({ name }) => name))
  const all = new Set([...read, ...typed].filter((name) => !ALWAYS.has(name)))
  return [...[...all].filter((name) => !MAKERS.includes(name)), ...MAKERS]
}
const MAKERS = ['created_by', 'updated_by']

export function catalogueOf(page: unknown): Catalogue {
  const operations = listOf(page, 'operations').map(operationOf)
  const lists = new Map(operations.filter(({ name }) => name === 'list').map(({ resource, path }) => [resource, path]))
  return {
    resources: new Map(listOf(page, 'resources').flatMap((row) => {
      const path = lists.get(text(row['name']))
      return path === undefined ? [] : [[text(row['name']), { path, actor: row['actor'] === true }] as const]
    })),
    operations: new Map(operations.map((one) => [one.id, one])),
    ruled: {
      has: new Set(operations.map(({ name }) => name)),
      steps: listOf(page, 'operations').filter((one) => one['op'] === 'patch' && one['effect'] !== 'read' && one['name'] !== 'patch').map((one) => ({name: text(one['name'])})),
      parts: listOf(listOf(page, 'resources')[0], 'fields').map((field) => text(field['part'])).filter(Boolean),
      fields: maskedIn(page, operations),
    },
  }
}

/** The pages of the catalogue that were asked for, by a name. */
const askedOnce = <T>(queryOf: (name: string) => string, read: (page: unknown) => T) =>
  perClient((hm: Hypermedia) => {
    const store = createStore<ReadonlyMap<string, Read<T>>>(new Map())
    const put = (name: string, page: Read<T>) => {
      store.set(new Map(store.get()).set(name, page))
    }
    const load = (name: string) => {
      put(name, undefined)
      void hm
        .json(`/catalogue.json?${queryOf(name)}`)
        .then((page) => {
          put(name, page.ok ? read(page.data) : 'failed')
        })
        .catch(() => {
          put(name, 'failed')
        })
    }
    return {
      ...store,
      ask(name: string) {
        if (!store.get().has(name)) load(name)
      },
      /** What could not be read is asked for once more, by a press and never by itself. */
      again() {
        for (const [name, page] of store.get()) if (page === 'failed') load(name)
      },
    }
  })

/** That of all resources by the empty name, that of one with its forms by its own. */
const pagesOf = askedOnce((name) => (name === '' ? 'view=compact' : new URLSearchParams({ resource: name }).toString()), catalogueOf)

/** What a line of a rule may read of the record or of whoever asks (docs/policy-reference.md, "Changing a table"). */
export interface Readable {
  readonly name: string
  readonly kind: string
  /** Of a field: read as it is, as it was before the change and as it will be. */
  readonly places: readonly string[]
  readonly among?: readonly string[]
  readonly empty: boolean
  readonly cmps: readonly string[]
  /** More comparisons in one place, and the actions whose lines cannot read it there. */
  readonly also: Readonly<Record<string, readonly string[]>>
  readonly refused: Readonly<Record<string, readonly string[]>>
}
const byPlace = (value: unknown): Readonly<Record<string, readonly string[]>> => (isObject(value) ? Object.fromEntries(Object.entries(value).map(([place, texts]) => [place, textsIn(texts)])) : {})
export const readablesOf = (page: unknown): readonly Readable[] =>
  listOf(page, 'names').map((row) => ({ name: text(row['name']), kind: text(row['kind']), places: textsIn(row['places']), ...(Array.isArray(row['enum']) ? { among: textsIn(row['enum']) } : {}), empty: row['empty'] === true, cmps: textsIn(row['cmps']), also: byPlace(row['also']), refused: byPlace(row['refused']) }))
const readablesFor = askedOnce((name) => new URLSearchParams({ view: 'rule', resource: name }).toString(), readablesOf)

function usePage<T>(pagesFor: ReturnType<typeof askedOnce<T>>, name: string | undefined): Read<T> {
  const pages = pagesFor(useHypermedia())
  useEffect(() => {
    if (name !== undefined) pages.ask(name)
  }, [pages, name])
  const all = useSyncExternalStore(pages.subscribe, pages.get)
  return name === undefined ? undefined : all.get(name)
}

/** Every resource and operation of the service, with no form; undefined until it is there. With `wanted` false it is not asked for. */
export const useCatalogue = (wanted = true): Read<Catalogue> => usePage(pagesOf, wanted ? '' : undefined)

/** Asks once more for the pages of the resources and the operations that could not be read. */
export function useAskAgain(): () => void {
  const hm = useHypermedia()
  return () => { pagesOf(hm).again(); readablesFor(hm).again() }
}

/** What the lines of the rule of a resource may read; undefined until it is there, and for a table that rules none. */
export const useReadables = (resource: string | undefined): Read<readonly Readable[]> => usePage(readablesFor, resource)

/** The fields of a resource, each once, as the form of a new record or of an edit has it, before what an action takes. */
export function fieldsOf(page: Catalogue): readonly FieldDoc[] {
  const forms = [...page.operations.values()].toSorted((a, b) => Number(b.name === 'create') - Number(a.name === 'create'))
  return [...new Map(forms.toReversed().flatMap((one) => one.fields.map((field) => [field.name, field] as const))).values()]
}

/** The pages of these resources, as they were read; undefined until each of them was. */
function useAll<T>(pagesFor: ReturnType<typeof askedOnce<T>>, names: readonly string[]): ReadonlyMap<string, T | 'failed'> | undefined {
  const pages = pagesFor(useHypermedia())
  useEffect(() => {
    for (const name of names) pages.ask(name)
  }, [pages, names])
  const all = useSyncExternalStore(pages.subscribe, pages.get)
  return useMemo(() => {
    const read = names.flatMap((name) => {
      const page = all.get(name)
      return page === undefined ? [] : [[name, page] as const]
    })
    return read.length < names.length ? undefined : new Map(read)
  }, [names, all])
}

const usePages = (names: readonly string[]): ReadonlyMap<string, Catalogue | 'failed'> | undefined => useAll(pagesOf, names)
/** What the lines of the rules of these resources may read; undefined until all of it is there. */
export const useReadablesOf = (names: readonly string[]): ReadonlyMap<string, readonly Readable[] | 'failed'> | undefined => useAll(readablesFor, names)

/** A page that could not be read is absent. */
export function useResources(names: readonly string[]): ReadonlyMap<string, ResourcePage> | undefined {
  const pages = usePages(names)
  return useMemo(() => pages === undefined ? undefined : new Map([...pages].flatMap(([name, page]) =>
    page === 'failed' ? [] : [[name, { fields: fieldsOf(page), operations: page.operations, ruled: page.ruled }] as const],
  )), [pages])
}

/** What is said of one resource. */
export function useResource(name: string | undefined): Read<ResourcePage> {
  const pages = useResources(useMemo(() => (name === undefined ? [] : [name]), [name]))
  return name === undefined || pages === undefined ? undefined : (pages.get(name) ?? 'failed')
}

/** The fields of each of these resources; undefined until all of them have been read. One that could not be read has none. */
export function useFieldsOf(names: readonly string[]): ReadonlyMap<string, readonly FieldDoc[]> | undefined {
  const pages = usePages(names)
  return useMemo(
    () =>
      pages === undefined
        ? undefined
        : new Map(
            names.map((name) => {
              const page = pages.get(name)
              return [name, page === undefined || page === 'failed' ? [] : fieldsOf(page)] as const
            }),
          ),
    [names, pages],
  )
}

/** The resources whose records name another, by an edge: those that may be a list of people, or a part. (The name of an edge ends so, and a few other names do.) */
export const namingOthers = (catalogue: Catalogue): ReadonlySet<string> => new Set([...catalogue.operations.values()].filter(({ takes }) => takes.some((name) => name.endsWith('_id'))).map(({ resource }) => resource))

/** What the records of a resource are called together: "purchase orders". Its name, while the catalogue is not there. */
export function manyOf(catalogue: Read<Catalogue>, resource: string): string {
  const path = catalogue === undefined || catalogue === 'failed' ? undefined : catalogue.resources.get(resource)?.path
  return spaced(path === undefined ? resource : path.slice(1))
}
