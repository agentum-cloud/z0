// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The line of a rule that is open where the rule is changed, under its row in the table: what it is called, and each of its cells with what there is to choose for it: for whom
// (rule-who.tsx), whether they may (rule-yes.tsx), what, and when (rule-when.tsx). What is chosen is put in the table at its place (logic/cells.ts); nothing is kept here.
import { Check, Copy, Pencil, Trash2 } from 'lucide-react'
import { useId, useMemo, useState } from 'react'
import { Several } from '../components/choices'
import { Button } from '../components/ui/button'
import { Input } from '../components/ui/input'
import { t } from '../i18n'
import { cn } from '../lib/cn'
import { calledAction, calledChoice, capital, choicesIn, piecesOf, withDoes } from '../logic/cells'
import { calledName, namesRead } from '../logic/condition'
import { textOfValue } from '../logic/exact'
import { textOf } from '../logic/fields'
import { isOfFlow, isRefused } from '../logic/questions'
import type { Warning } from '../logic/rule'
import { leftBehind, madeWith, unseenIn, withoutLines } from '../logic/rule-also'
import { copyLine, isTooDeep, isUnsaid, literalAt, mayNest, partsOfLine, rowAt, spotsOf, stillSaid, waitsIn, withFields } from '../logic/rule-edit'
import { type Place, type RowWords, fieldWord, inputsIn, inputsOf, isNeutral, placeIn, placesOf, quotedNames, rowsIn } from '../logic/words'
import { Idle } from './rule'
import { Advanced, type Changes, LetThemSee, Makes, Missing, Opens, Part, type PartProps, Small } from './rule-parts'
import { MayPart } from './rule-may'
import { WhenPart } from './rule-when'
import { WhoPart, useIsFlow } from './rule-who'

interface ChosenProps {
  row: RowWords
  table: unknown
  /** The table it began with. */
  base: unknown
  /** Another title. */
  onTitle: (at: string, value: unknown) => void
  /** What the check found: that the line opens nothing. */
  idle: Warning | undefined
  changes: Changes
}

const MOST_OF_A_TITLE = 120

/** Whether the line with this key allows, refuses, or waits for a yes. */
const mayOf = (table: unknown, key: string): unknown => { const i = rowsIn(table).findIndex((one) => one['key'] === key); return waitsIn(table, i) ? 'yes' : literalAt(table, `${rowAt(i)}/then/effect`) }

/** What a line is called, which whoever is refused reads; and that it still says what the line said before. `earlier`: the tables there were, the last first. */
export function TitleOf({ row, table, base, earlier = [], onTitle }: Omit<ChosenProps, 'idle' | 'changes'> & { earlier?: readonly unknown[] }) {
  const id = useId()
  const i = rowsIn(table).findIndex((one) => one['key'] === row.key)
  const title = textOf(rowsIn(table)[i] ?? {}, 'title')
  // (what it read in the words of its sentence is what its name may still say)
  const old = stillSaid(title === '' ? row.name : title, spotsOf(row), base, table)
  // (the first table in which it was called so)
  const named = title === '' ? undefined : earlier.findLast((of) => rowsIn(of).some((one) => one['key'] === row.key && one['title'] === title))
  const isTurned = named !== undefined && mayOf(named, row.key) !== mayOf(table, row.key)
  const about = [row.effect === 'deny' ? t('edit.title-refused') : '', old === undefined ? '' : t('edit.title-old', { value: old }), isTurned ? t('edit.title-turned') : '', title === '' && isNeutral(row.key) ? t('edit.title-none') : ''].filter((one) => one !== '')
  const isTooLong = Array.from(title).length > MOST_OF_A_TITLE
  const say = (next: string) => {
    onTitle(`${rowAt(i)}/title`, next === '' ? undefined : next)
  }
  return (
    <div className="flex flex-col gap-1">
      <label htmlFor={id} className="font-medium">
        {t('edit.line-title')}
      </label>
      <Input id={id} value={title} placeholder={row.name} autoComplete="off" className="bg-background" aria-invalid={isTooLong} aria-describedby={about.length > 0 || isTooLong ? `${id}-about` : undefined} onChange={(event) => { say(event.currentTarget.value) }} onBlur={() => { if (title !== title.trim()) say(title.trim()) }} />
      {(about.length > 0 || isTooLong) && (
        <p id={`${id}-about`} className={cn('text-xs', isTooLong ? 'text-destructive' : 'text-muted-foreground')}>
          {isTooLong ? t('check.at-most', { max: MOST_OF_A_TITLE }) : about.join(' ')}
        </p>
      )}
    </div>
  )
}

/** A line as it is written, with the inputs it reads. */
export function Exact({ row, table }: Pick<ChosenProps, 'row' | 'table'>) {
  const is = rowsIn(table).find((one) => one['key'] === row.key) ?? {}
  const inputs = inputsIn(table)
  return (
    <Opens label={t('edit.exactly')}>
      <p className="flex flex-col gap-2 rounded-md bg-muted p-3 font-mono text-xs wrap-anywhere">
        {[is, ...inputsOf(inputs, is).map((name) => ({ name, value: inputs.get(name) }))].map((one) => (
          <bdi key={textOf(one, 'key') + textOf(one, 'name')}>{textOfValue(one)}</bdi>
        ))}
      </p>
    </Opens>
  )
}

/** What it is called, its cells, and the text of all of it. */
export function Chosen({ row, table, base, onTitle, idle, changes }: ChosenProps) {
  const { resource, terms, onDone } = changes
  const i = rowsIn(table).findIndex((one) => one['key'] === row.key)
  const place = useMemo(() => placeIn(table, resource, terms, placesOf(table)), [table, resource, terms])
  const isFlowId = useIsFlow()
  const isFlow = isOfFlow(table, i, isFlowId)
  const props = { changes, table, i, line: row.key, place }
  return (
    <div className="flex min-w-0 flex-col gap-4 px-4 py-4 text-sm">
      {idle !== undefined && <Idle all={[idle]} table={table} />}
      <TitleOf row={row} table={table} base={base} earlier={changes.earlier} onTitle={onTitle} />
      <WhoPart {...props} />
      <MayPart {...props} isFlow={isFlow} />
      <DoesPart {...props} isFlow={isFlow} />
      <Fields {...props} />
      <WhenPart {...props} isFlow={isFlow} />
      <Foot {...props} name={row.title ?? row.name} onDone={() => { onDone(row.key) }} />
      <Exact row={row} table={table} />
    </div>
  )
}
type LineProps = PartProps & { line: string }

/** That whoever may take a step has to see the record of it: the line that was made for that and says what this one said before, with the press that changes it in the same way; else that none is found, with the press that makes one. */
function Sight({ isFlow, place, ...props }: LineProps & { isFlow: boolean; place: Place }) {
  const { changes: { terms, resource, actions, earlier, nameOf, onTable }, table, i } = props
  if (isUnsaid(literalAt(table, `${rowAt(i)}/when`))) return null
  const left = leftBehind(table, i, earlier)
  if (left !== undefined) return <Missing says={t('line.left-behind', { name: nameOf(left.key) })}><Makes icon={Pencil} onPress={() => { onTable(left.table) }}>{t('line.change-too')}</Makes></Missing>
  const finds = unseenIn(table, i, actions, isFlow)
  return finds === undefined ? null : <LetThemSee {...props} place={place} says={t(`line.unseen-${finds}`, { one: terms.oneOf(resource) })} />
}

function DoesPart({ isFlow, place, ...props }: LineProps & { isFlow: boolean; place: Place }) {
  const { changes, table, i, line } = props
  const { actions, names, page, onLine } = changes
  const id = useId()
  const { acts, elsewhere, conditions } = partsOfLine(table, i)
  const pieces = piecesOf(table, i).filter(({ cell }) => cell === 'does')
  const advanced = pieces.filter(({ is }) => is === 'advanced')
  if (actions.length === 0) return null
  const isBelow = acts === undefined && advanced.length > 0
  const chosen = acts?.names ?? []
  const except = pieces.some(({ is }) => is === 'except')
  const steps = page.ruled.steps.map(({ name }) => name)
  const all = [...steps.filter((name) => actions.includes(name)), ...inOrder(actions.filter((name) => !steps.includes(name))), ...chosen.filter((name) => !actions.includes(name))]
  // (a name that one of the conditions reads may be one that the lines of an action cannot read)
  const read = namesRead(conditions.map((at) => literalAt(table, at)), names ?? [])
  const cannot = (name: string) => read.find((one) => isRefused(one, name))
  const kept = [...new Map(all.flatMap((name) => { const one = cannot(name); return one === undefined ? [] : [[one.field, one] as const] })).values()]
  // (two that are one choice stand apart where the line has one of them, which is then not made to be both, and where it can have but one)
  const offered = choicesIn(all).flatMap((both) => {
    const mine = both.filter((name) => chosen.includes(name))
    const free = both.filter((name) => cannot(name) === undefined)
    return mine.length === both.length || both.length === 1 ? [both] : free.length === 1 ? both.map((name) => [name]) : [both, ...mine.map((name) => [name])]
  })
  const any = withDoes(table, i, undefined)
  const mayAny = kept.length === 0 && mayNest(table, any, i)
  const some = (these: readonly string[]) => withDoes(table, i, these)
  const maySome = acts !== undefined || mayNest(table, some([actions[0] ?? '']), i)
  return (
    <Part title={t('cell.does')}>
      {isBelow ? <p>{t('line.actions-below')}</p> : (
        <Several
          label={t('cell.does')}
          chosen={acts !== undefined ? choicesIn(chosen).map((both) => both.join(' ')) : except ? [] : [ANY]}
          choices={[
            ...offered.map((both) => ({ value: both.join(' '), label: calledChoice(both), why: both.some((name) => cannot(name) !== undefined && !chosen.includes(name)) ? `${id}-cannot` : !maySome ? `${id}-deep` : undefined })),
            { value: ANY, label: t('line.anything'), why: !mayAny && (acts !== undefined || except) ? `${id}-cannot` : undefined },
          ]}
          onPick={(value, on) => {
            if (value === ANY) onLine(any, line, isFlow)
            else { const mine = value.split(' '); onLine(some([...chosen.filter((name) => on || !mine.includes(name)), ...mine.filter((name) => on && !chosen.includes(name))]), line, isFlow) }
          }}
        />
      )}
      {except && <Small>{t('line.except')}</Small>}
      {acts?.names.length === 0 && <p>{t('line.choose-actions')}</p>}
      {acts === undefined && !isBelow && !except && <Small>{t(steps.length === 0 ? 'line.anything-what' : 'line.anything-steps', { steps: steps.map(calledAction).join(', ') })}</Small>}
      {kept.length > 0 && <Small id={`${id}-cannot`}>{t('line.cannot-read', { names: kept.map((one) => `“${calledName(place, one)}”`).join(', ') })}</Small>}
      {!maySome && <Small id={`${id}-deep`}>{t('line.deep')}</Small>}
      {acts !== undefined && elsewhere && <Small>{t('line.actions-too')}</Small>}
      <Advanced changes={changes} table={table} line={line} pieces={advanced} place={place} />
      {waitsIn(table, i) && chosen.some((name) => name !== 'delete' && !steps.includes(name)) && <p>{t('line.yes-alone')}</p>}
      <Sight {...props} place={place} isFlow={isFlow} />
    </Part>
  )
}
/** The operations that every resource has, in the order in which a person thinks of them. */
const OPERATIONS = ['get', 'list', 'create', 'patch', 'update', 'delete', 'restore', 'erase']
const placeOf = (name: string): number => (OPERATIONS.indexOf(name) + OPERATIONS.length + 1) % (OPERATIONS.length + 1)
const inOrder = (names: readonly string[]): readonly string[] => names.toSorted((a, b) => placeOf(a) - placeOf(b))
/** (no action has this name: theirs have no space) */
const ANY = 'any thing'

const NO_FIELDS: readonly string[] = []
/** The most fields that a line may list. */
const MOST_FIELDS = 64

function Fields({ changes: { page, names, onTable }, table, i }: PartProps) {
  const id = useId()
  // (a line of a resource whose records nobody may read has none to give)
  const every = names?.some(({ from }) => from === 'record') === true ? page.ruled.fields : NO_FIELDS
  const given = literalAt(table, `${rowAt(i)}/then/fields`)
  const isListed = Array.isArray(given)
  if (literalAt(table, `${rowAt(i)}/then/effect`) !== 'allow' || every.length === 0 || (given !== undefined && !isListed)) return null
  const chosen = isListed ? given.map(String) : []
  const listed = withFields(table, i, every)
  const why = isListed ? undefined : every.length > MOST_FIELDS ? 'line.fields-many' : mayNest(table, listed, i) ? undefined : 'line.fields-deep'
  const all = [...every, ...chosen.filter((name) => !every.includes(name))]
  return (
    <Part title={t('line.fields')}>
      <Several
        label={t('line.fields')}
        chosen={[isListed ? 'some' : 'every']}
        choices={[{ value: 'every', label: t('line.fields-every') }, { value: 'some', label: t('line.fields-some'), why: why === undefined ? undefined : `${id}-why` }]}
        onPick={(value, on) => { if (on) onTable(value === 'every' ? withFields(table, i, undefined) : listed) }}
      />
      {why !== undefined && <Small id={`${id}-why`}>{t(why, { max: MOST_FIELDS })}</Small>}
      {isListed && (
        <>
          <Several
            label={t('line.fields-some')}
            chosen={chosen}
            choices={all.map((name) => ({ value: name, label: capital(fieldWord(page.fields, name)), why: chosen.length === 1 && chosen[0] === name ? `${id}-last` : undefined }))}
            onPick={(name, on) => { onTable(withFields(table, i, on ? all.filter((one) => one === name || chosen.includes(one)) : chosen.filter((one) => one !== name))) }}
          />
          <Small>{t(all.length > chosen.length ? 'line.fields-what' : 'line.fields-all')}</Small>
          {chosen.length === 1 && <Small id={`${id}-last`}>{t('line.last-field')}</Small>}
        </>
      )}
    </Part>
  )
}

/** What is done with the whole line: it is put away, copied, or taken away, with what was made with it where somebody says so. */
function Foot({ changes: { onMore, onTake, nameOf }, table, i, line, name, onDone }: LineProps & { name: string; onDone: () => void }) {
  const made = madeWith(table, i)
  const id = useId()
  const [asking, setAsking] = useState(false)
  const isDeep = isTooDeep(table, i)
  const isOpen = isUnsaid(literalAt(table, `${rowAt(i)}/when`))
  return (
    <div className="flex min-w-0 flex-wrap items-center gap-2 border-t pt-4">
      <Button type="button" size="sm" onClick={onDone}>
        <Check aria-hidden="true" />
        {t('box.close')}
      </Button>
      {!isDeep && !isOpen && (
        <Button
          type="button"
          variant="outline"
          size="sm"
          onClick={() => {
            const copied = t('line.copied', { name })
            const more = Array.from(copied).length - MOST_OF_A_TITLE
            const copy = copyLine(table, i, more > 0 ? t('line.copied', { name: `${Array.from(name).slice(0, -more - 1).join('')}…` }) : copied)
            onMore(copy.table, copy.key)
          }}
        >
          <Copy aria-hidden="true" />
          {t('line.copy')}
        </Button>
      )}
      <Button type="button" variant="outline" size="sm" aria-expanded={made.length === 0 ? undefined : asking} onClick={(event) => { if (event.detail < 2) { if (made.length > 0) setAsking(!asking); else onTake(withoutLines(table, [line]), line, name) } }}>
        <Trash2 aria-hidden="true" />
        {t('line.take')}
      </Button>
      {asking && made.length > 0 && (
        <fieldset aria-label={t('line.take')} aria-describedby={id} className="flex w-full min-w-0 flex-col items-start gap-2 rounded-md border border-warning/50 bg-warning/10 px-3 py-2 wrap-anywhere">
          <p id={id} role="alert">{t(waitsIn(table, i) ? 'line.take-held' : 'line.take-sight', { count: made.length, names: quotedNames(made.map(nameOf)) })}</p>
          <div className="flex flex-wrap gap-2">
            <Button type="button" variant="outline" size="sm" className="bg-background" onClick={(event) => { if (event.detail < 2) onTake(withoutLines(table, [line, ...made]), line, name) }}>{t('line.take-all', { count: made.length + 1 })}</Button>
            <Button type="button" variant="outline" size="sm" className="bg-background" onClick={(event) => { if (event.detail < 2) onTake(withoutLines(table, [line]), line, name) }}>{t('line.take-alone')}</Button>
            <Button type="button" variant="ghost" size="sm" onClick={() => { setAsking(false) }}>{t('edit.leave-it')}</Button>
          </div>
        </fieldset>
      )}
    </div>
  )
}
