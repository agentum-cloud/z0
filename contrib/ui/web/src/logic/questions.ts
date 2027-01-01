// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// A line of a rule that is made from five answers: who, whether they may, what, with which records, and up to how much. What there is to answer is the catalogue's (the page
// `view=rule`), and what is made is lines as any others, whose words say them (words.ts). An answer that is missing stands open in the line, which is then not saved: nothing
// is ever wider for it.
//
// Two conditions are not told of every action. Who wrote a record is known of a change alone, so a step "not of what they wrote themselves" stands in a line beside the one that
// opens the record. And a state that a step itself changes is compared as it was before the step, which opening a record has not.
import type { FieldDoc } from '../sdk'
import type { Operation } from './catalogue'
import { type Name, nameOf } from './condition'
import { ACTION, BLANK, UNSAID, addLine, groupIn, taken, withInput } from './rule-edit'
import type { People } from './templates'
import { spaced } from './fields'
import { t } from '../i18n'

export type Who = 'some' | 'flow' | 'all' | 'maker' | 'owners' | 'list'
export type Does = 'allow' | 'deny' | 'yes'
/** The people in a list, and the fields of it that may be empty: a record that names nobody is left out. */
export interface Listed extends People {
  readonly empty: readonly string[]
}

export interface Answers {
  /** Undefined while it is still to be said. */
  readonly who?: Who | undefined
  readonly people: readonly string[]
  /** The flow it is for, which is nobody who comes: how it comes is not asked. */
  readonly flow?: string | undefined
  readonly list?: Listed | undefined
  /** In person alone, or through an AI too; undefined is what is usual: in person alone where a step is among the actions. */
  readonly alone?: boolean
  readonly does: Does
  readonly anything: boolean
  readonly actions: readonly string[]
  /** Of what is chosen with a step, what was taken out. */
  readonly out: readonly string[]
  /** `all`, `own`, `box` for what is said in the box of the conditions, or `state:` with the field whose states are chosen; "" while it is still to be said. */
  readonly which: string
  readonly states: readonly string[]
  /** A step on what they wrote themselves too. */
  readonly own: boolean
  /** The field of a number, "" for the first there is, and what was typed. */
  readonly number: string
  readonly most: string
  /** Whether one that has no such number is among them; undefined is the closed answer: not where they may, and where they may not or need a yes it is. */
  readonly none?: boolean | undefined
  /** Of a yes: how many, whether that of whoever wrote the record counts, whether that of an AI does, and whether it is only of the people in a list. */
  readonly votes: string
  readonly writer: boolean
  readonly ai: boolean
  readonly ofList: boolean
  readonly voters?: Listed | undefined
  /** Whether those whom it holds back may do it once somebody has said yes: else another line lets them, or nobody. */
  readonly same: boolean
  readonly title: string
  /** The line beside which the questions were opened, by its key: which records and up to how much is then to be said, and `unlimited` that there is no limit. */
  readonly beside?: string
  readonly unlimited?: boolean | undefined
  /** What was typed is where it begins, and not the most: only where the line that waits wants a yes. */
  readonly above?: boolean | undefined
  /** Every field, though other lines of the rule show some alone. */
  readonly every?: boolean
}
export const BEGIN: Answers = { people: [], does: 'allow', anything: false, actions: [], out: [], which: 'all', states: [], own: false, number: '', most: '', votes: '1', writer: false, ai: false, ofList: false, same: false, title: '' }
/** What is answered already where the questions are opened beside a line: what they are to do, and who where somebody was chosen, or the line names them by their ids. Of a line of whoever comes in person alone (`alone`) that is chosen too. Nothing else of that line is an answer. */
export const beginBeside = (beside: string, actions: readonly string[], people: readonly string[], alone = false): Answers => ({ ...BEGIN, beside, actions, people, which: '', ...(people.length === 0 ? {} : { who: 'some' }), ...(alone ? { alone } : {}) })

/** What the service says of the resource that the answers are of. */
export interface Asked {
  readonly resource: string
  readonly names: readonly Name[]
  /** All that a line may name, and which of them are steps. */
  readonly actions: readonly string[]
  readonly steps: readonly string[]
  readonly operations: ReadonlyMap<string, Operation>
  /** The sign-in does not say whether somebody is a person. */
  readonly unknown: boolean
  /** What is asked beside: a list of people of the app. */
  readonly lists: boolean
  /** The flows of the app are there to choose from. */
  readonly flows: boolean
  /** The fields that the other lines of the rule show, where they do not show all: a line that allows gives the same, unless it is said that it gives every one. */
  readonly fields?: readonly string[] | undefined
}

const WRITERS = '$request.writers'
/** What opens a record, by itself and among others. */
export const SIGHT = ['get', 'list']
/** What makes or opens a record finds none that is to be seen first. */
const needsSight = (action: string): boolean => ![...SIGHT, 'create'].includes(action)
const NUMBERS: ReadonlySet<string> = new Set(['int', 'decimal'])
const STATE = 'state:'
const KINDS = ['person', 'agent']
const ME = { ref: '$actor.id' }
/** Who asks, with the agents and the apps they act through. */
const SELF = { set: [ME, { ref: '$actor.via' }] }
const WROTE = { field: WRITERS, intersects: SELF }
const IN_PERSON = { field: '$request.kind', eq: 'person' }

interface StateField {
  readonly field: string
  readonly values: readonly string[]
}

/** What the answers so far leave to be asked, and what they come to. */
export interface Offer {
  readonly whos: readonly Who[]
  /** What may be said of them. A step of a flow cites no request, so nobody's yes would ever open what waits for one. */
  readonly mays: readonly Does[]
  /** Whether it is asked how they come, and what holds of it. */
  readonly kinds: boolean
  readonly alone: boolean
  /** The actions that may be chosen, and those that are; undefined for anything. */
  readonly may: readonly string[]
  readonly chosen: readonly string[] | undefined
  /** Those that are chosen with the others, for a record has to be seen. */
  readonly seen: readonly string[]
  readonly steps: readonly string[]
  readonly own: boolean
  readonly states: readonly StateField[]
  /** Whether it is asked if a step may be taken on what they wrote themselves. */
  readonly notOwn: boolean
  readonly numbers: readonly Name[]
  readonly number: Name | undefined
  /** The step is given the number: it is then asked about as it will be, for before the step there may be none. */
  readonly isGiven: boolean
  /** Those that a step is given, where anything is chosen: no one limit is of both. */
  readonly given: readonly Name[]
  /** Whether it is asked what becomes of one that has no such number. */
  readonly asksNone: boolean
  /** Whether it is asked if the yes of whoever wrote the record counts. */
  readonly writers: boolean
  /** Nobody can say whose yes is that of a person. */
  readonly unknown: boolean
}

/** The answers for a flow. That it needs somebody's yes is no answer of one: what it held back stays refused, until it is said that the flow may. */
export const withoutYes = (answers: Answers): Answers => (answers.who === 'flow' && answers.does === 'yes' ? { ...answers, does: 'deny' } : answers)

export function offerOf(answers: Answers, { names, actions, steps: all, operations, unknown, lists, flows }: Asked): Offer {
  const { does, who, which } = answers
  const has = (field: string) => nameOf(names, field) !== undefined
  const made = has('created_by')
  // (the pages ask for a yes to a step and to a delete, and to nothing else)
  const may = does === 'yes' ? [...all, ...actions.filter((name) => name === 'delete')] : actions
  const picked = answers.anything && does !== 'yes' ? undefined : may.filter((name) => answers.actions.includes(name))
  const seen = does !== 'allow' || which === 'box' || picked?.some(needsSight) !== true ? [] : SIGHT.filter((name) => actions.includes(name) && !picked.includes(name) && !answers.out.includes(name))
  const chosen = picked === undefined ? undefined : [...picked, ...seen]
  const steps = all.filter((name) => chosen === undefined || chosen.includes(name))
  // (a flow acts through whoever began it, who wrote the record as often as not: what "they wrote" says of a person would say of it what nobody means)
  const isFlow = who === 'flow'
  const own = made && who !== 'maker' && !isFlow
  const gives = (field: string) => [...operations.values()].some((one) => steps.includes(one.name) && one.takes.includes(field))
  const numeric = names.filter(({ field, from, kind, cmps }) => from === 'record' && field !== 'version' && NUMBERS.has(kind) && cmps.includes('lte'))
  const numbers = numeric.filter(({ field }) => chosen !== undefined || !gives(field))
  const number = numbers.find(({ field }) => field === answers.number) ?? numbers[0]
  return {
    whos: ['some', ...(flows ? (['flow'] as const) : []), 'all', ...(made ? (['maker'] as const) : []), 'owners', ...(lists ? (['list'] as const) : [])],
    mays: isFlow ? ['allow', 'deny'] : ['allow', 'deny', 'yes'],
    kinds: does === 'allow' && !unknown && !isFlow,
    alone: answers.alone ?? steps.length > 0,
    may,
    chosen,
    seen,
    steps,
    own,
    states: statesOf(names, [...operations.values()], chosen, steps, seen),
    notOwn: does === 'allow' && who !== 'maker' && !isFlow && !(own && which === 'own') && steps.length > 0 && (made || has(WRITERS)),
    numbers,
    number,
    isGiven: number !== undefined && chosen !== undefined && gives(number.field),
    given: numeric.filter((one) => !numbers.includes(one)),
    asksNone: number?.empty === true && answers.most.trim() !== '',
    writers: has(WRITERS),
    unknown,
  }
}

/** The fields whose value a step changes, each with the values that there is something to do with: those that the chosen steps begin from, where nothing else is chosen. */
function statesOf(names: readonly Name[], operations: readonly Operation[], chosen: readonly string[] | undefined, steps: readonly string[], seen: readonly string[]): readonly StateField[] {
  return [...new Set(operations.flatMap(({ sets }) => (sets === undefined ? [] : [sets])))].flatMap((field) => {
    const among = nameOf(names, field)?.among
    if (among === undefined) return []
    const setters = operations.filter((one) => one.sets === field && steps.includes(one.name))
    const isStepsAlone = chosen !== undefined && setters.length > 0 && chosen.every((name) => seen.includes(name) || setters.some((one) => one.name === name)) && setters.every(({ from }) => from !== undefined)
    return [{ field, values: isStepsAlone ? among.filter((value) => setters.some(({ from = [] }) => from.includes(value))) : among }]
  })
}

/** The states that are chosen, of those that are offered; undefined where the records are not chosen by one. */
function statesIn({ which, states }: Answers, offer: Offer): StateField | undefined {
  if (!which.startsWith(STATE)) return undefined
  const field = which.slice(STATE.length)
  const offered = offer.states.find((one) => one.field === field)?.values ?? []
  return { field, values: offered.filter((value) => states.includes(value)) }
}
export const byState = (field: string): string => STATE + field

/** What was typed as the number: its value, what is wrong with it, or nothing where nothing was typed. */
export function numberIn({ most }: Answers, { number, chosen }: Offer, scale: number | undefined): { readonly value: unknown } | { readonly fault: string } | undefined {
  if (most.trim() === '' || number === undefined) return undefined
  // (the database gives some fields their value after the rule was asked)
  if (number.refused.some((action) => chosen === undefined || chosen.includes(action))) return { fault: t('ask.number-refused') }
  return taken({ at: '', is: 'number', type: number.kind, scale }, most.trim(), undefined)
}

/** Whether it is still to be said up to how much, where the questions were opened beside a line: that nothing was typed says nothing there. */
const isOpenAmount = ({ beside, unlimited, most }: Answers, { number }: Offer): boolean => beside !== undefined && unlimited !== true && number !== undefined && most.trim() === ''
/** How many have to say yes, as it was typed; undefined for what is no such number. */
export const votesIn = ({ votes: typed }: Answers): number | undefined => (/^[1-9]\d?$/.test(typed.trim()) ? Number(typed) : undefined)

/** The fields of a list that may be empty, as far as its form says it: a default may be taken away, but where only a step changes the field. */
export const mayBeEmpty = (field: FieldDoc): boolean => field.required !== true && (field.strict !== true || field.default === undefined)

const filled = (empty: readonly string[], field: string, is: unknown): readonly unknown[] => (empty.includes(field) ? [{ field, ne: null }, is] : [is])
const together = (all: readonly unknown[]): unknown => (all.length === 1 ? all[0] : { all })

/** The count of the records of a list that name whoever asks: above none, they are in it. */
const countOf = ({ resource, edge, only, empty }: Listed): unknown => ({ count: { resource, where: together([...filled(empty, edge, { field: edge, eq: ME }), ...(only === undefined ? [] : filled(empty, only.field, { field: only.field, eq: only.value }))]) } })
/** The ids that a list names. */
function idsIn({ resource, edge, only, empty }: Listed): unknown {
  const where = [...(empty.includes(edge) ? [{ field: edge, ne: null }] : []), ...(only === undefined ? [] : filled(empty, only.field, { field: only.field, eq: only.value }))]
  return { values: { resource, field: edge, ...(where.length === 0 ? {} : { where: together(where) }) } }
}

/** What the lines are, and their keys: the first is the one that was asked for, and the other what the grammar has to say apart. */
export interface Made {
  readonly table: unknown
  readonly keys: readonly string[]
}

/** The table with the lines that the answers make, behind those that are there. */
export function linesOf(answers: Answers, asked: Asked, before: unknown, scale?: number): Made {
  const made = linesIn(answers, asked, before, scale)
  if (answers.does !== 'yes' || !answers.same) return made
  // (the same people, records and amount; in person, and not what they wrote, as is usual for a step)
  const more = linesIn({ ...answers, does: 'allow', alone: true, anything: false, actions: offerOf(answers, asked).chosen ?? [], out: [], own: false, title: '' }, asked, made.table, scale, true)
  return { table: more.table, keys: [...made.keys, ...more.keys] }
}
/** `isAbove`: the amount that was typed is where it begins, and not the most. */
function linesIn(answers: Answers, asked: Asked, before: unknown, scale: number | undefined, isAbove = answers.does !== 'allow' || answers.above === true): Made {
  const offer = offerOf(answers, asked)
  const { does, who, which } = answers
  const { chosen, steps } = offer
  const isAllow = does === 'allow'
  let table = before
  const input = (value: unknown, names: readonly string[]): string => {
    const [next, name] = withInput(table, value, names)
    table = next
    return name
  }

  const isOwn = who === 'maker' || (which === 'own' && offer.own)
  const people = (): readonly unknown[] => {
    const [one, ...more] = answers.people
    const kind = !offer.kinds ? [] : offer.alone ? [IN_PERSON] : who === 'some' || who === 'owners' ? [] : [{ field: '$request.kind', in: KINDS }]
    switch (who) {
      case 'some':
        return [...kind, { field: '$actor.id', ...(more.length > 0 ? { in: answers.people } : { eq: one ?? UNSAID }) }]
      case 'flow':
        return [{ field: '$actor.id', eq: answers.flow ?? UNSAID }]
      case 'owners':
        return [...kind, { field: '$actor.owner', eq: true }]
      case 'list':
        return answers.list === undefined ? [{ field: '$actor.id', eq: UNSAID }] : [...kind, { field: `$input.${input(countOf(answers.list), ['people'])}`, gte: 1 }]
      case 'all':
        return isAllow && kind.length === 0 ? [{ field: '$actor.present', eq: true }] : kind
      case 'maker':
        return kind
      case undefined:
        return [{ field: '$actor.id', eq: UNSAID }]
    }
  }
  const whom = people()
  const states = statesIn(answers, offer)
  const isApart = offer.notOwn && !answers.own
  /** The records that are meant; `ofStep`: in a line of steps alone. */
  const records = (ofStep: boolean): readonly unknown[] => {
    // (a refusal is of all who wrote it, themselves or through an agent, where that is known)
    const own = ofStep && !isAllow && offer.writers ? WROTE : { field: 'created_by', eq: ME }
    const some = states === undefined ? [] : states.values.length === 0 ? [BLANK] : [{ field: ofStep ? `$old.${states.field}` : states.field, ...(states.values.length === 1 ? { eq: states.values[0] } : { in: states.values }) }]
    return [...(isOwn ? [own] : []), ...some, ...(which === 'box' || which === '' ? [BLANK] : []), ...(ofStep && isApart ? [offer.writers ? { not: WROTE } : { field: 'created_by', ne: ME }] : [])]
  }
  const number = isOpenAmount(answers, offer) ? { fault: '' } : numberIn(answers, offer, scale)
  /** The limit, and what becomes of one that has no such number, which a comparison alone could not tell. */
  const amount = (ofStep: boolean, isSight: boolean): readonly unknown[] => {
    if (number === undefined || offer.number === undefined || (offer.isGiven && isSight)) return []
    const field = offer.isGiven && ofStep ? `$new.${offer.number.field}` : offer.number.field
    const is = { field, [isAbove ? 'gt' : 'lte']: 'fault' in number ? UNSAID : number.value }
    if (!offer.asksNone || (!isAbove && answers.none !== true)) return [is]
    return !isAbove || answers.none !== false ? [{ any: [{ field, eq: null }, is] }] : [{ field, ne: null }, is]
  }
  const yes = does !== 'yes' ? [] : [{ any: [{ field: '$request.approval_request', eq: null }, { field: `$input.${votes(answers, offer, input)}`, lt: answers.ofList && answers.voters === undefined ? UNSAID : (votesIn(answers) ?? UNSAID) }] }]

  const isSplit = steps.length > 0 && (isApart || states !== undefined || (offer.isGiven && number !== undefined) || (isOwn && !isAllow && offer.writers))
  const rest = chosen?.filter((name) => !steps.includes(name))
  // (before a step gives the number there is none, and a record that only a limit opens could not be opened for the step)
  const isSightApart = offer.isGiven && number !== undefined && isAllow
  const apart = (isSightApart ? [rest?.filter((name) => !SIGHT.includes(name)) ?? [], rest?.filter((name) => SIGHT.includes(name)) ?? []] : [rest ?? []]).filter((some) => some.length > 0)
  const named = (names: readonly string[]) => ({ field: ACTION, ...(names.length === 1 ? { eq: names[0] } : { in: names }) })
  const parts: readonly { readonly ofStep: boolean; readonly action: readonly unknown[]; readonly names?: readonly string[] | undefined }[] = !isSplit
    ? [{ ofStep: false, action: chosen === undefined ? [] : [named(chosen)], names: chosen }]
    : chosen === undefined && isAllow
      ? // (a step that the app gets later is of the first: not on what they wrote, either)
        [{ ofStep: true, action: [] }, { ofStep: false, action: [named([...SIGHT, 'create'].filter((name) => asked.actions.includes(name)))] }]
      : [{ ofStep: true, action: [named(steps)], names: steps }, ...(rest === undefined ? [{ ofStep: false, action: [{ field: ACTION, not_in: steps }] }] : apart.map((some) => ({ ofStep: false, action: [named(some)], names: some })))]
  const title = answers.title.trim() === '' ? undefined : answers.title.trim()
  const fields = isAllow && answers.every !== true ? asked.fields : undefined
  const keys: string[] = []
  for (const { ofStep, action, names } of parts) {
    const much = amount(ofStep, names?.every((name) => SIGHT.includes(name)) === true)
    const either = groupIn(much[0])
    // (a line that lists its fields takes no group: two of them say the same)
    for (const limit of fields !== undefined && either !== undefined ? either.of.map((one) => [one]) : [much]) {
      const all = [...action, ...whom, ...records(ofStep), ...limit, ...yes]
      const made = addLine(table, { title: keys.length === 0 ? title : undefined, when: all.length === 0 ? undefined : { all }, then: { effect: isAllow ? 'allow' : 'deny', ...(fields === undefined ? {} : { fields }) } })
      table = made.table
      keys.push(made.key)
    }
  }
  return { table, keys }
}

/** The names that a count of votes is given, the first that is free: they say what it is and nothing else. */
const VOTES = ['votes', 'other_votes', 'further_votes']
/** The input that counts the yes of those who may give it. That of whoever asked never counts, nor that of their agent: both are authors of the request. */
function votes({ writer, ai, ofList, voters }: Answers, { writers, unknown }: Offer, input: (value: unknown, names: readonly string[]) => string): string {
  const among = ofList && voters !== undefined ? [{ field: 'created_by', in: { ref: `$input.${input(idsIn(voters), [`${spaced(voters.resource).replaceAll(' ', '_')}_list`])}` } }] : []
  const where = [{ field: 'approval_request_id', eq: { ref: '$request.approval_request' } }, { field: 'verdict', eq: 'approve' }, { field: 'by_author', eq: false }, ...(writers && !writer ? [{ not: { field: 'created_by', intersects: { ref: WRITERS } } }] : []), ...(ai || unknown ? [] : [{ field: 'created_kind', eq: 'person' }]), ...among]
  return input({ count: { resource: 'approval', where: { all: where } } }, VOTES)
}
