// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { Play } from 'lucide-react'
import { use, useEffect, useId, useRef, useState, useSyncExternalStore } from 'react'
import { Choices } from '../components/choices'
import { Notes } from '../components/drawn'
import { Flow, FlowDrawing } from '../components/flow'
import { RefPicker } from '../components/ref-picker'
import { Button } from '../components/ui/button'
import { Input } from '../components/ui/input'
import { Textarea } from '../components/ui/textarea'
import { timeText } from '../components/waits'
import { t } from '../i18n'
import { MeContext } from '../logic/actors'
import { useCatalogue } from '../logic/catalogue'
import { changesOf } from '../logic/changes'
import { useHypermedia } from '../logic/client'
import { member, textOf, words } from '../logic/fields'
import { useFlowWords } from '../logic/flow-read'
import { type StepWords, cellNotes, failedCell, startedBy, stepHeading, triggerOf } from '../logic/flow-words'
import { isObject } from '../logic/words'
import { type Doc, type FlowPreview, type PreviewInput, type PreviewStep, parseJson, readFlow } from '../sdk'

const reasons = new Set(['not_shown', 'missing_input', 'missing_output', 'when', 'value', 'end', 'operation_gone', 'limit', 'too_large', 'future_unknown'])

function Reason({ of }: { of: { readonly field?: string; readonly code?: string } }) {
  if (of.code === undefined) return null
  const cell = of.code === 'value' ? /^\/definition\/steps\/\d+\/compute\/([a-z][a-z0-9_]*)$/.exec(of.field ?? '')?.[1] : undefined
  if (cell !== undefined) return <p>{failedCell(cell)}</p>
  return <div className="space-y-1"><p>{t(`preview.why-${reasons.has(of.code) ? of.code.replaceAll('_', '-') : 'unknown'}`)}</p>{of.field !== undefined && <code className="text-xs">{of.field}</code>}</div>
}

function Details({ step, title, at }: { step: PreviewStep; title: string; at: string }) {
  const { step_id: id, operationId, wait, delay } = step
  const deadline = wait?.['deadline']
  const past = typeof deadline === 'string' && Date.parse(deadline) <= Date.parse(at)
  const payload = { parameters: step.parameters, requestBody: step.requestBody }
  const shown = wait ?? (operationId === undefined ? undefined : payload)
  return (
    <li id={`preview-${id}`} className="scroll-mt-24 space-y-2 border-t py-3">
      <a href={`#flow-step-${id}`} className="inline-flex min-h-6 items-center font-semibold underline underline-offset-4">{title}</a>
      <p>{t(`preview.status-${step.status.replaceAll('_', '-')}`)}</p>
      {past ? <p>{t('preview.past')}</p> : <Reason of={step} />}
      {wait?.['default_timeout'] === true && <p>{t('preview.default')}</p>}
      {operationId !== undefined && <code>{operationId}</code>}
      {delay !== undefined && <p>{t('preview.delay', { duration: delay })}</p>}
      {wait !== undefined && <p>{t(wait['on_timeout'] === 'wait_timeout' ? 'preview.continue' : 'preview.incident')}</p>}
      {step.outputs !== undefined && <Notes of={cellNotes(id, step.outputs)} />}
      {shown !== undefined && <pre className="rounded-md bg-muted p-3 text-xs whitespace-pre-wrap wrap-anywhere">{JSON.stringify(shown, null, 2)}</pre>}
      {step.sources?.map(({ field, reads }) => (
        <dl key={field} className="text-xs">
          <dt className="font-mono">{field.replace(/^\/definition\/steps\/\d+\//, '')}</dt>
          <dd className="text-muted-foreground">{reads.length === 0 ? t('preview.fixed') : t('preview.reads', { fields: reads.join(', ') })}</dd>
        </dl>
      ))}
    </li>
  )
}

function Report({ answer, steps }: { answer: FlowPreview; steps: readonly StepWords[] }) {
  return (
    <div className="space-y-2">
      <h3 className="font-semibold">{t(answer.complete ? 'preview.complete' : 'preview.partial')}</h3>
      <p className="text-xs text-muted-foreground">{timeText(answer.at)}</p>
      {answer.source !== undefined && <p>{t(answer.source === 'current' ? 'preview.current' : 'preview.given')}</p>}
      {answer.old !== undefined && <p>{t('preview.before')}</p>}
      <p>{t(`preview.trigger-${answer.trigger.replaceAll('_', '-')}`)}</p>
      <Reason of={answer} />
      <ol>{answer.steps.map((step) => {
        const drawn = steps.find(({ id }) => id === step.step_id)
        return <Details key={step.step_id} step={step} at={answer.at} title={drawn ? stepHeading(drawn) : words(step.step_id)} />
      })}</ol>
    </div>
  )
}

function sampleOf(raw: string) {
  const value = parseJson(raw)
  if (!isObject(value)) throw new TypeError()
  return value
}

interface Source {
  readonly record: string
  readonly sample: string
  readonly old: string
  readonly made: boolean
}

function inputOf(trigger: string, source: Source): PreviewInput {
  if (trigger === '') return {}
  if (!source.made) return { record_id: source.record.trim() }
  const record = sampleOf(source.sample)
  return source.old.trim() === '' ? { record } : { record, old: sampleOf(source.old) }
}

function Trial({ definition, href }: { definition: unknown; href: string }) {
  const hm = useHypermedia()
  const catalogue = useCatalogue()
  const drawing = useFlowWords(definition)
  const trigger = triggerOf(definition)
  const resource = startedBy(trigger)
  const path = catalogue === 'failed' ? undefined : catalogue?.resources.get(resource)?.path
  const list = use(MeContext).lists
  const picker = useId()
  const [source, setSource] = useState<Source>({ record: '', sample: '{}', old: '', made: false })
  const [answer, setAnswer] = useState<FlowPreview | string>()
  const request = useRef<AbortController | undefined>(undefined)
  const reset = () => {
    request.current?.abort()
    setAnswer(undefined)
  }
  useEffect(() => () => { request.current?.abort() }, [])
  const change = (patch: Partial<Source>) => {
    reset()
    setSource({ ...source, ...patch })
  }
  const preview = async () => {
    reset()
    let input: PreviewInput
    try {
      input = inputOf(trigger, source)
    } catch {
      setAnswer(t('preview.invalid'))
      return
    }
    const controller = new AbortController()
    request.current = controller
    setAnswer(t('preview.loading'))
    const { signal } = controller
    const reply = await hm.previewFlow({ method: 'POST', href }, input, { signal }).catch(() => undefined)
    if (signal.aborted) return
    if (reply?.ok === true) setAnswer(reply.data)
    else if (reply?.problem.status === 400) setAnswer(reply.problem.detail ?? t('preview.invalid'))
    else setAnswer(t('preview.unavailable'))
  }
  const reads = source.made ? readFlow(JSON.stringify(definition))?.reads : undefined
  const fields = [...new Set(reads?.flatMap(({ name }) => /^\$(input|new|old)\./.test(name) ? [name.split('.')[1] ?? ''] : []))]
  return (
    <div className="grid min-w-0 items-start gap-4 xl:grid-cols-[minmax(0,1fr)_minmax(0,24rem)]">
      <div className="min-w-0 max-xl:order-last"><FlowDrawing words={drawing} preview={typeof answer === 'object' ? answer : undefined} /></div>
      <form onSubmit={(event) => { event.preventDefault(); void preview() }} className="min-w-0 space-y-4 rounded-xl border p-4 text-sm wrap-anywhere xl:sticky xl:top-20 xl:max-h-[calc(100dvh-6rem)] xl:overflow-y-auto">
        <h2 className="text-lg font-semibold">{t('preview.title')}</h2>
        <p>{t('preview.about')}</p>
        {resource !== '' && <>
          <Choices
            label={t('try.which')}
            choices={[{ value: 'record', label: t('preview.record') }, { value: 'sample', label: t('preview.sample') }]}
            value={source.made ? 'sample' : 'record'}
            onPick={(next) => { if (next !== undefined) change({ made: next === 'sample' }) }}
          />
          {source.made ? <>
            {fields.length > 0 && <p>{t('preview.fields', { fields: fields.join(', ') })}</p>}
            <label className="grid gap-1">{t('preview.json')}
              <Textarea className="font-mono" autoComplete="off" spellCheck={false} value={source.sample} onChange={(event) => { change({ sample: event.target.value }) }} />
            </label>
            {/\.(patch|update)$/.test(trigger) && <label className="grid gap-1">{t('preview.old')}
              <Textarea className="font-mono" autoComplete="off" spellCheck={false} value={source.old} onChange={(event) => { change({ old: event.target.value }) }} />
            </label>}
          </> : <>
            {path !== undefined && list.has(path) && <div className="grid gap-1">
              <label htmlFor={picker}>{words(resource)}</label>
              <RefPicker id={picker} field={{ name: 'record_id', type: 'ref', label: words(resource), options: { href: path, value: 'id' } }} value={source.record} empty onChange={(record) => { change({ record }) }} />
            </div>}
            <label className="grid gap-1">{t('preview.id')}
              <Input autoComplete="off" spellCheck={false} value={source.record} onChange={(event) => { change({ record: event.target.value }) }} />
            </label>
          </>}
        </>}
        <Button type="submit" disabled={resource !== '' && !source.made && source.record.trim() === ''}><Play aria-hidden="true" />{t('preview.run')}</Button>
        <div aria-live="polite">{typeof answer === 'string' ? answer : answer !== undefined && <Report answer={answer} steps={drawing?.steps ?? []} />}</div>
      </form>
    </div>
  )
}

/** A new version document, client, person or change to permissions discards the whole trial. */
export function Preview({ version }: { version: Doc }) {
  const store = changesOf(useHypermedia())
  const changes = useSyncExternalStore(store.subscribe, store.get)
  const person = use(MeContext)
  const [opened, setOpened] = useState<{ version: Doc; changes: typeof changes; person: typeof person }>()
  const control = version._controls?.['preview']
  const definition = member(version, 'definition')
  if (control?.method !== 'POST' || control.high_impact === true || textOf(version, 'id') === '') return <Flow definition={definition} />
  const active = opened?.version === version && opened.changes === changes && opened.person === person
  return (
    <div className="flex min-w-0 flex-col gap-3">
      <Button type="button" variant="outline" className="self-start" aria-expanded={active} onClick={() => { setOpened(active ? undefined : { version, changes, person }) }}>{t(active ? 'preview.close' : 'preview.open')}</Button>
      {active ? <Trial definition={definition} href={control.href} /> : <Flow definition={definition} />}
    </div>
  )
}
