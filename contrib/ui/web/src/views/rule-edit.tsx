// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The page on which a rule is changed: its lines in a table (rule-lines.tsx), of which one is open and changed under its row (rule-line.tsx), with the box of the conditions that no
// card says (condition-box.tsx). What comes of it is another version (version-edit.tsx).
import { CircleAlert } from 'lucide-react'
import { use, useEffect, useEffectEvent, useMemo, useRef, useState, useSyncExternalStore } from 'react'
import { toast } from 'sonner'
import { Actors } from '../components/actor'
import { Bars, useTermsOf } from '../components/rule'
import { hashNow, onHash, rowId } from '../components/drawn'
import { type Changing, ChangingContext, type Typing } from '../components/rule-value'
import { TryIt, mayTry, trialOfRule } from '../components/try-it'
import { Alert, AlertDescription } from '../components/ui/alert'
import { t } from '../i18n'
import { who } from '../logic/actors'
import { type ResourcePage, useReadables, useResource } from '../logic/catalogue'
import { useHypermedia } from '../logic/client'
import { type Name, namesIn } from '../logic/condition'
import { type Counting, NO_COUNT, countingIn, readersOf, textOfCounting } from '../logic/count'
import type { RuleDraft } from '../logic/drafts'
import { FactsContext, titleOfRule } from '../logic/facts'
import { member, textOf } from '../logic/fields'
import { type Asked, type Fresh, freshened, openLine as withOpenLine } from '../logic/questions'
import { piecesOf } from '../logic/cells'
import { idsOfTable } from '../logic/rule'
import { fieldsIn, readyCount, readyIn } from '../logic/rule-also'
import { addCondition, changedLines, foundIn, linesAt, literalAt, partsOfLine, putAt, mayPut, rowAt, sameTable, settled, stillToSay, unfinishedIn } from '../logic/rule-edit'
import { RULES, type RuleRead, mayEdit } from '../logic/rule-read'
import { wouldSave } from '../logic/rule-save'
import { type Held, headOf, isObject, placesOf, rowsIn, tableWords } from '../logic/words'
import { useLocation } from '../router'
import { type Control, type Doc, type Problem, type WriteMethod, canonicalJson, isWrite, parseJson } from '../sdk'
import { type Boxed, ConditionBox } from './condition-box'
import { CountBox } from './count-box'
import { New } from './record-form'
import { type Aim, type Checked, Lines, Values, addressOf, openLine } from './rule-lines'
import { StillWaiting } from './rule-yes'
import { WhatItCounts } from './rule-counts'
import type { AsksAndGives, Changes } from './rule-parts'
import { type EditableProps, NotToBeChanged, ReadToEdit, VersionPage, useVersion, whyNot } from './version-edit'

/** A new version of a rule: the rule that the address names, whose values are changed; with none, the form of a version. */
export function RuleEdit(of: { plural: string; title: string; one: string }) {
  const query = new URLSearchParams(useLocation().split('?')[1])
  const [rule, from] = [query.get('decision_id') ?? '', query.get('from') ?? '']
  return /^[\w-]+$/.test(rule) ? <ReadToEdit key={`${rule} ${from}`} list={RULES} id={rule} from={from} as={Editable} /> : <New {...of} />
}

function Editable({ data: { read, from: docs }, from, draft, again }: EditableProps) {
  const name = titleOfRule(read.rule, use(FactsContext))
  const asked = from === '' ? read.active?.doc : docs.get(from)
  const why = whyNot(read, from, asked)
  if (why !== undefined || asked === undefined || read.createVersion === undefined || (from === '' && !mayEdit(read))) {
    return <NotToBeChanged read={read} name={name} why={why ?? 'edit.may-not'} again={again} />
  }
  return <Editor read={read} docs={docs} asked={asked} draft={draft} create={read.createVersion} name={name} />
}

// ---- What is being changed

/** The table as it is now, and the version it was changed from. */
interface At {
  readonly table: unknown
  readonly from: Doc
}
const startOf = (from: Doc): At => ({ table: parseJson(canonicalJson(member(from, 'table'))), from }) // (read from a text: no object is in two places of it)

/** What was kept of it in this tab; undefined when there is nothing. Where the version it began with is not there any more, it goes on from the one that is asked for. */
function restored(draft: RuleDraft | undefined, docs: ReadonlyMap<string, Doc>, asked: Doc): At | undefined {
  if (draft === undefined) return undefined
  const from = docs.get(draft.from) ?? asked
  try {
    const table = parseJson(draft.table)
    return isObject(table) ? { table, from } : undefined
  } catch {
    return undefined
  }
}

/** The box of the conditions of a line as it was left; undefined where that line is not there. */
function boxedIn(draft: RuleDraft | undefined, table: unknown): Boxed | undefined {
  const { line = '', at = '', table: text = '', count } = draft?.box ?? {}
  try {
    const held = parseJson(text)
    return isObject(held) && [table, held].every((one) => rowsIn(one).some((row) => row['key'] === line)) ? { line, at: at === '' ? undefined : at, table: held, count: countingIn(count) } : undefined
  } catch {
    return undefined
  }
}

/** What is known of the lines that were made here and not saved yet, by their keys. */
type FreshLines = Readonly<Record<string, Fresh>>
function freshIn(draft: RuleDraft | undefined): FreshLines {
  const held = draft?.fresh === undefined ? undefined : parseJson(draft.fresh)
  return !isObject(held) ? {} : Object.fromEntries(Object.entries(held).map(([line, one]): [string, Fresh] => [line, isObject(one) ? { ...(one['brought'] === true && { brought: true }), ...(one['how'] === true && { how: true }) } : {}]))
}

type Yeses = Readonly<Record<string, AsksAndGives>>
const NOBODY: AsksAndGives = { asker: '', giver: '' }
/** Whom somebody had chosen for a yes, by the line. */
function yesesIn(draft: RuleDraft | undefined): Yeses {
  const held = draft?.yeses === undefined ? undefined : parseJson(draft.yeses)
  return !isObject(held) ? {} : Object.fromEntries(Object.entries(held).map(([line, one]) => [line, isObject(one) ? { asker: textOf(one, 'asker'), giver: textOf(one, 'giver') } : NOBODY]))
}

interface EditorProps {
  read: RuleRead
  docs: ReadonlyMap<string, Doc>
  /** The version that the address asks for: that in force when it names none. */
  asked: Doc
  draft: RuleDraft | undefined
  create: Control<WriteMethod>
  name: string
}

const idOf = (version: Doc | undefined): string => (version === undefined ? '' : textOf(version, 'id'))

function Editor({ read, docs, asked: begins, draft, create, name }: EditorProps) {
  const hm = useHypermedia()
  const rule = textOf(read.rule, 'id')
  const resource = textOf(read.rule, 'resource') === '' ? undefined : textOf(read.rule, 'resource')

  const [kept] = useState(() => restored(draft, docs, begins))
  const [now, setNow] = useState<At>(() => kept ?? startOf(begins))
  const [past, setPast] = useState<readonly (At & { readonly fresh: FreshLines })[]>([])
  const [typing, setTyping] = useState<Typing | undefined>(kept === undefined ? undefined : draft?.typing)
  const [box, setBox] = useState<Boxed | undefined>(() => (kept === undefined ? undefined : boxedIn(draft, kept.table)))
  /** What is counted, in the box that is open on the page itself, and what it was when it was opened. */
  const [counting, setCounting] = useState<Counting | undefined>(() => (kept === undefined ? undefined : countingIn(draft?.count)))
  const [counted, setCounted] = useState(counting)
  const [yeses, setYeses] = useState<Yeses>(() => yesesIn(draft))
  const [fresh, setFresh] = useState<FreshLines>(() => (kept === undefined ? {} : freshIn(draft)))
  const [checked, setChecked] = useState<Checked>()
  /** The line that was taken away last, until something else is done. */
  const [gone, setGone] = useState<{ readonly key: string; readonly name: string; readonly before: string | undefined }>()
  /** What has the focus again when the box of the conditions is closed. */
  const pressed = useRef<Element | null>(null)
  const [aim, setAim] = useState<Aim>()
  /** How often something was taken back. */
  const [turn, setTurn] = useState(0)

  const base = useMemo(() => startOf(now.from).table, [now.from])
  const dirty = !sameTable(base, now.table)
  /** Something was typed in the box: one that was only opened is no change. */
  const isTyped = typing !== undefined && typing.held !== typing.first
  const boxedAt = box === undefined ? -1 : rowsIn(now.table).findIndex((row) => row['key'] === box.line)
  const isBoxed = box !== undefined && ((box.count !== undefined && !sameTable(box.count, NO_COUNT)) || !sameTable(settled(box.table, now.table, boxedAt), settled(now.table, now.table, boxedAt)))
  const isCounted = counting !== undefined && !sameTable(counting, counted)
  const holds = dirty || isTyped || isBoxed || isCounted
  const ready = kept === undefined ? undefined : draft?.ready
  const made = readyCount(readyIn(draft), now.table)

  /** What there is to keep, for a page that goes without a word. */
  const own = useMemo(() => ({ table: canonicalJson(now.table), ...(typing === undefined || !isTyped ? {} : { typing: { at: typing.at, held: typing.held } }), ...(isBoxed ? { box: { line: box.line, at: box.at ?? '', table: canonicalJson(box.table), ...(box.count === undefined ? {} : { count: textOfCounting(box.count) }) } } : {}), ...(isCounted ? { count: textOfCounting(counting) } : {}), ...(Object.keys(yeses).length === 0 ? {} : { yeses: JSON.stringify(yeses) }), ...(Object.keys(fresh).length === 0 ? {} : { fresh: JSON.stringify(fresh) }), ...(ready === undefined ? {} : { ready }) }), [now, typing, isTyped, box, isBoxed, counting, isCounted, yeses, fresh, ready])
  const terms = useTermsOf(resource, now.table)
  const unfinished = useMemo(() => unfinishedIn(now.table), [now.table])
  /** The line that is open, which the page of a trial leads back to. It stays where it was drawn, and every line has its number by that. */
  const here = useSyncExternalStore(onHash, hashNow)
  const [held, setHeld] = useState<Held>()
  const words = useMemo(() => (terms === undefined ? undefined : tableWords(now.table, resource, terms, placesOf(now.table), held)), [now.table, resource, terms, held])
  const openRow = words?.rows.find((row) => rowId(row.key) === here)
  if (words !== undefined && openRow?.key !== held?.key) setHeld(openRow === undefined ? undefined : { key: openRow.key, head: headOf(openRow) as Held['head'] })
  const changed = useMemo(() => changedLines(base, now.table), [base, now.table])
  /** What a refusal says of the table, at its place; undefined when it says nothing of what was sent. */
  const faultsIn = (problem: Problem): Extract<Checked, { state: 'bad' }> | undefined =>
    problem.errors === undefined || problem.errors.length === 0 || words === undefined ? undefined : { state: 'bad', ...foundIn(problem.errors, now.table, words) }
  const version = useVersion({
    read, docs, draft: kept === undefined ? undefined : draft, create, name, from: now.from, dirty, holds, written: own, body: () => ({ table: now.table }),
    onRefused: (problem) => { const faults = faultsIn(problem); if (faults !== undefined) setChecked(faults); return faults !== undefined },
  })
  const { saving, seen, inForce, other, overRef, keptRef, leaveFor } = version
  const ids = useMemo(() => [...(other === undefined ? [] : [who(textOf(other.rule, 'updated_by'))]), ...(words === undefined ? [] : idsOfTable(words))], [other, words])

  const page = useResource(resource)
  const readables = useReadables(resource)
  const names = useMemo(() => {
    if (terms === undefined || readables === undefined) return undefined
    return readables === 'failed' ? NO_NAMES : namesIn(readables, box?.table ?? now.table, terms)
  }, [terms, readables, box, now.table])
  const actions = useMemo(() => (readables === undefined || readables === 'failed' ? undefined : readables.find((one) => one.name === '$request.action')?.among) ?? NONE, [readables])

  /** The place that was changed last: a title that is typed is one change, however many letters it has. */
  const last = useRef('')
  const go = (next: At, at = '', isOneMore = at.endsWith('/title')) => {
    if (saving) return
    if (at === '' || at !== last.current) setPast([...past.slice(-49), { ...now, fresh }])
    last.current = isOneMore ? at : ''
    setNow(next)
    setTyping(undefined)
    setBox(undefined)
    setCounting(undefined)
    setChecked(undefined)
    version.touch()
    setGone(undefined)
  }
  const put = (at: string, value: unknown) => {
    const table = putAt(now.table, at, value)
    if (sameTable(table, now.table)) setTyping(undefined)
    else go({ ...now, table }, at)
  }
  const nameOf = (key: string): string => {
    const row = words?.rows.find((one) => one.key === key)
    return row?.title ?? row?.name ?? key
  }
  const changing: Changing = { typing, onType: setTyping, onClaim: (at, by) => { setTyping((one) => (one?.at === at && one.by === undefined ? { ...one, by } : one)) }, literal: (at) => literalAt(now.table, at), onTake: put, lines: (at) => linesAt(now.table, at).map(nameOf) }

  const { unknown } = use(FactsContext)
  const asked = useMemo((): Asked => ({ names: names ?? NO_NAMES, actions, steps: page === undefined || page === 'failed' ? NONE : page.ruled.steps.map(({ name: step }) => step).filter((step) => actions.includes(step)), operations: page === undefined || page === 'failed' ? NO_OPERATIONS : page.operations, unknown }), [names, actions, page, unknown])
  const fields = useMemo(() => (page === undefined || page === 'failed' ? undefined : fieldsIn(now.table, page.ruled.fields)?.fields), [now.table, page])
  /** Whether a save takes these conditions as deep as they stand in each other; where it does not, that is said and nothing is changed. */
  const nests = (table: unknown): boolean => {
    const may = mayPut(now.table, table)
    if (!may) toast.error(t('line.deep-stays'))
    return may
  }
  const changes: Changes | undefined =
    resource === undefined || terms === undefined || page === undefined || page === 'failed' || readables === undefined
      ? undefined
      : {
          resource,
          terms,
          page,
          names: readables === 'failed' ? undefined : names,
          actions,
          nameOf,
          asked,
          fields,
          turn,
          isNew: (line) => fresh[line] !== undefined,
          onTable: (table, typed = '', at) => {
            if (sameTable(table, now.table) || !nests(table)) return
            go({ ...now, table }, typed, typed !== '')
            if (at !== undefined) setAim({ line: undefined, to: 'place', at })
          },
          onLine: (table, line, isFlow, isHow = false) => {
            const mine = fresh[line]
            const i = rowsIn(table).findIndex((row) => row['key'] === line)
            const next = mine === undefined ? undefined : freshened(table, i, { ...mine, ...(isHow ? { how: true as const } : {}) }, asked, isFlow)
            if (!nests(next?.table ?? table)) return
            if (next !== undefined) setFresh({ ...fresh, [line]: next.fresh })
            if (!sameTable(next?.table ?? table, now.table)) go({ ...now, table: next?.table ?? table })
          },
          onMore: (table, line, as) => {
            if (as !== undefined) setFresh({ ...fresh, [line]: {} })
            go({ ...now, table })
            if (as === 'ready') return
            openLine(rowId(line))
            setAim({ line, to: as === 'open' ? 'open' : 'line' })
          },
          onDone: (line) => { openLine(undefined); setAim({ line, to: 'button' }) },
          earlier: [...past.map(({ table }) => table).toReversed(), base],
          onTake: (table, key, called, drawn = []) => {
            // (the line that stood behind it is the next)
            const at = drawn.indexOf(key)
            const isThere = (one: string | undefined) => one !== undefined && one !== key && rowsIn(table).some((row) => row['key'] === one)
            const before = drawn.slice(at + 1).find(isThere)
            go({ ...now, table })
            setGone({ key, name: called, before })
            openLine(undefined)
            setAim({ line: before ?? drawn.slice(0, Math.max(at, 0)).findLast(isThere), to: 'button' })
          },
          onAway: leaveFor,
          yeses: { of: (line) => yeses[line] ?? NOBODY, onPick: (line, they) => { setYeses((all) => ({ ...all, [line]: they })) } },
          onBox: (line, at) => {
            if (saving) return
            const i = rowsIn(now.table).findIndex((row) => row['key'] === line)
            pressed.current = document.activeElement
            // (it opens at the first condition of when; where there is none, one is begun: a name that is pressed there takes the place of no "who")
            const first = at ?? piecesOf(now.table, i).find(({ cell }) => cell === 'when')?.at
            const table = first === undefined ? addCondition(now.table, i) : now.table
            setTyping(undefined)
            setBox({ line, table, at: first ?? partsOfLine(table, i).conditions.at(-1) })
          },
        }
  /** The table that was asked about last: an answer about another one, for it was changed meanwhile, says nothing of this one. */
  const asking = useRef<unknown>(undefined)
  async function check() {
    if (unfinished.length > 0) {
      setChecked({ state: 'bad', rest: [], found: unfinished.map((one) => ({ detail: stillToSay(one), line: one.key })) })
      return
    }
    setChecked({ state: 'busy' })
    const table = now.table
    asking.current = table
    const settle = (next: Checked) => {
      if (asking.current === table) setChecked((before) => (before?.state === 'busy' ? next : before))
    }
    const said = await wouldSave(hm, { decision_id: rule, table })
    settle(said.ok ? { state: 'good', version: { ...said.record, table } } : ((said.faults ? faultsIn(said.problem) : undefined) ?? { state: 'unknown', problem: said.problem }))
  }

  const undo = () => {
    const [before] = past.slice(-1)
    if (before === undefined || saving) return
    if (gone !== undefined) setAim({ line: gone.key, to: 'button' }) // (it is there again)
    setGone(undefined)
    setPast(past.slice(0, -1))
    setNow({ table: before.table, from: before.from })
    setFresh(before.fresh)
    setTurn(turn + 1)
    setTyping(undefined)
    setChecked(undefined)
    last.current = ''
  }
  const counts = counting?.input
  /** The lines that read the number whose box is open: what they do, and whether one of them refuses. */
  const readers = useMemo(() => {
    const { lines } = readersOf(now.table, counts ?? '')
    const some = rowsIn(now.table).flatMap((row, i) => (lines.includes(String(row['key'])) ? [i] : []))
    return { lines, actions: [...new Set(some.flatMap((i) => partsOfLine(now.table, i).acts?.names ?? actions))], refuse: some.some((i) => literalAt(now.table, `${rowAt(i)}/then/effect`) === 'deny') }
  }, [now.table, counts, actions])
  // (the way back from a sign-in names no line: the one in which something was typed is then open)
  const startAt = useEffectEvent(() => {
    const at = box === undefined ? typing?.at : rowAt(boxedAt)
    if (at !== undefined && hashNow() === '') openLine(addressOf(now.table, at))
  })
  useEffect(() => {
    startAt()
  }, [])
  const drawn = { table: now.table, base, changed, checked, onTitle: put, aim, onAim: setAim }
  const how = t(!dirty ? 'edit.unchanged' : changed.size === 0 ? 'edit.changed-else' : 'edit.changed', { count: changed.size })
  return (
    <Actors ids={ids}>
      <VersionPage
        of={version}
        says={[how, ...(unfinished.length === 0 ? [] : [t('line.unfinished', { names: unfinished.map(({ key }) => `“${nameOf(key)}”`).join(', ') })])]}
        resource={resource}
        asked={begins}
        hasPast={past.length > 0}
        isOther={inForce !== undefined && !sameTable(now.table, member(inForce, 'table'))}
        isChecking={checked?.state === 'busy'}
        isWhole={unfinished.length === 0}
        onUndo={undo}
        onCheck={() => { void check() }}
        onBegin={(from) => { if (from !== undefined) go(startOf(from)) }}
        buttons={mayTry(read.rule) && (
          <TryIt to={`${trialOfRule(rule, { from: idOf(now.from), ...(dirty ? { draft: '1' as const } : {}) })}${here === '' ? '' : `#${encodeURIComponent(here)}`}`} onLeave={() => { overRef.current = keptRef.current }} />
        )}
      >
        {draft?.made !== undefined && !seen && made > 0 && (
          <Alert role="note">
            <CircleAlert aria-hidden="true" />
            <AlertDescription className="text-foreground">{t(draft.made === 'new' ? 'yes.made' : 'yes.made-beside', { count: made })}</AlertDescription>
          </Alert>
        )}
        <StillWaiting rule={rule} />
        {words === undefined ? (
          <Bars />
        ) : (
          <ChangingContext value={changing}>
            <div inert={saving} className="min-w-0">
              {resource === undefined ? <Values {...drawn} words={words} /> : changes === undefined ? <Bars /> : (
                <Lines
                  {...drawn}
                  words={words}
                  changes={changes}
                  held={held}
                  gone={gone}
                  onUndo={undo}
                  onAdd={() => {
                    const { table, key } = withOpenLine(now.table, fields)
                    setFresh({ ...fresh, [key]: {} })
                    go({ ...now, table })
                    openLine(rowId(key))
                    setAim({ line: key, to: 'line' })
                  }}
                />
              )}
            </div>
            {resource !== undefined && (
              <div inert={saving} className="min-w-0">
                <WhatItCounts
                  resource={resource}
                  table={now.table}
                  nameOf={nameOf}
                  onTable={(table) => {
                    go({ ...now, table })
                    // (the button went with what it took away)
                    setTimeout(() => { if (document.activeElement === document.body) document.querySelector<HTMLElement>('[data-counts], [data-chosen], [data-add]')?.focus() })
                  }}
                  onOpen={(of) => {
                    if (saving) return
                    pressed.current = document.activeElement
                    setTyping(undefined)
                    setCounted(of)
                    setCounting(of)
                  }}
                />
              </div>
            )}
          </ChangingContext>
        )}
        {counting !== undefined && counted !== undefined && box === undefined && resource !== undefined && (
          <CountBox
            counting={counting}
            begun={counted}
            table={now.table}
            rule={rule}
            resource={resource}
            control={controlOf(read.rule)}
            actions={readers.actions}
            isRefusal={readers.refuse}
            lines={readers.lines.map(nameOf)}
            onChange={setCounting}
            onPut={({ table }) => { if (sameTable(table, now.table)) setCounting(undefined); else go({ ...now, table }) }}
            onLeave={() => { setCounting(undefined) }}
            onClosed={() => {
              const at = pressed.current
              const to = at instanceof HTMLElement && at.isConnected ? at : document.querySelector<HTMLElement>('[data-counts]')
              to?.focus()
            }}
          />
        )}
        {box !== undefined && boxedAt >= 0 && resource !== undefined && names !== undefined && (
          <ConditionBox
            boxed={box}
            i={boxedAt}
            base={now.table}
            name={nameOf(box.line)}
            rule={rule}
            resource={resource}
            names={names}
            actions={actions}
            operations={page === undefined || page === 'failed' ? NO_OPERATIONS : page.operations}
            control={controlOf(read.rule)}
            linesOf={(at) => linesAt(box.table, at).map(nameOf)}
            onChange={setBox}
            onPut={(table) => {
              if (sameTable(table, now.table)) setBox(undefined)
              else go({ ...now, table })
            }}
            onLeave={() => { setBox(undefined) }}
            onClosed={() => {
              const button = pressed.current
              const to = button instanceof HTMLElement && button.isConnected ? button : document.querySelector<HTMLElement>('[data-chosen]')
              to?.focus()
            }}
          />
        )}
      </VersionPage>
    </Actors>
  )
}

const NONE: readonly string[] = []
const NO_NAMES: readonly Name[] = []
const NO_OPERATIONS: ResourcePage['operations'] = new Map()
const controlOf = (rule: Doc): Control<WriteMethod> | undefined => {
  const control = rule._controls?.['evaluate']
  return control !== undefined && isWrite(control) ? control : undefined
}
