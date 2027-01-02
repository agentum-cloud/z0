// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What is different between two versions of a flow, step by step, in the form that the difference of a rule has (rule.ts), so that one place draws both and one
// place says whether a person has been shown it (shown.ts). The exact list of what changes (exact.ts) is made of the whole definition; each part of it stands
// under the step it is of, which is known by its `stepId`, and what no step has is said at the end.
import { t } from '../i18n'
import { type Leaf, exactly } from './exact'
import { type FlowTerms, type Step, type StepWords, flat, startOf, startedBy, stepWords, stepsOf, triggerOf } from './flow-words'
import { type Changed, type TableChange, inOrder, placesIn } from './rule'
import { type RowWords, isObject, says } from './words'

/** What there is before the first version of a flow. */
const EMPTY = { steps: [] }
/** What starts the flow is a row as the steps are; no step has an empty id. */
const START = ''

/** One step of a definition: where it stands in it, and how it reads. */
interface Row {
  readonly at: string
  readonly row: RowWords
}

/** Where a step stands: among those of the flow, or among those that are done for each record of the list of another. */
const placeOf = ({ id }: Step, within?: Step): readonly string[] => (within === undefined ? ['steps', id] : ['steps', within.id, 'steps', id])
const textOfAt = (at: Leaf['at']): string => JSON.stringify(at)

/** The steps of a flow in the order they are done, those of an each behind it. */
function rowsOf(definition: unknown, terms: FlowTerms): readonly Row[] {
  const rowOf = ({ id, name, title, notes }: StepWords, within?: Step): RowWords => ({ key: id, name, effect: 'step', gives: says(within === undefined ? title : t('flow.inside', { what: title, of: stepWords(definition, within, terms).title })), notes })
  return flat(stepsOf(definition)).map((step) => ({ at: textOfAt(placeOf(step, step.within)), row: rowOf(stepWords(definition, step, terms, step.within), step.within) }))
}

/** What is new or gone as a whole, with a step of its own for each of the steps inside it: put on in this order, they are the same. */
function spread(leaf: Leaf): readonly Leaf[] {
  const { at, before, after } = leaf
  if (leaf.order === true || (before !== undefined && after !== undefined)) return [leaf]
  const value = before ?? after
  const side = (is: unknown) => (before === undefined ? { after: is } : { before: is })
  if (Array.isArray(value) && value.length > 0 && at.at(-1) === 'steps') return (before === undefined ? exactly([], value, at) : exactly(value, [], at)).flatMap(spread)
  if (!isObject(value) || at.at(-2) !== 'steps' || !Array.isArray(value['steps']) || value['steps'].length === 0) return [leaf]
  const { steps, ...own } = value
  return [{ at, ...side(own) }, ...spread({ at: [...at, 'steps'], ...side(steps) })]
}

/** The place of the step that a part of the list is of; undefined for one of none, or of a step that has no id of its own. */
function stepAt(at: Leaf['at']): Leaf['at'] | undefined {
  const [list, id, inner, one] = at
  if (list !== 'steps' || typeof id !== 'string') return undefined
  return inner === 'steps' && typeof one === 'string' ? at.slice(0, 4) : at.slice(0, 2)
}

export function changeOfFlow(before: unknown, after: unknown, terms: FlowTerms): TableChange {
  const first = before ?? EMPTY
  const leaves = exactly(first, after).flatMap(spread)
  const [was, will] = [rowsOf(first, terms), rowsOf(after, terms)]
  const isSteps = ({ at, order }: Leaf) => order === true && at.at(-1) === 'steps'
  const find = (all: readonly Row[], key: string): Row | undefined => {
    const found = all.filter(({ row }) => row.key === key)
    return found.length === 1 ? found[0] : undefined
  }
  const [moved, start] = [leaves.filter(isSteps), leaves.filter(({ at }) => at[0] === 'trigger')]
  const told = new Set<Leaf>([...moved, ...start])

  const ids = (all: readonly Row[]) => all.map(({ row }) => row.key)
  const place = placesIn(ids(was), ids(will), (key) => find(will, key)?.row.name ?? key, 'flow')
  const keys = [...new Set([...ids(will), ...ids(was)])]
  const steps = keys.flatMap((key): readonly Changed[] => {
    const [a, b] = [find(was, key), find(will, key)]
    if (a === undefined && b === undefined) return [] // (an id that is there twice names no step)
    const mine = leaves.filter((leaf) => !told.has(leaf) && [a?.at, b?.at].includes(textOfAt(stepAt(leaf.at) ?? [])))
    for (const leaf of mine) told.add(leaf)
    // (one that has gone in or out of an each is told by its two places)
    const isMoved = a !== undefined && b !== undefined && a.at !== b.at
    return mine.length === 0 ? [] : [{ key, before: a?.row, after: b?.row, place: before === undefined ? undefined : place(key), leaves: isMoved ? mine : mine.map((leaf) => ({ ...leaf, at: leaf.at.slice(stepAt(leaf.at)?.length) })) }]
  })

  const starts = (definition: unknown): RowWords => {
    const said = startOf(definition, terms)
    return { key: START, name: t('flow.starts'), effect: 'step', gives: says(said.starts), notes: said.notes }
  }
  // (what the steps call "$input" is the record that starts it, so they say something else with the same words)
  const isOther = before !== undefined && startedBy(triggerOf(before)) !== startedBy(triggerOf(after)) && /"\$(input|old|new)\./.test(JSON.stringify(isObject(after) ? (after['steps'] ?? null) : null))
  const rows = [...(start.length === 0 ? [] : [{ key: START, before: before === undefined ? undefined : starts(before), after: starts(after), place: isOther ? t('flow.input-other') : undefined, leaves: start }]), ...steps]
  const other = leaves.filter((leaf) => !told.has(leaf))
  const listed = (all: readonly Row[]) => inOrder(all.map(({ row }) => row))
  return {
    rows,
    // (steps that have no id each cannot be told apart, and what changes in them is among the rest)
    same: other.some(({ at }) => at[0] === 'steps') ? 0 : keys.length + 1 - rows.length,
    rest: [...(moved.length === 0 ? [] : [{ what: 'order' as const, before: listed(was), after: listed(will), leaves: moved }]), ...(other.length === 0 ? [] : [{ what: 'other' as const, before: undefined, after: undefined, leaves: other }])],
    turned: [],
  }
}
