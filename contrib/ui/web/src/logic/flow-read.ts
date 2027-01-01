// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What the documents say of what a flow speaks of: the operations it calls, and the labels of the fields of their resources.
import { useMemo } from 'react'
import type { FieldDoc } from '../sdk'
import { manyOf, useCatalogue, useFieldsOf } from './catalogue'
import { spaced } from './fields'
import { type FlowTerms, resourcesOf } from './flow-words'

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
