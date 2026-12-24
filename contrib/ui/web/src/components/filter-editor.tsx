// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// How a person sets the filter of a field, by its kind. A tick or a word acts at once; what is typed (a number, a day, a text) acts when it is applied,
// because half of it is another filter.
import { type ComponentProps, type ReactNode, type SubmitEvent, useId, useState } from 'react'
import { t } from '../i18n'
import { cn } from '../lib/cn'
import { type Day, addDays, dayOf, firstWeekday, startOf } from '../logic/days'
import { words } from '../logic/fields'
import { type Facet, type Op, type Query, accepts, chosen, dayTests, daysOf, refChoices, testsOf } from '../logic/search'
import { Choices } from './choices'
import { OptionList } from './option-list'
import { RefList } from './ref-list'
import { Button } from './ui/button'
import { Calendar } from './ui/calendar'
import { Input } from './ui/input'

export interface EditorProps {
  facet: Facet
  query: Query
  /** The tests of this field from now on; those left out are none. */
  onChange: (tests: Partial<Record<Op, string>>) => void
  /** Called after a filter that is set in one go, for the popover that closes. */
  onDone: () => void
  /** Whether there is room for a calendar; the date inputs open the one of a phone. */
  calendar: boolean
  /** The name of a record a Ref names. */
  nameOf: (facet: Facet, id: string) => string
}

export function FilterEditor(props: EditorProps) {
  switch (props.facet.kind) {
    case 'enum':
    case 'ref':
      return <Several {...props} />
    case 'bool':
      return (
        <div className="p-3">
          <Bool {...props} />
        </div>
      )
    case 'day':
      return <Days {...props} />
    case 'number':
      return <Span {...props} />
    case 'text':
      return <Exact {...props} />
    case 'none':
      return null
  }
}

/** Empty and Not empty, for a field that may have no value. */
function Emptiness({ facet, query, onChange, onDone, className }: EditorProps & { className?: string }) {
  if (!facet.ops.has('null')) return null
  return (
    <Choices
      label={t('filter.or-empty', { field: facet.label })}
      choices={[
        { value: 'true', label: t('filter.empty') },
        { value: 'false', label: t('filter.not-empty') },
      ]}
      value={testsOf(facet, query).get('null')}
      onPick={(value) => {
        onChange(value === undefined ? {} : { null: value })
        onDone()
      }}
      className={cn('border-t p-3', className)}
    />
  )
}

function Bool({ facet, query, onChange, onDone }: EditorProps) {
  const tests = testsOf(facet, query)
  return (
    <Choices
      label={facet.label}
      choices={[
        { value: 'true', label: t('value.yes') },
        { value: 'false', label: t('value.no') },
        ...(facet.ops.has('null') ? [{ value: 'empty', label: t('filter.empty') }] : []),
      ]}
      value={tests.get('null') === 'true' ? 'empty' : tests.get('eq')}
      onPick={(value) => {
        onChange(value === undefined ? {} : value === 'empty' ? { null: 'true' } : { eq: value })
        onDone()
      }}
    />
  )
}

function Several(props: EditorProps) {
  const { facet, query, onChange, nameOf } = props
  const from = refChoices(facet)
  const picked = chosen(facet, query)
  const choose = (ids: readonly string[]) => {
    onChange({ in: ids.join(',') })
  }
  const options = facet.ops.get('in')?.options
  return (
    <>
      {from === undefined ? (
        <OptionList
          label={facet.label}
          placeholder={t('filter.find-shown')}
          options={(Array.isArray(options) ? (options as readonly unknown[]) : []).map((option) => ({ value: String(option), label: words(String(option)) }))}
          chosen={picked}
          onChoose={choose}
          empty={t('filter.none-found')}
        />
      ) : (
        <RefList label={facet.label} from={from} chosen={picked} onChoose={choose} nameOf={(id) => nameOf(facet, id)} />
      )}
      <Emptiness {...props} />
    </>
  )
}

/**
 * The frame of a filter that is typed: its inputs, what is wrong with them, and the button that applies it. `whole` is false when the browser could not
 * read what an input holds (half a day, the 31st of February): the value of that input is then the empty text, as if nothing were there.
 */
function Typed({ fault, onApply, children }: { fault: string | undefined; onApply: (whole: boolean) => void; children: ReactNode }) {
  return (
    <form
      noValidate
      className="flex flex-col gap-3 p-3"
      onSubmit={(event: SubmitEvent<HTMLFormElement>) => {
        event.preventDefault()
        onApply(event.currentTarget.checkValidity())
      }}
    >
      {children}
      {fault !== undefined && (
        <p role="alert" className="text-sm text-destructive">
          {fault}
        </p>
      )}
      <Button type="submit" size="sm">
        {t('filter.apply')}
      </Button>
    </form>
  )
}

function Labelled({ label, ...input }: { label: string } & ComponentProps<typeof Input>) {
  const id = useId()
  return (
    <div className="flex min-w-0 flex-1 flex-col gap-1.5">
      <label htmlFor={id} className="text-sm font-medium">
        {label}
      </label>
      <Input id={id} {...input} />
    </div>
  )
}

function Span(props: EditorProps) {
  const { facet, query, onChange, onDone } = props
  const tests = testsOf(facet, query)
  const upper: Op = facet.ops.has('lte') ? 'lte' : 'lt'
  const [from, setFrom] = useState(tests.get('gte') ?? '')
  const [to, setTo] = useState(tests.get(upper) ?? '')
  const [fault, setFault] = useState<string>()
  const whole = facet.ops.get('gte')?.type === 'int'
  function apply() {
    const [a, b] = [from.trim(), to.trim()]
    if ((a !== '' && !accepts(facet, 'gte', a)) || (b !== '' && !accepts(facet, upper, b))) setFault(t(whole ? 'filter.whole-number' : 'filter.number'))
    else if (a !== '' && b !== '' && Number(a) > Number(b)) setFault(t('filter.order-number'))
    else {
      onChange({ gte: a, [upper]: b })
      onDone()
    }
  }
  const type = (set: (text: string) => void) => (event: { currentTarget: { value: string } }) => {
    set(event.currentTarget.value)
    setFault(undefined)
  }
  const input = { inputMode: whole ? 'numeric' : 'decimal', autoComplete: 'off', 'aria-invalid': fault !== undefined } as const
  return (
    <>
      <Typed fault={fault} onApply={apply}>
        <div className="flex gap-3">
          <Labelled label={t('filter.from-label')} value={from} onChange={type(setFrom)} {...input} />
          <Labelled label={t('filter.to-label')} value={to} onChange={type(setTo)} {...input} />
        </div>
      </Typed>
      <Emptiness {...props} />
    </>
  )
}

function Exact(props: EditorProps) {
  const { facet, query, onChange, onDone } = props
  const [text, setText] = useState(testsOf(facet, query).get('eq') ?? '')
  const [fault, setFault] = useState<string>()
  function apply() {
    if (text !== '' && !accepts(facet, 'eq', text)) {
      setFault(t('filter.unreadable'))
      return
    }
    onChange({ eq: text })
    onDone()
  }
  return (
    <>
      <Typed fault={fault} onApply={apply}>
        <Labelled
          label={t('filter.exactly', { field: facet.label })}
          value={text}
          autoComplete="off"
          aria-invalid={fault !== undefined}
          onChange={(event) => {
            setText(event.currentTarget.value)
            setFault(undefined)
          }}
        />
      </Typed>
      <Emptiness {...props} />
    </>
  )
}

const FULL_DAY = new Intl.DateTimeFormat(undefined, { dateStyle: 'full' })
/** A day as this person types one; its day is no month, so the order of the two is plain. */
const TYPED_DAY = new Intl.DateTimeFormat(undefined, { year: 'numeric', month: '2-digit', day: '2-digit' }).format(new Date(2026, 8, 17))

/** The spans of days a person asks for most, both ends within them. */
const SPANS = [
  { value: 'today', label: 'filter.today', days: 1 },
  { value: 'week', label: 'filter.last-week', days: 7 },
  { value: 'month', label: 'filter.last-month', days: 30 },
] as const

function Days(props: EditorProps) {
  const { facet, query, onChange, onDone, calendar } = props
  const set = daysOf(facet, query)
  const [from, setFrom] = useState<Day>(set.from ?? '')
  const [to, setTo] = useState<Day>(set.to ?? '')
  const [fault, setFault] = useState<string>()
  const [now] = useState(() => new Date())
  const spans = SPANS.map((span) => ({ ...span, from: dayOf(addDays(now, 1 - span.days)), to: dayOf(now) }))
  const [begin, end] = [startOf(from), startOf(to)]
  const [month, setMonth] = useState(begin ?? end ?? now)
  function apply(whole: boolean) {
    if (!whole) setFault(t('filter.whole-day', { day: TYPED_DAY }))
    else if (begin !== undefined && end !== undefined && begin > end) setFault(t('filter.order-day'))
    else {
      onChange(dayTests(facet, from, to))
      onDone()
    }
  }
  const pick = (a: Day, b: Day, typed: Day = '') => {
    setFrom(a)
    setTo(b)
    setFault(undefined)
    const day = startOf(typed)
    if (day !== undefined) setMonth(day) // the calendar goes to a day that was typed
  }
  // the browser draws a day in the way of the person, takes it typed, and opens the calendar of a phone; the calendar of this panel stands for its own on a desk
  const input = { type: 'date', max: '9999-12-31', 'aria-invalid': fault !== undefined, className: cn('px-2', calendar && '[&::-webkit-calendar-picker-indicator]:hidden') } as const
  return (
    <>
      <Choices
        label={t('filter.spans', { field: facet.label })}
        choices={spans.map((span) => ({ value: span.value, label: t(span.label) }))}
        value={spans.find((span) => span.from === set.from && span.to === set.to)?.value}
        onPick={(value) => {
          const span = spans.find((one) => one.value === value)
          onChange(dayTests(facet, span?.from, span?.to))
          onDone()
        }}
        className="border-b p-3"
      />
      <Typed fault={fault} onApply={apply}>
        <div className="flex gap-3">
          <Labelled label={t('filter.from-label')} value={from} onChange={(event) => { pick(event.currentTarget.value, to, event.currentTarget.value) }} {...input} />
          <Labelled label={t('filter.to-label')} value={to} onChange={(event) => { pick(from, event.currentTarget.value, event.currentTarget.value) }} {...input} />
        </div>
        {calendar && (
          <Calendar
            mode="range"
            weekStartsOn={firstWeekday()}
            selected={begin === undefined ? undefined : { from: begin, to: end }}
            month={month}
            onMonthChange={setMonth}
            labels={{
              labelDayButton: (date) => FULL_DAY.format(date), // the words of the calendar are English, and the day of the button is not in them as it is drawn
              labelPrevious: () => t('filter.month-before'),
              labelNext: () => t('filter.month-after'),
            }}
            onSelect={(range) => {
              pick(range?.from === undefined ? '' : dayOf(range.from), range?.to === undefined ? '' : dayOf(range.to))
            }}
            className="mx-auto p-0 [--cell-size:--spacing(7)]"
          />
        )}
      </Typed>
      <Emptiness {...props} />
    </>
  )
}
