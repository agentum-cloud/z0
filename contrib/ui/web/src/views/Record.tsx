// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { ChevronRight, FileQuestion, Pencil, Trash2 } from 'lucide-react'
import { type ReactNode, use, useMemo, useSyncExternalStore } from 'react'
import { IdentitySummary } from '../components/identity-summary'
import { RecordActions } from '../components/actions'
import { FieldValue } from '../components/field-value'
import { Link } from '../components/link'
import { Notice } from '../components/notice'
import { ProblemScreen } from '../components/problem'
import { KeptSteps } from '../components/refused'
import { RelatedLinks } from '../components/related-links'
import { Trail } from '../components/trail'
import { TryOnRecord } from '../components/try-it'
import { Alert, AlertDescription, AlertTitle } from '../components/ui/alert'
import { Button } from '../components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '../components/ui/card'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '../components/ui/collapsible'
import { Skeleton } from '../components/ui/skeleton'
import { RecordWaits } from '../components/waits'
import { t } from '../i18n'
import { cn } from '../lib/cn'
import { useIsMobile } from '../lib/use-mobile'
import { actionsOf, editOf, isDeleted } from '../logic/actions'
import { MeContext } from '../logic/actors'
import { changesOf, latest } from '../logic/changes'
import { useHypermedia } from '../logic/client'
import { type Entry, fieldLabel, isJSON, recordSections, sectionsOf, textOf, textOfName } from '../logic/fields'
import { useLoad } from '../logic/load'
import { type Labels, deletedKey, nameOfRecord, saidOf } from '../logic/names'
import { useRefLabels } from '../logic/refs'
import { relatedOf } from '../logic/related'
import { RULES } from '../logic/rule-read'
import { useTitle } from '../logic/title'
import type { Doc, FieldDoc, Hypermedia } from '../sdk'

export const NO_FIELDS: readonly FieldDoc[] = []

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

interface FactsProps {
  title: string
  entries: readonly Entry[]
  doc: Doc
  labels: Labels
}

export function Facts({ title, ...facts }: FactsProps) {
  if (facts.entries.length === 0) return null
  return (
    <Part title={title}>
      <Entries {...facts} />
    </Part>
  )
}

const Entries = ({ entries, doc, labels }: Omit<FactsProps, 'title'>) => (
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
)

/** What the service stamps on every record, which few people ask for: closed until somebody does. */
function Stamps({ title, ...facts }: FactsProps) {
  return (
    <Card>
      <Collapsible className="flex flex-col gap-6">
        <CardHeader>
          <CardTitle>
            <h2>
              <CollapsibleTrigger className="group/stamps -my-2 flex w-full items-center gap-2 rounded-sm py-2 text-left outline-none focus-visible:ring-2 focus-visible:ring-ring">
                {title}
                <ChevronRight aria-hidden="true" className="ml-auto size-4 text-muted-foreground transition-transform group-data-[state=open]/stamps:rotate-90" />
              </CollapsibleTrigger>
            </h2>
          </CardTitle>
        </CardHeader>
        <CollapsibleContent>
          <CardContent>
            <Entries {...facts} />
          </CardContent>
        </CollapsibleContent>
      </Collapsible>
    </Card>
  )
}

function Details({ doc, path, level }: { doc: Doc; path: string; level: 1 | 2 }) {
  const Tag = level === 1 ? 'h1' : 'h2'
  const fields = doc._fields ?? NO_FIELDS
  const docs = useMemo(() => [doc], [doc])
  const labels = useRefLabels(fields, docs)
  const { key, system } = recordSections(fields, doc)
  const hm = useHypermedia()
  const name = nameOfRecord(hm, fields, doc)
  const ended = deletedKey(hm, doc, path)
  const details = ended === undefined ? key : key.filter(({ field }) => field.name !== 'status')
  useTitle(textOfName(name))
  const phone = useIsMobile()
  const target = { doc, fields }
  return (
    // (it has the focus when the button of an action went with the action)
    <article data-home tabIndex={-1} className="flex min-w-0 flex-1 flex-col gap-4 outline-none">
      <div className="flex min-h-9 flex-wrap items-start justify-between gap-x-6 gap-y-3">
        <Tag className={cn('min-w-0 font-semibold tracking-tight wrap-anywhere', level === 1 ? 'text-2xl' : 'text-lg')}>
          <bdi>{name.text}</bdi>
          {name.short !== undefined && <code className={cn('ml-2 font-mono text-muted-foreground', level === 1 ? 'text-lg' : 'text-base')}> {name.short}</code>}
        </Tag>
        <div className="flex items-center gap-2">
          {editOf(doc) !== undefined && (
            <Button asChild variant="outline">
              <Link to={`${path}/edit`}>
                <Pencil aria-hidden="true" />
                {t('action.edit')}
              </Link>
            </Button>
          )}
          {!isDeleted(doc) && level === 1 && <TryAs doc={doc} path={path} />}
          {!phone && <RecordActions target={target} bar={false} />}
        </div>
      </div>
      {isDeleted(doc) && (
        <Alert role="note">
          <Trash2 aria-hidden="true" />
          <AlertTitle>{t('record.deleted')}</AlertTitle>
          <AlertDescription>{ended !== undefined ? t(`key.${ended}-hint`) : t(actionsOf(doc).some((action) => action.name === 'restore') ? 'record.deleted-restore' : 'record.deleted-hint')}</AlertDescription>
        </Alert>
      )}
      {!isDeleted(doc) && <IdentitySummary doc={doc} path={path} />}
      <RecordWaits target={target} />
      <KeptSteps doc={doc} />
      {sectionsOf(saidOf(hm).get(path.slice(0, path.lastIndexOf('/')))?.groups ?? [], details, ({ field }) => field.name).map(({ label, items }) => (
        <Facts key={items[0]?.field.name} title={label ?? t('record.key')} entries={items} doc={doc} labels={labels} />
      ))}
      {relatedOf(doc).length > 0 && (
        <Part title={t('record.related')}>
          <RelatedLinks doc={doc} />
        </Part>
      )}
      <Trail path={path} doc={doc} fields={fields} />
      <Stamps title={t('record.system')} entries={system} doc={doc} labels={labels} />
      {phone && <RecordActions target={target} bar />}
    </article>
  )
}

/** The way to try the rule on this record as somebody else, for whoever may read the rules. */
const TryAs = ({ path, doc }: { path: string; doc: Doc }) => (use(MeContext).lists.has(RULES) ? <TryOnRecord list={path.slice(0, path.lastIndexOf('/'))} id={textOf(doc, 'id')} /> : null)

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
 * has no row. It is drawn as it was read, or as the answer of an action has said it since. `title` is what the menu calls its list; `level` is that of its name,
 * 2 on a page that has a title of its own.
 */
export function Record({ plural, id, title, level = 1 }: { plural: string; id: string; title: string; level?: 1 | 2 }) {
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
      return <ProblemScreen problem={loaded.problem} again={loaded.again} level={level} list={{ path: `/${plural}`, title }} />
    case 'ready': {
      const doc = latest(known, loaded.data)
      return doc === undefined ? <Gone plural={plural} title={title} /> : <Details doc={doc} path={`/${plural}/${id}`} level={level} />
    }
  }
}
