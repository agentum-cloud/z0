// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The page on which a rule is changed: the lines on the left, the one that is chosen on the right (rule-line.tsx), with the box of its conditions (condition-box.tsx) and
// each value a button in its sentence. What comes of it is another version, which changes nothing until it is put in force on its own page. What was changed is kept in the tab until it is
// saved or thrown away (logic/drafts.ts).
import { CircleAlert, CircleCheck, LoaderCircle, Lock, Save, Undo2, Users } from 'lucide-react'
import { type RefObject, use, useEffect, useEffectEvent, useId, useMemo, useRef, useState, useSyncExternalStore } from 'react'
import { toast } from 'sonner'
import { Actors, Id } from '../components/actor'
import { Fault } from '../components/fault'
import { type FormNotice, NoticeOfForm, keepsWhatWasTyped } from '../components/form-notice'
import { Link } from '../components/link'
import { Notice } from '../components/notice'
import { ProblemPanel, ProblemScreen } from '../components/problem'
import { Bars, Called, DifferenceOf, ICONS, Sentence, TONES, hashNow, onHash, rowId, useDifference, useTermsOf } from '../components/rule'
import { type Changing, ChangingContext, type Typing } from '../components/rule-value'
import { TryIt, mayTry, trialOfRule } from '../components/try-it'
import { Alert, AlertDescription, AlertTitle } from '../components/ui/alert'
import { Badge } from '../components/ui/badge'
import { Button } from '../components/ui/button'
import { Card, CardContent } from '../components/ui/card'
import { Input } from '../components/ui/input'
import { timeText } from '../components/waits'
import { t } from '../i18n'
import { cn } from '../lib/cn'
import { who } from '../logic/actors'
import { type ResourcePage, useReadables, useResource } from '../logic/catalogue'
import { useHypermedia } from '../logic/client'
import { type Name, namesIn } from '../logic/condition'
import { type Counting, NO_COUNT, countingIn, readersOf, textOfCounting } from '../logic/count'
import { PersonContext, type RuleDraft, keepRuleDraft, ruleDraftOf } from '../logic/drafts'
import { FactsContext, titleOfRule } from '../logic/facts'
import { isTold, member, textOf } from '../logic/fields'
import { useLoad } from '../logic/load'
import { type Owned, renamed } from '../logic/line-names'
import { type Answers, BEGIN } from '../logic/questions'
import { idsOfTable, warningsOf } from '../logic/rule'
import { readyCount, readyIn } from '../logic/rule-also'
import { type Found, addCondition, changedLines, foundIn, linesAt, literalAt, openIn, partsOfLine, putAt, rowAt, sameTable, settled, stillToSay, unfinishedIn } from '../logic/rule-edit'
import { type EditRead, RULES, type RuleRead, inForceNow, mayEdit, readEdit, unreadOf } from '../logic/rule-read'
import { wouldSave } from '../logic/rule-save'
import { STAYS, type Sent, isAgain, runnerOf } from '../logic/run'
import { HEADS, type RowWords, type TableWords, headOf, isObject, placesOf, plain, rowsIn, tableWords } from '../logic/words'
import { PrefixContext, navigate, toHref, useLocation } from '../router'
import { type Control, type Doc, type Problem, type WriteMethod, canonicalJson, isWrite, parseJson } from '../sdk'
import { type Boxed, ConditionBox } from './condition-box'
import { CountBox } from './count-box'
import { useLeave } from './expression'
import { New } from './record-form'
import { Loading, Page, Warnings, titleOfVersion } from './rule'
import { AddLine } from './rule-ask'
import { StillWaiting } from './rule-yes'
import { ChangingLine, Chosen } from './rule-line'
import { WhatItCounts } from './rule-counts'
import { AddALine, type AsksAndGives, type Changes, Opens, useNaming } from './rule-parts'

/** A new version of a rule: the rule that the address names, whose values are changed; with none, the form of a version. */
export function RuleEdit(of: { plural: string; title: string; one: string }) {
  const query = new URLSearchParams(useLocation().split('?')[1])
  const [rule, from] = [query.get('decision_id') ?? '', query.get('from') ?? '']
  return /^[\w-]+$/.test(rule) ? <Reading key={`${rule} ${from}`} rule={rule} from={from} /> : <New {...of} />
}

function Reading({ rule, from }: { rule: string; from: string }) {
  const person = use(PersonContext)
  const [draft] = useState(() => ruleDraftOf(person, rule))
  const loaded = useLoad(`${RULES}/${rule}#${[from, draft?.from ?? '', draft?.inForce ?? ''].join(',')}`, readEdit)
  if (loaded.state === 'loading') return <Loading />
  if (loaded.state === 'failed') return <ProblemScreen problem={loaded.problem} again={loaded.again} />
  return <Editable data={loaded.data} from={from} draft={draft} again={loaded.again} />
}

/** Why the values of a rule are not to be changed by this person, or from this version. */
function whyNot(read: RuleRead, from: string, start: Doc | undefined): string | undefined {
  if (read.versions === undefined) return 'edit.unread'
  if (read.mayWrite !== true) return 'edit.may-not'
  const unread = unreadOf(read)
  if (unread !== undefined) return `rule.${unread}`
  if (start !== undefined) return undefined
  return from === '' ? 'edit.none' : 'rule.unread-version'
}

function Editable({ data: { read, from: docs }, from, draft, again }: { data: EditRead; from: string; draft: RuleDraft | undefined; again: () => void }) {
  const name = titleOfRule(read.rule, use(FactsContext))
  const asked = from === '' ? read.active?.doc : docs.get(from)
  const why = whyNot(read, from, asked)
  if (why !== undefined || asked === undefined || read.createVersion === undefined || (from === '' && !mayEdit(read))) {
    return (
      <Notice
        icon={Lock}
        title={t('edit.not', { name })}
        action={
          <div className="flex flex-wrap justify-center gap-2">
            {read.versions === undefined && <Button onClick={again}>{t('problem.again')}</Button>}
            <Button asChild variant="outline">
              <Link to={`${RULES}/${textOf(read.rule, 'id')}`}>{t('edit.to-rule')}</Link>
            </Button>
          </div>
        }
      >
        {t(why ?? 'edit.may-not')}
      </Notice>
    )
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

/** The answers of which a line was being made; undefined where there were none. */
function askedIn(draft: RuleDraft | undefined): Answers | undefined {
  if (draft?.asked === undefined) return undefined
  const held = parseJson(draft.asked)
  return isObject(held) ? { ...BEGIN, ...held } : undefined
}

/** The line that is chosen is the one the address names. */
const toHash = (row: string) => { window.location.hash = encodeURIComponent(row) }

type Yeses = Readonly<Record<string, AsksAndGives>>
const NOBODY: AsksAndGives = { asker: '', giver: '' }
/** Whom somebody had chosen for a yes, by the line. */
function yesesIn(draft: RuleDraft | undefined): Yeses {
  const held = draft?.yeses === undefined ? undefined : parseJson(draft.yeses)
  return !isObject(held) ? {} : Object.fromEntries(Object.entries(held).map(([line, one]) => [line, isObject(one) ? { asker: textOf(one, 'asker'), giver: textOf(one, 'giver') } : NOBODY]))
}

type Checked = { readonly state: 'busy' } | { readonly state: 'good'; readonly version: object } | { readonly state: 'bad'; readonly found: readonly Found[]; readonly rest: readonly string[] } | { readonly state: 'unknown'; readonly problem: Problem }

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

function Editor({ read, docs, asked, draft, create, name }: EditorProps) {
  const hm = useHypermedia()
  const runner = runnerOf(hm)
  const prefix = use(PrefixContext)
  const person = use(PersonContext)
  const rule = textOf(read.rule, 'id')
  const resource = textOf(read.rule, 'resource') === '' ? undefined : textOf(read.rule, 'resource')

  const [kept] = useState(() => restored(draft, docs, asked))
  const [now, setNow] = useState<At>(() => kept ?? startOf(asked))
  const [past, setPast] = useState<readonly At[]>([])
  const [typing, setTyping] = useState<Typing | undefined>(kept === undefined ? undefined : draft?.typing)
  const [box, setBox] = useState<Boxed | undefined>(() => (kept === undefined ? undefined : boxedIn(draft, kept.table)))
  /** What is counted, in the box that is open on the page itself, and what it was when it was opened. */
  const [counting, setCounting] = useState<Counting | undefined>(() => (kept === undefined ? undefined : countingIn(draft?.count)))
  const [counted, setCounted] = useState(counting)
  const [yeses, setYeses] = useState<Yeses>(() => yesesIn(draft))
  const [answers, setAnswers] = useState<Answers | undefined>(() => (kept === undefined ? undefined : askedIn(draft)))
  /** What was answered already when the questions were opened. */
  const [begun, setBegun] = useState(BEGIN)
  const [reason, setReason] = useState(kept === undefined ? '' : (draft?.reason ?? ''))
  /** What is in force as far as this person has been told, and what it is by now when that is another. */
  const [told, setTold] = useState<Doc | undefined>(read.active?.doc)
  const [other, setOther] = useState<{ readonly rule: Doc; readonly version: Doc; readonly was: Doc | undefined } | undefined>(() =>
    kept === undefined || draft === undefined || read.active === undefined || draft.inForce === read.active.id ? undefined : { rule: read.rule, version: read.active.doc, was: docs.get(draft.inForce) },
  )
  const sent = useRef<Sent | undefined>(kept === undefined ? undefined : draft?.sent)
  const [checked, setChecked] = useState<Checked>()
  const [saving, setSaving] = useState(false)
  const [notice, setNotice] = useState<FormNotice>()
  const [fault, setFault] = useState<string>()
  /** The line that was taken away last, until something else is done. */
  const [gone, setGone] = useState<{ readonly key: string; readonly name: string }>()
  /** What has the focus again when the box of the conditions is closed. */
  const pressed = useRef<Element | null>(null)
  /** What has the focus when the questions are closed: their button, the line that was made of them, or the box that is opened at it. */
  const after = useRef<'ask' | 'chosen' | 'box'>('ask')

  const base = useMemo(() => startOf(now.from).table, [now.from])
  const dirty = !sameTable(base, now.table)
  /** Something was typed in the box: one that was only opened is no change. */
  const isTyped = typing !== undefined && typing.held !== typing.first
  const boxedAt = box === undefined ? -1 : rowsIn(now.table).findIndex((row) => row['key'] === box.line)
  const isBoxed = box !== undefined && ((box.count !== undefined && !sameTable(box.count, NO_COUNT)) || !sameTable(settled(box.table, now.table, boxedAt), settled(now.table, now.table, boxedAt)))
  const isCounted = counting !== undefined && !sameTable(counting, counted)
  const isAnswered = answers !== undefined && !sameTable(answers, begun)
  const holds = dirty || isTyped || isBoxed || isCounted || isAnswered
  /** Whether the storage of the tab has taken it, which it may refuse. */
  const keptRef = useRef(true)
  const { question, over: overRef } = useLeave(holds, () => keptRef.current)
  const bodyNow = () => ({ decision_id: rule, table: now.table, ...(reason.trim() === '' ? {} : { reason: reason.trim() }) })
  const [opened] = useState<FormNotice | undefined>(() => (kept === undefined || draft?.made !== undefined ? undefined : { kind: 'draft', left: [], lost: draft?.sent?.doubt !== true ? undefined : isAgain(draft.sent, create, bodyNow) ? 'safe' : 'look' }))
  const [seen, setSeen] = useState(false)
  const ready = kept === undefined ? undefined : draft?.ready
  const made = readyCount(readyIn(draft), now.table)

  /** What there is to keep, for a page that goes without a word. */
  const written = useMemo((): RuleDraft => ({ name, from: idOf(now.from), inForce: idOf(other === undefined ? told : other.was), table: canonicalJson(now.table), reason, ...(typing === undefined || !isTyped ? {} : { typing: { at: typing.at, held: typing.held } }), ...(isBoxed ? { box: { line: box.line, at: box.at ?? '', table: canonicalJson(box.table), ...(box.count === undefined ? {} : { count: textOfCounting(box.count) }) } } : {}), ...(isCounted ? { count: textOfCounting(counting) } : {}), ...(Object.keys(yeses).length === 0 ? {} : { yeses: JSON.stringify(yeses) }), ...(isAnswered ? { asked: canonicalJson(answers) } : {}), ...(ready === undefined ? {} : { ready }) }), [now, other, told, reason, typing, isTyped, box, isBoxed, counting, isCounted, yeses, answers, isAnswered, ready, name])
  const saved = useRef(false)
  const keep = (draftNow: RuleDraft) => {
    if (saved.current) return
    keptRef.current = keepRuleDraft(person, rule, holds || sent.current?.doubt === true ? { ...draftNow, ...(sent.current === undefined ? {} : { sent: sent.current }) } : undefined)
  }
  const keepNow = useEffectEvent(keep)
  useEffect(() => {
    keepNow(written)
  }, [written])

  /** Whether another version was put in force since: then it is said, and nothing is sent over it. */
  const look = async (): Promise<boolean> => {
    const found = await inForceNow(hm, rule, idOf(other?.version ?? told))
    if (found !== undefined) setOther({ ...found, was: other === undefined ? told : other.was })
    return found !== undefined
  }
  const lookNow = useEffectEvent(() => { void look() })
  useEffect(() => {
    const back = () => {
      if (document.visibilityState === 'visible') lookNow()
    }
    document.addEventListener('visibilitychange', back)
    return () => {
      document.removeEventListener('visibilitychange', back)
    }
  }, [])

  const terms = useTermsOf(resource, now.table)
  const unfinished = useMemo(() => unfinishedIn(now.table), [now.table])
  const words = useMemo(() => {
    if (terms === undefined) return undefined
    const all = tableWords(now.table, resource, terms, placesOf(now.table))
    // (a line that is not finished says nothing yet)
    return unfinished.length === 0 ? all : { ...all, rows: all.rows.map((row) => { const one = unfinished.find(({ key }) => key === row.key); return one === undefined ? row : { ...row, words: [t(one.needs.includes('does') ? 'line.nothing-yet' : one.needs.includes('who') ? 'line.nobody-yet' : 'line.not-yet')], notes: [] } }) }
  }, [now.table, resource, terms, unfinished])
  const changed = useMemo(() => changedLines(base, now.table), [base, now.table])
  const others = useMemo(() => (other === undefined ? [] : [who(textOf(other.rule, 'updated_by'))]), [other])
  const ids = useMemo(() => [...others, ...(words === undefined ? [] : idsOfTable(words))], [others, words])

  const page = useResource(resource)
  const readables = useReadables(resource)
  const names = useMemo(() => {
    if (terms === undefined || readables === undefined) return undefined
    return readables === 'failed' ? NO_NAMES : namesIn(readables, box?.table ?? now.table, terms)
  }, [terms, readables, box, now.table])
  const actions = useMemo(() => (readables === undefined || readables === 'failed' ? undefined : readables.find((one) => one.name === '$request.action')?.among) ?? NONE, [readables])

  /** The place that was changed last: a title that is typed is one change, however many letters it has. */
  const last = useRef('')
  const go = (next: At, at = '') => {
    if (saving) return
    if (at === '' || at !== last.current) setPast([...past.slice(-49), now])
    last.current = at.endsWith('/title') ? at : ''
    setNow(next)
    setTyping(undefined)
    setBox(undefined)
    setCounting(undefined)
    setChecked(undefined)
    setNotice(undefined)
    setSeen(true)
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

  /** To another page of this app; what was changed here is kept in the tab, or asked about. */
  function leaveFor(to: string) {
    overRef.current = keptRef.current
    navigate(toHref(prefix, to) ?? prefix)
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
          onTable: (table, line) => {
            if (sameTable(table, now.table)) return
            go({ ...now, table })
            if (line !== undefined) toHash(line)
          },
          earlier: [...past.map(({ table }) => table).toReversed(), base],
          onTake: (table, key, line) => {
            // (the line that stood behind it is the next, and never the first of all under the same hand)
            const drawn = HEADS.flatMap((head) => (words?.rows ?? []).filter((row) => headOf(row) === head).map((row) => row.key))
            const at = drawn.indexOf(key)
            const isThere = (one: string | undefined) => one !== undefined && one !== key && rowsIn(table).some((row) => row['key'] === one)
            const next = drawn.slice(at + 1).find(isThere) ?? drawn.slice(0, Math.max(at, 0)).findLast(isThere)
            go({ ...now, table })
            setGone({ key, name: line })
            if (next !== undefined) toHash(rowId(next))
          },
          onAsk: (first = BEGIN) => {
            if (saving) return
            after.current = 'ask'
            pressed.current = document.activeElement
            setTyping(undefined)
            setBegun(first)
            setAnswers(first)
          },
          onAway: leaveFor,
          yeses: { of: (line) => yeses[line] ?? NOBODY, onPick: (line, they) => { setYeses((all) => ({ ...all, [line]: they })) } },
          onBox: (line, at) => {
            if (saving) return
            const i = rowsIn(now.table).findIndex((row) => row['key'] === line)
            pressed.current = document.activeElement
            const table = at === undefined ? addCondition(now.table, i) : now.table
            setTyping(undefined)
            setBox({ line, table, at: at ?? partsOfLine(table, i).conditions.at(-1) })
          },
        }
  /** What a refusal says of the table, at its place; undefined when it says nothing of what was sent. */
  const faultsIn = (problem: Problem): Extract<Checked, { state: 'bad' }> | undefined =>
    problem.errors === undefined || problem.errors.length === 0 || words === undefined ? undefined : { state: 'bad', ...foundIn(problem.errors, now.table, words) }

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
    const said = await wouldSave(hm, bodyNow())
    settle(said.ok ? { state: 'good', version: { ...said.record, table } } : ((said.faults ? faultsIn(said.problem) : undefined) ?? { state: 'unknown', problem: said.problem }))
  }

  const needs = read.reason?.required === true || (read.reason?.minLength ?? 0) > 0
  const reasonBox = useRef<HTMLInputElement>(null)
  /** The person has left the page while a save was on its way: it is said where they are now. */
  const away = useRef(false)
  useEffect(() => {
    away.current = false
    return () => {
      away.current = true
    }
  }, [])
  async function save() {
    if (saving || saved.current) return
    if (needs && reason.trim() === '') {
      setFault(t('check.required'))
      reasonBox.current?.focus()
      return
    }
    setSaving(true)
    setNotice(undefined)
    try {
      // (one whose end nobody knows is the same request again, whatever is in force by now; one that was changed since is another)
      const isSame = sent.current?.doubt === true && isAgain(sent.current, create, bodyNow)
      if (!isSame && (await look())) return
      const writing = runner.write({ control: create, body: bodyNow(), sent, confirmed: true })
      keep(written)
      const ending = await writing
      if (ending.done) {
        const id = textOf(ending.now ?? {}, 'id')
        overRef.current = true
        saved.current = true
        keepRuleDraft(person, rule, undefined)
        if (away.current) {
          toast.success(t('form.done-away', { name }))
          return
        }
        navigate(toHref(prefix, id === '' ? `${RULES}/${rule}` : `/decision_versions/${id}`) ?? prefix, { replace: true })
        return
      }
      const { trouble } = ending
      if (away.current) {
        toast.error(t(trouble.kind === 'unknown' || trouble.kind === 'lost' ? 'form.unknown-away' : 'form.not-done-away', { name }), STAYS)
        return
      }
      const faults = trouble.kind === 'refused' ? faultsIn(trouble.problem) : undefined
      if (faults === undefined) setNotice({ kind: 'trouble', trouble, rest: [] })
      else setChecked(faults)
      keep(written)
    } finally {
      setSaving(false)
    }
  }

  const undo = () => {
    const [before] = past.slice(-1)
    if (before === undefined || saving) return
    if (gone !== undefined) toHash(rowId(gone.key)) // (it is there again)
    setGone(undefined)
    setPast(past.slice(0, -1))
    setNow(before)
    setTyping(undefined)
    setChecked(undefined)
    last.current = ''
  }
  /** All of it goes: the page begins with this version, and nothing that was sent is spoken of any more. */
  const beginWith = (from: Doc) => {
    if (saving) return
    go(startOf(from))
    setReason('')
    sent.current = undefined
  }
  /** What is in force by now, where it tells its table. */
  const inForce = [other?.version, told].find((one) => one !== undefined && isTold(one, 'table'))
  const back = () => {
    if (inForce === undefined || saving) return
    beginWith(inForce)
    if (other !== undefined && inForce === other.version) {
      setTold(other.version)
      setOther(undefined)
    }
  }
  const why = useId()
  const counts = counting?.input
  /** The lines that read the number whose box is open: what they do, and whether one of them refuses. */
  const readers = useMemo(() => {
    const { lines } = readersOf(now.table, counts ?? '')
    const some = rowsIn(now.table).flatMap((row, i) => (lines.includes(String(row['key'])) ? [i] : []))
    return { lines, actions: [...new Set(some.flatMap((i) => partsOfLine(now.table, i).acts?.names ?? actions))], refuse: some.some((i) => literalAt(now.table, `${rowAt(i)}/then/effect`) === 'deny') }
  }, [now.table, counts, actions])
  /** The line that is open, which the page of a trial leads back to. */
  const here = useSyncExternalStore(onHash, () => window.location.hash)
  const maySave = dirty && other === undefined && !saving && unfinished.length === 0
  const saying = notice ?? (seen ? undefined : opened)
  const versionName = (doc: Doc) => titleOfVersion(name, read.versions?.find(({ id }) => id === idOf(doc)))
  return (
    <Actors ids={ids}>
      <Page
        name={t('edit.title', { name })}
        about={<p id={why}>{`${t('edit.from', { version: versionName(now.from) })} · ${t(!dirty ? 'edit.unchanged' : changed.size === 0 ? 'edit.changed-else' : 'edit.changed', { count: changed.size })}${unfinished.length === 0 ? '' : ` · ${t('line.unfinished', { names: unfinished.map(({ key }) => `“${nameOf(key)}”`).join(', ') })}`}`}</p>}
        buttons={
          <>
            {/* (one that does nothing now keeps its place, and is reached by the keyboard: beside it stands why) */}
            <Button variant="ghost" aria-disabled={past.length === 0 || saving} aria-describedby={why} className={IDLE} onClick={undo}>
              <Undo2 aria-hidden="true" />
              {t('expr.undo')}
            </Button>
            {inForce !== undefined && !sameTable(now.table, member(inForce, 'table')) && (
              <Button variant="ghost" aria-disabled={saving} className={IDLE} onClick={back}>
                {t('edit.back')}
              </Button>
            )}
            {mayTry(read.rule) && (
              <TryIt to={`${trialOfRule(rule, { from: idOf(now.from), ...(dirty ? { draft: '1' as const } : {}) })}${here}`} onLeave={() => { overRef.current = keptRef.current }} />
            )}
            <Button variant="outline" aria-disabled={checked?.state === 'busy'} className={IDLE} onClick={() => { if (checked?.state !== 'busy') void check() }}>
              {t('edit.check')}
            </Button>
            <Button aria-disabled={!maySave} aria-describedby={other === undefined ? why : `${why}-other`} className={IDLE} onClick={(event) => { if (event.detail < 2 && maySave) void save() }}>
              {saving ? <LoaderCircle aria-hidden="true" className="animate-spin" /> : <Save aria-hidden="true" />}
              {t('edit.save')}
            </Button>
          </>
        }
      >
        {dirty && <Reason sending={saving} of={reason} box={reasonBox} fault={fault} max={read.reason?.maxLength} onChange={(next) => { setFault(undefined); setReason(next) }} />}
        {saying !== undefined && (
          <div onClickCapture={(event) => { if (event.target instanceof Element && event.target.closest('a[href]') !== null && keepsWhatWasTyped(saying)) overRef.current = true }}>
            <NoticeOfForm notice={saying} name={name} word={t('edit.save')} step={undefined} isNew doc={undefined} shown={[]} labelOf={(one) => one} onStartOver={() => { beginWith(now.from) }} onField={() => undefined} />
          </div>
        )}
        {draft?.made !== undefined && !seen && made > 0 && (
          <Alert role="note">
            <CircleAlert aria-hidden="true" />
            <AlertDescription className="text-foreground">{t(draft.made === 'new' ? 'yes.made' : 'yes.made-beside', { count: made })}</AlertDescription>
          </Alert>
        )}
        {kept !== undefined && !seen && idOf(asked) !== idOf(now.from) && idOf(asked) !== idOf(told) && (
          <Alert role="note">
            <CircleAlert aria-hidden="true" />
            <AlertTitle className="line-clamp-none">{t('edit.other-start', { version: versionName(now.from) })}</AlertTitle>
            <AlertDescription>
              <Button variant="outline" size="sm" onClick={() => { go(startOf(asked)) }}>
                {t('edit.start-from', { version: versionName(asked) })}
              </Button>
            </AlertDescription>
          </Alert>
        )}
        <StillWaiting rule={rule} />
        {resource !== undefined && terms !== undefined && page !== undefined && page !== 'failed' && <Names terms={terms} page={page} table={now.table} base={base} onNamed={(table) => { if (!saving) setNow({ ...now, table }) }} />}
        {other !== undefined && (
          <PutInForce
            {...other}
            id={`${why}-other`}
            name={versionName(other.version)}
            resource={resource}
            onGoOn={() => {
              setTold(other.version)
              setOther(undefined)
            }}
            onAnew={isTold(other.version, 'table') ? back : undefined}
          />
        )}
        {words === undefined ? (
          <Bars />
        ) : (
          <ChangingContext value={changing}>
            <div inert={saving} className="min-w-0">
              <Lines words={words} table={now.table} base={base} changed={changed} checked={checked} typedAt={box === undefined ? typing?.at : rowAt(boxedAt)} onTitle={put} changes={changes} gone={gone?.name} onUndo={undo} />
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
                    setTimeout(() => { if (document.activeElement === document.body) document.querySelector<HTMLElement>('[data-counts], [data-chosen]')?.focus() })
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
        {answers !== undefined && box === undefined && (
          <AddLine
            changes={changes}
            table={now.table}
            answers={answers}
            begun={begun}
            onAnswer={setAnswers}
            onAdd={({ table, keys }) => {
              setAnswers(undefined)
              go({ ...now, table })
              const [first = ''] = keys
              toHash(rowId(first))
              // (what was left for the box is said there at once)
              const i = rowsIn(table).findIndex((row) => row['key'] === first)
              const at = partsOfLine(table, i).conditions.find((one) => openIn(literalAt(table, one)) === 'which')
              after.current = answers.which === 'box' && at !== undefined ? 'box' : 'chosen'
              if (after.current === 'box') setBox({ line: first, table, at })
            }}
            onLeave={() => { setAnswers(undefined) }}
            onClosed={() => {
              const button = pressed.current
              if (after.current === 'ask' && button instanceof HTMLButtonElement && button.isConnected) button.focus()
              else if (after.current !== 'box') document.querySelector<HTMLElement>(`[data-${after.current}]`)?.focus()
            }}
          />
        )}
      </Page>
      {question}
    </Actors>
  )
}

/** Keeps the names that the page gave with their lines, each time one is changed or somebody's name is known. */
function Names({ terms, page, table, base, onNamed }: Pick<Changes, 'terms' | 'page'> & { table: unknown; base: unknown; onNamed: (table: unknown) => void }) {
  const naming = useNaming({ terms, page })
  const owned = useRef<Owned>(new Map())
  useEffect(() => {
    const now = renamed(table, base, owned.current, naming)
    owned.current = now.owned
    if (now.table !== table) onNamed(now.table)
  })
  return null
}

const NONE: readonly string[] = []
const NO_NAMES: readonly Name[] = []
const NO_OPERATIONS: ResourcePage['operations'] = new Map()
const controlOf = (rule: Doc): Control<WriteMethod> | undefined => {
  const control = rule._controls?.['evaluate']
  return control !== undefined && isWrite(control) ? control : undefined
}

/** The look of a button that does nothing now. */
const IDLE = 'aria-disabled:cursor-default aria-disabled:opacity-50'

function Reason({ sending, of, box, fault, max, onChange }: { sending: boolean; of: string; box: RefObject<HTMLInputElement | null>; fault: string | undefined; max: number | undefined; onChange: (reason: string) => void }) {
  const id = useId()
  return (
    <div inert={sending} className="flex max-w-2xl flex-col gap-1 text-sm">
      <label htmlFor={id} className="font-medium">
        {t('edit.reason')}
      </label>
      <Input id={id} ref={box} value={of} maxLength={max} autoComplete="off" aria-invalid={fault !== undefined} aria-describedby={fault === undefined ? undefined : `${id}-fault`} onChange={(event) => { onChange(event.currentTarget.value) }} />
      {fault !== undefined && <Fault id={`${id}-fault`}>{fault}</Fault>}
    </div>
  )
}

/** Somebody put another version in force while this one was changed: who, when, what is different, and the two ways on. */
function PutInForce({ id, rule, version, was, name, resource, onGoOn, onAnew }: { id: string; rule: Doc; version: Doc; was: Doc | undefined; name: string; resource: string | undefined; onGoOn: () => void; /** Undefined where the version does not tell its table. */ onAnew: (() => void) | undefined }) {
  const by = useMemo(() => who(textOf(rule, 'updated_by')), [rule])
  const at = timeText(textOf(rule, 'updated_at'))
  const isShown = was !== undefined && isTold(was, 'table') && isTold(version, 'table')
  return (
    <Alert role="alert">
      <Users aria-hidden="true" />
      <AlertTitle id={id} className="line-clamp-none">{t('edit.in-force-now', { version: name })}</AlertTitle>
      <AlertDescription className="wrap-anywhere">
        {textOf(rule, 'updated_by') !== '' && (
          <p>
            {t('edit.rule-changed')} <Id part={by} />
            {`, ${at}.`}
          </p>
        )}
        <p>{t('edit.go-on-what')}</p>
        {isShown && <WhatIsDifferent before={member(was, 'table')} after={member(version, 'table')} resource={resource} />}
        <div className="flex flex-wrap gap-2 pt-1">
          <Button variant="outline" size="sm" onClick={onGoOn}>
            {t('edit.go-on')}
          </Button>
          {onAnew !== undefined && (
            <Button variant="outline" size="sm" onClick={onAnew}>
              {t('edit.start-from', { version: name })}
            </Button>
          )}
        </div>
      </AlertDescription>
    </Alert>
  )
}

function WhatIsDifferent(change: { before: unknown; after: unknown; resource: string | undefined }) {
  const of = useDifference(useMemo(() => ({ before: change.before, after: change.after, resource: change.resource }), [change.before, change.after, change.resource]))
  return <Opens label={t('edit.see-difference')}>{of === undefined ? <Bars /> : <DifferenceOf of={of} />}</Opens>
}

// ---- The lines, and the one that is chosen

/** What a table of values gives where no line fits is chosen as a line is; no line has this address. */
const OTHERWISE = 'otherwise'

interface LinesProps {
  words: TableWords
  table: unknown
  /** The table it began with. */
  base: unknown
  changed: ReadonlySet<string>
  checked: Checked | undefined
  /** Where something stands in an open box. */
  typedAt: string | undefined
  /** Another value at a place: a title, which is a member of its line. */
  onTitle: (at: string, value: unknown) => void
  /** Of a permission: what changes its lines. */
  changes: Changes | undefined
  /** The name of the line that was just taken away, and the way to have it again. */
  gone: string | undefined
  onUndo: () => void
}

/** The address of the line that a place is read in. */
const addressOf = (table: unknown, at: string): string => {
  const [line] = linesAt(table, at)
  return at.startsWith('/default/') ? OTHERWISE : line === undefined ? '' : rowId(line)
}

function Lines({ words, table, base, changed, checked, typedAt, onTitle, changes, gone, onUndo }: LinesProps) {
  // (the way back from a sign-in names no line: the page then begins where something was typed)
  const [begun] = useState(() => (typedAt === undefined ? '' : addressOf(table, typedAt)))
  const named = useSyncExternalStore(onHash, hashNow)
  const here = named === '' ? begun : named
  const drawn = HEADS.flatMap((head) => words.rows.filter((row) => headOf(row) === head))
  const isLast = here === OTHERWISE && words.otherwise !== undefined
  const chosen = isLast ? undefined : (drawn.find((row) => rowId(row.key) === here) ?? drawn[0])
  const idle = checked?.state === 'good' ? warningsOf(checked.version).find((one) => one.idle !== undefined && one.row === chosen?.key) : undefined
  const panel = useRef<HTMLElement>(null)
  /** The place of the value that a fault leads to, for when its line is drawn. */
  const aim = useRef<string>(undefined)
  /** The line that was chosen, or the value in it, is where whoever uses the keyboard goes on; with one column it stands under the list. */
  const point = () => {
    const to = [...(panel.current?.querySelectorAll<HTMLElement>('[data-at]') ?? [])].find((one) => one.getAttribute('data-at') === aim.current) ?? panel.current
    aim.current = undefined
    to?.focus()
  }
  const pointNow = useEffectEvent(point)
  const at = useRef(here)
  useEffect(() => {
    if (at.current === here) return
    at.current = here
    pointNow()
  }, [here])
  const was = useRef(table)
  useEffect(() => {
    if (was.current === table) return undefined
    was.current = table
    // (a value that is none of its sentence any more took its button with it)
    const timer = setTimeout(() => {
      if (document.activeElement === document.body) panel.current?.focus({ preventScroll: true })
    }, 100)
    return () => {
      clearTimeout(timer)
    }
  }, [table])
  return (
    <div className="@container flex min-w-0 flex-col gap-4">
      {checked !== undefined && <Answer of={checked} words={words} onAim={({ line = '', spot, piece }) => { if (piece !== undefined && changes?.names !== undefined && isCondition(table, piece)) changes.onBox(line, piece); else { aim.current = spot; if (line === chosen?.key) point() } }} />}
      <div className="grid min-w-0 items-start gap-4 @3xl:grid-cols-[minmax(0,20rem)_minmax(0,1fr)]">
        <nav aria-label={t('edit.lines')} className="flex min-w-0 flex-col gap-4 text-sm">
          {words.pick !== undefined && (
            <p className="text-muted-foreground">
              <Sentence of={words.pick} />
            </p>
          )}
          {changes !== undefined && <AddALine changes={changes} />}
          {HEADS.map((head) => (
            <Group key={head} head={head} rows={words.rows.filter((row) => headOf(row) === head)} chosen={chosen?.key} changed={changed} onAgain={point} />
          ))}
          {words.otherwise === undefined ? (
            <p className="text-muted-foreground">{t('rule.otherwise')}</p>
          ) : (
            <a href={`#${OTHERWISE}`} aria-current={isLast ? 'true' : undefined} className={LINE}>
              {plain(words.otherwise)}
            </a>
          )}
        </nav>
        <div className="flex min-w-0 flex-col gap-4">
          {gone !== undefined && (
            <output className="flex flex-wrap items-center justify-between gap-2 rounded-lg border px-4 py-2 text-sm wrap-anywhere">
              <bdi>{t('line.gone', { name: gone })}</bdi>
              <Button type="button" variant="outline" size="sm" onClick={onUndo}>
                <Undo2 aria-hidden="true" />
                {t('expr.undo')}
              </Button>
            </output>
          )}
          <Card className="min-w-0 has-[>section:focus-visible]:ring-2 has-[>section:focus-visible]:ring-ring">
            <section ref={panel} data-chosen tabIndex={-1} aria-label={chosen === undefined ? t(words.otherwise === undefined ? 'edit.lines' : 'rule.rest-default') : (chosen.title ?? chosen.name)} className="outline-none">
              {chosen === undefined ? (
                <CardContent className="text-sm">{words.otherwise !== undefined ? <ChangingLine of={words.otherwise} /> : <p>{t('line.none-left')}</p>}</CardContent>
              ) : (
                <Chosen key={chosen.key} row={chosen} table={table} base={base} onTitle={onTitle} idle={idle} changes={changes} />
              )}
            </section>
          </Card>
        </div>
      </div>
    </div>
  )
}

/** Whether a condition stands in the box, and is not the list of the actions of its line. */
function isCondition(table: unknown, at: string): boolean {
  const i = Number(at.split('/')[2])
  return partsOfLine(table, i).conditions.some((one) => at === one || at.startsWith(`${one}/`))
}

const LINE = 'flex min-w-0 flex-col gap-1 rounded-md border px-3 py-2 wrap-anywhere hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring aria-[current=true]:border-primary aria-[current=true]:bg-accent'

function Group({ head, rows, chosen, changed, onAgain }: { head: (typeof HEADS)[number]; rows: readonly RowWords[]; chosen: string | undefined; changed: ReadonlySet<string>; /** The line that is open already is pressed: the address does not change then. */ onAgain: () => void }) {
  const Icon = ICONS[head]
  if (rows.length === 0) return null
  return (
    <div className="flex min-w-0 flex-col gap-2">
      <h2 className="flex items-center gap-2 font-semibold">
        <Icon aria-hidden="true" className={cn('size-4', TONES[head])} />
        {t(`rule.${head}`)}
      </h2>
      <ul className="flex flex-col gap-2">
        {rows.map((row) => (
          <li key={row.key}>
            <a href={`#${encodeURIComponent(rowId(row.key))}`} aria-current={row.key === chosen ? 'true' : undefined} className={LINE} onClick={() => { if (row.key === chosen) onAgain() }}>
              <span className="font-medium">
                <Called row={row}>{changed.has(row.key) && <Badge variant="secondary" className="ml-2">{t('rule.row-changed')}</Badge>}</Called>
              </span>
              {/* (its values are pressed in the line that is chosen, and not in a link) */}
              <span className={cn('block text-muted-foreground', typeof row.words[0] === 'string' && 'first-letter:uppercase')}>
                <ChangingContext value={undefined}>
                  <Sentence of={row.words} />
                </ChangingContext>
              </span>
            </a>
          </li>
        ))}
      </ul>
    </div>
  )
}

/** What the service said of the table when it was asked, with nothing kept. It says that it can be saved, and never that it is right. */
function Answer({ of, words, onAim }: { of: Checked; words: TableWords; /** A fault leads to its line and its value in it, or to its condition. */ onAim: (found: Found) => void }) {
  if (of.state === 'busy') return <output className="text-sm text-muted-foreground">{t('edit.checking')}</output>
  if (of.state === 'good') {
    return (
      <>
        <output className="flex items-center gap-2 rounded-lg border px-4 py-3 text-sm font-medium">
          <CircleCheck aria-hidden="true" className="size-4 shrink-0" />
          {t('edit.can-be-saved')}
        </output>
        <Warnings version={of.version} />
      </>
    )
  }
  if (of.state === 'unknown') {
    return (
      <Alert role="alert">
        <CircleAlert aria-hidden="true" />
        <AlertTitle className="line-clamp-none">{t('edit.unchecked')}</AlertTitle>
        <AlertDescription>
          <ProblemPanel problem={of.problem} />
        </AlertDescription>
      </Alert>
    )
  }
  return (
    <Alert role="alert">
      <CircleAlert aria-hidden="true" />
      <AlertTitle className="line-clamp-none">{t('edit.cannot-be-saved')}</AlertTitle>
      <AlertDescription className="wrap-anywhere">
        <ul className="flex flex-col gap-1">
          {of.found.map((found) => {
            const { detail, line, spot, piece } = found
            const row = words.rows.find(({ key }) => key === line)
            return (
              <li key={`${spot ?? piece ?? line ?? ''} ${detail}`}>
                {row !== undefined && (
                  <a href={`#${encodeURIComponent(rowId(row.key))}`} className="mr-2 inline-block py-0.5 font-medium underline underline-offset-4" onClick={() => { onAim(found) }}>
                    <bdi>{row.title ?? row.name}</bdi>
                  </a>
                )}
                <bdi>{detail}</bdi>
              </li>
            )
          })}
          {of.rest.map((detail) => (
            <li key={detail}>{detail}</li>
          ))}
        </ul>
      </AlertDescription>
    </Alert>
  )
}
