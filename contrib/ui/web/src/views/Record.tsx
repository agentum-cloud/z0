// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { useMemo } from 'react'
import { ProblemScreen } from '../components/problem'
import { RefName } from '../components/ref-name'
import { Card, CardContent, CardHeader, CardTitle } from '../components/ui/card'
import { Skeleton } from '../components/ui/skeleton'
import { Value } from '../components/value'
import { t } from '../i18n'
import { cn } from '../lib/cn'
import { type Entry, fieldLabel, isJSON, recordName, recordSections } from '../logic/fields'
import { useLoad } from '../logic/load'
import type { Labels } from '../logic/names'
import { labelOf, pathOf, refOf, useRefLabels } from '../logic/refs'
import { useTitle } from '../logic/title'
import type { Doc, FieldDoc, Hypermedia } from '../sdk'

const NO_FIELDS: readonly FieldDoc[] = []

// `async`: a path the SDK refuses rejects, and the screen says the service could not be reached, instead of throwing in an effect.
async function readRecord(hm: Hypermedia, path: string, signal: AbortSignal) {
  return hm.get(path, { signal })
}

function Facts({ title, entries, doc, labels }: { title: string; entries: readonly Entry[]; doc: Doc; labels: Labels }) {
  if (entries.length === 0) return null
  return (
    <Card>
      <CardHeader>
        <CardTitle>
          <h2>{title}</h2>
        </CardTitle>
      </CardHeader>
      <CardContent>
        <dl className="grid gap-x-8 gap-y-5 text-sm sm:grid-cols-2">
          {entries.map(({ field, value }) => {
            const ref = refOf(field, doc)
            return (
              <div key={field.name} className={cn('flex min-w-0 flex-col gap-1', isJSON(value) && 'sm:col-span-2')}>
                <dt className="text-muted-foreground">
                  <bdi>{fieldLabel(field)}</bdi>
                </dt>
                <dd className="break-words">{ref === undefined ? <Value field={field} value={value} /> : <RefName label={labelOf(labels, ref.href, ref.id)} to={pathOf(ref)} />}</dd>
              </div>
            )
          })}
        </dl>
      </CardContent>
    </Card>
  )
}

function Details({ doc }: { doc: Doc }) {
  const fields = doc._fields ?? NO_FIELDS
  const docs = useMemo(() => [doc], [doc])
  const labels = useRefLabels(fields, docs)
  const { key, system } = recordSections(fields, doc)
  const name = recordName(fields, doc)
  useTitle(name.short === undefined ? name.text : `${name.text} ${name.short}`)
  return (
    <article className="flex min-w-0 flex-col gap-4">
      <h1 className="text-2xl font-semibold tracking-tight break-words">
        <bdi>{name.text}</bdi>
        {name.short !== undefined && <code className="ml-2 font-mono text-lg text-muted-foreground"> {name.short}</code>}
      </h1>
      <Facts title={t('record.key')} entries={key} doc={doc} labels={labels} />
      <Facts title={t('record.system')} entries={system} doc={doc} labels={labels} />
    </article>
  )
}

/** One record: its own fields (the title field first), and a card last of what the service stamps on every record. A masked field has no row. */
export function Record({ plural, id }: { plural: string; id: string }) {
  const loaded = useLoad(`/${plural}/${id}`, readRecord)
  switch (loaded.state) {
    case 'loading':
      return (
        <div className="flex flex-col gap-4">
          <output className="sr-only">{t('record.loading')}</output>
          <Skeleton className="h-8 w-1/3" />
          <Skeleton className="h-48 w-full rounded-xl" />
          <Skeleton className="h-32 w-full rounded-xl" />
        </div>
      )
    case 'failed':
      return <ProblemScreen problem={loaded.problem} again={loaded.again} />
    case 'ready':
      return <Details doc={loaded.data} />
  }
}
