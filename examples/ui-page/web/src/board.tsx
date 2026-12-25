import { Button, Heading, type Item, Link, Notice, ProblemScreen, RecordActions, RecordValue, Skeleton, useList } from '@agentum-cloud/z0-ui'
import type { ReactNode } from 'react'

/** What the board reads of a repair. A field this person may not see is not there, so each may be missing. */
interface Repair {
  status?: string
  bike?: string
  customer?: string
  due_on?: string
}

const COLUMNS = [
  { status: 'waiting', title: 'Waiting', empty: 'No bike is waiting.' },
  { status: 'in_progress', title: 'In progress', empty: 'Nobody is at work on one.' },
  { status: 'ready', title: 'Ready to collect', empty: 'None is ready yet.' },
]
const MOST = 100
const REPAIRS = `/repairs?status_in=${COLUMNS.map(({ status }) => status).join(',')}&sort=due_on&limit=${String(MOST)}`

/** The repairs in the shop, a column for each status. A card is moved by the actions its record offers to this person, and by nothing else. */
export function Board() {
  const repairs = useList<Repair>(REPAIRS)
  if (repairs.state === 'failed') return <ProblemScreen problem={repairs.problem} again={repairs.again} />
  const data = repairs.state === 'ready' ? repairs.data : undefined
  // what was handed over a moment ago is still among them, as what it is now
  const here = data?.items.filter(({ doc }) => COLUMNS.some(({ status }) => status === doc.status))
  return (
    <>
      <Heading title="Board">
        {data?.create === true && (
          <Button asChild size="sm">
            <Link to="/repairs/new">New repair</Link>
          </Button>
        )}
      </Heading>
      {here?.length === 0 ? (
        <Notice title="No bike is in the shop" level={2}>
          A repair is here from the day it is taken in until the bike is handed over.
        </Notice>
      ) : (
        <div className="grid items-start gap-4 md:grid-cols-3">
          {COLUMNS.map(({ status, title, empty }) => {
            const items = here?.filter(({ doc }) => doc.status === status)
            return (
              <Column key={status} title={title} count={items?.length}>
                {items === undefined ? <Waiting /> : items.length === 0 ? <p className="px-1 py-2 text-sm text-muted-foreground">{empty}</p> : <Cards title={title} items={items} />}
              </Column>
            )
          })}
        </div>
      )}
      {data?.more === true && (
        <p className="text-sm text-muted-foreground">
          These are the {MOST} promised first.{' '}
          <Link to="/repairs" className="underline underline-offset-4 hover:text-foreground">
            All repairs
          </Link>
        </p>
      )}
    </>
  )
}

function Column({ title, count, children }: { title: string; count: number | undefined; children: ReactNode }) {
  return (
    <section aria-label={title} className="flex min-w-0 flex-col gap-3 rounded-xl bg-muted p-3">
      <h2 className="flex items-center justify-between px-1 text-sm font-semibold">
        {title}
        {count !== undefined && <span className="font-normal text-muted-foreground tabular-nums">{count}</span>}
      </h2>
      {children}
    </section>
  )
}

function Waiting() {
  return (
    <>
      <output className="sr-only">Loading</output>
      <Skeleton className="h-32 rounded-lg bg-card" />
      <Skeleton className="h-32 rounded-lg bg-card" />
    </>
  )
}

function Cards({ title, items }: { title: string; items: readonly Item<Repair>[] }) {
  return (
    <ul aria-label={title} className="flex flex-col gap-3">
      {items.map((item) => (
        <li key={item.key} className="flex flex-col gap-3 rounded-lg border bg-card p-3 text-sm shadow-xs">
          <div className="flex flex-col gap-1">
            <div className="flex flex-wrap items-baseline justify-between gap-x-3">
              <Link to={item.path} className="py-0.5 font-medium wrap-anywhere hover:underline">
                {item.name}
              </Link>
              <Promised item={item} />
            </div>
            <p className="wrap-anywhere">{item.doc.bike}</p>
            <p className="wrap-anywhere text-muted-foreground">{item.doc.customer}</p>
          </div>
          <RecordActions item={item} card />
        </li>
      ))}
    </ul>
  )
}

/** The day a repair was promised for, and that it has passed. */
function Promised({ item }: { item: Item<Repair> }) {
  const { due_on: due, status } = item.doc
  const today = new Date().toLocaleDateString('en-CA') // as the API writes a day: 2026-12-28
  const late = due !== undefined && due < today && status !== 'ready'
  return (
    <span className={late ? 'font-medium text-destructive' : 'text-muted-foreground'}>
      {late && 'Late: '}
      <RecordValue item={item} field="due_on" />
    </span>
  )
}
