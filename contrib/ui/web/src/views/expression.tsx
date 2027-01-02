// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { Save, Undo2 } from 'lucide-react'
import { createContext, type ReactNode, use, useEffect, useEffectEvent, useId, useLayoutEffect, useRef, useState } from 'react'
import { CellResult, ExpressionEditor, SampleInputs, type Context, checkCell } from '../components/expression'
import { ProblemPanel } from '../components/problem'
import { Question } from '../components/question'
import { Badge } from '../components/ui/badge'
import { Button } from '../components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '../components/ui/card'
import { Input } from '../components/ui/input'
import { NativeSelect, NativeSelectOption } from '../components/ui/native-select'
import { t } from '../i18n'
import { MeContext } from '../logic/actors'
import { useHypermedia } from '../logic/client'
import { changedTable, digits, formula, quickEdit, numericSheet, type Samples, type Sheet } from '../logic/expression'
import { isTold, member, textOf } from '../logic/fields'
import { displayProblem, unreachable } from '../logic/load'
import { readVersion, RULE_VERSIONS, type RuleRead } from '../logic/rule-read'
import { runnerOf, type Sent } from '../logic/run'
import { isObject } from '../logic/words'
import { guardLeaving, navigate, PrefixContext, toHref } from '../router'
import { canonicalJson, expressionCapability, type Doc, type Problem } from '../sdk'

interface Origin {
  readonly read: RuleRead
  readonly version: Doc
}

function origin({ read, version }: Origin) {
  const control = read.rule._controls?.['evaluate']
  const capability = expressionCapability(control)
  const decision = textOf(read.rule, 'id')
  const id = textOf(version, 'id')
  if (
    !id ||
    !decision ||
    textOf(version, 'decision_id') !== decision ||
    !capability ||
    control?.method !== 'POST' ||
    !control.href.endsWith(`/decisions/${decision}/evaluate`) ||
    !isTold(read.rule, 'active_version_id')
  )
    return
  const sheet = numericSheet(member(version, 'table'), capability)
  if (!sheet) return
  const create = read.createVersion
  const write =
    create?.method === 'POST' &&
    create.href.endsWith(RULE_VERSIONS) &&
    create.high_impact !== true &&
    (create.writable === undefined || ['table', 'decision_id', 'reason'].every((k) => create.writable?.includes(k)))
      ? create
      : undefined
  const stamp = canonicalJson({ id, decision, control, capability, table: sheet.table, active: textOf(read.rule, 'active_version_id'), write: write ?? null })
  return { id, decision, control, capability, sheet, write, stamp }
}
type OriginInfo = NonNullable<ReturnType<typeof origin>>

// A normal refresh keeps the last successful read on screen until the next one
// settles. A loss of access must discard it immediately, including the saved
// table shown beside the editor. Remount the reader and keep editing closed.
const Invalidate = createContext<((problem?: Problem) => void) | undefined>(undefined)

export function TableReview({ children }: { children: ReactNode }) {
  const [expired, setExpired] = useState<{ notice?: Problem }>()
  const invalidate = (problem?: Problem) => {
    // Keep only the message and sign-in guidance. Field errors and the
    // decision, row or scope of the old operation cannot cross the remount.
    if (!problem) {
      setExpired({})
      return
    }
    const { status, code, title, detail, acr_values } = problem
    setExpired({ notice: { status, code, title, ...(detail === undefined ? {} : { detail }), ...(acr_values === undefined ? {} : { acr_values }) } })
  }
  return (
    <Invalidate key={expired ? 'expired' : 'current'} value={expired ? undefined : invalidate}>
      {expired?.notice && <ProblemPanel problem={expired.notice} />}
      {expired && <p role="alert">{t('expr.changed')}</p>}
      {children}
    </Invalidate>
  )
}

/** A version is immutable. Changing the actor, version, visible fields or
 * offered operation starts a fresh session, including the samples. */
export function Results(props: Origin) {
  const me = use(MeContext)
  if (!use(Invalidate)) return null
  if (props.read.holder.resource !== 'decision' || textOf(props.read.rule, 'resource') !== '') return null
  const info = origin(props)
  if (info === undefined) return <p className="text-sm text-muted-foreground">{t('expr.locked')}</p>
  return <ResultCard key={JSON.stringify([me.id, info.stamp])} info={info} />
}

function ResultCard({ info }: { info: OriginInfo }) {
  const [selected, setSelected] = useState('')
  const cell = info.sheet.cells.find((item) => item.pointer === selected) ?? info.sheet.cells[0]
  if (!cell) return null
  return (
    <Card>
      <CardHeader>
        <CardTitle>
          <h2>{t('expr.results')}</h2>
        </CardTitle>
        <p className="text-sm text-muted-foreground wrap-anywhere">{t('expr.version', { id: info.id })}</p>
      </CardHeader>
      <CardContent>
        <EditCell key={cell.pointer} info={info} context={{ cell, version: info.id, capability: info.capability, sources: info.sheet.sources }} select={setSelected} restoreFocus={selected !== ''} />
      </CardContent>
    </Card>
  )
}

function ResultPicker({ sheet, selected, select, disabled, restoreFocus }: { sheet: Sheet; selected: string; select: (value: string) => void; disabled: boolean; restoreFocus: boolean }) {
  const picker = useRef<HTMLSelectElement>(null)
  useLayoutEffect(() => {
    if (restoreFocus) picker.current?.focus()
  }, [restoreFocus])
  return (
    <label className="flex min-w-0 flex-wrap items-center gap-2 text-sm font-medium [&>div]:max-w-full">
      {t('expr.result')}
      <NativeSelect
        ref={picker}
        value={selected}
        onChange={(event) => {
          select(event.target.value)
        }}
        disabled={disabled}
      >
        {sheet.cells.map((cell) => (
          <NativeSelectOption key={cell.pointer} value={cell.pointer}>
            {t('expr.title', { row: cell.row, column: cell.name })} · {cell.type}
          </NativeSelectOption>
        ))}
      </NativeSelect>
    </label>
  )
}

const NOTHING_KEPT = () => false
/** Asks before the page is left while something of it would go. `isKept` is asked then: whether what was changed stays in the tab, and nothing is lost. */
export function useLeave(dirty: boolean, isKept: () => boolean = NOTHING_KEPT) {
  const [leaving, setLeaving] = useState<{ readonly leave: () => void; readonly kept: boolean }>()
  const over = useRef(false)
  const holds = useEffectEvent(() => !over.current && dirty)
  const keptNow = useEffectEvent(isKept)
  useEffect(() => {
    const release = guardLeaving({
      holds: () => holds(),
      ask: (go) => {
        setLeaving({ leave: go, kept: keptNow() })
      },
    })
    const unload = (event: BeforeUnloadEvent) => {
      if (holds()) event.preventDefault()
    }
    window.addEventListener('beforeunload', unload)
    return () => {
      release()
      window.removeEventListener('beforeunload', unload)
    }
  }, [])
  return {
    over,
    question:
      leaving === undefined ? null : (
        <Question
          saying={{
            title: t(leaving.kept ? 'edit.leave' : 'expr.leave'),
            body: t(leaving.kept ? 'edit.leave-kept' : 'expr.discard'),
            away: t('expr.stay'),
            next: {
              label: t(leaving.kept ? 'form.leave-yes' : 'expr.leave-yes'),
              removes: !leaving.kept,
              run: () => {
                over.current = true
                leaving.leave()
              },
            },
          }}
          onAway={() => {
            setLeaving(undefined)
          }}
        />
      ),
  }
}

interface Trial {
  readonly row: string
  readonly value: string
}

const accessLost = ({ status }: Problem) => [401, 403, 404, 410].includes(status)

function useActions(info: OriginInfo, context: Context, overRef: { current: boolean }) {
  const invalidate = use(Invalidate)
  const hm = useHypermedia()
  const prefix = use(PrefixContext)
  const [busy, setBusy] = useState(false)
  const [problem, setProblem] = useState<Problem>()
  const [message, setMessage] = useState('')
  const [stopped, setStopped] = useState(false)
  const [trial, setTrial] = useState<Trial>()
  const sent = useRef<Sent>(undefined)
  const request = useRef<AbortController>(undefined)
  useEffect(
    () => () => {
      request.current?.abort()
    },
    [],
  )
  const clear = () => {
    setProblem(undefined)
    setTrial(undefined)
    setMessage('')
  }
  const run = async (task: { table: object; reason: string } | { inputs: Readonly<Record<string, unknown>> }) => {
    if (stopped || request.current) return
    const pending = new AbortController()
    const gone = () => pending.signal.aborted || overRef.current
    request.current = pending
    clear()
    setBusy(true)
    const stop = (key: string) => {
      setStopped(true)
      setMessage(t(key))
    }
    try {
      // Scope and control changes can happen while the dialog is open.
      const latest = await readVersion(hm, `${RULE_VERSIONS}/${info.id}`, pending.signal)
      if (gone()) return
      if (!latest.ok) {
        if (accessLost(latest.problem)) invalidate?.()
        else setProblem(displayProblem(latest))
        return
      }
      const current = latest.data.of && origin({ read: latest.data.of, version: latest.data.version })
      if (!current || info.stamp !== current.stamp) {
        invalidate?.()
        return
      }
      if ('inputs' in task) {
        if (!hm.evaluate) return
        const requiredOutputs = [...new Set(info.sheet.cells.map((cell) => cell.name))]
        const response = await hm.evaluate(current.control, { version_id: info.id, inputs: task.inputs }, { signal: pending.signal, requiredOutputs })
        if (gone()) return
        if (!response.ok) {
          if (accessLost(response.problem)) invalidate?.()
          else setProblem(displayProblem(response))
          return
        }
        const data = response.data
        if (!isObject(data) || data['version_id'] !== info.id || typeof data['row'] !== 'string' || !isObject(data['outputs'])) {
          stop('expr.changed')
          return
        }
        const value = data['outputs'][context.cell.name]
        if (!/^-?\d/.test(JSON.stringify(value))) {
          stop('expr.changed')
          return
        }
        setTrial({ row: data['row'], value: JSON.stringify(value) })
        return
      }
      if (!current.write) return
      const body = { decision_id: info.decision, table: task.table, ...(task.reason === '' ? {} : { reason: task.reason }) }
      const result = await runnerOf(hm).write({ control: current.write, body, sent, confirmed: false })
      if (gone()) return
      if (!result.done) {
        const { problem: refusal, kind } = result.trouble
        if (kind === 'changed' || kind === 'sign-in' || accessLost(refusal)) {
          invalidate?.(refusal)
          return
        }
        setProblem(refusal)
        if (kind === 'lost' || kind === 'unknown') stop('expr.unknown')
        return
      }
      const id = textOf(result.now ?? {}, 'id')
      const href = id ? toHref(prefix, `${RULE_VERSIONS}/${id}`) : undefined
      if (!href) {
        stop('expr.unknown')
        return
      }
      overRef.current = true
      navigate(href)
    } catch {
      if (!pending.signal.aborted) setProblem(unreachable())
    } finally {
      request.current = undefined
      setBusy(false)
    }
  }
  return { busy, stopped, trial, problem, message, run, clear, canTry: hm.evaluate !== undefined }
}

/** (what a version takes, of core's own resource) */
const MOST_OF_A_REASON = 500

function EditCell({ info, context, select, restoreFocus }: { info: OriginInfo; context: Context; select: (at: string) => void; restoreFocus: boolean }) {
  const { cell, sources } = context
  const [history, setHistory] = useState<readonly unknown[]>([cell.value])
  const [samples, setSamples] = useState<Samples>({})
  const [reason, setReason] = useState('')
  const reasonId = useId()
  const [quick, setQuick] = useState<{ index: number; text: string }>()
  const value = history.at(-1)
  const leaves = quickEdit(value)
  const quickText = quick && leaves[quick.index]?.replace(quick.text)
  const text = quickText ?? formula(value)
  const draft = { text, samples }
  const check = checkCell(context, draft)
  const dirty = canonicalJson(value) !== canonicalJson(cell.value)
  const { question, over } = useLeave(dirty || quick !== undefined)
  const action = useActions(info, context, over)
  const { trial, problem } = action
  const locked = action.stopped || action.busy
  const apply = (next: unknown, values: Samples) => {
    action.clear()
    setSamples(values)
    setQuick(undefined)
    if (canonicalJson(next) !== canonicalJson(value)) setHistory([...history.slice(-49), next])
  }
  return (
    <div className="flex min-w-0 flex-col gap-4 text-sm">
      <ResultPicker sheet={info.sheet} selected={cell.pointer} select={select} restoreFocus={restoreFocus} disabled={locked || dirty || !!quick} />
      <div className="flex min-w-0 flex-wrap items-center justify-between gap-2">
        <code className="min-w-0 font-medium wrap-anywhere">{formula(value)}</code>
        <Badge variant="secondary">{t(dirty ? 'expr.draft' : 'expr.saved')}</Badge>
      </div>
      {!info.write && <p>{t('expr.cannot-save')}</p>}
      {info.write && !locked && (
        <div className="flex flex-wrap items-end gap-2">
          {leaves.map((leaf, index) => (
            <label className="grid max-w-full gap-1 text-xs font-medium" key={leaf.path}>
              {t('expr.quick', { position: index + 1 })}
              <Input
                className="w-36 max-w-full font-mono"
                inputMode="decimal"
                disabled={!!quick && quick.index !== index}
                value={quick?.index === index ? quick.text : leaf.text}
                aria-invalid={quick?.index === index && !check.allowed}
                onChange={(event) => {
                  action.clear()
                  setQuick(event.target.value === leaf.text ? undefined : { index, text: event.target.value })
                }}
              />
            </label>
          ))}
          {quick && (
            <>
              <Button
                disabled={!check.allowed || !digits.test(quick.text)}
                onClick={() => {
                  if (check.parsed.ok) apply(check.parsed.value, samples)
                }}
              >
                {t('expr.apply')}
              </Button>
              <Button
                variant="ghost"
                onClick={() => {
                  setQuick(undefined)
                }}
              >
                {t('expr.cancel')}
              </Button>
            </>
          )}
          <ExpressionEditor context={{ ...context, cell: { ...cell, value } }} initial={draft} apply={apply} />
          {history.length > 1 && (
            <Button
              variant="ghost"
              disabled={!!quick}
              onClick={() => {
                action.clear()
                setHistory(history.slice(0, -1))
              }}
            >
              <Undo2 aria-hidden="true" />
              {t('expr.undo')}
            </Button>
          )}
        </div>
      )}
      <div className="grid min-w-0 items-start gap-3 md:grid-cols-2">
        <CellResult check={check} />
        <SampleInputs
          disabled={locked}
          sources={sources}
          samples={samples}
          invalid={check.invalid}
          change={(s) => {
            action.clear()
            setSamples(s)
          }}
        />
      </div>
      {dirty && <p className="wrap-anywhere">{t('expr.original', { value: formula(cell.value) })}</p>}
      {dirty && info.write && (
        <div className="flex max-w-2xl flex-col gap-1">
          <label htmlFor={reasonId} className="font-medium">{t('edit.reason')}</label>
          <Input id={reasonId} value={reason} maxLength={MOST_OF_A_REASON} autoComplete="off" disabled={locked} onChange={(event) => { setReason(event.currentTarget.value) }} />
        </div>
      )}
      <p className="text-muted-foreground">{t(dirty ? 'expr.save-hint' : 'expr.try-hint')}</p>
      {!action.stopped && (
        <div className="flex flex-wrap items-center gap-2">
          {!dirty && action.canTry && (
            <Button
              variant="outline"
              disabled={locked || !!quick || Object.keys(check.inputs).length !== sources.length}
              onClick={() => {
                void action.run({ inputs: check.inputs })
              }}
            >
              {t('expr.try')}
            </Button>
          )}
          {dirty && info.write && (
            <Button
              disabled={locked || !!quick || !check.allowed}
              onClick={() => {
                void action.run({ table: changedTable(info.sheet, cell, value), reason: reason.trim() })
              }}
            >
              <Save aria-hidden="true" />
              {t('expr.save')}
            </Button>
          )}
          {dirty && (
            <Button
              variant="outline"
              disabled={locked}
              onClick={() => {
                action.clear()
                setHistory([cell.value])
                setQuick(undefined)
              }}
            >
              {t('expr.revert')}
            </Button>
          )}
          {action.busy && <output>{t('expr.wait')}</output>}
        </div>
      )}
      {trial && <output className="rounded-md border p-3 wrap-anywhere">{t('expr.answer', { row: trial.row, column: cell.name, value: trial.value })}</output>}
      {action.message && <p role="alert">{action.message}</p>}
      {problem && (
        <>
          <ProblemPanel problem={problem} />
          {problem.errors?.map((error) => (
            <p key={JSON.stringify(error)} className="wrap-anywhere">
              {error.field} · {error.detail}
            </p>
          ))}
          {problem.errors_truncated && <p>{t('expr.more')}</p>}
        </>
      )}
      {question}
    </div>
  )
}
