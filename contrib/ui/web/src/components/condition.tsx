// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// One comparison of a rule while it is open: what is compared, how, and with what. What there is to choose is logic/condition.ts, and a value has the box that it has where
// it is pressed (rule-value.tsx). What is typed and is no value yet is said to be missing, and nothing is kept in its place.
import { Plus, X } from 'lucide-react'
import { use, useId, useState } from 'react'
import { listText, t } from '../i18n'
import { MeContext } from '../logic/actors'
import { FROM, type Name, type Opened, type Other, type Way, atomWith, bareOf, beginWith, calledAlone, canCalculate, comparedIn, isSameWay, nameOf, nameTurned, namesRead, openedOf, otherNames, othersOf, saidName, valueOf, valueWords, wayTurned, wayWords, waysOf } from '../logic/condition'
import { UNSAID, heldOf, sameTable, taken } from '../logic/rule-edit'
import { type Place, besideOf, isObject, operand, plain } from '../logic/words'
import { useNamed } from './actor'
import { Several } from './choices'
import { Fault } from './fault'
import { FormulaField } from './formula-field'
import { Some } from './drawn'
import { ChangingContext, RecordPicker, Typed, WhoPicker, inApp } from './rule-value'
import { Button } from './ui/button'
import { NativeSelect, NativeSelectOptGroup, NativeSelectOption } from './ui/native-select'

type Value = Exclude<ReturnType<typeof valueOf>, undefined>

type TypedProps = { spot: Value; value: unknown; label: string; onTake: (value: unknown) => void }

/** A value that is typed or picked by its kind. `onTake` has it as it is read, and nothing (`UNSAID`) while it is none. */
export function TypedValue({ spot, value, label, onTake }: TypedProps) {
  const id = useId()
  const at = { at: '', ...spot }
  const [first] = useState(() => (isObject(value) ? undefined : value))
  const [held, setHeld] = useState(() => (first === undefined ? '' : heldOf(at, first)))
  const [fault, setFault] = useState<string>()
  return (
    <div className="flex min-w-0 flex-col gap-1">
      <Typed
        spot={spot}
        held={held}
        label={label}
        wrong={fault === undefined ? undefined : id}
        onHold={(next) => {
          setHeld(next)
          const got = next === '' ? { value: UNSAID } : taken(at, next, first)
          setFault('fault' in got ? got.fault : undefined)
          onTake('fault' in got ? UNSAID : got.value)
        }}
      />
      {fault !== undefined && <Fault id={id}>{fault}</Fault>}
    </div>
  )
}

function OneValue({ name, spot, value, place, onTake }: { name: Name; spot: Value; value: unknown; place: Place; onTake: (value: unknown) => void }) {
  const { lists } = use(MeContext)
  const label = t('box.value')
  const text = typeof value === 'string' ? value : ''
  if (spot.is === 'who') return <WhoPicker value={text} label={label} onChange={onTake} />
  if (spot.is === 'record') {
    const list = inApp(spot.list ?? '')
    return lists.has(list) ? <RecordPicker list={list} value={text} label={label} onChange={onTake} /> : <p className="text-sm">{t('edit.no-list')}</p>
  }
  if (spot.is !== 'choice') return <TypedValue spot={spot} value={value} label={label} onTake={onTake} />
  return (
    <NativeSelect aria-label={label} value={text} onChange={(event) => { onTake(event.target.value) }}>
      {text === '' && <NativeSelectOption value="">{t('form.choose')}</NativeSelectOption>}
      {(spot.among ?? []).map((one) => <NativeSelectOption key={one} value={one}>{valueWords(place, { ...name, among: spot.among }, one)}</NativeSelectOption>)}
    </NativeSelect>
  )
}

/** Several values: of a closed list all are in sight, and of any other kind they are added one by one. */
function SomeValues({ name, spot, values, place, onTake }: { name: Name; spot: Value; values: readonly unknown[]; place: Place; onTake: (values: readonly unknown[]) => void }) {
  const [next, setNext] = useState<unknown>(UNSAID)
  const [turn, setTurn] = useState(0)
  const names = useNamed()
  if (spot.is === 'choice') {
    const among = spot.among ?? []
    return <Several label={t('box.values')} chosen={values.map(String)} choices={among.map((value) => ({ value, label: valueWords(place, { ...name, among }, value) }))} onPick={(value, on) => { onTake(on ? among.filter((one) => one === value || values.includes(one)) : values.filter((one) => one !== value)) }} />
  }
  const add = (value: unknown) => {
    if (isObject(value) || value === '') return
    if (!values.some((one) => JSON.stringify(one) === JSON.stringify(value))) onTake([...values, value])
    setNext(UNSAID)
    setTurn((n) => n + 1)
  }
  const picked = spot.is === 'who' || spot.is === 'record'
  const beside = spot.is === 'who' ? { who: true } : besideOf(place, place.resource, bareOf(name.field))
  return (
    <div className="flex min-w-0 flex-col gap-2">
      {values.length > 0 && (
        <ul aria-label={t('box.values')} className="flex flex-wrap gap-2">
          {values.map((value) => {
            const said = operand(place, value, beside)
            return (
              <li key={JSON.stringify(value)} className="flex max-w-full items-center gap-1 rounded-md border py-0.5 pl-2 text-sm wrap-anywhere">
                <ChangingContext value={undefined}>
                  <Some of={said} />
                </ChangingContext>
                <Button type="button" variant="ghost" size="icon" className="size-7" aria-label={t('box.take-value', { value: plain(said, (id) => names(id).text) })} onClick={() => { onTake(values.filter((one) => one !== value)) }}>
                  <X aria-hidden="true" />
                </Button>
              </li>
            )
          })}
        </ul>
      )}
      <form key={turn} noValidate className="flex min-w-0 items-start gap-2" onSubmit={(event) => { event.preventDefault(); event.stopPropagation(); add(next) }}>
        <OneValue name={name} spot={spot} value={UNSAID} place={place} onTake={picked ? add : setNext} />
        {!picked && (
          <Button type="submit" variant="outline">
            <Plus aria-hidden="true" />
            {t('box.add-value')}
          </Button>
        )}
      </form>
    </div>
  )
}

interface OpenProps {
  node: unknown
  names: readonly Name[]
  place: Place
  /** Whether the actions of the line can read a name. */
  mayRead: (name: Name) => boolean
  /** The line is about a change: the record is meant as it is and as it will be. */
  isOfChange: boolean
  /** It stands under this name already: what is compared is then not chosen. */
  called?: string
  /** `isTyped`: one more letter of a value. */
  onChange: (node: unknown, isTyped?: boolean) => void
}

type SideProps = { of: Opened } & Omit<OpenProps, 'node' | 'mayRead' | 'isOfChange' | 'called'>

function OtherSide(props: SideProps) {
  const { of: { name, way, other, right }, names, place, onChange } = props
  const [turn, reset] = useState(0)
  if (other === undefined || other === 'values' || !canCalculate(name.kind, name) || place.counted) return <SmallValue {...props} />
  const term = other === 'value' && isObject(right) && Object.keys(right).length > 0
  return (
    <FormulaField comparison={{ name, op: way.op }} label={calledAlone(place, name)} names={names} place={place} scale={valueOf(name, place)?.scale} value={right}
      onTake={next => { reset(turn + 1); onChange(atomWith(name.field, way.op, next)) }}>
      {term ? undefined : <SmallValue key={turn} {...props} />}
    </FormulaField>
  )
}

function SmallValue({ of: { name, way, other, right }, names, place, onChange }: SideProps) {
  const spot = valueOf(name, place)
  const take = (value: unknown) => { onChange(atomWith(name.field, way.op, value), other !== 'values' && other !== 'name' && spot !== undefined && !['who', 'record', 'choice'].includes(spot.is)) }
  if (other === undefined) return null
  if (other === 'name') {
    const some = otherNames(name, way.op, names, place)
    return (
      <NativeSelect aria-label={t('box.other-name')} value={isObject(right) ? String(right['ref']) : ''} onChange={(event) => { take({ ref: event.target.value }) }}>
        {some.map((one) => <NativeSelectOption key={one.field} value={one.field}>{saidName(place, one)}</NativeSelectOption>)}
      </NativeSelect>
    )
  }
  if (other === 'ago' || other === 'ahead') return <TypedValue spot={{ is: 'span' }} value={isObject(right) ? right['now'] : right} label={t('box.how-long')} onTake={(now) => { take({ now: isObject(now) ? (other === 'ago' ? '-' : '') : now }) }} />
  if (spot === undefined) return null
  if (other === 'values') return <SomeValues name={name} spot={spot} values={Array.isArray(right) ? (right as unknown[]) : []} place={place} onTake={take} />
  return <OneValue name={name} spot={spot} value={right} place={place} onTake={take} />
}

/** The boxes of a comparison: its name, how it is compared, and what with. One that has no name yet has the first alone. */
export function OpenCondition({ node, names, place, mayRead, isOfChange, called, onChange }: OpenProps) {
  const named = useNamed()
  const opened = openedOf(node, names, place)
  const compared = comparedIn(names, place)
  // (what stands on the other side has to be read by the actions of the line too)
  const beside = [...names.filter(mayRead), ...namesRead(node, names).filter((name) => !mayRead(name))]
  const said = (kind: Other): string => t(`box.other-${kind}`)
  const others = opened === undefined || opened.other === undefined ? [] : othersOf(opened.name, opened.way.op, beside, place)
  const ways: readonly Way[] = opened === undefined ? [] : waysOf(opened.name, beside, place)
  /** The values there were, of which one alone was kept: they are back when several are asked for again. */
  const [many, setMany] = useState<readonly unknown[]>([])
  const turn = (way: Way) => {
    if (opened === undefined) return
    const held = Array.isArray(opened.right) ? (opened.right as unknown[]) : undefined
    const isOfMany = held === undefined && many.length > 0 && sameTable(many[0], opened.right)
    if (held !== undefined && held.length > 1) setMany(held)
    onChange(wayTurned(isOfMany ? { ...opened, way: { op: 'in' }, right: many } : opened, way, beside, place))
  }
  const left = opened !== undefined && !Array.isArray(opened.right) && many.length > 1 && sameTable(many[0], opened.right) ? many.slice(1) : []
  return (
    <>
    <div className="flex min-w-0 flex-wrap items-start gap-2 *:max-w-full">
      {called !== undefined ? <span className="flex min-h-9 items-center font-medium wrap-anywhere">{called}</span> : <NativeSelect
        data-compared
        aria-label={t('box.what')}
        value={opened?.name.field ?? ''}
        onChange={(event) => {
          const name = nameOf(names, event.target.value)
          if (name !== undefined) onChange(nameTurned(node, name, beside, place))
        }}
      >
        {opened === undefined && <NativeSelectOption value="">{t('form.choose')}</NativeSelectOption>}
        {FROM.map((from) => {
          const some = compared.filter((name) => name.from === from)
          return some.length === 0 ? null : (
            <NativeSelectOptGroup key={from} label={t(from === 'record' && isOfChange ? 'read.from-both' : `read.from-${from}`)}>
              {some.map((name) => <NativeSelectOption key={name.field} value={name.field} disabled={!mayRead(name)}>{calledAlone(place, name)}</NativeSelectOption>)}
            </NativeSelectOptGroup>
          )
        })}
      </NativeSelect>}
      {opened !== undefined && (
        <>
          <NativeSelect data-way aria-label={t('box.way')} value={String(ways.findIndex((way) => isSameWay(way, opened.way)))} onChange={(event) => { const way = ways[Number(event.target.value)]; if (way !== undefined) turn(way) }}>
            {ways.map((way, i) => <NativeSelectOption key={`${way.op} ${JSON.stringify(way.whole)}`} value={String(i)}>{wayWords(opened.name, way)}</NativeSelectOption>)}
          </NativeSelect>
          {others.length > 1 && (called === undefined || (opened.other !== 'value' && opened.other !== 'values')) && (
            <NativeSelect aria-label={t('box.with')} value={opened.other} onChange={(event) => { const other = others.find((one) => one === event.target.value); if (other !== undefined) onChange(atomWith(opened.name.field, opened.way.op, beginWith(opened.name, opened.way.op, other, beside, place))) }}>
              {others.map((other) => <NativeSelectOption key={other} value={other}>{said(other)}</NativeSelectOption>)}
            </NativeSelect>
          )}
          <OtherSide key={`${opened.name.field} ${opened.other ?? ''}`} of={opened} names={beside} place={place} onChange={onChange} />
        </>
      )}
    </div>
    {left.length > 0 && opened !== undefined && <p className="text-xs text-muted-foreground">{t('box.one-value', { values: listText(left.map((value) => plain(operand(place, value, besideOf(place, place.resource, bareOf(opened.name.field))), (id) => named(id).text))) })}</p>}
    </>
  )
}
