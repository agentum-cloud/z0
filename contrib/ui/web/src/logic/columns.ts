// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The columns of a list, chosen from the `_fields` of its document and the rows it holds: nothing here knows a resource by name.
import type { Doc, FieldDoc } from '../sdk'
import { canName, hasMember, systemField, titleField } from './fields'

/** The most columns of the resource's own fields a list draws; the title field is always one of them. */
export const MAX_COLUMNS = 6

// A long text, a JSON value and a file are read on the record, not scanned down a table.
const NOT_FOR_A_TABLE: ReadonlySet<string> = new Set(['text', 'json', 'file'])

/**
 * The columns of a list: the lead column first, then the records the row names (a Ref is an edge, which a schema declares after its fields: the
 * customer of an order would be the column that is cut), then the other fields in the order declared (at most `MAX_COLUMNS`), then `updated_at`. The lead is the field the schema marked as the title; when none is marked (or the viewer is masked from it) it is the
 * first declared field that is a column, so a row always has its link. A field no row holds is no column: `_fields` lists a masked field
 * too, but the rows have no member for it, so a column of empty cells would only say that something is hidden. A list with no rows has no
 * table, so its columns do not matter.
 */
export function listColumns(fields: readonly FieldDoc[], items: readonly Doc[]): readonly FieldDoc[] {
  const shown = fields.filter(
    (field) => field.writeOnly !== true && (field.title === true || !NOT_FOR_A_TABLE.has(field.type)) && items.some((item) => hasMember(item, field.name)),
  )
  const lead = shown.find((field) => field === titleField(fields) && canName(field)) ?? shown.find(canName) ?? shown[0]
  const rest = shown.filter((field) => field !== lead)
  const isRef = (field: FieldDoc) => field.type === 'ref'
  const own = lead === undefined ? [] : [lead, ...rest.filter(isRef), ...rest.filter((field) => !isRef(field))]
  const stamp = items.some((item) => hasMember(item, 'updated_at')) ? [systemField('updated_at')] : []
  return [...own.slice(0, MAX_COLUMNS), ...stamp]
}
