// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The page on which a flow is built and changed: its steps (flow-steps.tsx), the form of the one that is chosen (flow-step.tsx), and the box of a condition (flow-conditions.tsx).
// The text of the definition is the one state: what is drawn is read from it, and a change is made at its place, so what the page does not know keeps every byte. What comes of it
// is another version (version-edit.tsx).
import { CircleAlert } from 'lucide-react'
import { createPortal } from 'react-dom'
import { useCallback, useEffect, useEffectEvent, useMemo, useRef, useState } from 'react'
import { toast } from 'sonner'
import { Actors } from '../components/actor'
import { Question } from '../components/question'
import { Alert, AlertDescription, AlertTitle } from '../components/ui/alert'
import { Button } from '../components/ui/button'
import { t } from '../i18n'
import { useIsWide } from '../lib/use-room'
import { who } from '../logic/actors'
import { useAskAgain } from '../logic/catalogue'
import { useHypermedia } from '../logic/client'
import type { RuleDraft } from '../logic/drafts'
import { titleOfRule } from '../logic/facts'
import { member, textOf } from '../logic/fields'
import { type Edit, type Target, addBranch, addCase, armsIn, heresIn, itemsIn, setCase, setStep, setTrigger, setWhen } from '../logic/flow-edit'
import { type FlowFault, faultsIn } from '../logic/flow-faults'
import { keeping } from '../logic/flow-names'
import { type FlowPages, useFlowPages } from '../logic/flow-read'
import { flowWords } from '../logic/flow-words'
import { idsOfNotes } from '../logic/rule'
import type { RuleRead } from '../logic/rule-read'
import { wouldSave } from '../logic/rule-save'
import { isObject } from '../logic/words'
import { type Control, type Doc, type Problem, type WriteMethod, canonicalJson, jsonAt, parseJson, readFlow, rewriteFlow } from '../sdk'
import type { Boxed } from './condition-box'
import { type Aim, type Build, BuildContext, PendingJson, START, type Then, calledKey, firstNew, isIn, readsAt } from './flow-build'
import { FlowConditions, boxOf, conditionAt, isSameBox } from './flow-conditions'
import { Form } from './flow-step'
import { Steps } from './flow-steps'
import { FaultsOf } from './flow-value'
import { AsWritten, Written } from './flow-written'
import { Loading } from './rule'
import { Answer, type Checked } from './rule-lines'
import { type EditableProps, NotToBeChanged, ReadToEdit, VersionPage, useVersion, whyNot } from './version-edit'

/** A new version of the flow `flow`, from the version in force, from the version `from`, or from the last one that there is. */
export const FlowEdit = ({ flow, from }: { flow: string; from: string }) => <ReadToEdit list="/flows" id={flow} from={from} as={Editable} />

function Editable({ data: { read, from: docs }, from, draft, again }: EditableProps) {
  const name = titleOfRule(read.rule)
  const begins = from === '' ? (read.active?.doc ?? read.versions?.[0]?.doc) : docs.get(from)
  const isTold = begins !== undefined && docs.has(textOf(begins, 'id'))
  const why = whyNot(read, from, isTold ? begins : undefined, read.versions?.length === 0) ?? (begins !== undefined && !isTold ? 'rule.unread-version' : undefined)
  if (why !== undefined || read.createVersion === undefined) return <NotToBeChanged read={read} name={name} why={why ?? 'build.may-not'} again={again} />
  return <Editor read={read} docs={docs} begins={begins} draft={draft} create={read.createVersion} name={name} />
}

interface At {
  readonly text: string
  readonly from: Doc | undefined
}
const NOTHING = JSON.stringify({ steps: [] }, null, 2)
const startOf = (from: Doc | undefined): At => ({ text: from === undefined ? NOTHING : JSON.stringify(member(from, 'definition'), null, 2), from })
/** What was kept of it in this tab. Where the version it began with is not there any more, it goes on from the one that is asked for. */
function restored(draft: RuleDraft | undefined, docs: ReadonlyMap<string, Doc>, begins: Doc | undefined): At | undefined {
  try {
    return draft !== undefined && isObject(parseJson(draft.table)) ? { text: draft.table, from: docs.get(draft.from) ?? begins } : undefined
  } catch {
    return undefined
  }
}

/** The box of a condition that is open: of which condition, and what stands in it. */
interface Open {
  readonly target: Target
  readonly boxed: Boxed
}
function openIn(draft: RuleDraft | undefined): Open | undefined {
  const { line = '', at = '', table = '' } = draft?.box ?? {}
  try {
    const [target, held] = [parseJson(line), parseJson(table)]
    return isObject(target) && typeof target['to'] === 'string' && isObject(held) ? { target: target as unknown as Target, boxed: { line: 'c', at: at === '' ? undefined : at, table: held } } : undefined
  } catch {
    return undefined
  }
}

interface EditorProps {
  read: RuleRead
  docs: ReadonlyMap<string, Doc>
  /** The version that it begins with; undefined for the first one of a flow. */
  begins: Doc | undefined
  draft: RuleDraft | undefined
  create: Control<WriteMethod>
  name: string
}

function Editor({ read, docs, begins, draft, create, name }: EditorProps) {
  const [kept] = useState(() => restored(draft, docs, begins))
  const [now, setNow] = useState<At>(() => kept ?? startOf(begins))
  const definition = useMemo(() => parseJson(now.text), [now.text])
  const app = useFlowPages(definition)
  if (app === undefined) return <Loading />
  if (app === 'failed') return <Unread />
  return <Building read={read} docs={docs} begins={begins} draft={kept === undefined ? undefined : draft} create={create} name={name} now={now} onNow={setNow} definition={definition} app={app} />
}

/** The catalogue could not be read, or a page of it: without that nobody can say what a step takes. */
function Unread() {
  const again = useAskAgain()
  return (
    <Alert role="alert">
      <CircleAlert aria-hidden="true" />
      <AlertTitle>{t('build.app-unread')}</AlertTitle>
      <AlertDescription><Button type="button" variant="outline" size="sm" onClick={again}>{t('problem.again')}</Button></AlertDescription>
    </Alert>
  )
}

const isSame = (a: unknown, b: unknown): boolean => canonicalJson(a) === canonicalJson(b)
/** The step or the start that a place of the definition is of, by what it is chosen by. */
const keyAt = (build: Pick<Build, 'items'>, at: string): string => { const i = /^\/steps\/(\d+)/.exec(at)?.[1]; return (i === undefined ? undefined : heresIn(build.items).find(({ index }) => index === Number(i))?.key) ?? START }

function Building({ read, docs, begins, draft, create, name, now, onNow, definition, app }: EditorProps & { now: At; onNow: (now: At) => void; definition: unknown; app: FlowPages }) {
  const hm = useHypermedia()
  const flow = textOf(read.rule, 'id')
  const [past, setPast] = useState<readonly (At & { readonly chosen: string })[]>([])
  const [chosen, setChosen] = useState(START)
  const [aim, setAim] = useState<Aim>()
  const [said, setSaid] = useState('')
  const [open, setOpen] = useState<Open | undefined>(() => openIn(draft))
  const [question, setQuestion] = useState<Parameters<Build['onAsk']>[0]>()
  const [checked, setChecked] = useState<Checked>()
  const [edits, setEdits] = useState<ReadonlyMap<string, string>>(new Map())
  const pending = edits.size > 0
  const json = { edits, write(key: string, value?: string) {
    setEdits(before => {
      const after = new Map(before)
      if (value === undefined) after.delete(key)
      else after.set(key, value)
      return after
    })
    setChecked(undefined)
  } }
  const last = useRef('')
  const pressed = useRef<Element | null>(null)

  const base = useMemo(() => parseJson(startOf(now.from).text), [now.from])
  const dirty = !isSame(base, definition)
  const draftOfFlow = useMemo(() => readFlow(now.text), [now.text])
  const items = useMemo(() => itemsIn(definition), [definition])
  const faults = useMemo((): readonly FlowFault[] => (draftOfFlow === undefined ? [] : faultsIn(definition, draftOfFlow, app, app.pages)), [definition, draftOfFlow, app])
  const unsaid = faults.filter(({ is }) => is !== 'note')

  const isBoxed = open !== undefined && items !== undefined && !isSameBox(open.boxed, conditionAt({ definition, items }, open.target))
  const own = useMemo(() => ({ table: now.text, flow: true as const, ...(isBoxed ? { box: { line: JSON.stringify(open.target), at: open.boxed.at ?? '', table: canonicalJson(open.boxed.table) } } : {}) }), [now.text, isBoxed, open])
  const foundIn = (found: readonly { readonly at: string; readonly detail: string }[], rest: readonly string[] = []): Checked => ({ state: 'bad', rest, found: found.map(({ at, detail }) => ({ detail, line: keyAt({ items: items ?? [] }, at), spot: at })) })
  /** What a refusal says of the definition, each at its place. */
  const onRefused = (problem: Problem): boolean => {
    const errors = problem.errors ?? []
    if (errors.length === 0) return false
    const inside = (field = ''): boolean => isIn(field, '/definition')
    setChecked(foundIn(errors.flatMap(({ field = '', detail }) => (inside(field) ? [{ at: field.slice('/definition'.length), detail }] : [])), errors.filter(({ field }) => !inside(field)).map(({ detail }) => detail)))
    return true
  }
  const version = useVersion({ read, docs, draft, create, name, from: now.from, dirty, holds: dirty || isBoxed || pending, written: own, body: () => ({ definition }), onRefused })
  const { saving, inForce, other, touch, leaveFor } = version

  const replaceDefinition = (next: At) => {
    if (pending) setEdits(before => new Map([...before].filter(([at]) => {
      const source = jsonAt(next.text, at)
      return source !== undefined && source === jsonAt(now.text, at)
    })))
    onNow(next)
  }
  const go = (next: At, { chosen: to = chosen, aim: where, said: says = '', typed }: Then = {}) => {
    if (saving) return
    if (typed === undefined || typed !== last.current) setPast([...past.slice(-49), { ...now, chosen }])
    last.current = typed ?? ''
    replaceDefinition(next)
    setChosen(to)
    if (where !== undefined) setAim(where)
    setSaid(says)
    setOpen(undefined)
    setChecked(undefined)
    touch()
  }
  const onEdit = (edit: Edit, then: Then = {}) => {
    if ('why' in edit) {
      toast.error(edit.why)
      return
    }
    const text = rewriteFlow(now.text, keeping(edit.definition, then.names ?? []))
    const [was = '', will = ''] = then.renamed ?? []
    const renamed = then.renamed === undefined ? undefined : readFlow(text)?.rename(was, will)?.text
    if (text !== now.text) go({ ...now, text: renamed ?? text }, then.renamed !== undefined && renamed === undefined ? { ...then, chosen: was } : then)
  }
  const undo = () => {
    const [before] = past.slice(-1)
    if (before === undefined || saving) return
    setPast(past.slice(0, -1))
    replaceDefinition({ text: before.text, from: before.from })
    setChosen(before.chosen)
    setSaid(t('build.taken-back'))
    setChecked(undefined)
    last.current = ''
  }
  const reading = useMemo(() => (draftOfFlow === undefined || items === undefined ? undefined : { definition, app, items, draft: draftOfFlow }), [definition, app, items, draftOfFlow])
  const keys = items === undefined ? [] : [START, ...heresIn(items).map(({ key }) => key), ...armsIn(items).map(({ key }) => key)]
  const here = keys.includes(chosen) ? chosen : START
  const onChoose: Build['onChoose'] = (key, where) => { setChosen(key); if (where !== undefined) setAim(where) }
  const build: Build | undefined = reading === undefined ? undefined : {
    ...reading, flow, text: now.text, faults, chosen: here,
    onChoose, onEdit,
    onText: (text, then) => { go({ ...now, text }, then) },
    onRename: (from, to) => { const renamed = reading.draft.rename(from, to); if (renamed !== undefined) go({ ...now, text: renamed.text }, { chosen: chosen === from ? to : chosen, said: t('build.renamed', { name: calledKey(to) }) }) },
    onBox: (target) => {
      if (saving) return
      pressed.current = document.activeElement
      setOpen({ target, boxed: boxOf(conditionAt(reading, target)) })
    },
    onAsk: setQuestion,
    onAway: leaveFor,
  }
  /** A condition is put where its box was opened. */
  const put = (target: Target, when: unknown) => {
    if (build === undefined) return
    const { names } = readsAt(build, target)
    const { key, part = 0 } = target
    const step = heresIn(build.items).find((one) => one.key === key)
    const arm = armsIn(build.items).find((one) => one.key === key)
    const shown = { names, aim: { to: 'form' } } as const
    if (when === undefined && target.to !== 'when' && target.to !== 'criteria' && target.to !== 'until') {
      toast.error(t('build.arm-needs'))
      return
    }
    switch (target.to) {
      case 'when':
        if (step !== undefined) onEdit(setWhen(definition, step.index, when), shown)
        break
      case 'until':
        if (step !== undefined) onEdit({ definition: setStep(definition, step.index, { ...step.step, wait: { ...(isObject(step.step['wait']) ? step.step['wait'] : {}), until: when } }) }, shown)
        break
      case 'criteria':
        onEdit({ definition: setTrigger(definition, { ...(isObject(definition) && isObject(definition['trigger']) ? definition['trigger'] : {}), criteria: when }) }, shown)
        break
      case 'case':
        if (arm !== undefined) onEdit(setCase(definition, arm, when), shown)
        break
      default: {
        const edit = target.to === 'branch' ? addBranch(definition, part, when) : addCase(definition, part, when)
        onEdit(edit, { ...shown, ...firstNew(build.items, edit) })
      }
    }
    setOpen(undefined)
  }

  const asking = useRef<string>(undefined)
  async function check() {
    if (pending) return
    if (unsaid.length > 0) {
      setChecked(foundIn(unsaid))
      return
    }
    setChecked({ state: 'busy' })
    const { text } = now
    asking.current = text
    const answer = await wouldSave(hm, { flow_id: flow, definition })
    if (asking.current !== text) return
    if (answer.ok) setChecked((before) => (before?.state === 'busy' ? { state: 'good', version: answer.record } : before))
    else if (!answer.faults || !onRefused(answer.problem)) setChecked((before) => (before?.state === 'busy' ? { state: 'unknown', problem: answer.problem } : before))
  }

  const box = useRef<HTMLDivElement>(null)
  const isWide = useIsWide(box, 52)
  const form = useRef<HTMLElement>(null)
  const goThere = useEffectEvent(() => {
    if (aim === undefined) return
    const card = document.getElementById(`build-${here}`)
    if (aim.to === 'card') {
      (card?.querySelector<HTMLElement>('button') ?? box.current?.querySelector<HTMLElement>('button'))?.focus()
      return
    }
    if (aim.to === 'move') {
      const moves = [aim.by, -aim.by].map((by) => card?.querySelector<HTMLElement>(`[data-move="${String(by)}"]:not([aria-disabled="true"])`))
      ;(moves[0] ?? moves[1])?.focus()
      return
    }
    const places = [...(form.current?.querySelectorAll<HTMLElement>('[data-field]') ?? [])]
    const at = aim.to === 'place' ? aim.at : ''
    const place = at === '' ? undefined : places.filter((one) => isIn(at, one.dataset['field'] ?? '-')).toSorted((a, b) => (b.dataset['field'] ?? '').length - (a.dataset['field'] ?? '').length)[0]
    const to = place?.querySelector<HTMLElement>('input, select, textarea, button:not([aria-disabled="true"])') ?? form.current
    to?.focus()
  })
  useEffect(() => {
    if (aim !== undefined) goThere()
  }, [aim])
  const ids = useMemo(() => {
    const words = flowWords(definition, app.terms)
    return [...(other === undefined ? [] : [who(textOf(other.rule, 'updated_by'))]), ...idsOfNotes([...words.notes, ...words.steps.flatMap((step) => [step, ...step.steps]).flatMap(({ notes }) => notes)])]
  }, [definition, app.terms, other])

  // Keep the same form and its open editors when the available width changes.
  const [host] = useState(() => document.createElement('div'))
  const attach = useCallback((slot: HTMLDivElement | null) => { slot?.append(host) }, [host])
  return (
    <PendingJson value={json}><Actors ids={ids}>
      <VersionPage
        of={version}
        says={[t(dirty ? 'build.changed' : 'edit.unchanged'), ...(unsaid.length === 0 || (!dirty && checked === undefined) ? [] : [t('build.unfinished', { count: unsaid.length })])]}
        asked={begins}
        hasPast={past.length > 0}
        isOther={inForce !== undefined && !isSame(definition, member(inForce, 'definition'))}
        isChecking={pending || checked?.state === 'busy'}
        isWhole={!pending && unsaid.length === 0}
        onUndo={undo}
        onCheck={() => { void check() }}
        onBegin={(from) => { go(startOf(from), { chosen: START }) }}
      >
        <output className="sr-only">{said}</output>
        {pending && <Alert><CircleAlert aria-hidden="true" /><AlertTitle className="line-clamp-none">{t('build.pending-json')}</AlertTitle>
          <AlertDescription><Button variant="link" size="sm" onClick={() => { setEdits(new Map()) }}>{t('build.discard-json')}</Button></AlertDescription>
        </Alert>}
        {app.isShort && <Unread />}
        {reading === undefined ? (
          <>
            <Alert role="alert"><CircleAlert aria-hidden="true" /><AlertTitle className="line-clamp-none">{t('build.not-drawn')}</AlertTitle></Alert>
            <Written at="" now={now.text} label={t('build.written-whole')} isOpen onTake={(text) => { go({ ...now, text }) }} />
          </>
        ) : (
          <BuildContext value={build}>
            {checked !== undefined && (
              <Answer
                of={checked}
                lineOf={(key) => (key === undefined ? undefined : { name: key === START ? t('flow.starts') : calledKey(key), href: `#build-${encodeURIComponent(key)}` })}
                onAim={({ line = START, spot = '' }, event) => { event.preventDefault(); onChoose(line, { to: 'place', at: spot }) }}
              />
            )}
            <FaultsOf of={faults.filter(({ at, is }) => at === '/steps' && is === 'wrong')} />
            <div ref={box} inert={saving} className={isWide ? 'grid min-w-0 grid-cols-[minmax(0,1fr)_minmax(0,26rem)] items-start gap-6' : 'flex min-w-0 flex-col gap-6'}>
              <div className="mx-auto w-full max-w-2xl min-w-0"><Steps under={isWide ? null : <div ref={attach} className="pt-2" />} /></div>
              {isWide && <div ref={attach} className="sticky top-20 max-h-[calc(100dvh-6rem)] min-w-0 overflow-y-auto rounded-xl p-0.5" />}
              {createPortal(<Form box={form} />, host)}
            </div>
            <AsWritten at="" label={t('build.written-whole')} />
            {open !== undefined && (
              <FlowConditions
                of={reading}
                target={open.target}
                boxed={open.boxed}
                pressed={pressed}
                onChange={(boxed) => { setOpen({ ...open, boxed }) }}
                onPut={(when) => { put(open.target, when) }}
                onLeave={() => { setOpen(undefined) }}
              />
            )}
          </BuildContext>
        )}
      </VersionPage>
      {question !== undefined && (
        <Question
          saying={{ title: question.title, body: question.body.map((one) => <p key={one}>{one}</p>), away: t('expr.stay'), next: { label: question.yes, removes: true, run: question.run } }}
          onAway={() => { setQuestion(undefined) }}
          onClosed={() => { setTimeout(() => { if (document.activeElement === document.body) document.getElementById(`build-${here}`)?.querySelector<HTMLElement>('button')?.focus() }) }}
        />
      )}
    </Actors></PendingJson>
  )
}
