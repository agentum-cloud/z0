// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// A flow as a person reads it (logic/flow-words.ts): what starts it, and its steps from the first to the last, each with what is said of it under it.
import { useMemo } from 'react'
import { t } from '../i18n'
import { useFlowTerms } from '../logic/flow-read'
import { type StepWords, flowWords } from '../logic/flow-words'
import { idsOfNotes } from '../logic/rule'
import { Actors } from './actor'
import { useComing } from './coming'
import { Notes, Sentence } from './sentence'
import { Card, CardContent, CardHeader, CardTitle } from './ui/card'
import { Skeleton } from './ui/skeleton'

function Steps({ of, label }: { of: readonly StepWords[]; label: string }) {
  return (
    <ol aria-label={label} className="flex flex-col gap-5 text-sm">
      {of.map((step, i) => (
        <li key={step.id} id={`flow-step-${step.id}`} tabIndex={-1} className="grid scroll-mt-24 rounded-lg focus:ring-2 focus:ring-primary grid-cols-[1.75rem_1fr] gap-x-3">
          <span aria-hidden="true" className="flex size-7 items-center justify-center rounded-full border text-xs font-medium tabular-nums">
            {i + 1}
          </span>
          <div className="flex min-w-0 flex-col gap-1 pt-0.5 wrap-anywhere">
            <p className="flex flex-wrap items-baseline gap-x-2">
              <span className="font-medium">
                <Sentence of={step.title} />
              </span>
              <bdi className="text-xs text-muted-foreground">{step.name}</bdi>
            </p>
            <Notes of={step.notes} />
            {step.steps.length > 0 && (
              <div className="mt-3 border-l pl-4">
                <Steps of={step.steps} label={t('flow.steps-of', { name: step.name })} />
              </div>
            )}
          </div>
        </li>
      ))}
    </ol>
  )
}

export function Flow({ definition }: { definition: unknown }) {
  const terms = useFlowTerms(useMemo(() => [definition], [definition]))
  const words = useMemo(() => (terms === undefined ? undefined : flowWords(definition, terms)), [definition, terms])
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
          <div className="flex flex-col gap-1 text-sm wrap-anywhere">
            <p className="font-medium">
              <Sentence of={words.starts} />
            </p>
            <Notes of={words.notes} />
          </div>
          <Steps of={words.steps} label={t('flow.steps')} />
          {words.rest.length > 0 && (
            <p className="text-sm">
              <Sentence of={words.rest.flat()} />
            </p>
          )}
        </CardContent>
      </Card>
    </Actors>
  )
}
