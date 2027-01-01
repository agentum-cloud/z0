// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The line of a rule that is chosen where the rule is changed: what it is called, its sentence, and what makes it up, each a choice of its own: whether it allows or
// refuses, what they do, which fields, and when. What is chosen is put in the table at its place (logic/rule-edit.ts); nothing is kept here.
import { Copy, Eye, Pencil, Plus, Trash2 } from 'lucide-react'
import { useId, useMemo, useState } from 'react'
import { Choices, Several } from '../components/choices'
import { useNamed } from '../components/actor'
import { Called, Line, Notes, rowId } from '../components/rule'
import { ChangingContext } from '../components/rule-value'
import { Button } from '../components/ui/button'
import { CardContent, CardHeader, CardTitle } from '../components/ui/card'
import { Input } from '../components/ui/input'
import { t } from '../i18n'
import { cn } from '../lib/cn'
import { type Never, calledName, isChange, namesRead, neverIn } from '../logic/condition'
import { textOfValue } from '../logic/exact'
import { SIGHT, beginBeside } from '../logic/questions'
import { isInPerson, leftBehind, madeWith, namedIn, unseenIn, withoutLines } from '../logic/rule-also'
import { textOf, words as wordsOf } from '../logic/fields'
import type { Warning } from '../logic/rule'
import { copyLine, isTooDeep, isUnsaid, literalAt, mayNest, ofLine, openIn, partsOfLine, putAt, rowAt, saysWho, spotsOf, stillSaid, takeAt, waitsIn, withActions, withEffect, withFields } from '../logic/rule-edit'
import { type Place, type RowWords, actionWords, besideOf, fieldWord, inputsIn, inputsOf, isNeutral, operand, placeIn, placesOf, plain, quotedNames, rowsIn, sentence } from '../logic/words'
import { Idle } from './rule'
import { type Changes, Missing, Opens, Part, type PartProps, Small } from './rule-parts'
import { TheYes } from './rule-yes'

interface ChosenProps {
  row: RowWords
  table: unknown
  /** The table it began with. */
  base: unknown
  /** Another title. */
  onTitle: (at: string, value: unknown) => void
  /** What the check found: that the line opens nothing. */
  idle: Warning | undefined
  /** Absent of a table of values, whose lines are written in the form of a version. */
  changes: Changes | undefined
}

export const ChangingLine = ({ of }: { of: RowWords['words'] }) => (
  <div className="text-base leading-8 wrap-anywhere">
    <Line of={of} />
  </div>
)

const MOST_OF_A_TITLE = 120

/** What it is called, its sentence, what the inputs in it are, what makes it up, and the text of all of it. */
export function Chosen({ row, table, base, onTitle, idle, changes }: ChosenProps) {
  const id = useId()
  const i = rowsIn(table).findIndex((one) => one['key'] === row.key)
  const is = rowsIn(table)[i] ?? {}
  const title = textOf(is, 'title')
  const spots = spotsOf(row)
  const old = stillSaid(title === '' ? row.name : title, spots, base, table)
  const inputs = inputsIn(table)
  const reads = inputsOf(inputs, is)
  const about = [row.effect === 'deny' ? t('edit.title-refused') : '', old === undefined ? '' : t('edit.title-old', { value: old }), title === '' && isNeutral(row.key) ? t('edit.title-none') : ''].filter((one) => one !== '')
  const isTooLong = Array.from(title).length > MOST_OF_A_TITLE
  const say = (next: string) => {
    onTitle(`${rowAt(i)}/title`, next === '' ? undefined : next)
  }
  const isWhole = changes !== undefined && (row.effect === 'allow' || row.effect === 'deny')
  return (
    <>
      <CardHeader>
        <CardTitle>
          <h2 className="wrap-anywhere">
            <Called row={row} />
          </h2>
        </CardTitle>
      </CardHeader>
      <CardContent className="flex min-w-0 flex-col gap-5 pt-4 text-sm">
        {idle !== undefined && <Idle all={[idle]} table={table} />}
        <div className="flex flex-col gap-1">
          <label htmlFor={id} className="font-medium">
            {t('edit.line-title')}
          </label>
          <Input id={id} value={title} placeholder={row.name} autoComplete="off" aria-invalid={isTooLong} aria-describedby={about.length > 0 || isTooLong ? `${id}-about` : undefined} onChange={(event) => { say(event.currentTarget.value) }} onBlur={() => { if (title !== title.trim()) say(title.trim()) }} />
          {(about.length > 0 || isTooLong) && (
            <p id={`${id}-about`} className={cn('text-xs', isTooLong ? 'text-destructive' : 'text-muted-foreground')}>
              {isTooLong ? t('check.at-most', { max: MOST_OF_A_TITLE }) : about.join(' ')}
            </p>
          )}
        </div>
        {isWhole ? (
          <>
            {/* (its values are pressed in its conditions, below) */}
            <ChangingContext value={undefined}>
              <ChangingLine of={row.words} />
            </ChangingContext>
            <Notes of={row.notes} />
            <MadeOf changes={changes} row={row} table={table} i={i} />
          </>
        ) : (
          <>
            <ChangingLine of={row.words} />
            <Notes of={row.notes} />
            {spots.length === 0 && row.effect === 'gives' && <p className="text-muted-foreground">{t('edit.nothing-values')}</p>}
          </>
        )}
        <Opens label={t('edit.exactly')}>
          <p className="flex flex-col gap-2 rounded-md bg-muted p-3 font-mono text-xs wrap-anywhere">
            {[is, ...reads.map((name) => ({ name, value: inputs.get(name) }))].map((one) => (
              <bdi key={textOf(one, 'key') + textOf(one, 'name')}>{textOfValue(one)}</bdi>
            ))}
          </p>
        </Opens>
      </CardContent>
    </>
  )
}

const capital = (text: string): string => text.charAt(0).toLocaleUpperCase() + text.slice(1)
/** An action as a rule says it: "Open", "Approve". */
export const calledAction = (name: string): string => capital(plain(actionWords([name])[0] ?? [wordsOf(name)]))

function MadeOf({ row, ...props }: PartProps & { row: RowWords }) {
  const { changes: { onTable, onTake, nameOf }, table, i } = props
  const { conditions } = partsOfLine(table, i)
  const made = madeWith(table, i)
  const id = useId()
  const [asking, setAsking] = useState(false)
  const name = row.title ?? row.name
  const isDeep = isTooDeep(table, i)
  const isOpen = isUnsaid(literalAt(table, `${rowAt(i)}/when`))
  return (
    <>
      {row.waits === true ? <TheYes {...props} /> : <Does {...props} />}
      {!isOpen && <Sight {...props} />}
      <Actions {...props} />
      <Fields {...props} />
      <When {...props} line={row.key} conditions={conditions} />
      <div className="flex min-w-0 flex-wrap items-center gap-2 border-t pt-4">
        {!isDeep && !isOpen && (
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={() => {
              const copied = t('line.copied', { name })
              const more = Array.from(copied).length - MOST_OF_A_TITLE
              const copy = copyLine(table, i, more > 0 ? t('line.copied', { name: `${Array.from(name).slice(0, -more - 1).join('')}…` }) : copied)
              onTable(copy.table, rowId(copy.key))
            }}
          >
            <Copy aria-hidden="true" />
            {t('line.copy')}
          </Button>
        )}
        <Button type="button" variant="outline" size="sm" aria-expanded={made.length === 0 ? undefined : asking} onClick={(event) => { if (event.detail < 2) { if (made.length > 0) setAsking(!asking); else onTake(takeAt(table, rowAt(i)), row.key, name) } }}>
          <Trash2 aria-hidden="true" />
          {t('line.take')}
        </Button>
        {asking && made.length > 0 && (
          <fieldset aria-label={t('line.take')} aria-describedby={id} className="flex w-full min-w-0 flex-col items-start gap-2 rounded-md border border-warning/50 bg-warning/10 px-3 py-2 wrap-anywhere">
            <p id={id} role="alert">{t(row.waits === true ? 'line.take-held' : 'line.take-sight', { count: made.length, names: quotedNames(made.map(nameOf)) })}</p>
            <div className="flex flex-wrap gap-2">
              <Button type="button" variant="outline" size="sm" className="bg-background" onClick={(event) => { if (event.detail < 2) onTake(withoutLines(table, [row.key, ...made]), row.key, name) }}>{t('line.take-all', { count: made.length + 1 })}</Button>
              <Button type="button" variant="outline" size="sm" className="bg-background" onClick={(event) => { if (event.detail < 2) onTake(takeAt(table, rowAt(i)), row.key, name) }}>{t('line.take-alone')}</Button>
              <Button type="button" variant="ghost" size="sm" onClick={() => { setAsking(false) }}>{t('edit.leave-it')}</Button>
            </div>
          </fieldset>
        )}
      </div>
    </>
  )
}

/** That whoever may take a step has to see the record of it, where no line is found that lets them; and the questions for one. */
function Unseen({ changes: { terms, resource, actions, names, onAsk }, table, i }: PartProps) {
  const finds = unseenIn(table, i, actions)
  const key = String(rowsIn(table)[i]?.['key'])
  return finds === undefined ? null : <Missing says={t(`line.unseen-${finds}`, { one: terms.oneOf(resource) })} makes={t('line.see-too')} icon={Eye} onPress={names === undefined ? undefined : () => { onAsk(beginBeside(key, SIGHT.filter((name) => actions.includes(name)), namedIn(table, i), isInPerson(table, i))) }} />
}

/** Of whoever may take a step and has to see the record of it: the line that was made for that and says what this one said before, with the press that changes it in the same way; else that none is found. */
function Sight(props: PartProps) {
  const { changes: { earlier, onTable, nameOf }, table, i } = props
  const left = leftBehind(table, i, earlier)
  return left === undefined ? <Unseen {...props} /> : <Missing says={t('line.left-behind', { name: nameOf(left.key) })} makes={t('line.change-too')} icon={Pencil} onPress={() => { onTable(left.table) }} />
}

/** Whether one of the actions of a line changes a record: what is read of it is then meant as it is and as it will be. */
export const isOfChange = (table: unknown, i: number, actions: readonly string[]): boolean => (partsOfLine(table, i).acts?.names ?? actions).some(isChange)

/** That a line which says nobody is for all who sign in: said wherever its conditions stand, for a rule is opened to everybody by one press too many. */
export function Everybody({ table, i }: { table: unknown; i: number }) {
  if (saysWho(table, i)) return null
  const deny = literalAt(table, `${rowAt(i)}/then/effect`) === 'deny'
  const isAlways = ofLine(table, i).length === 0
  const isOfKind = ofLine(table, i).some((node) => JSON.stringify(node).includes('"$request.kind"'))
  const everybody = t(isOfKind ? 'line.everybody-kind' : deny ? 'line.everybody-deny' : literalAt(table, `${rowAt(i)}/anonymous`) === true ? 'line.everybody-too' : 'line.everybody')
  return <p className="font-medium">{isAlways ? t('line.always', { who: everybody }) : `${capital(everybody)}.`}</p>
}

/** Why a condition is so for nobody who takes a step of this line, and the way to say what was meant. */
export function NeverSo({ never, place, onBefore }: { never: Never | undefined; place: Place; onBefore: (node: unknown) => void }) {
  if (never === undefined) return null
  const { field, steps, before } = never
  const value = (to: string) => plain(operand(place, place.ruled, to, besideOf(place, place.ruled, field)))
  return (
    <div role="note" className="flex min-w-0 flex-col items-start gap-2 rounded-md border border-warning/50 bg-warning/10 px-3 py-2 wrap-anywhere">
      {steps.map(({ name, to }) => <p key={name}>{t('line.never', { action: calledAction(name), field: fieldWord(place.terms.fieldsOf(place.ruled), field), value: value(to) })}</p>)}
      {before === undefined ? (
        <p>{t('line.own-line', { action: steps.map(({ name }) => calledAction(name)).join(', ') })}</p>
      ) : (
        <Button type="button" variant="outline" size="sm" className="bg-background" onClick={() => { onBefore(before) }}>
          {t('line.compare-before')}
        </Button>
      )}
    </div>
  )
}

function Does({ changes: { onTable, earlier }, table, i }: PartProps) {
  const effect = literalAt(table, `${rowAt(i)}/then/effect`)
  const loses = effect === 'allow' && (literalAt(table, `${rowAt(i)}/then/fields`) !== undefined || literalAt(table, `${rowAt(i)}/anonymous`) !== undefined)
  return (
    <Part title={t('line.does')}>
      <Choices label={t('line.does')} value={String(effect)} onPick={(next) => { if (next === 'allow' || next === 'deny') onTable(withEffect(table, i, next, earlier)) }} choices={['allow', 'deny'].map((value) => ({ value, label: t(`line.${value}`) }))} />
      <Small>
        {t(`line.${String(effect)}-what`)}
        {loses && ` ${t('line.deny-loses')}`}
      </Small>
    </Part>
  )
}

function Actions({ changes: { actions, names, page, onTable, terms, resource }, table, i }: PartProps) {
  const id = useId()
  const { acts, elsewhere, conditions } = partsOfLine(table, i)
  if (actions.length === 0) return null
  if (acts === undefined && elsewhere) return <Part title={t('line.actions')}><p>{t('line.actions-below')}</p></Part>
  const chosen = acts?.names ?? []
  const steps = page.ruled.steps.map(({ name }) => name)
  const all = [...steps.filter((name) => actions.includes(name)), ...inOrder(actions.filter((name) => !steps.includes(name))), ...chosen.filter((name) => !actions.includes(name))]
  // (a name that one of the conditions reads may be one that the lines of an action cannot read)
  const read = namesRead(conditions.map((at) => literalAt(table, at)), names ?? [])
  const cannot = (name: string) => read.find(({ refused }) => refused.includes(name))
  const place = placeIn(table, resource, terms)
  const kept = [...new Map(all.flatMap((name) => { const one = cannot(name); return one === undefined ? [] : [[one.field, one] as const] })).values()]
  const any = withActions(table, i, undefined)
  const mayAny = kept.length === 0 && mayNest(table, any, i)
  const some = (these: readonly string[]) => withActions(table, i, these)
  const maySome = acts !== undefined || mayNest(table, some([actions[0] ?? '']), i)
  return (
    <Part title={t('line.actions')}>
      <Several
        label={t('line.actions')}
        chosen={acts === undefined ? [ANY] : chosen}
        choices={[
          ...all.map((name) => ({ value: name, label: calledAction(name), why: cannot(name) !== undefined && !chosen.includes(name) ? `${id}-cannot` : !maySome ? `${id}-deep` : chosen.length === 1 && chosen[0] === name ? `${id}-last` : undefined })),
          { value: ANY, label: t('line.anything'), why: !mayAny && acts !== undefined ? `${id}-cannot` : undefined },
        ]}
        onPick={(value, on) => {
          if (value === ANY) onTable(any)
          else onTable(some(on ? [...chosen, value] : chosen.filter((name) => name !== value)))
        }}
      />
      {acts?.names.length === 0 && <p>{t('line.choose-actions')}</p>}
      {acts === undefined && <Small>{t(steps.length === 0 ? 'line.anything-what' : 'line.anything-steps', { steps: steps.map(calledAction).join(', ') })}</Small>}
      {chosen.length === 1 && <Small id={`${id}-last`}>{t('line.last-action')}</Small>}
      {kept.length > 0 && <Small id={`${id}-cannot`}>{t('line.cannot-read', { names: kept.map((one) => `“${calledName(place, one)}”`).join(', ') })}</Small>}
      {!maySome && <Small id={`${id}-deep`}>{t('line.deep')}</Small>}
      {acts !== undefined && elsewhere && <Small>{t('line.actions-too')}</Small>}
      {waitsIn(table, i) && chosen.some((name) => name !== 'delete' && !steps.includes(name)) && <p>{t('ask.yes-alone')}</p>}
    </Part>
  )
}
/** The operations that every resource has, in the order in which a person thinks of them. */
const OPERATIONS = ['get', 'list', 'create', 'patch', 'update', 'delete', 'restore', 'erase']
const placeOf = (name: string): number => (OPERATIONS.indexOf(name) + OPERATIONS.length + 1) % (OPERATIONS.length + 1)
export const inOrder = (names: readonly string[]): readonly string[] => names.toSorted((a, b) => placeOf(a) - placeOf(b))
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

/** The conditions of the line, one under the other, each with the ways to change it. */
function When({ changes: { resource, terms, names, page, actions, onTable, onBox }, table, i, line, conditions }: PartProps & { line: string } & { conditions: readonly string[] }) {
  const place = useMemo(() => placeIn(table, resource, terms, placesOf(table)), [table, resource, terms])
  const called = useNamed()
  return (
    <Part title={t('line.when')}>
      <Everybody table={table} i={i} />
      {conditions.length > 0 && (
        <ul aria-label={t('line.when')} className="flex flex-col gap-2">
          {conditions.map((at) => {
            const node = literalAt(table, at)
            const open = openIn(node)
            const isOpen = open !== undefined
            const of = isOpen ? [t(`line.open-${open}`)] : sentence(place, node)
            const said = plain(of, (id) => called(id).text)
            return (
              <li key={at} className="flex min-w-0 flex-col gap-2 rounded-md border px-3 py-2">
              <div className="flex min-w-0 flex-wrap items-center justify-between gap-2">
                <div className="min-w-40 flex-1 leading-7 wrap-anywhere">
                  <Line of={of} />
                </div>
                <div className="flex gap-1">
                  {names !== undefined && (
                    <Button type="button" variant="ghost" size="sm" data-condition={at} aria-label={`${t('line.change')}: ${said}`} onClick={() => { onBox(line, at) }}>
                      <Pencil aria-hidden="true" />
                      {t('line.change')}
                    </Button>
                  )}
                  {!isOpen && (
                    <Button type="button" variant="ghost" size="icon" className="size-8" aria-label={`${t('line.take-condition')}: ${said}`} onClick={(event) => { if (event.detail < 2) onTable(takeAt(table, at)) }}>
                      <Trash2 aria-hidden="true" />
                    </Button>
                  )}
                </div>
              </div>
              <NeverSo never={neverIn(node, table, i, actions, page.operations)} place={place} onBefore={(before) => { onTable(putAt(table, at, before)) }} />
              </li>
            )
          })}
        </ul>
      )}
      {names === undefined ? (
        <Small>{t('line.unread')}</Small>
      ) : (
        <div>
          <Button type="button" variant="outline" size="sm" data-condition="" onClick={() => { onBox(line, undefined) }}>
            <Plus aria-hidden="true" />
            {t('line.add-condition')}
          </Button>
        </div>
      )}
    </Part>
  )
}
