// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The lists a record leads to: the orders of a customer. The document names each in `_links`, with the filter that makes it the list of this record
// (docs/hypermedia.md section 3.2), and nothing here guesses one.
import type { Doc } from '../sdk'
import { words } from './fields'
import { queryOf } from './search'

interface Related {
  readonly label: string
  /** The path in the app: the list, with its filter. */
  readonly to: string
}

/** A link with a query is a list; `self`, `collection` and the record a Ref names have none. The list is the last segment of its path, whatever root the service put in front. */
export function relatedOf(doc: Doc): readonly Related[] {
  return Object.entries(doc._links).flatMap(([rel, one]) => {
    if ('length' in one || queryOf(one.href) === '') return []
    const [path = ''] = one.href.split('?', 1)
    return [{ label: words(rel), to: `${path.slice(path.lastIndexOf('/'))}?${queryOf(one.href)}` }]
  })
}
