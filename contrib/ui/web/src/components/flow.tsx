// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// A flow as a person reads it (logic/flow-words.ts): what starts it, and its steps from the first to the last, each with what it has under it.
import { useMemo } from 'react'
import { t } from '../i18n'
import type { FlowPreview } from '../sdk'
import { useFlowWords } from '../logic/flow-read'
import { type FlowWords, type StepWords, stepHeading } from '../logic/flow-words'
import { idsOfNotes } from '../logic/rule'
import { Actors } from './actor'
import { useComing } from './coming'
import { Notes, Some } from './drawn'
import { Card, CardContent, CardHeader, CardTitle } from './ui/card'
import { Skeleton } from './ui/skeleton'

function Steps({ of, label, preview }: { of: readonly StepWords[]; label: string; preview?: FlowPreview | undefined }) {
  return (
    <ol aria-label={label} className="flex flex-col gap-5 text-sm">
      {of.map((step, i) => {
        const status = preview?.steps.find((row) => row.step_id === step.id)?.status
        return (
          <li key={step.id} id={`flow-step-${step.id}`} tabIndex={-1} data-preview={status} className="grid scroll-mt-24 rounded-lg data-preview:relative data-preview:border-l-4 data-preview:border-primary data-preview:bg-accent/40 data-preview:p-3 data-[preview=blocked]:border-destructive data-[preview=waiting]:border-warning data-[preview=skipped]:border-muted data-[preview=not\_evaluated]:border-muted focus:ring-2 focus:ring-primary grid-cols-[1.75rem_1fr] gap-x-3">
            <span aria-hidden="true" className="flex size-7 items-center justify-center rounded-full border text-xs font-medium tabular-nums">
              {i + 1}
            </span>
            <div className="flex min-w-0 flex-col gap-2 pt-0.5 wrap-anywhere">
              <p className="flex flex-wrap items-baseline gap-x-2">
                <span className="font-medium">
                  <bdi>{stepHeading(step)}</bdi>
                </span>
                <bdi className="text-xs text-muted-foreground">{step.computes ? step.title : step.name}</bdi>
              </p>
              {status !== undefined && <a className="inline-flex min-h-6 w-fit items-center font-medium underline underline-offset-4" href={`#preview-${step.id}`}>{t(`preview.status-${status.replaceAll('_', '-')}`)}</a>}
              <Notes of={step.notes} anchor={(name) => `flow-field-${name.replaceAll(' ', '-')}`} />
              {step.steps.length > 0 && (
                <div className="mt-3 border-l pl-4">
                  <Steps of={step.steps} label={t('flow.steps-of', { name: step.name })} />
                </div>
              )}
            </div>
          </li>
        )
      })}
    </ol>
  )
}

export function Flow({ definition }: { definition: unknown }) {
  const words = useFlowWords(definition)
  return <FlowDrawing words={words} />
}

export function FlowDrawing({ words, preview }: { words: FlowWords | undefined; preview?: FlowPreview | undefined }) {
  const ids = useMemo(() => (words === undefined ? [] : idsOfNotes([...words.notes, ...words.steps.flatMap((step) => [step, ...step.steps]).flatMap(({ notes }) => notes)])), [words])
  useComing(words === undefined)
  if (words === undefined) return <Skeleton className="h-44 w-full rounded-xl" />
  return (
    <Actors ids={ids}>
      <Card>
        <CardHeader>
          <CardTitle>
            <h2>{t('flow.steps')}</h2>
          </CardTitle>
        </CardHeader>
        <CardContent className="flex flex-col gap-5">
          <div id="flow-trigger" tabIndex={-1} className="flex scroll-mt-24 flex-col gap-1 text-sm wrap-anywhere">
            <p className="font-medium">
              {words.starts}
            </p>
            <Notes of={words.notes} />
          </div>
          <Steps of={words.steps} label={t('flow.steps')} preview={preview} />
          {words.rest.length > 0 && (
            <p className="text-sm">
              <Some of={words.rest.flat()} />
            </p>
          )}
        </CardContent>
      </Card>
    </Actors>
  )
}
