// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The lines of a permission as a table (logic/cells.ts): the name of each over its four cells, and what no card says behind "Advanced", which is pressed to be read. Where there is
// little room the cells stand under each other, each with the word of its column.
import { ChevronDown, SlidersHorizontal } from 'lucide-react'
import { Fragment, type ReactNode, useSyncExternalStore } from 'react'
import { t } from '../i18n'
import { cn } from '../lib/cn'
import { CELLS, type Cell, type Cells, type Tag, notesOfTag, saidOf, spelled } from '../logic/cells'
import { type Phrase, type Place, type RowWords, HEADS, headOf, plain } from '../logic/words'
import { useNamed } from './actor'
import { ICONS, Line, Notes, Sentence, TONES, calledLine, hashNow, onHash, rowId } from './sentence'
import { ChangingContext } from './rule-value'
import { Badge } from './ui/badge'
import { Popover, PopoverContent, PopoverTrigger } from './ui/popover'

/** What the parts of a table are: laid out as a grid they are it no more to some browsers, unless it is said. */
const ROLES = { table: { role: 'table' }, row: { role: 'row' }, cell: { role: 'cell' }, columnheader: { role: 'columnheader' }, rowheader: { role: 'rowheader' } } as const
/** The columns, where there is room for them. */
const GRID = '@3xl:grid-cols-[minmax(0,1.3fr)_minmax(0,0.9fr)_minmax(0,1.5fr)_minmax(0,1.5fr)]'
const CARD = 'inline-block max-w-full rounded-md border bg-background px-2 py-0.5 wrap-anywhere text-foreground'
/** What can be pressed in a line that is a button itself stands over it. */
const PRESSED = 'relative z-10 inline-flex min-h-6 max-w-full cursor-pointer items-center gap-1 rounded-md border border-dashed border-info/60 bg-info/10 px-2 py-0.5 text-left wrap-anywhere text-foreground hover:bg-info/20 focus-visible:outline-2 focus-visible:outline-ring'

/** The whole of what a few words stand for, behind them. */
function Behind({ tag, place, children }: { tag: Tag; place: Place; children: ReactNode }) {
  const names = useNamed()
  const { full = tag.says } = tag
  const said = plain(full, (id) => names(id).text)
  return (
    <Popover>
      <PopoverTrigger className={PRESSED} aria-label={`${plain(tag.says, (id) => names(id).text)}: ${said}`}>{children}</PopoverTrigger>
      {/* (it has no control, so the focus is on itself, and the keys move what is longer than the window) */}
      <PopoverContent tabIndex={0} align="start" collisionPadding={16} aria-label={plain(tag.says, (id) => names(id).text)} className="flex max-h-(--radix-popover-content-available-height) w-96 max-w-[calc(100vw-2rem)] flex-col gap-2 overflow-y-auto text-sm wrap-anywhere">
        <Line of={full} />
        <Notes of={notesOfTag(place, tag)} />
      </PopoverContent>
    </Popover>
  )
}

/** `isSpelled`: nothing is behind a press. */
function OneTag({ tag, place, isSpelled }: { tag: Tag; place: Place; isSpelled: boolean }) {
  const isBehind = tag.full !== undefined && !isSpelled
  const said: Phrase = isSpelled ? spelled(tag) : tag.says
  if (isBehind) return <Behind tag={tag} place={place}>{tag.look === 'advanced' && <SlidersHorizontal aria-hidden="true" className="size-3.5 shrink-0" />}<span className={cn('min-w-0', tag.look === 'main' && 'font-medium')}><Sentence of={tag.says} /></span></Behind>
  switch (tag.look) {
    case 'main':
      return <div className="font-medium"><Line of={said} /></div>
    case 'tag':
    case 'advanced':
      return <span className={cn(CARD, tag.look === 'advanced' && 'border-dashed')}><Sentence of={said} /></span>
    case 'small':
      return <div className="text-xs text-muted-foreground"><Line of={said} /></div>
    case 'none':
      return <span className="text-muted-foreground"><Sentence of={said} /></span>
  }
}

interface CellProps {
  cell: Cell
  cells: Cells
  place: Place
  head: 'deny' | 'yes' | 'allow'
  isSpelled?: boolean
  /** It says another thing than the other of two lines that are held against each other. */
  isOther?: boolean
}
/** One cell, with the word of its column where that does not stand over it. */
function LineCell({ cell, cells, place, head, isSpelled = false, isOther = false }: CellProps) {
  const names = useNamed()
  const Icon = ICONS[head]
  const all = saidOf(cells[cell], names)
  // (the cards go on beside each other, and what is small stands under what it is of)
  const isList = cell === 'does' || cell === 'when'
  return (
    <td {...ROLES.cell} data-cell={cell} {...(isOther ? { 'data-other': true } : {})} className={cn('grid min-w-0 grid-cols-[5.5rem_minmax(0,1fr)] gap-x-2 gap-y-1 @3xl:flex @3xl:flex-col', isOther && '-m-1 rounded-md border border-warning/60 bg-warning/10 p-1')}>
      <span className="pt-0.5 text-xs text-muted-foreground @3xl:hidden">{t(`cell.${cell}`)}</span>
      <div className={cn('flex min-w-0 wrap-anywhere', isList ? 'flex-row flex-wrap items-start gap-1' : 'flex-col items-start gap-0.5')}>
        {all.map((tag, k) => (
          <div key={tag.key} className={cn('flex max-w-full min-w-0 items-start gap-1.5', isList && tag.look === 'small' && 'basis-full')}>
            {cell === 'may' && k === 0 && <Icon aria-hidden="true" className={cn('mt-0.5 size-4 shrink-0', TONES[head])} />}
            <OneTag tag={tag} place={place} isSpelled={isSpelled} />
          </div>
        ))}
        {isOther && <span className="basis-full text-xs font-medium">{t('cell.changed')}</span>}
      </div>
    </td>
  )
}

const ROW = `grid min-w-0 grid-cols-1 gap-x-4 gap-y-2 px-4 py-3 ${GRID}`
const Heads = ({ first }: { first: string }) => (
  <thead className="hidden bg-muted/50 text-xs text-muted-foreground @3xl:block">
    <tr {...ROLES.row} className={cn('grid gap-x-4 px-4 py-2', GRID)}>
      <th {...ROLES.columnheader} scope="col" className="sr-only">{first}</th>
      {CELLS.map((cell) => <th key={cell} {...ROLES.columnheader} scope="col" className="text-left font-medium">{t(`cell.${cell}`)}</th>)}
    </tr>
  </thead>
)
const TABLE = 'block w-full min-w-0 text-sm'

/** A line of the table: its words, which have its name, and its cells. */
export interface Drawn {
  readonly row: RowWords
  readonly cells: Cells
}
/** What refuses stands first, then what waits for somebody's yes, then what allows, whatever the order in the rule is: a refusal wins wherever it stands. */
export const inOrder = <T,>(all: readonly T[], of: (one: T) => RowWords): readonly T[] => HEADS.flatMap((head) => all.filter((one) => headOf(of(one)) === head))
const headIn = (row: RowWords): 'deny' | 'yes' | 'allow' => { const head = headOf(row); return head === 'deny' || head === 'yes' ? head : 'allow' }

interface TableProps {
  label: string
  all: readonly Drawn[]
  place: Place
  /** Where lines are opened: which is, and what stands in it; without it the table is read alone. */
  opens?: { readonly key: string | undefined; readonly onToggle: (key: string) => void; readonly changed: ReadonlySet<string>; readonly body: ReactNode } | undefined
  /** What stands in the place of a line that was taken away: before this one, or behind the last. */
  gone?: { readonly before: string | undefined; readonly says: ReactNode } | undefined
}
const intoSight = (row: HTMLElement | null) => {
  row?.scrollIntoView({ block: 'center' })
}

export function LinesTable({ label, all, place, opens, gone }: TableProps) {
  const here = useSyncExternalStore(onHash, hashNow)
  const inPlace = gone === undefined ? null : <tr {...ROLES.row} className="block border-t first:border-t-0"><td {...ROLES.cell} colSpan={5} className="block px-4 py-2">{gone.says}</td></tr>
  return (
    <div className="@container min-w-0 rounded-xl border bg-card text-card-foreground">
      <table {...ROLES.table} aria-label={label} className={TABLE}>
        <Heads first={t('cell.name')} />
        <tbody className="block">
          {all.flatMap(({ row, cells }) => {
            const [id, isOpen] = [rowId(row.key), opens?.key === row.key]
            const isHere = opens === undefined && id === here
            return [
              ...(gone !== undefined && gone.before === row.key ? [<Fragment key={`gone ${row.key}`}>{inPlace}</Fragment>] : []),
              <tr key={row.key} {...ROLES.row} {...(opens === undefined ? { id, ref: isHere ? intoSight : undefined } : {})} className={cn(ROW, 'relative border-t first:border-t-0', isHere && 'bg-accent', isOpen && 'bg-accent', opens !== undefined && 'hover:bg-accent/60')}>
                <th {...ROLES.rowheader} scope="row" className="min-w-0 text-left font-semibold wrap-anywhere @3xl:col-span-full">
                  {opens === undefined ? <bdi>{calledLine(row)}</bdi> : (
                    <button type="button" data-line={row.key} aria-expanded={isOpen} className="flex w-full min-w-0 cursor-pointer items-start justify-between gap-2 text-left outline-none after:absolute after:inset-0 focus-visible:after:outline-2 focus-visible:after:-outline-offset-2 focus-visible:after:outline-ring" onClick={() => { opens.onToggle(row.key) }}>
                      <span className="min-w-0"><bdi>{calledLine(row)}</bdi>{opens.changed.has(row.key) && <Badge variant="secondary" className="ml-2">{t('rule.row-changed')}</Badge>}</span>
                      <ChevronDown aria-hidden="true" className={cn('mt-0.5 size-4 shrink-0 text-muted-foreground', isOpen && 'rotate-180')} />
                    </button>
                  )}
                </th>
                {/* (its values are changed in the line that is open, and not in a button) */}
                <ChangingContext value={undefined}>
                  {CELLS.map((cell) => <LineCell key={cell} cell={cell} cells={cells} place={place} head={headIn(row)} />)}
                </ChangingContext>
              </tr>,
              ...(opens !== undefined && isOpen ? [<tr key={`open ${row.key}`} {...ROLES.row} className="block border-t border-dashed"><td {...ROLES.cell} colSpan={5} className="block min-w-0">{opens.body}</td></tr>] : []),
            ]
          })}
          {gone !== undefined && !all.some(({ row }) => row.key === gone.before) && inPlace}
        </tbody>
      </table>
    </div>
  )
}

/** One line as it is now and as it would be, cell by cell; what says another thing is marked, by a word too. What is said of it in words stands beside (`says`). */
export function LineBeside({ label, sides, place, others }: { label: string; sides: readonly { readonly when: 'now' | 'after'; readonly row: RowWords | undefined; readonly cells: Cells | undefined; readonly none: string; readonly says: ReactNode }[]; place: Place; others: ReadonlySet<string> }) {
  return (
    <div className="@container min-w-0">
      <table {...ROLES.table} aria-label={label} className={TABLE}>
        <Heads first={t('cell.side')} />
        <tbody className="block">
          {sides.map(({ when, row, cells, none, says }) => (
            <tr key={when} {...ROLES.row} data-side={when} className={cn(ROW, 'border-l-3', when === 'now' ? 'border-warning' : 'mt-2 border-success')}>
              <th {...ROLES.rowheader} scope="row" className="text-left text-xs font-medium text-muted-foreground @3xl:col-span-full">{t(when === 'now' ? 'rule.now' : 'rule.after')}</th>
              {row === undefined || cells === undefined ? <td {...ROLES.cell} colSpan={4} className="@3xl:col-span-full">{none}</td> : CELLS.map((cell) => <LineCell key={cell} cell={cell} cells={cells} place={place} head={headIn(row)} isSpelled isOther={others.has(cell)} />)}
              {says !== null && <td {...ROLES.cell} colSpan={4} className="flex min-w-0 flex-col gap-1 wrap-anywhere @3xl:col-span-full">{says}</td>}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}
