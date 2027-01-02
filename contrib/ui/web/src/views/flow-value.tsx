// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What a step gives to a field: something that is typed, a field of the record that started the flow, or what an earlier step gave. Offered is what there is at that step and what
// the save takes there.
import { ChevronsUpDown, X } from 'lucide-react'
import { type ReactNode, use, useId, useState } from 'react'
import { TypedValue } from '../components/condition'
import { Draw } from '../components/drawn'
import { Fault } from '../components/fault'
import { FormulaField } from '../components/formula-field'
import { NoneFound } from '../components/none-found'
import { ChangingContext, RecordPicker, inApp, useOwn } from '../components/rule-value'
import { Button } from '../components/ui/button'
import { Command, CommandGroup, CommandInput, CommandItem, CommandList } from '../components/ui/command'
import { NativeSelect, NativeSelectOption } from '../components/ui/native-select'
import { Popover, PopoverContent, PopoverTrigger } from '../components/ui/popover'
import { Textarea } from '../components/ui/textarea'
import { t } from '../i18n'
import { MeContext } from '../logic/actors'
import { calledName, calledUnder, canCalculate } from '../logic/condition'
import { fieldLabel, spaced, words } from '../logic/fields'
import { type FlowFault, givenOf, isLiteral, typedValue } from '../logic/flow-faults'
import { type FlowName, fits } from '../logic/flow-names'
import { startedBy, triggerOf, valueWords } from '../logic/flow-words'
import { refOptions } from '../logic/refs'
import { UNSAID } from '../logic/rule-edit'
import { type Place, says } from '../logic/words'
import { type FieldDoc, parseJson } from '../sdk'
import { calledKey, faultsAt, useBuild } from './flow-build'
import { Written } from './flow-written'

/** What is wrong there, or is still to be said, or to be known: the red is of the first alone. */
export function FaultsOf({ of }: { of: readonly FlowFault[] }) {
  return of.map(({ at, detail, is }) => (is !== 'wrong' ? <p key={`${at} ${detail}`} className="text-xs text-muted-foreground wrap-anywhere">{detail}</p> : <Fault key={`${at} ${detail}`} role={undefined}>{detail}</Fault>))
}

/** The names that fit, by where they come from, found by typing. */
function Picker({ label, chosen, names, place, onPick, onType }: { label: string; chosen: FlowName | undefined; names: readonly FlowName[]; place: Place; onPick: (name: FlowName) => void; /** Absent where nothing can be typed. */ onType: (() => void) | undefined }) {
  const { definition } = useBuild()
  const [open, setOpen] = useState(false)
  const sections = [...new Set(names.map(({ step }) => step))].map((step) => ({ step, some: names.filter((one) => one.step === step) }))
  const take = (run: () => void) => { setOpen(false); run() }
  return (
    <Popover modal open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <Button type="button" variant="outline" aria-label={chosen === undefined ? t('build.take-from-for', { field: label }) : `${label}: ${calledName(place, chosen)}`} className="h-auto min-h-9 max-w-full justify-between text-left font-normal whitespace-normal">
          <bdi className="min-w-0 wrap-anywhere">{chosen === undefined ? t('build.take-from') : calledName(place, chosen)}</bdi>
          <ChevronsUpDown aria-hidden="true" className="opacity-50" />
        </Button>
      </PopoverTrigger>
      <PopoverContent align="start" collisionPadding={16} aria-label={t('build.take-from-for', { field: label })} className="max-h-(--radix-popover-content-available-height) w-96 max-w-[calc(100vw-2rem)] overflow-y-auto p-0">
        <Command label={label} className="bg-transparent">
          <CommandInput placeholder={t('build.find-value')} className="h-9 text-base md:text-sm" />
          <CommandList label={label} className="max-h-96">
            {onType !== undefined && <CommandGroup className="border-b"><CommandItem value="z0 type" keywords={[t('build.type-it')]} onSelect={() => { take(onType) }}>{t('build.type-it')}</CommandItem></CommandGroup>}
            {sections.map(({ step, some }) => (
              <CommandGroup key={step ?? ''} heading={step === undefined ? t('build.from-start', { one: spaced(startedBy(triggerOf(definition))) }) : t('build.from-step', { name: calledKey(step) })}>
                {some.map((name) => (
                  <CommandItem key={name.field} value={name.field} keywords={[calledName(place, name)]} onSelect={() => { take(() => { onPick(name) }) }} className="items-start justify-between pointer-coarse:py-2.5">
                    <bdi className="min-w-0 wrap-anywhere">{calledUnder(place, name)}</bdi>
                    <span className="shrink-0 text-xs text-muted-foreground">{t(`build.kind-${name.among === undefined ? name.kind : 'choice'}`)}</span>
                  </CommandItem>
                ))}
              </CommandGroup>
            ))}
          </CommandList>
          <NoneFound text={t('build.nothing-fits')} busy={false} />
        </Command>
      </PopoverContent>
    </Popover>
  )
}

/** The input of a value that is typed, or picked. */
function Input({ field, value, label, onTake }: { field: FieldDoc; value: unknown; label: string; onTake: (value: unknown, isTyped?: boolean) => void }) {
  const { lists } = use(MeContext)
  const options = Array.isArray(field.options) ? (field.options as readonly unknown[]).map(String) : field.type === 'bool' ? ['true', 'false'] : undefined
  if (options !== undefined) {
    const held = typeof value === 'string' ? value : typeof value === 'boolean' ? String(value) : ''
    return (
      <NativeSelect aria-label={label} value={held} onChange={(event) => { const next = event.target.value; onTake(next === '' ? UNSAID : field.type === 'bool' ? next === 'true' : next) }}>
        <NativeSelectOption value="">{t('form.choose')}</NativeSelectOption>
        {options.map((one) => <NativeSelectOption key={one} value={one}>{field.type === 'bool' ? t(one === 'true' ? 'value.yes' : 'value.no') : words(one)}</NativeSelectOption>)}
      </NativeSelect>
    )
  }
  if (field.type === 'ref') {
    const list = inApp(refOptions(field)?.href ?? '')
    return lists.has(list) ? <RecordPicker list={list} value={typeof value === 'string' ? value : ''} label={label} onChange={onTake} /> : <p className="text-sm text-muted-foreground">{t('edit.no-list')}</p>
  }
  if (field.type === 'text') return <Textarea aria-label={label} className="max-h-96 min-h-20" value={typeof value === 'string' ? value : ''} onChange={(event) => { onTake(event.currentTarget.value === '' ? UNSAID : event.currentTarget.value, true) }} />
  const is = field.type === 'int' || field.type === 'decimal' ? 'number' : field.type === 'date' || field.type === 'time' ? field.type : 'text'
  return <TypedValue spot={{ is, type: field.type, scale: field.scale }} value={value} label={label} onTake={(next) => { onTake(next, true) }} />
}

interface ValueProps {
  field: FieldDoc
  /** Its place in the definition. */
  at: string
  value: unknown
  names: readonly FlowName[]
  place: Place
  /** Nothing can be typed there. */
  isName?: boolean
  onTake: (value: unknown, isTyped?: boolean) => void
  /** Leaves the field out; absent for one that is needed. */
  onRemove?: (() => void) | undefined
  children?: ReactNode
}
export function ValueField({ field, at, value, names, place, isName = false, onTake, onRemove, children }: ValueProps) {
  const { faults, definition } = useBuild()
  const [turn, gives] = useOwn(value)
  const id = useId()
  const given = givenOf(value)
  const isJson = field.type === 'json' && (given.is === 'open' || isLiteral(value))
  const some = names.filter((name) => fits(field, name))
  const chosen = given.is === 'name' ? names.find((name) => name.field === given.name) : undefined
  const label = fieldLabel(field)
  const compact = given.is === 'other' ? undefined : (
    <div className="flex min-w-0 flex-wrap items-start gap-2 *:max-w-full">
      {given.is !== 'name' && !isName && <div className="min-w-40 flex-1"><Input key={turn} field={field} value={given.is === 'typed' ? given.value : UNSAID} label={label} onTake={(next, isTyped) => { gives(typedValue(next)); onTake(typedValue(next), isTyped) }} /></div>}
      <Picker label={label} chosen={chosen} names={some} place={place} onPick={(name) => { onTake(name.field) }} onType={isName || given.is !== 'name' ? undefined : () => { onTake(UNSAID) }} />
    </div>
  )
  return (
    <fieldset data-field={at} aria-labelledby={id} className="flex min-w-0 flex-col gap-1.5">
      <div className="flex min-h-8 items-center justify-between gap-2">
        <span id={id} className="font-medium wrap-anywhere"><bdi>{label}</bdi></span>
        {onRemove !== undefined && <Button type="button" variant="ghost" size="icon" className="size-8" aria-label={t('build.leave-out', { field: label })} onClick={onRemove}><X aria-hidden="true" /></Button>}
      </div>
      {isJson ? (
        <Written at={at} now={isLiteral(value) ? JSON.stringify(value.literal, null, 2) : ''} label={label} isOpen onTake={(text) => { onTake({ literal: parseJson(text) }) }} />
      ) : !isName && !Array.isArray(field.options) && canCalculate(field.type) ? (
        <FormulaField label={label} value={value} field={field} names={names} place={place} onTake={onTake}>{compact}</FormulaField>
      ) : given.is === 'other' || field.type === 'json' ? (
        <>
          <div className="min-w-0 leading-7 wrap-anywhere"><ChangingContext value={undefined}><Draw of={says(...valueWords(place, '', field.name, value))} /></ChangingContext></div>
          <p className="text-xs text-muted-foreground">{t('build.as-written')}</p>
        </>
      ) : compact}
      {given.is === 'name' && chosen === undefined && <div className="min-w-0 wrap-anywhere"><Draw of={says(...valueWords(place, '', field.name, value))} /></div>}
      {given.is === 'name' && given.name.startsWith('$input.') && given.name !== '$input.id' && <p className="text-xs text-muted-foreground">{t('build.as-it-was', { one: spaced(startedBy(triggerOf(definition))) })}</p>}
      <FaultsOf of={faultsAt(faults, at)} />
      {children}
    </fieldset>
  )
}
