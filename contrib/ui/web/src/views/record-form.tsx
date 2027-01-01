// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The two pages with a form: a new record of a list, and the edit of one. Both are read when they are opened, so an edit begins from the record as it is. On a
// page of the application they are a part of it (`Within`).
import { Lock } from 'lucide-react'
import { type ReactNode, use, useState } from 'react'
import { toast } from 'sonner'
import { Form } from '../components/form'
import { Heading } from '../components/heading'
import { Link } from '../components/link'
import { LostText } from '../components/lost-text'
import type { ListOf } from '../components/not-open'
import { Notice } from '../components/notice'
import { ProblemScreen } from '../components/problem'
import { Button } from '../components/ui/button'
import { Skeleton } from '../components/ui/skeleton'
import { WebKey } from '../components/web-key'
import { t } from '../i18n'
import { cn } from '../lib/cn'
import { editOf } from '../logic/actions'
import { useHypermedia } from '../logic/client'
import { PersonContext, draftOf, typedIn } from '../logic/drafts'
import { FactsContext } from '../logic/facts'
import { clip, idOf, textOfName } from '../logic/fields'
import { type Loaded, useLoad } from '../logic/load'
import { isKeyList, nameOfRecord, saidOf } from '../logic/names'
import { runnerOf } from '../logic/run'
import { useTitle } from '../logic/title'
import { PrefixContext, goBack, leave, navigate, toHref } from '../router'
import { type Doc, type FieldDoc, type Hypermedia, type Listing, isWrite } from '../sdk'

// `async`: a path the SDK refuses rejects, and the screen says the service could not be reached, instead of throwing in an effect.
const readList = async (hm: Hypermedia, path: string, signal: AbortSignal) => hm.list(path, { pages: 1, signal })
const readRecord = async (hm: Hypermedia, path: string, signal: AbortSignal) => hm.get(path, { signal })

/** The page of the application a form stands on, and what it does when the form was sent or put away; without `onDone` the person is led to the record, and without `onAway` back to where they came from. */
export interface Within {
  /** The path of the page: what was typed there is of no other form of the same record. */
  readonly at: string
  /** The record as it is now, when the answer said it. */
  readonly onDone?: ((now: Doc | undefined) => void) | undefined
  readonly onAway?: (() => void) | undefined
}

/** The page of a form: its title, and the form in a column that is read from top to bottom. */
function Page({ title, within, children }: { title: string; within: Within | undefined; children: ReactNode }) {
  useTitle(title)
  return (
    <article className="flex min-w-0 flex-1 flex-col gap-6">
      <Heading title={title} level={levelOf(within)} />
      {children}
    </article>
  )
}

/** A form on a page of the application has the title of the page over it. */
const levelOf = (within: Within | undefined): 1 | 2 => (within === undefined ? 1 : 2)
const draftName = (within: Within | undefined, form: string): string => (within === undefined ? form : `${within.at}:${form}`)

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
function Waiting({ loaded, draft, level, list }: { loaded: Exclude<Loaded<unknown>, { state: 'ready' }>; draft: string; level: 1 | 2; list: ListOf }) {
  if (loaded.state === 'failed') {
    return (
      <>
        <ProblemScreen problem={loaded.problem} again={loaded.again} level={level} list={list} />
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
function NotOffered({ title, hint, to, back, draft, fields, level }: { title: string; hint: ReactNode; to: string; back: string; draft: string; fields: readonly FieldDoc[]; level: 1 | 2 }) {
  return (
    <>
      <Notice
        icon={Lock}
        title={title}
        level={level}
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

export function KeyHelp() {
  const { server } = use(FactsContext)
  if (!isKeyList(useHypermedia(), '/api_keys')) return null
  if (server?.webKeys === true) return <WebKey resource={server.resource} />
  return (
    <span className="text-sm text-muted-foreground">
      {t('key.help')}{' '}
      <a href={`${use(FactsContext).docs}identity.md#making-a-key`} target="_blank" rel="noreferrer" className="underline underline-offset-4 hover:text-primary">
        {t('key.guide')}
      </a>
    </span>
  )
}

export interface NewProps {
  /** What the menu calls its list. */
  readonly title: string
  readonly plural: string
  /** What a record of it is called. */
  readonly one: string
  readonly within?: Within
  /** What stands in a field at first, beside what the application proposes. */
  readonly begins?: Readonly<Record<string, string>>
  /** The fields that this page does not ask for: a new record can have nothing there. */
  readonly without?: readonly string[]
}

/** A new record. */
export function New({ plural, title, one, within, begins, without = [] }: NewProps) {
  const draft = draftName(within, `/${plural}/new`)
  const [round, setRound] = useState(0)
  const loaded = useLoad<Listing>(`/${plural}?limit=1`, readList) // the document of the list says what a new record takes; its rows are not asked for
  const hm = useHypermedia()
  const runner = runnerOf(hm)
  const prefix = use(PrefixContext)
  if (loaded.state !== 'ready') return <Waiting loaded={loaded} draft={draft} level={levelOf(within)} list={{ path: `/${plural}`, title }} />
  const { controls } = loaded.data
  const fields = loaded.data.fields.filter(({ name }) => !without.includes(name))
  /** What the application calls the making of one. */
  const words = saidOf(hm).get(`/${plural}`)?.create
  const create = controls['create']
  if (isKeyList(hm, `/${plural}`) && use(FactsContext).server?.webKeys === true) {
    return <section className="grid justify-items-start gap-4"><h1 className="text-xl font-semibold">{title}</h1><KeyHelp /></section>
  }
  if (create === undefined || !isWrite(create)) return <NotOffered level={levelOf(within)} draft={draft} fields={fields} title={t('form.no-new')} hint={isKeyList(hm, `/${plural}`) ? <KeyHelp /> : t('form.no-new-hint')} to={`/${plural}`} back={t('record.gone-list', { plural: title })} />

  const pathOf = (doc: Doc | undefined) => {
    const id = doc === undefined ? undefined : idOf(doc)
    return toHref(prefix, id === undefined ? `/${plural}` : `/${plural}/${id}`) ?? prefix
  }
  return (
    <Page title={t('form.new', { one })} within={within}>
      <Form
        key={round}
        draft={draft}
        operation="create"
        fields={fields}
        groups={saidOf(hm).get(`/${plural}`)?.groups}
        begins={begins ?? saidOf(hm).get(`/${plural}`)?.begins}
        control={create}
        word={words?.button ?? t('form.create')}
        {...(within === undefined ? { another: t('form.another') } : {})}
        away={t('action.dismiss')}
        onDone={(now, more) => {
          const name = now === undefined ? '' : textOfName(nameOfRecord(hm, fields, now))
          toast.success(words === undefined ? t('form.created', { name: clip(name, 60) }) : words.done.replaceAll('{name}', () => clip(name, 60)), more ? { action: { label: t('list.open'), onClick: () => { navigate(pathOf(now)) } } } : {})
          void runner.showOnce(now, fields)
          if (within?.onDone !== undefined) {
            setRound((n) => n + 1) // the page stays, and its form begins anew
            within.onDone(now)
          } else if (!more) navigate(pathOf(now), { replace: within === undefined }) // the way back is to the list, or to the page the form stood on, not to the empty form
        }}
        onAway={() => {
          leave(
            within?.onAway ??
              (() => {
                goBack(toHref(prefix, `/${plural}`) ?? prefix)
              }),
          )
        }}
      />
    </Page>
  )
}

/** The edit of a record. `title` is what the menu calls its list. */
export function Edit({ plural, id, title, within }: { plural: string; id: string; title: string; within?: Within }) {
  const path = `/${plural}/${id}`
  const draft = draftName(within, `${path}/edit`)
  const loaded = useLoad(path, readRecord)
  /** The form that was begun anew on a page that stays, and the record it began from: what the answer to the one before said. */
  const [anew, setAnew] = useState<{ readonly round: number; readonly doc: Doc | undefined }>({ round: 0, doc: undefined })
  if (loaded.state !== 'ready') return <Waiting loaded={loaded} draft={draft} level={levelOf(within)} list={{ path: `/${plural}`, title }} />
  // A form is of the record it began with, whatever is done to the record beside it: the form alone goes on to a newer one, with what was typed (`rebase`). Were
  // the newest given here, a record that offers no edit any more would take the form away, and what was typed with it.
  const { round, doc = loaded.data } = anew
  return <EditOf key={`${id} ${String(round)}`} doc={doc} path={path} draft={draft} title={title} within={within} onAnew={(now) => { setAnew({ round: round + 1, doc: now ?? doc }) }} />
}

interface EditOfProps {
  doc: Doc
  path: string
  draft: string
  title: string
  within: Within | undefined
  onAnew: (now: Doc | undefined) => void
}

function EditOf({ doc, path, draft, title, within, onAnew }: EditOfProps) {
  const prefix = use(PrefixContext)
  const fields = doc._fields ?? []
  const hm = useHypermedia()
  const called = textOfName(nameOfRecord(hm, fields, doc))
  const control = editOf(doc)
  if (control === undefined) return <NotOffered level={levelOf(within)} draft={draft} fields={fields} title={t('form.no-edit', { name: clip(called, 80) })} hint={t('form.no-edit-hint', { plural: title })} to={path} back={t('form.no-edit-back')} />
  const back = () => {
    goBack(toHref(prefix, path) ?? prefix)
  }
  return (
    <Page title={t('form.edit', { name: called })} within={within}>
      <Form
        draft={draft}
        operation={control.method === 'PATCH' ? 'patch' : 'update'}
        name={called}
        fields={fields}
        groups={saidOf(hm).get(path.slice(0, path.lastIndexOf('/')))?.groups}
        doc={doc}
        control={control}
        again={editOf}
        word={t('form.save')}
        away={t('action.dismiss')}
        onDone={(now) => {
          toast.success(t('form.saved', { name: clip(called, 60) }))
          if (within === undefined) back()
          else if (within.onDone === undefined) navigate(toHref(prefix, path) ?? prefix)
          else {
            onAnew(now)
            within.onDone(now)
          }
        }}
        onAway={() => {
          leave(within?.onAway ?? back)
        }}
      />
    </Page>
  )
}
