// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What the documents say of what a flow speaks of: the operations it calls, and the labels of the fields of their resources.
import { useMemo, useState } from 'react'
import type { FieldDoc } from '../sdk'
import { type ResourcePage, manyOf, useCatalogue, useFieldsOf, useReadablesOf, useResources } from './catalogue'
import { spaced } from './fields'
import type { FlowApp } from './flow-names'
import { type FlowTerms, flowWords, resourcesOf } from './flow-words'

const NONE: readonly FieldDoc[] = []
const NOTHING: readonly string[] = []

/** Undefined while it is on its way, and when no definition is given. A catalogue that cannot be read leaves the names as the flow has them, and nothing out. */
export function useFlowTerms(definitions: readonly unknown[]): FlowTerms | undefined {
  const wanted = definitions.length > 0
  const catalogue = useCatalogue(wanted)
  const operationOf = useMemo(() => (id: string) => (catalogue === undefined || catalogue === 'failed' ? undefined : catalogue.operations.get(id)), [catalogue])
  const named = useMemo(() => (catalogue === undefined || catalogue === 'failed' ? NOTHING : [...new Set(definitions.flatMap((one) => resourcesOf(one, operationOf)))].filter((name) => catalogue.resources.has(name))), [catalogue, definitions, operationOf])
  const fields = useFieldsOf(named)
  return useMemo(() => {
    if (!wanted || catalogue === undefined || fields === undefined) return undefined
    const of = (name: string) => (catalogue === 'failed' ? undefined : catalogue.resources.get(name))
    return {
      one: undefined,
      oneOf: spaced,
      fieldsOf: (name) => fields.get(name) ?? NONE,
      many: (name) => manyOf(catalogue, name),
      listOf: (name) => of(name)?.path,
      at: (path) => (catalogue === 'failed' ? undefined : [...catalogue.resources].find(([, one]) => one.path === path)?.[0]),
      acts: (name) => of(name)?.actor === true,
      operationOf,
    }
  }, [catalogue, fields, operationOf, wanted])
}

export function useFlowWords(definition: unknown) {
  const terms = useFlowTerms(useMemo(() => [definition], [definition]))
  return useMemo(() => (terms === undefined ? undefined : flowWords(definition, terms)), [definition, terms])
}

/** What a flow is changed with. */
export interface FlowPages extends FlowApp {
  readonly pages: ReadonlyMap<string, ResourcePage>
  /** A page that the flow needs could not be read. */
  readonly isShort: boolean
}
/**
 * All that the page on which a flow is changed reads of the catalogue: `failed` where that cannot be read, and undefined until it is there. What was read stays while that of a
 * resource which the flow speaks of since is on its way, and so does what is drawn by it.
 */
export function useFlowPages(definition: unknown): FlowPages | 'failed' | undefined {
  const catalogue = useCatalogue()
  const terms = useFlowTerms(useMemo(() => [definition], [definition]))
  // (a list that is another object each time is the same question)
  const named = catalogue === undefined || catalogue === 'failed' ? '' : resourcesOf(definition, (id) => catalogue.operations.get(id)).filter((name) => catalogue.resources.has(name)).join(' ')
  const names = useMemo(() => (named === '' ? NOTHING : named.split(' ')), [named])
  const pages = useResources(names)
  const readables = useReadablesOf(names)
  const now = useMemo(() => (catalogue === undefined || catalogue === 'failed' || terms === undefined || pages === undefined || readables === undefined ? undefined : { catalogue, terms, pages, readables, isShort: names.some((name) => !pages.has(name) || readables.get(name) === 'failed') }), [catalogue, terms, pages, readables, names])
  const [last, setLast] = useState(now)
  if (now !== undefined && now !== last) setLast(now)
  return catalogue === 'failed' ? 'failed' : (now ?? last)
}
