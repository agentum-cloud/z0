// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// One field of a form, drawn by its type: its label, its input, what it takes, and what is wrong with it, each joined to the input for a screen reader.
import { Eye, EyeOff } from 'lucide-react'
import { type ComponentProps, type ReactNode, type Ref, useId, useMemo, useRef, useState } from 'react'
import { type Control as FormControl, useController } from 'react-hook-form'
import { t } from '../i18n'
import { cn } from '../lib/cn'
import { actionsOf, keptToSay, rowText } from '../logic/actions'
import { partsOf, typedOf, unitsOf } from '../logic/duration'
import { fieldLabel, formatValue, isEnum, words } from '../logic/fields'
import { HALF, type Held, type Slot, faultOf, hintOf, isSame, keysOfNumber, read } from '../logic/form'
import { labelOf, refOf, textOfLabel, useRefLabels } from '../logic/refs'
import { type Doc, type FieldDoc, parseJson } from '../sdk'
import { DraftCheck } from './draft-check'
import { Choices } from './choices'
import { Fault } from './fault'
import { FieldValue } from './field-value'
import { FilePicker } from './file-picker'
import { RefPicker } from './ref-picker'
import { Button } from './ui/button'
import { Field, FieldDescription, FieldLabel, FieldLegend, FieldSet, FieldTitle } from './ui/field'
import { Input } from './ui/input'
import { NativeSelect, NativeSelectOption } from './ui/native-select'
import { RadioGroup, RadioGroupItem } from './ui/radio-group'
import { Textarea } from './ui/textarea'

/** What somebody else has made of a field meanwhile, and what this person had typed. */
export interface Clash {
  readonly mine: Held
  readonly theirs: Held
}

interface FormFieldProps {
  slot: Slot
  control: FormControl<Record<string, Held>>
  /** The record that is changed; a new one has none. */
  doc: Doc | undefined
  /** The list of the records, which takes a file. */
  collection: string
  /** What the field held at first. */
  first: Held
  clash: Clash | undefined
  onSending: (sending: Promise<void>) => void
  /** The field was left with this wrong in it. */
  onFault: (fault: string) => void
  /** What was wrong with it is typed over: it is judged again when it is left, and not at every letter. */
  onRetype: () => void
}

/** What was typed keeps its colour when there is a fault: the red of the field is too pale to read on the ground of an input in the dark. */
const TYPED = 'text-foreground'

/** A secret looks so until the person asks to see it, whatever its type. (An input of the type `password` would have the browser offer to keep it, and is one line.) */
const HIDDEN = '[-webkit-text-security:disc]'
/** What no browser and no phone does with a secret: keep it for the next form, send it to be checked, or change it. */
const UNTOUCHED = { autoComplete: 'off', autoCorrect: 'off', autoCapitalize: 'none', spellCheck: false } as const

/** The most words of which one is chosen that are all in sight. */
const IN_SIGHT = 3
/** Of the length a text may have, how much is typed before the count is said. */
const NEARLY = 0.8

/** The keys a phone shows for a field. */
function keysOf({ field, kind }: Slot): ComponentProps<'input'>['inputMode'] {
  if (kind === 'int' || kind === 'decimal') return keysOfNumber(kind === 'int', field.minimum)
  return ({ email: 'email', phone: 'tel', url: 'url', domain: 'url' } as const)[field.type]
}

/** The label of a field. What needs no value says so, and what needs one says nothing: most do. */
function Label({ slot }: { slot: Slot }): ReactNode {
  return (
    <>
      <bdi className="wrap-anywhere">{fieldLabel(slot.field)}</bdi>
      {slot.empty && <span className="font-normal text-muted-foreground">{t('form.optional')}</span>}
    </>
  )
}

/** A value beside another: what a person typed, or what somebody else has saved. */
export function Shown({ slot, held }: { slot: Slot; held: Held }) {
  const { field } = slot
  const value = typeof held === 'string' ? (read(slot, held).value ?? held) : held
  const doc = useMemo(() => ({ [field.name]: value }), [field.name, value])
  const labels = useRefLabels(
    useMemo(() => [field], [field]),
    useMemo(() => [doc], [doc]),
  )
  const ref = refOf(field, doc)
  if (held === '') return t('value.none')
  if (ref !== undefined) return textOfLabel(labelOf(labels, ref.href, ref.id))
  return textOf(field, value)
}

const textOf = (field: FieldDoc, value: unknown): string => (isEnum(field) ? words(formatValue(field, value)) : formatValue(field, value))

/** Both have changed the field: the two side by side, and which of them the form holds. */
function BothChanged({ slot, clash, held, onPick }: { slot: Slot; clash: Clash; held: Held; onPick: (held: Held) => void }) {
  const sides = [
    ['mine', clash.mine],
    ['theirs', clash.theirs],
  ] as const
  return (
    <div className={cn(TYPED, 'flex flex-col gap-3 rounded-md border border-warning p-3 text-sm')}>
      <p className="font-medium">{t('form.both')}</p>
      <dl className="grid gap-3 sm:grid-cols-2">
        {sides.map(([side, one]) => (
          <div key={side} className="min-w-0">
            <dt className="text-muted-foreground">{t(`form.${side}`)}</dt>
            <dd className="max-h-40 overflow-y-auto wrap-anywhere whitespace-pre-wrap">
              <bdi>
                <Shown slot={slot} held={one} />
              </bdi>
            </dd>
          </div>
        ))}
      </dl>
      <Choices
        label={t('form.which', { field: fieldLabel(slot.field) })}
        choices={sides.map(([side]) => ({ value: side, label: t(`form.take-${side}`) }))}
        value={sides.find(([, one]) => isSame(one, held))?.[0]}
        onPick={(side) => {
          if (side !== undefined) onPick(side === 'mine' ? clash.mine : clash.theirs)
        }}
      />
    </div>
  )
}

/** What a JSON text is so far, said quietly while it is typed. */
function jsonSoFar(text: string): string {
  if (text.trim() === '') return t('form.hint-json')
  try {
    parseJson(text)
  } catch {
    return t('form.json-part')
  }
  return t('form.json-whole')
}

export function FormField(props: FormFieldProps) {
  const { slot, doc } = props
  return slot.why === undefined ? <Written {...props} /> : doc === undefined ? null : <ReadOnly slot={slot} doc={doc} />
}

const oneOf = (field: FieldDoc): readonly string[] => (Array.isArray(field.options) ? (field.options as readonly unknown[]).map(String) : [])

function Written({ slot, control, doc, collection, first, clash, onSending, onFault, onRetype }: FormFieldProps) {
  const { field, kind, empty } = slot
  const id = useId()
  const secret = field.writeOnly === true && kind !== 'file'
  const [asked, setAsked] = useState(false)
  const {
    field: { value, onChange, onBlur, ref },
    fieldState: { error },
  } = useController({ name: field.name, control })
  /** A field that was only passed by is not found fault with before the form is sent, and what the service has said of it stays. */
  const typed = useRef(false)
  const change = (held: Held) => {
    typed.current = true
    if (error !== undefined) onRetype()
    onChange(held)
  }
  const leave = (held: Held) => {
    if (!typed.current) return
    typed.current = false
    onBlur()
    const fault = faultOf(slot, held, first)
    if (fault !== undefined) onFault(fault)
  }
  const left = () => {
    leave(value)
  }
  const text = typeof value === 'string' ? value : ''
  const [about, wrong] = [`${id}about`, `${id}wrong`]
  const { maxLength } = field
  const count = maxLength !== undefined && (kind === 'text' || kind === 'long') && text.length > maxLength * NEARLY ? Array.from(text).length : undefined
  const falls = doc === undefined && value === '' && field.default !== undefined && !secret && kind !== 'bool' ? t('form.falls-to', { value: textOf(field, field.default) }) : undefined
  const notes = [field.description, hintOf(slot, doc === undefined, value), kind === 'json' && error === undefined ? jsonSoFar(text) : undefined, slot.unseen === true && value === '' ? t('form.unseen') : undefined, falls, count === undefined ? undefined : t('form.count', { count, max: maxLength ?? 0 })].filter((note) => note !== undefined && note !== '')
  const describedBy = [notes.length > 0 ? about : '', error === undefined ? '' : wrong].join(' ').trim()
  const joined = { 'aria-invalid': error !== undefined, ...(describedBy === '' ? {} : { 'aria-describedby': describedBy }) }
  const needed = field.required === true

  const below = (
    <>
      {notes.length > 0 && (
        <FieldDescription id={about}>
          <bdi className="wrap-anywhere">{notes.join(' ')}</bdi>
        </FieldDescription>
      )}
      {/* (no alert of its own: it is in the description of the input, and the form says it once, by the name of the field) */}
      {error?.message !== undefined && (
        <Fault id={wrong} role={undefined}>
          {error.message}
        </Fault>
      )}
      {clash !== undefined && <BothChanged slot={slot} clash={clash} held={value} onPick={change} />}
    </>
  )

  const options = kind === 'bool' ? ['true', 'false'] : oneOf(field)
  const wordOf = (option: string): string => (option === '' ? t('form.nothing') : kind === 'bool' ? t(option === 'true' ? 'value.yes' : 'value.no') : words(option))
  if ((kind === 'choice' || kind === 'bool') && options.length <= IN_SIGHT && !secret) {
    return (
      <FieldSet className="min-w-0 gap-3">
        <FieldLegend variant="label" id={id} className="mb-0 flex gap-2">
          <Label slot={slot} />
        </FieldLegend>
        <RadioGroup ref={ref} value={text} onValueChange={change} onBlur={left} aria-labelledby={id} aria-required={needed} {...joined} className="flex flex-wrap gap-x-6 gap-y-3">
          {[...options, ...(text !== '' && !options.includes(text) ? [text] : []), ...(empty ? [''] : [])].map((option) => (
            <div key={option} className="flex items-center gap-2">
              <RadioGroupItem id={`${id}${option}`} value={option} aria-invalid={error !== undefined} className="relative after:absolute after:-inset-1.5" />
              <FieldLabel htmlFor={`${id}${option}`} className="py-1 font-normal">
                <bdi>{wordOf(option)}</bdi>
              </FieldLabel>
            </div>
          ))}
        </RadioGroup>
        {below}
      </FieldSet>
    )
  }

  if (kind === 'duration') {
    return (
      <FieldSet className="min-w-0 gap-3" aria-describedby={describedBy === '' ? undefined : describedBy}>
        <FieldLegend variant="label" id={id} className="mb-0 flex gap-2">
          <Label slot={slot} />
        </FieldLegend>
        <DurationInput field={field} held={text} onChange={change} onBlur={left} inputRef={ref} invalid={error !== undefined} needed={needed} />
        {below}
      </FieldSet>
    )
  }

  const input = { id, ref, ...joined, ...(secret ? UNTOUCHED : {}) }
  const look = cn(TYPED, secret && !asked && HIDDEN)
  const day = {
    ...input,
    required: needed,
    value: text === HALF ? '' : text,
    onChange: (event: { currentTarget: HTMLInputElement }) => {
      change(event.currentTarget.value)
    },
    // half a day has no value, and its input says nothing of it but this
    onKeyUp: (event: { currentTarget: HTMLInputElement }) => {
      const held = event.currentTarget.validity.badInput ? HALF : event.currentTarget.value
      if (held !== text) change(held)
    },
    onBlur: left,
    className: cn(look, 'sm:max-w-60'),
  }
  const drawn = () => {
    switch (kind) {
      case 'choice':
      case 'bool':
        return (
          <NativeSelect {...input} required={needed} value={text} onBlur={left} onChange={(event) => { change(event.currentTarget.value) }} className={cn(look, 'text-base md:text-sm')}>
            {(empty || text === '') && <NativeSelectOption value="">{t(empty ? 'form.nothing' : 'form.choose')}</NativeSelectOption>}
            {[...options, ...(text !== '' && !options.includes(text) ? [text] : [])].map((option) => (
              <NativeSelectOption key={option} value={option}>
                {wordOf(option)}
              </NativeSelectOption>
            ))}
          </NativeSelect>
        )
      case 'ref':
        return <RefPicker {...input} field={field} value={text} onChange={change} empty={empty} aria-required={needed} />
      case 'file':
        return <FilePicker id={id} {...joined} inputRef={ref} slot={slot} collection={collection} value={value} first={first} onSending={onSending} onChange={(held) => { change(held); leave(held) }} required={needed} />
      case 'date':
        return <Input {...day} type="date" max="9999-12-31" />
      case 'time':
        return <Input {...day} type="datetime-local" max="9999-12-31T23:59:59" step={text.length > 16 ? 1 : 60} />
      case 'long':
      case 'json':
        return <Textarea spellCheck={kind === 'long'} {...input} required={needed} value={text} onBlur={left} onChange={(event) => { change(event.currentTarget.value) }} className={cn(look, 'max-h-96 min-h-24', kind === 'json' && 'font-mono')} />
      default:
        return (
          <Input
            autoComplete="off"
            autoCapitalize={field.type === 'string' ? undefined : 'none'}
            spellCheck={field.type === 'string' ? undefined : false}
            {...input}
            type="text"
            inputMode={keysOf(slot)}
            required={needed}
            value={text}
            onBlur={left}
            onChange={(event) => { change(event.currentTarget.value) }}
            className={cn(look, (kind === 'int' || kind === 'decimal') && 'tabular-nums sm:max-w-60')}
          />
        )
    }
  }
  return (
    <Field data-invalid={error !== undefined} className="min-w-0">
      <FieldLabel htmlFor={id}>
        <Label slot={slot} />
      </FieldLabel>
      <div className="flex min-w-0 items-start gap-1 *:first:min-w-0 *:first:flex-1">
        {drawn()}
        {secret && (
          <Button
            type="button"
            variant="ghost"
            size="icon"
            aria-label={t(asked ? 'form.hide' : 'form.show', { field: fieldLabel(field) })}
            onClick={() => {
              setAsked(!asked)
            }}
          >
            {asked ? <EyeOff aria-hidden="true" /> : <Eye aria-hidden="true" />}
          </Button>
        )}
      </div>
      {below}
      {kind === 'json' && doc === undefined && !secret && <DraftCheck collection={collection} slot={slot} text={text} change={change} />}
    </Field>
  )
}

/** A length of time, typed in the units a person thinks in: 14 days, 2 hours. */
function DurationInput({ field, held, onChange, onBlur, inputRef, invalid, needed }: { field: FieldDoc; held: string; onChange: (held: Held) => void; onBlur: () => void; inputRef: Ref<HTMLInputElement>; invalid: boolean; needed: boolean }) {
  const id = useId()
  const [units] = useState(() => unitsOf({ minimum: field.minimum, maximum: field.maximum, now: Number(held) || 0 }))
  const [parts, setParts] = useState(() => partsOf(Number(held) || 0, units))
  return (
    <div className="flex flex-wrap gap-3">
      {units.map((unit, i) => (
        <div key={unit} className="flex w-20 flex-col gap-1">
          <Input
            id={`${id}${unit}`}
            ref={i === 0 ? inputRef : undefined}
            type="text"
            inputMode="numeric"
            autoComplete="off"
            required={needed && i === 0}
            aria-invalid={invalid}
            value={parts[unit] ?? ''}
            placeholder="0"
            onBlur={onBlur}
            onChange={(event) => {
              const next = { ...parts, [unit]: event.currentTarget.value }
              setParts(next)
              onChange(typedOf(next))
            }}
            className={cn(TYPED, 'tabular-nums')}
          />
          <FieldLabel htmlFor={`${id}${unit}`} className="text-xs font-normal text-muted-foreground">
            {t(`form.unit-${unit}`)}
          </FieldLabel>
        </div>
      ))}
    </div>
  )
}

/** What changes a field that no form writes: the actions that this person may do, else those that the rules refuse them, with the line that says so. */
function whyStrict(field: FieldDoc, doc: Doc): string {
  const by = actionsOf(doc).filter(({ control, fields }) => control.sets === field.name || fields.some(({ name }) => name === field.name))
  if (by.length > 0) return t('form.why-strict-by', { actions: by.map(({ label }) => label).join(', ') })
  const kept = keptToSay(doc).filter(({ sets }) => sets === field.name)
  if (kept.length === 0) return t('form.why-strict')
  return kept.map(({ label, row }) => t(row === undefined ? 'form.why-strict-default' : 'form.why-strict-kept', { action: label, ...(row === undefined ? {} : { rule: rowText(row) }) })).join(' ')
}

/** A field that this form does not write: its value, and why. */
function ReadOnly({ slot: { field, why = 'may-not' }, doc }: { slot: Slot; doc: Doc }) {
  const labels = useRefLabels(
    useMemo(() => [field], [field]),
    useMemo(() => [doc], [doc]),
  )
  return (
    <Field className="min-w-0 gap-1.5">
      <FieldTitle>
        <bdi className="wrap-anywhere">{fieldLabel(field)}</bdi>
      </FieldTitle>
      <div className="min-w-0 text-sm wrap-anywhere">
        <FieldValue field={field} doc={doc} labels={labels} />
      </div>
      <FieldDescription>{why === 'strict' ? whyStrict(field, doc) : t(`form.why-${why}`)}</FieldDescription>
    </Field>
  )
}
