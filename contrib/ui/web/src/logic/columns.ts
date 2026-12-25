// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The columns of a list, chosen from the `_fields` of its document: nothing here knows a resource by name.
import type { FieldDoc } from '../sdk'
import { canLead, canName, systemField, titleField } from './fields'

/** The most columns of the resource's own fields a list draws before the person chooses; the title field is always one of them. */
export const MAX_COLUMNS = 6

// A long text, a JSON value and a file are read on the record, not scanned down a table.
const NOT_FOR_A_TABLE: ReadonlySet<string> = new Set(['text', 'json', 'file'])

export interface Column {
  readonly field: FieldDoc
  /** Drawn until the person hides it. The others are in the menu of the columns. */
  readonly shown: boolean
}

/**
 * The columns of a list, always in one order: the lead column first, then the records the row names (a Ref is an edge, which a schema declares after its
 * fields: the customer of an order would be the column that is cut), then the other fields in the order declared, then the two times the service stamps.
 * The lead is the field the schema marked as the title; when none is marked (or the viewer is masked from it) it is the first declared field that is a
 * column, so a row always has its link.
 *
 * The rows decide only whether there is a column at all. `_fields` lists a masked field too, but the rows have no member for it, so a column of empty
 * cells would only say that something is hidden. `first` are the fields the first page of the list holds, whatever the filters are now, and decide what is
 * drawn at first, at most `most` of the resource's own; a field that only a later page holds is offered (`seen`) and moves nothing.
 *
 * `said` are the columns the application names, which then come before all others, in its order, and are the ones that are drawn, at most `most` of them. The
 * first that is drawn leads, whatever it is. One that no row holds is no column, as above; when none is held the list is as if nothing were said.
 */
export function listColumns(fields: readonly FieldDoc[], first: ReadonlySet<string>, seen: ReadonlySet<string> = first, most = MAX_COLUMNS, said: readonly string[] = []): readonly Column[] {
  const usual = usualColumns(fields, first, seen, most, said)
  const named = said.flatMap((name) => usual.find(({ field }) => field.name === name)?.field ?? [])
  const drawn = named.filter(({ name }) => first.has(name)).slice(0, most)
  const [lead] = drawn
  if (lead === undefined) return usual
  const others = usual.map(({ field }) => field).filter((field) => !named.includes(field))
  return [lead, ...named.filter((field) => field !== lead), ...others].map((field) => ({ field, shown: drawn.includes(field) }))
}

/** The columns of a list of which the application says nothing; a kind that is none is one when it is `said`. */
function usualColumns(fields: readonly FieldDoc[], first: ReadonlySet<string>, seen: ReadonlySet<string>, most: number, said: readonly string[]): readonly Column[] {
  const can = fields.filter((field) => field.writeOnly !== true && (field.title === true || said.includes(field.name) || !NOT_FOR_A_TABLE.has(field.type)) && (first.has(field.name) || seen.has(field.name)))
  const early = can.filter((field) => first.has(field.name))
  const lead = early.find((field) => field === titleField(fields) && canName(field)) ?? early.find(canName) ?? early.find(canLead) ?? early[0] ?? can[0]
  const rest = can.filter((field) => field !== lead)
  const own = lead === undefined ? [] : [lead, ...rest.filter((field) => field.type === 'ref'), ...rest.filter((field) => field.type !== 'ref')]
  const drawn = new Set(own.filter((field) => field === lead || first.has(field.name)).slice(0, most))
  const stamps = (['updated_at', 'created_at'] as const).filter((name) => first.has(name) || seen.has(name))
  return [...own.map((field) => ({ field, shown: drawn.has(field) })), ...stamps.map((name) => ({ field: systemField(name), shown: name === 'updated_at' }))]
}
