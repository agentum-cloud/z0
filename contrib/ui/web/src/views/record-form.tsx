// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The two pages with a form: a new record of a list, and the edit of one. Both are read when they are opened, so an edit begins from the record as it is.
import { Lock } from 'lucide-react'
import { type ReactNode, use, useState } from 'react'
import { toast } from 'sonner'
import { Form } from '../components/form'
import { Link } from '../components/link'
import { LostText } from '../components/lost-text'
import { Notice } from '../components/notice'
import { ProblemScreen } from '../components/problem'
import { Button } from '../components/ui/button'
import { Skeleton } from '../components/ui/skeleton'
import { t } from '../i18n'
import { cn } from '../lib/cn'
import { editOf } from '../logic/actions'
import { useHypermedia } from '../logic/client'
import { PersonContext, draftOf, typedIn } from '../logic/drafts'
import { clip, idOf, textOfName } from '../logic/fields'
import { type Loaded, useLoad } from '../logic/load'
import { nameOfRecord } from '../logic/names'
import { runnerOf } from '../logic/run'
import { useTitle } from '../logic/title'
import { PrefixContext, goBack, leave, navigate, toHref } from '../router'
import { type Doc, type FieldDoc, type Hypermedia, type Listing, isWrite } from '../sdk'

// `async`: a path the SDK refuses rejects, and the screen says the service could not be reached, instead of throwing in an effect.
const readList = async (hm: Hypermedia, path: string, signal: AbortSignal) => hm.list(path, { pages: 1, signal })
const readRecord = async (hm: Hypermedia, path: string, signal: AbortSignal) => hm.get(path, { signal })

/** The page of a form: its title, and the form in a column that is read from top to bottom. */
function Page({ title, children }: { title: string; children: ReactNode }) {
  useTitle(title)
  return (
    <article className="flex min-w-0 flex-1 flex-col gap-6">
      <h1 className="min-w-0 text-2xl font-semibold tracking-tight wrap-anywhere">
        <bdi>{title}</bdi>
      </h1>
      {children}
    </article>
  )
}

const BARS = ['w-full', 'w-1/2', 'w-2/3']

/** What was typed in the form of this page before it went away, where it has no form any more. */
function Typed({ draft, fields = [] }: { draft: string; fields?: readonly FieldDoc[] }) {
  const person = use(PersonContext)
  const [lost] = useState(() => {
    const kept = draftOf(person, draft)
    return kept === undefined ? {} : typedIn(kept)
  })
  return <LostText fields={fields} lost={lost} />
}

/** What a page of a form shows until it has its document, and why it has none. */
function Waiting({ loaded, draft }: { loaded: Exclude<Loaded<unknown>, { state: 'ready' }>; draft: string }) {
  if (loaded.state === 'failed') {
    return (
      <>
        <ProblemScreen problem={loaded.problem} again={loaded.again} />
        {/* (with no answer, or with no session, what was typed is there again once there is one) */}
        {[403, 404].includes(loaded.problem.status) && <Typed draft={draft} />}
      </>
    )
  }
  return (
    <div className="flex max-w-2xl flex-col gap-6">
      <output className="sr-only">{t('record.loading')}</output>
      <Skeleton className="h-8 w-1/3" />
      {BARS.map((width) => (
        <Skeleton key={width} className={cn('h-9', width)} />
      ))}
    </div>
  )
}

/** The person may open the page and not do what it is for: the document offers no control for it. */
function NotOffered({ title, hint, to, back, draft, fields }: { title: string; hint: string; to: string; back: string; draft: string; fields: readonly FieldDoc[] }) {
  return (
    <>
      <Notice
        icon={Lock}
        title={title}
        action={
          <Button asChild variant="outline">
            <Link to={to}>{back}</Link>
          </Button>
        }
      >
        {hint}
      </Notice>
      <Typed draft={draft} fields={fields} />
    </>
  )
}

/** A new record. `title` is what the menu calls its list, and `one` a record of it. */
export function New({ plural, title, one }: { plural: string; title: string; one: string }) {
  const draft = `/${plural}/new`
  const loaded = useLoad<Listing>(`/${plural}?limit=1`, readList) // the document of the list says what a new record takes; its rows are not asked for
  const hm = useHypermedia()
  const runner = runnerOf(hm)
  const prefix = use(PrefixContext)
  if (loaded.state !== 'ready') return <Waiting loaded={loaded} draft={draft} />
  const { fields, controls } = loaded.data
  const create = controls['create']
  if (create === undefined || !isWrite(create)) return <NotOffered draft={draft} fields={fields} title={t('form.no-new')} hint={t('form.no-new-hint')} to={`/${plural}`} back={t('record.gone-list', { plural: title })} />

  const pathOf = (doc: Doc | undefined) => {
    const id = doc === undefined ? undefined : idOf(doc)
    return toHref(prefix, id === undefined ? `/${plural}` : `/${plural}/${id}`) ?? prefix
  }
  return (
    <Page title={t('form.new', { one })}>
      <Form
        draft={draft}
        operation="create"
        fields={fields}
        control={create}
        word={t('form.create')}
        another={t('form.another')}
        away={t('action.dismiss')}
        onDone={(now, more) => {
          const name = now === undefined ? '' : textOfName(nameOfRecord(hm, fields, now))
          toast.success(t('form.created', { name: clip(name, 60) }), more ? { action: { label: t('list.open'), onClick: () => { navigate(pathOf(now)) } } } : {})
          void runner.showOnce(now, fields)
          if (!more) navigate(pathOf(now), { replace: true }) // the way back is to the list, not to the empty form
        }}
        onAway={() => {
          leave(() => {
            goBack(toHref(prefix, `/${plural}`) ?? prefix)
          })
        }}
      />
    </Page>
  )
}

const editDraft = (path: string): string => `${path}/edit`

/** The edit of a record. `title` is what the menu calls its list. */
export function Edit({ plural, id, title }: { plural: string; id: string; title: string }) {
  const loaded = useLoad(`/${plural}/${id}`, readRecord)
  if (loaded.state !== 'ready') return <Waiting loaded={loaded} draft={editDraft(`/${plural}/${id}`)} />
  return <EditOf key={id} doc={loaded.data} path={`/${plural}/${id}`} title={title} />
}

function EditOf({ doc, path, title }: { doc: Doc; path: string; title: string }) {
  const prefix = use(PrefixContext)
  const fields = doc._fields ?? []
  const called = textOfName(nameOfRecord(useHypermedia(), fields, doc))
  const control = editOf(doc)
  if (control === undefined) return <NotOffered draft={editDraft(path)} fields={fields} title={t('form.no-edit', { name: clip(called, 80) })} hint={t('form.no-edit-hint', { plural: title })} to={path} back={t('form.no-edit-back')} />
  const back = () => {
    goBack(toHref(prefix, path) ?? prefix)
  }
  return (
    <Page title={t('form.edit', { name: called })}>
      <Form
        draft={editDraft(path)}
        operation={control.method === 'PATCH' ? 'patch' : 'update'}
        name={called}
        fields={fields}
        doc={doc}
        control={control}
        again={editOf}
        word={t('form.save')}
        away={t('action.dismiss')}
        onDone={() => {
          toast.success(t('form.saved', { name: clip(called, 60) }))
          back()
        }}
        onAway={() => {
          leave(back)
        }}
      />
    </Page>
  )
}
