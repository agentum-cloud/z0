// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What the service says of itself (`/catalogue.json`, docs/schema.md): its resources and what can be done with each. A record that speaks of an operation or of
// a resource by its name (a request for an approval, a rule) is put in words with it. It is read once in a visit, when a screen first needs it.
import { useEffect, useMemo, useSyncExternalStore } from 'react'
import type { FieldDoc, Hypermedia } from '../sdk'
import { useHypermedia } from './client'
import { spaced } from './fields'
import { createStore, perClient } from './store'
import { type Ruled, joined, ruledOf } from './templates'

/** One thing that can be done, by the `operation` a request names. */
export interface Operation {
  readonly id: string
  readonly name: string
  readonly resource: string
  readonly path: string
  /** Its form, and what else is said of it: in the page of its resource alone. */
  readonly fields: readonly FieldDoc[]
  readonly comment?: string
  /** The names of the fields it takes, which the page of all resources has too. */
  readonly takes: readonly string[]
  /** Of an action: the field it changes, and what to. */
  readonly sets?: string
  readonly to?: string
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
/** An entry of the forms of the catalogue, which is one of `_fields` (docs/hypermedia.md section 5); one with no name and no type is none. */
const fieldsIn = (row: unknown): readonly FieldDoc[] => (isObject(row) && Array.isArray(row['fields']) ? (row['fields'] as unknown[]) : []).filter((value): value is FieldDoc => isObject(value) && typeof value['name'] === 'string' && typeof value['type'] === 'string')

function operationOf(row: Readonly<Record<string, unknown>>): Operation {
  const [comment, sets, to] = [text(row['description']), text(row['sets']), text(row['to'])]
  return {
    id: text(row['id']),
    name: text(row['name']),
    resource: text(row['resource']),
    path: text(row['path']),
    fields: fieldsIn(row),
    takes: Array.isArray(row['input']) ? row['input'].filter((name) => typeof name === 'string') : [],
    ...(comment === '' ? {} : { comment }),
    ...(sets === '' ? {} : { sets }),
    ...(to === '' ? {} : { to }),
  }
}

function catalogueOf(page: unknown): Catalogue {
  const operations = listOf(page, 'operations').map(operationOf)
  const lists = new Map(operations.filter(({ name }) => name === 'list').map(({ resource, path }) => [resource, path]))
  return {
    resources: new Map(listOf(page, 'resources').flatMap((row) => {
      const path = lists.get(text(row['name']))
      return path === undefined ? [] : [[text(row['name']), { path, actor: row['actor'] === true }] as const]
    })),
    operations: new Map(operations.map((one) => [one.id, one])),
    ruled: ruledOf(page),
  }
}

/** The pages of the catalogue that were asked for: that of all resources by the empty name, that of one with its forms by its own. */
const pagesOf = perClient((hm: Hypermedia) => {
  const store = createStore<ReadonlyMap<string, Read<Catalogue>>>(new Map())
  const put = (name: string, page: Read<Catalogue>) => {
    store.set(new Map(store.get()).set(name, page))
  }
  return {
    ...store,
    ask(name: string) {
      if (store.get().has(name)) return
      put(name, undefined)
      void hm
        .json(`/catalogue.json?${name === '' ? 'view=compact' : new URLSearchParams({ resource: name }).toString()}`)
        .then((page) => {
          put(name, page.ok ? catalogueOf(page.data) : 'failed')
        })
        .catch(() => {
          put(name, 'failed')
        })
    },
  }
})

function usePage(name: string | undefined): Read<Catalogue> {
  const pages = pagesOf(useHypermedia())
  useEffect(() => {
    if (name !== undefined) pages.ask(name)
  }, [pages, name])
  const all = useSyncExternalStore(pages.subscribe, pages.get)
  return name === undefined ? undefined : all.get(name)
}

/** Every resource and operation of the service, with no form; undefined until it is there. With `wanted` false it is not asked for. */
export const useCatalogue = (wanted = true): Read<Catalogue> => usePage(wanted ? '' : undefined)

/** The fields of a resource, each once, as the form of a new record or of an edit has it, before what an action takes. */
function fieldsOf(page: Catalogue): readonly FieldDoc[] {
  const forms = [...page.operations.values()].toSorted((a, b) => Number(b.name === 'create') - Number(a.name === 'create'))
  return [...new Map(forms.toReversed().flatMap((one) => one.fields.map((field) => [field.name, field] as const))).values()]
}

/** The pages of these resources, as they were read; undefined until each of them was. */
function usePages(names: readonly string[]): ReadonlyMap<string, Catalogue | 'failed'> | undefined {
  const pages = pagesOf(useHypermedia())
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

/**
 * What is said of each of these resources; undefined until all of them have been read, with those that one of them is a part of, for a rule of a part asks about its
 * whole. One that could not be read is not there, nor one whose whole could not.
 */
export function useResources(names: readonly string[]): ReadonlyMap<string, ResourcePage> | undefined {
  const pages = usePages(names)
  const wholes = usePages(useMemo(() => [...new Set([...(pages?.values() ?? [])].flatMap((page) => (page === 'failed' ? [] : page.ruled.wholes.map(({ resource }) => resource))))], [pages]))
  return useMemo(() => {
    if (pages === undefined || wholes === undefined) return undefined
    const wholeOf = (name: string) => {
      const page = wholes.get(name)
      return page === 'failed' ? undefined : page?.ruled
    }
    return new Map(
      [...pages].flatMap(([name, page]) =>
        page === 'failed' || page.ruled.wholes.some(({ resource }) => wholeOf(resource) === undefined) ? [] : [[name, { fields: fieldsOf(page), operations: page.operations, ruled: joined(page.ruled, wholeOf) }] as const],
      ),
    )
  }, [pages, wholes])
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
