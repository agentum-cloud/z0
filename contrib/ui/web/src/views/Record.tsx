// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { FileQuestion, Pencil, Trash2 } from 'lucide-react'
import { type ReactNode, useMemo, useSyncExternalStore } from 'react'
import { RecordActions } from '../components/actions'
import { FieldValue } from '../components/field-value'
import { Link } from '../components/link'
import { Notice } from '../components/notice'
import { ProblemScreen } from '../components/problem'
import { RelatedLinks } from '../components/related-links'
import { Alert, AlertDescription, AlertTitle } from '../components/ui/alert'
import { Button } from '../components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '../components/ui/card'
import { Skeleton } from '../components/ui/skeleton'
import { RecordWaits } from '../components/waits'
import { t } from '../i18n'
import { cn } from '../lib/cn'
import { useIsMobile } from '../lib/use-mobile'
import { actionsOf, editOf, isDeleted } from '../logic/actions'
import { changesOf, latest } from '../logic/changes'
import { useHypermedia } from '../logic/client'
import { type Entry, fieldLabel, isJSON, recordName, recordSections } from '../logic/fields'
import { useLoad } from '../logic/load'
import type { Labels } from '../logic/names'
import { useRefLabels } from '../logic/refs'
import { relatedOf } from '../logic/related'
import { useTitle } from '../logic/title'
import type { Doc, FieldDoc, Hypermedia } from '../sdk'

export const NO_FIELDS:readonly FieldDoc[] = []

// `async`: a path the SDK refuses rejects, and the screen says the service could not be reached, instead of throwing in an effect.
async function readRecord(hm: Hypermedia, path: string, signal: AbortSignal) {
  return hm.get(path, { signal })
}

/** A part of a record, under its heading. */
function Part({ title, children }: { title: string; children: ReactNode }) {
  return (
    <Card>
      <CardHeader>
        <CardTitle>
          <h2>{title}</h2>
        </CardTitle>
      </CardHeader>
      <CardContent>{children}</CardContent>
    </Card>
  )
}

export function Facts({ title, entries, doc, labels }: { title: string; entries: readonly Entry[]; doc: Doc; labels: Labels }) {
  if (entries.length === 0) return null
  return (
    <Part title={title}>
      <dl className="grid gap-x-8 gap-y-5 text-sm sm:grid-cols-2">
        {entries.map(({ field, value }) => (
          <div key={field.name} className={cn('flex min-w-0 flex-col gap-1', isJSON(field, value) && 'sm:col-span-2')}>
            <dt className="text-muted-foreground">
              <bdi>{fieldLabel(field)}</bdi>
            </dt>
            <dd className="break-words">
              <FieldValue field={field} doc={doc} labels={labels} />
            </dd>
          </div>
        ))}
      </dl>
    </Part>
  )
}

function Details({ doc, path }: { doc: Doc; path: string }) {
  const fields = doc._fields ?? NO_FIELDS
  const docs = useMemo(() => [doc], [doc])
  const labels = useRefLabels(fields, docs)
  const { key, system } = recordSections(fields, doc)
  const name = recordName(fields, doc)
  useTitle(name.short === undefined ? name.text : `${name.text} ${name.short}`)
  const phone = useIsMobile()
  const target = { doc, fields }
  return (
    // (it has the focus when the button of an action went with the action)
    <article data-home tabIndex={-1} className="flex min-w-0 flex-1 flex-col gap-4 outline-none">
      <div className="flex min-h-9 flex-wrap items-start justify-between gap-x-6 gap-y-3">
        <h1 className="min-w-0 text-2xl font-semibold tracking-tight wrap-anywhere">
          <bdi>{name.text}</bdi>
          {name.short !== undefined && <code className="ml-2 font-mono text-lg text-muted-foreground"> {name.short}</code>}
        </h1>
        <div className="flex items-center gap-2">
          {editOf(doc) !== undefined && (
            <Button asChild variant="outline">
              <Link to={`${path}/edit`}>
                <Pencil aria-hidden="true" />
                {t('action.edit')}
              </Link>
            </Button>
          )}
          {!phone && <RecordActions target={target} bar={false} />}
        </div>
      </div>
      {isDeleted(doc) && (
        <Alert role="note">
          <Trash2 aria-hidden="true" />
          <AlertTitle>{t('record.deleted')}</AlertTitle>
          <AlertDescription>{t(actionsOf(doc).some((action) => action.name === 'restore') ? 'record.deleted-restore' : 'record.deleted-hint')}</AlertDescription>
        </Alert>
      )}
      <RecordWaits target={target} />
      <Facts title={t('record.key')} entries={key} doc={doc} labels={labels} />
      {relatedOf(doc).length > 0 && (
        <Part title={t('record.related')}>
          <RelatedLinks doc={doc} />
        </Part>
      )}
      <Facts title={t('record.system')} entries={system} doc={doc} labels={labels} />
      {phone && <RecordActions target={target} bar />}
    </article>
  )
}

/** The place of a record that was there and is not any more. */
export function Gone({ plural, title }: { plural: string; title: string }) {
  return (
    <Notice
      icon={FileQuestion}
      title={t('record.gone')}
      action={
        <Button asChild variant="outline">
          <Link to={`/${plural}`}>{t('record.gone-list', { plural: title })}</Link>
        </Button>
      }
    >
      {t('record.gone-hint')}
    </Notice>
  )
}

/**
 * One record: its own fields (the title field first), the lists it leads to, and a card last of what the service stamps on every record. A masked field
 * has no row. It is drawn as it was read, or as the answer of an action has said it since. `title` is what the menu calls its list.
 */
export function Record({ plural, id, title }: { plural: string; id: string; title: string }) {
  const loaded = useLoad(`/${plural}/${id}`, readRecord)
  const changes = changesOf(useHypermedia())
  const known = useSyncExternalStore(changes.subscribe, changes.get)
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
    case 'ready': {
      const doc = latest(known, loaded.data)
      return doc === undefined ? <Gone plural={plural} title={title} /> : <Details doc={doc} path={`/${plural}/${id}`} />
    }
  }
}
