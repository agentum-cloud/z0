// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { useHypermedia } from '../logic/client'
import { member } from '../logic/fields'
import { type Labels, toneOf } from '../logic/names'
import { labelOf, pathOf, refOf } from '../logic/refs'
import type { Doc, FieldDoc } from '../sdk'
import { RefName } from './ref-name'
import { Value } from './value'

/** The value a record has in a field, in full: the name of the record a Ref points at, which is a link to it, or the value itself. */
export function FieldValue({ field, doc, labels }: { field: FieldDoc; doc: Doc; labels: Labels }) {
  const hm = useHypermedia()
  const ref = refOf(field, doc)
  return ref === undefined ? <Value field={field} value={member(doc, field.name)} tone={toneOf(hm, doc, field)} /> : <RefName label={labelOf(labels, ref.href, ref.id)} to={pathOf(ref)} />
}
