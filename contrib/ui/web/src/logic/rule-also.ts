// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What a line of a rule needs beside it, and the lines that give it: whoever may take a step has to see the record; a line that waits for the yes of others lets nobody in by
// itself; and a yes is asked for and given by the rules of two other resources.
//
// A line that is made here speaks of no record and of nobody that the line it is for does not speak of. So each condition of that one is turned into what it says of a record that is
// only opened (`atRest`), or of somebody else (`ofOthers`), and where one cannot be, no line is made and the page says so. What is found is read from the conditions as they are
// written: where this finds no line that does it, the page says that it finds none, and no more.
import type { Hypermedia } from '../sdk'
import { canonicalJson, parseJson } from '../sdk'
import { type RuleDraft, keepRuleDraft, ruleDraftOf } from './drafts'
import { type Facts, titleOfRule } from './facts'
import { member, textOf } from './fields'
import { writersOf } from './people'
import { ACTION, addLine, insertAt, literalAt, ofLine, partsOfLine, rowAt, sameTable, saysWho, waitsIn, withInput } from './rule-edit'
import { editOfRule, mayEdit, pathOfRule, readRule } from './rule-read'
import { inputsIn, inputsOf, isObject, rowsIn, shape } from './words'

const SIGHT = ['get', 'list']
const WRITERS = '$request.writers'
const ME = { ref: '$actor.id' }

/** What the service says of the resource of the rule. */
export interface Ruled {
  /** The actions that a line may name. */
  readonly actions: readonly string[]
  /** Whether whoever made a record, and whoever wrote it, can be asked about. */
  readonly maker: boolean
  readonly writers: boolean
  /** Whether an action writes a field: by what it is given, or as its own doing. */
  readonly writes: (action: string, field: string) => boolean
  /** The sign-in does not say whether somebody is a person. */
  readonly unknown: boolean
}

/** A comparison with values that are written out: what it compares, whatever the time it speaks of, and with which. */
export function valuesOf(node: unknown): { readonly field: string; readonly op: string; readonly values: readonly unknown[] } | undefined {
  const atom = shape(node)
  if (atom === undefined || !('slot' in atom)) return undefined
  const { slot, name, op, right } = atom
  const values: readonly unknown[] = Array.isArray(right) ? (right as unknown[]) : [right]
  return values.some((one) => isObject(one)) ? undefined : { field: ['', '$old', '$new'].includes(slot) ? name : `${slot}.${name}`, op: op === 'eq' ? 'in' : op === 'ne' ? 'not_in' : op, values }
}
const numberOf = (value: unknown): number => (typeof value === 'string' ? Number.NaN : Number(JSON.stringify(value)))
const DOWN: ReadonlySet<string> = new Set(['lt', 'lte'])
const UP: ReadonlySet<string> = new Set(['gt', 'gte'])

/** Whether a condition of another line holds wherever those of this one do, as far as they say it. */
function follows(node: unknown, from: readonly unknown[]): boolean {
  if (from.some((one) => sameTable(one, node))) return true
  const is = valuesOf(node)
  if (is === undefined) return false
  // (who is no person, and who has not signed in, is none of whom a page speaks)
  if (is.field === '$request.kind' && is.op === 'in' && is.values.includes('person')) return true
  if (is.field === '$actor.present' && is.op === 'in' && is.values[0] === true) return true
  return from.some((one) => {
    const has = valuesOf(one)
    if (has === undefined || has.field !== is.field) return false
    if (has.op === 'in' && is.op === 'in') return has.values.every((value) => is.values.includes(value))
    const [mine, wide] = [numberOf(has.values[0]), numberOf(is.values[0])]
    return (DOWN.has(has.op) && DOWN.has(is.op) && (mine < wide || (mine === wide && (has.op === is.op || is.op === 'lte')))) || (UP.has(has.op) && UP.has(is.op) && (mine > wide || (mine === wide && (has.op === is.op || is.op === 'gte'))))
  })
}

/** Whether two conditions are never so together, as far as they say it: "up to 100" and "above 500", Bob and Kim. */
function isApart(a: unknown, b: unknown): boolean {
  const [one, two] = [valuesOf(a), valuesOf(b)]
  if (one === undefined || two === undefined || one.field !== two.field) return false
  if (one.op === 'in' && two.op === 'in') return !one.values.some((value) => two.values.includes(value))
  if (one.op === 'in' && two.op === 'not_in') return one.values.every((value) => two.values.includes(value))
  if (one.op === 'not_in' && two.op === 'in') return isApart(b, a)
  const [low, high] = DOWN.has(one.op) && UP.has(two.op) ? [one, two] : UP.has(one.op) && DOWN.has(two.op) ? [two, one] : []
  if (low === undefined || high === undefined) return false
  const [most, least] = [numberOf(low.values[0]), numberOf(high.values[0])]
  return most < least || (most === least && (low.op === 'lt' || high.op === 'gt'))
}

/** What a line that allows an action asks beside it; undefined where it does not allow it, and `unsure` where its actions are said in a way that this does not read. */
function asksOf(table: unknown, k: number, action: string): readonly unknown[] | 'unsure' | undefined {
  if (literalAt(table, `${rowAt(k)}/then/effect`) !== 'allow') return undefined
  const { acts } = partsOfLine(table, k)
  if (acts !== undefined && !acts.names.includes(action)) return undefined
  const rest: unknown[] = []
  for (const node of ofLine(table, k)) {
    const is = valuesOf(node)
    if (is?.field === ACTION) {
      if (is.values.includes(action) !== (is.op === 'in')) return undefined
    } else if (JSON.stringify(node).includes(`"${ACTION}"`)) return 'unsure'
    else rest.push(node)
  }
  return rest
}

/** Whether a line that allows lets whoever these conditions speak of do this, wherever they hold. */
const isLet = (table: unknown, from: readonly unknown[], action: string, but: (node: unknown) => boolean = () => false): boolean =>
  rowsIn(table).some((_, k) => {
    const asks = asksOf(table, k, action)
    return asks !== undefined && asks !== 'unsure' && asks.every((node) => but(node) || follows(node, from))
  })

// ---- What a condition says of a record that is only opened

/** All that a condition says, with the inputs it reads. */
const saidIn = (table: unknown, node: unknown): string => JSON.stringify([node, ...inputsOf(inputsIn(table), node).map((name) => inputsIn(table).get(name) ?? null)])
const inputsSaid = (table: unknown, node: unknown): string => JSON.stringify(inputsOf(inputsIn(table), node).map((name) => inputsIn(table).get(name) ?? null))
/** Whether who asks wrote the record, themselves or through an agent: `wrote`, `not`, or undefined for a condition that says something else. */
function ownOf(node: unknown): 'wrote' | 'not' | undefined {
  const atom = shape(node)
  if (atom === undefined || !('slot' in atom) || `${atom.slot}.${atom.name}` !== WRITERS) return undefined
  const all: readonly unknown[] = isObject(atom.right) && Array.isArray(atom.right['set']) ? (atom.right['set'] as unknown[]) : [atom.right]
  const isOwn = all.some((one) => sameTable(one, ME)) && all.every((one) => isObject(one) && (one['ref'] === '$actor.id' || one['ref'] === '$actor.via'))
  return !isOwn ? undefined : atom.op === 'has' || atom.op === 'intersects' ? 'wrote' : atom.op === 'lacks' || atom.op === 'apart' ? 'not' : undefined
}

/** A condition that is left out: it says nothing that holds of a record before the step. */
const LEFT = { left: true } as const
type Turned = { readonly node: unknown } | typeof LEFT | undefined
const MINE = { field: 'created_by', eq: ME }

/**
 * What a condition of a step says of the record while it is opened; undefined where that cannot be said. There is no record before then, and none after: what was is what is.
 * What the step itself will write is no matter of the record as it is. Who wrote a record is not told of one that is opened, and whoever made it is one of them: so "what they wrote"
 * becomes "what they made". "Not what they wrote" is left out: to see a little of their own is no more than they know.
 */
function atRest(table: unknown, node: unknown, ruled: Ruled, writes: (field: string) => boolean, isTop = true, isUpright = true): Turned {
  if (!/"\$(?:old|new)\.|"\$request\.(?:writers|approval_request)"/.test(saidIn(table, node))) return { node }
  if (/"\$(?:old|new)\.|"\$request\.(?:writers|approval_request)"/.test(inputsSaid(table, node))) return undefined
  const own = ownOf(node)
  if (own === 'wrote') return ruled.maker && isUpright ? { node: MINE } : undefined
  if (own === 'not') return isTop ? LEFT : undefined
  const one = shape(node)
  if (one !== undefined && !('slot' in one)) {
    const of = one.of.map((part) => atRest(table, part, ruled, writes, false, isUpright && one.op !== 'not'))
    const nodes = of.flatMap((part) => (part !== undefined && 'node' in part ? [part.node] : []))
    return nodes.length < of.length ? undefined : { node: one.op === 'not' ? { not: nodes[0] } : { [one.op]: nodes } }
  }
  const text = JSON.stringify(node)
  if (text.includes(`"${WRITERS}"`) || text.includes('"$request.approval_request"')) return undefined
  if ([...text.matchAll(/"\$new\.(\w+)"/g)].some(([, field = '']) => writes(field))) return isTop ? LEFT : undefined
  return { node: parseJson(text.replaceAll(/"\$(?:old|new)\.(\w+)"/g, '"$1"')) }
}

/** The conditions of a line, each turned; undefined where one of them cannot be. */
function turned(all: readonly Turned[]): readonly unknown[] | undefined {
  const out: unknown[] = []
  for (const one of all) {
    if (one === undefined) return undefined
    if ('node' in one && !out.some((node) => sameTable(node, one.node))) out.push(one.node)
  }
  return out
}
const writesIn = (table: unknown, i: number, { writes }: Ruled) => {
  const { acts } = partsOfLine(table, i)
  return (field: string): boolean => acts?.names.some((action) => writes(action, field)) !== false
}
const seesOf = (table: unknown, i: number, ruled: Ruled): readonly unknown[] | undefined => turned(ofLine(table, i).map((node) => atRest(table, node, ruled, writesIn(table, i, ruled))))

/** A line that is made ready beside another, or that it cannot be said by this page. */
export type Beside = { readonly table: unknown; readonly key: string } | 'unsaid'
const sight = ({ actions }: Ruled) => ({ field: ACTION, in: SIGHT.filter((name) => actions.includes(name)) })

/** What a line lets somebody do with a record that they have to see first, where no line is found that lets them see it; none where there is one. */
export function unseenIn(table: unknown, i: number, ruled: Ruled): readonly string[] {
  const { acts } = partsOfLine(table, i)
  if (!ruled.actions.includes('get') || acts === undefined || literalAt(table, `${rowAt(i)}/then/effect`) !== 'allow' || literalAt(table, `${rowAt(i)}/anonymous`) === true) return []
  const does = acts.names.filter((name) => ![...SIGHT, 'create'].includes(name))
  return does.length === 0 || isLet(table, [...ofLine(table, i), ...(seesOf(table, i, ruled) ?? [])], 'get') ? [] : does
}
/** The table with a line behind the `i`th that lets the same people open the same records, and list them. */
export function alsoSee(table: unknown, i: number, ruled: Ruled, title: string): Beside {
  const rest = seesOf(table, i, ruled)
  return rest === undefined ? 'unsaid' : addLine(table, { title, when: { all: [sight(ruled), ...rest] }, then: literalAt(table, `${rowAt(i)}/then`) ?? {} }, i)
}

// ---- What a line says of somebody else

/** Whether a condition asks about the record, and about who asks. */
function aboutOf(table: unknown, node: unknown): { readonly record: boolean; readonly caller: boolean } {
  const [text, inputs] = [JSON.stringify(node), inputsSaid(table, node)]
  const names = [...text.matchAll(/"(?:field|ref)":"([^"]+)"/g)].map(([, name = '']) => name)
  return {
    record: names.some((name) => !name.startsWith('$') || /^\$(?:old|new|record)\./.test(name) || name === WRITERS) || /"\$(?:old|new|record)\.|"\$request\.writers"/.test(inputs),
    caller: /"\$actor\.|"\$request\.(?!(?:action|at|writers)")/.test(text + inputs),
  }
}
/** Whom a line names by their ids; undefined where it names nobody so. */
const idsIn = (all: readonly unknown[]): readonly unknown[] | undefined => all.map(valuesOf).find((one) => one?.field === '$actor.id' && one.op === 'in')?.values

/** The table with a line that lets somebody see what the `i`th is about, whoever that one is for; undefined where a line is found that does. */
export function toSee(table: unknown, i: number, id: string, ruled: Ruled, title: string): Beside | undefined {
  const all = ofLine(table, i)
  const about = all.map((node) => ({ node, ...aboutOf(table, node) }))
  const who = about.filter(({ record, caller }) => caller && !record).map(({ node }) => node)
  const ids = idsIn(who)
  /** "What they made", of whoever the line is for: of those it names, and of anybody where it names nobody at all. */
  const ofOthers = (node: unknown): Turned => {
    const own = ownOf(node)
    const atom = shape(own === 'wrote' ? MINE : node)
    if (own === 'not') return who.length === 0 ? LEFT : undefined
    if (atom === undefined || !('slot' in atom) || atom.slot !== '' || atom.op !== 'eq' || !sameTable(atom.right, ME)) return undefined
    if (ids !== undefined) return { node: { field: atom.name, ...(ids.length === 1 ? { eq: ids[0] } : { in: ids }) } }
    return who.length > 0 ? undefined : atom.name === 'created_by' ? LEFT : { node: { field: atom.name, ne: null } }
  }
  const rest = turned(about.map(({ node, record, caller }) => (caller ? (record ? ofOthers(node) : LEFT) : atRest(table, node, ruled, writesIn(table, i, ruled)))))
  const mine = [{ field: '$actor.id', eq: id }, ...(rest ?? [])]
  if (!ruled.actions.includes('get') || isLet(table, mine, 'get')) return undefined
  return rest === undefined ? 'unsaid' : addLine(table, { title, when: { all: [sight(ruled), ...mine] }, then: { effect: 'allow' } }, i)
}

/** The key of a line that refuses these actions to whoever is no person, and asks nothing else: an AI then does none of them, whatever another line says. */
export const refusesAI = (table: unknown, actions: readonly string[]): string | undefined => {
  const k = rowsIn(table).findIndex((_, i) => {
    const { acts } = partsOfLine(table, i)
    const all = ofLine(table, i).map(valuesOf)
    return literalAt(table, `${rowAt(i)}/then/effect`) === 'deny' && (acts === undefined || acts.names.some((name) => actions.includes(name))) && all.length > 0 && all.every((one) => one?.field === '$request.kind' && one.values.includes('agent') === (one.op === 'in'))
  })
  return k < 0 ? undefined : String(rowsIn(table)[k]?.['key'])
}

// ---- Whether whoever waits for a yes could do it with one

/** Whether a line says who it is for by name, by a list, or as the owners. */
const namesSome = (table: unknown, all: readonly unknown[]): boolean =>
  idsIn(all) !== undefined || all.some((node) => {
    const is = valuesOf(node)
    return (is?.field === '$actor.owner' && is.op === 'in' && is.values[0] === true) || (is?.field.startsWith('$input.') === true && UP.has(is.op) && aboutOf(table, node).caller && !aboutOf(table, node).record)
  })
const isOwners = (node: unknown): boolean => { const is = valuesOf(node); return is?.field === '$actor.owner' && is.op === 'in' && is.values[0] === true }

/**
 * What a line holds back until others have said yes, where no line is found that lets whoever it is for do it; undefined where there is one, or one that may be of them.
 * `owners`: but for a line of the owners. `mayAdd`: it names somebody, so a line for them can be made.
 */
export function undoneIn(table: unknown, i: number): { readonly names: readonly string[]; readonly owners: boolean; readonly mayAdd: boolean } | undefined {
  const { acts } = partsOfLine(table, i)
  const all = ofLine(table, i)
  if (acts === undefined || !waitsIn(table, i) || !saysWho(table, i)) return undefined
  const names = acts.names.filter((action) => !isLet(table, all, action, (node) => ownOf(node) === 'not'))
  const others = names.flatMap((action) => rowsIn(table).flatMap((_, k) => {
    const asks = asksOf(table, k, action)
    return asks === undefined || (asks !== 'unsure' && asks.some((node) => all.some((one) => isApart(node, one)))) ? [] : [asks !== 'unsure' && asks.some(isOwners) && !all.some(isOwners)]
  }))
  return names.length === 0 || others.includes(false) ? undefined : { names, owners: others.length > 0, mayAdd: namesSome(table, all) }
}
/**
 * The table with a line behind the `i`th that lets the same people do the same with the same records: in person, where that line says nothing of it and the sign-in tells, and
 * not on what they wrote themselves, unless that is what the line is about.
 */
export function alsoDo(table: unknown, i: number, { writers, unknown }: Ruled, title: string): { readonly table: unknown; readonly key: string } {
  const all = ofLine(table, i)
  const text = JSON.stringify(all)
  const apart = writers && !text.includes(`"${WRITERS}"`) && !text.includes('"created_by"') ? [{ not: { field: WRITERS, intersects: { set: [ME, { ref: '$actor.via' }] } } }] : []
  const person = unknown || text.includes('"$request.kind"') ? [] : [{ field: '$request.kind', eq: 'person' }]
  return addLine(table, { title, when: { all: [{ field: ACTION, in: partsOfLine(table, i).acts?.names ?? [] }, ...person, ...all, ...apart] }, then: { effect: 'allow' } }, i)
}

// ---- Who may ask for a yes, and who may give one: the rules of two resources of core, which their first tables leave to the owners

export const REQUEST = 'approval_request'
export const VOTE = 'approval'

/** The operations that a condition of one of the two rules is of: of a request by itself, and of a yes by the request that it answers, as this page writes them both. */
function operationsIn(table: unknown, node: unknown): readonly unknown[] | undefined {
  const is = valuesOf(node)
  if (is?.field === 'operation' && is.op === 'in') return is.values
  const read = is?.field.startsWith('$input.') === true && UP.has(is.op) ? inputsIn(table).get(is.field.slice('$input.'.length)) : undefined
  const count = isObject(read) && isObject(read['count']) ? read['count'] : {}
  const where = count['where']
  const parts: readonly unknown[] = isObject(where) && Array.isArray(where['all']) ? (where['all'] as unknown[]) : [where]
  if (count['resource'] !== REQUEST || !parts.some((part) => sameTable(part, { field: 'id', eq: { ref: '$record.approval_request_id' } }))) return undefined
  return parts.map(valuesOf).find((part) => part?.field === 'operation' && part.op === 'in')?.values
}
/** Who may make a record of `approval_request`, or of `approval`, by the rule of it in force, for these operations: the owners alone, or others too. */
export function mayMake(table: unknown, operations: readonly string[]): 'owners' | 'others' {
  if (!isObject(table)) return 'others'
  const isOther = (node: unknown) => { const of = operationsIn(table, node); return of !== undefined && !operations.some((one) => of.includes(one)) }
  return writersOf({ has: new Set(['create']), steps: [] }, { ...table, rows: rowsIn(table).filter((_, i) => !ofLine(table, i).some(isOther)) }) === 'owners' ? 'owners' : 'others'
}

const isSomebody = (id: string) => ({ field: '$actor.id', eq: id })
const among = (field: string, names: readonly string[]) => ({ field, ...(names.length === 1 ? { eq: names[0] } : { in: names }) })

/** A line that is put in another rule: what changes its table, and the key of the line. One that is there already is not put there twice. */
export type Puts = (table: unknown) => { readonly table: unknown; readonly key: string }
const put = (table: unknown, title: string, when: unknown) => {
  const there = rowsIn(table).find((row) => sameTable(row['when'], when))
  return there === undefined ? addLine(table, { title, when, then: { effect: 'allow' } }) : { table, key: String(there['key']) }
}
/** In the rule of `approval_request`: somebody asks for a yes to these operations, sees what they asked for and takes it back. */
export const putAsks = (id: string, operations: readonly string[], title: string): Puts => (table) => put(table, title, { all: [{ field: ACTION, in: ['get', 'list', 'create', 'cancel'] }, isSomebody(id), among('operation', operations), MINE] })
/** In the same: somebody sees what was asked for, to say yes or no to it. */
export const putSees = (id: string, operations: readonly string[], title: string): Puts => (table) => put(table, title, { all: [{ field: ACTION, in: SIGHT }, isSomebody(id), among('operation', operations)] })
/** In the rule of `approval`: somebody says yes or no to a request for these operations, sees what they said and takes it back. */
export const putGives = (id: string, operations: readonly string[], title: string): Puts => (table) => {
  const [next, name] = withInput(table, { count: { resource: REQUEST, where: { all: [{ field: 'id', eq: { ref: '$record.approval_request_id' } }, among('operation', operations)] } } }, ['asked_for'])
  return put(next, title, { all: [{ field: ACTION, in: ['get', 'list', 'create', 'delete'] }, isSomebody(id), { field: `$input.${name}`, gte: 1 }, MINE] })
}

/** In the same: whoever asked sees what was said to their own requests for these operations, a no and its reason too. */
export const putHears = (id: string, operations: readonly string[], title: string): Puts => (table) => {
  const [next, name] = withInput(table, { count: { resource: REQUEST, where: { all: [{ field: 'id', eq: { ref: '$record.approval_request_id' } }, among('operation', operations), MINE] } } }, ['asked_by_them'])
  return put(next, title, { all: [{ field: ACTION, in: SIGHT }, isSomebody(id), { field: `$input.${name}`, gte: 1 }] })
}

/** What is put in the rule of one resource. */
export interface Into {
  readonly resource: string
  readonly lines: readonly Puts[]
}
/** A table with the lines of another one that it does not have, and with the inputs they read. */
function withLines(table: unknown, from: unknown, keys: readonly string[]): unknown {
  const has = (key: unknown) => rowsIn(table).some((row) => row['key'] === key)
  const rows = rowsIn(from).filter((row) => keys.includes(String(row['key'])) && !has(row['key']))
  const inputs = [...inputsIn(from)].filter(([name]) => !inputsIn(table).has(name))
  const list = (at: string): number => { const of = literalAt(table, at); return Array.isArray(of) ? of.length : 0 }
  const next = inputs.reduce((one, [name, value], n) => insertAt(one, '/inputs', list('/inputs') + n, { name, value }), table)
  return rows.reduce((one, row, n) => insertAt(one, '/rows', list('/rows') + n, row), next)
}

/**
 * Puts lines in the drafts of other rules, which this person then reads, saves and puts in force on their pages: nothing is sent. Gives for each the address of its first line there; or
 * why there is none, and of which rule: this person may not change it, or the browser keeps nothing. What else was changed in such a draft stays, and an open box of it has the lines too.
 */
export async function draftsInto(hm: Hypermedia, person: string, facts: Facts, all: readonly Into[]): Promise<ReadonlyMap<string, string> | { readonly why: 'yes.may-not' | 'yes.not-kept'; readonly resource: string }> {
  const drafts: { readonly id: string; readonly draft: RuleDraft; readonly resource: string; readonly key: string }[] = []
  for (const { resource, lines } of all) {
    const path = await pathOfRule(hm, { resource }, new AbortController().signal)
    const read = path === undefined ? undefined : await readRule(hm, path, new AbortController().signal)
    if (read?.ok !== true || !mayEdit(read.data) || read.data.active === undefined) return { why: 'yes.may-not', resource }
    const { rule, active } = read.data
    const id = textOf(rule, 'id')
    const kept = ruleDraftOf(person, id)
    const draft: RuleDraft = kept ?? { from: active.id, inForce: active.id, table: canonicalJson(member(active.doc, 'table')), reason: '' }
    let table = parseJson(draft.table)
    const keys = lines.map((line) => {
      const made = line(table)
      table = made.table
      return made.key
    })
    const box = draft.box === undefined ? undefined : { ...draft.box, table: canonicalJson(withLines(parseJson(draft.box.table), table, keys)) }
    drafts.push({ id, resource, key: keys[0] ?? '', draft: { ...draft, ...(box === undefined ? {} : { box }), name: titleOfRule(rule, facts), table: canonicalJson(table), made: kept === undefined || kept.made === 'new' ? 'new' : 'beside', line: keys[0] ?? '' } })
  }
  for (const { id, draft, resource } of drafts) if (!keepRuleDraft(person, id, draft)) return { why: 'yes.not-kept', resource }
  return new Map(drafts.map(({ id, resource, key }) => [resource, `${editOfRule(id)}#${encodeURIComponent(`row-${key}`)}`]))
}
