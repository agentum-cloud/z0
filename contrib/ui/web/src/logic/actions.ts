// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What can be done to a record. The `_controls` of its document are the one source, each known by its name and by nothing else.
import { t } from '../i18n'
import { type Control, type Doc, type FieldDoc, type Hypermedia, type WriteMethod, isWrite, link } from '../sdk'
import { useCatalogue } from './catalogue'
import { useHypermedia } from './client'
import { fieldLabel, formatValue, hasMember, isEnum, member, systemField, words } from './fields'
import { displayValue, isKeyList, listIn } from './names'
import { relatedOf } from './related'

export interface Action {
  /** The name of the control. */
  readonly name: string
  readonly label: string
  readonly control: Control<WriteMethod>
  /** What it takes from the person; empty for one that is a press alone. */
  readonly fields: readonly FieldDoc[]
  /** The person is asked before it runs: whether, or for what it takes. */
  readonly asks: boolean
  /** It takes the record away. */
  readonly removes: boolean
  /** What is sent, of an action whose values are known: nobody is asked for them. */
  readonly body?: unknown
  /** What is said of it before it runs and after, when its name is not enough. */
  readonly says?: Says
  /** It makes a record of another list and leaves this one as it is. */
  readonly makes?: Makes
  /** What the screen does once it was done. */
  readonly then?: () => void
  /** Recheck the visible dependencies before sending a reviewed activation. */
  readonly current?: (() => Promise<boolean>) | undefined
  readonly onFailure?: () => void
  /** It was asked beside what the screen shows: when the record has changed since, the screen is read again and nothing is pressed over what was not seen. */
  readonly ofScreen?: true
}

interface Says {
  readonly title: string
  /** What the record is called, when its own fields do not say it for a person. */
  readonly of?: string
  /** The button that does it. */
  readonly yes: string
  readonly done: string
  /** The button that sends the same request again after a lost answer, where "Try again" is the word for something else. */
  readonly resend?: string
  readonly lines?: readonly string[]
  /** What a rule or a flow is before and after it (components/rule.tsx). */
  readonly change?: RuleChange
}

/** Two tables of one rule, or two definitions of one flow: the one in force, and the one that would be. */
export interface RuleChange {
  /** They are definitions of a flow. */
  readonly flow?: true
  readonly resource: string | undefined
  readonly before: unknown
  readonly after: unknown
}

interface Makes {
  /** What is sent, of what the person gave: a request for an approval holds what the action takes. */
  readonly wrap?: (given: unknown) => unknown
  /** Where in it that is, as the faults of the service say it. */
  readonly within?: string
}

const REMOVES: ReadonlySet<string> = new Set(['delete', 'erase'])
/** Whether a control is one every resource may have, whose name is z0's (docs/hypermedia.md section 6); any other name is an action of the application. */
export const isOwn = (name: string): boolean => REMOVES.has(name) || name === 'restore'

const place = (action: Action): number => (action.removes ? 2 : action.asks ? 1 : 0)

/**
 * The actions of a record: those that run at once, then those that ask first, then what takes the record away. A control with a body (`type`) and no
 * `fields` to say what is in it is not among them: `update` and `patch`, which are the form of the record (`editOf`), and one that no screen knows.
 */
export function actionsOf(doc: Doc): readonly Action[] {
  const all = Object.entries(doc._controls ?? {}).flatMap(([name, control]): Action[] => {
    if (!isWrite(control) || (control.type !== undefined && control.fields === undefined)) return []
    const removes = REMOVES.has(name)
    const fields = (control.fields ?? []).filter((field) => field.readOnly !== true)
    return [{ name, label: isOwn(name) ? t(`action.${name}`) : words(name), control, fields, asks: removes || control.high_impact === true || fields.length > 0, removes }]
  })
  return all.sort((a, b) => place(a) - place(b))
}

/** What a refusal calls the case that no row decided: no allow row fits (docs/policy.md). */
export const NO_ROW = 'default'

/** A step of the record that the rules refuse this person now: what it is called, the field it changes, and the row that says so; undefined where none allows it. */
export interface Kept {
  readonly label: string
  readonly sets: string
  readonly decision: string
  readonly row: string | undefined
}

/** Every step of the record that the rules refuse this person now, as its document says (`_refused`). */
export const keptOf = (doc: Doc): readonly Kept[] => (doc._refused ?? []).map(({ name, sets, decision, row }) => ({ label: words(name), sets, decision, row: row === NO_ROW ? undefined : row }))

/**
 * Those that are said on the page of the record. A row that refuses says who may, or why not, in its key, and is always said. A step that no row allows may be a
 * flow's, or nobody's: it is said only to whoever finds no step of their own here.
 */
export function keptToSay(doc: Doc): readonly Kept[] {
  const all = keptOf(doc)
  return actionsOf(doc).some(({ removes }) => !removes) ? all.filter(({ row }) => row !== undefined) : all
}

/** The key of a row as a sentence: it is named for who may, or for what has to be done ("only-an-owner-approves", docs/policy.md). */
export const rowText = (row: string): string => words(row.replaceAll('-', '_'))

/** The control that changes the fields of a record: `patch`, which is sent what was changed, or `update` where there is no `patch`. Undefined when the person may do neither now. */
export function editOf(doc: Doc): Control<WriteMethod> | undefined {
  const control = doc._controls?.['patch'] ?? doc._controls?.['update']
  return control !== undefined && isWrite(control) ? control : undefined
}

export const isDeleted = (doc: Doc): boolean => hasMember(doc, 'deleted_at')

/** A value as a person reads it in a sentence. */
export function valueText(hm: Hypermedia, field: FieldDoc, doc: Doc): string {
  const text = formatValue(field, displayValue(hm, doc, field))
  return isEnum(field) ? words(text) : text
}

/**
 * What will happen, for the person who is asked. The application says it of an action in its own words (the `Comment` of the action). Where it says nothing,
 * the document says that an action is high impact and which field it changes, and not to what; and which records name this one (its lists), and not
 * whether they go with it (`Cascade()`) or keep it.
 */
export function useConsequences({ name, control, says }: Pick<Action, 'name' | 'says'> & { readonly control: Pick<Control, 'description' | 'high_impact' | 'sets'> }, fields: readonly FieldDoc[], doc: Doc): readonly string[] {
  const hm = useHypermedia()
  const path = listIn(link(doc, 'collection') ?? link(doc, 'self') ?? '')
  const key = name === 'delete' && isKeyList(hm, path)
  // A live record has no Restore control. The catalogue declares the operation independently of this person's controls.
  const catalogue = useCatalogue(name === 'delete' && !key && says?.lines === undefined)
  const restore = catalogue !== undefined && catalogue !== 'failed' && [...catalogue.operations.values()].some((op) => op.name === 'restore' && catalogue.resources.get(op.resource)?.path === path)
  if (says?.lines !== undefined) return says.lines
  const field = fields.find((one) => one.name === control.sets)
  return [
    ...(name === 'erase' ? [t('action.what-erase')] : []),
    ...(name === 'delete' ? [t(key ? 'action.what-delete-key' : restore ? 'action.what-delete-restore' : 'action.what-delete')] : []),
    ...(name === 'delete' && relatedOf(doc).length > 0 ? [t(restore ? 'action.what-belongs-restore' : 'action.what-belongs')] : []),
    ...(control.description !== undefined ? [control.description] : control.high_impact === true && !REMOVES.has(name) ? [t('action.what-high-impact')] : []),
    ...(field !== undefined && hasMember(doc, field.name) ? [t('action.what-sets', { field: fieldLabel(field), value: valueText(hm, field, doc) })] : []),
  ]
}

/** The fields whose value is another now, that it was deleted among them; what the person may not see is in neither document. */
export function differences(fields: readonly FieldDoc[], before: Doc, now: Doc): readonly FieldDoc[] {
  const text = (doc: Doc, field: FieldDoc) => JSON.stringify(member(doc, field.name))
  return [...fields.filter((field) => field.writeOnly !== true), systemField('deleted_at')].filter((field) => text(before, field) !== text(now, field))
}
