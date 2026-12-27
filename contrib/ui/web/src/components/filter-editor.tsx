// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// How a person sets the filter of a field, by its kind. A tick or a word acts at once; what is typed (a number, a day, a text) acts when it is applied,
// because half of it is another filter.
import { type ComponentProps, type ReactNode, type SubmitEvent, useId, useState } from 'react'
import { t } from '../i18n'
import { cn } from '../lib/cn'
import { type Day, addDays, dayOf, firstWeekday, startOf } from '../logic/days'
import { words } from '../logic/fields'
import { decimalOf, keysOfNumber, twoWays } from '../logic/form'
import { type Facet, type Op, type Query, accepts, chosen, dayTests, daysOf, refChoices, testsOf } from '../logic/search'
import { Choices } from './choices'
import { Fault } from './fault'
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

type End = 'from' | 'to'
/** What is wrong with a filter, and with which of its inputs: with both, when it is their order. */
interface Wrong {
  readonly said: string
  readonly at: readonly End[]
}

/** What says at an input that it is the one that is wrong, and how: `id` is that of the fault. */
const saysWrong = (wrong: Wrong | undefined, end: End, id: string) => (wrong?.at.includes(end) === true ? { 'aria-invalid': true, 'aria-describedby': id } : {})

/**
 * The frame of a filter that is typed: its inputs, what is wrong with them, and the button that applies it. `half` are the inputs the browser could not
 * read (half a day, the 31st of February), by their names: the value of such an input is the empty text, as if nothing were there.
 */
function Typed({ fault, id, onApply, children }: { fault: string | undefined; id: string; onApply: (half: readonly End[]) => void; children: ReactNode }) {
  return (
    <form
      noValidate
      className="flex flex-col gap-3 p-3"
      onSubmit={(event: SubmitEvent<HTMLFormElement>) => {
        event.preventDefault()
        const inputs = [...event.currentTarget.querySelectorAll('input')]
        onApply(inputs.filter((input) => !input.checkValidity()).map(({ name }) => (name === 'to' ? 'to' : 'from')))
      }}
    >
      {children}
      {fault !== undefined && <Fault id={id}>{fault}</Fault>}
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
  const id = useId()
  const [from, setFrom] = useState(tests.get('gte') ?? '')
  const [to, setTo] = useState(tests.get(upper) ?? '')
  const [fault, setFault] = useState<Wrong>()
  const whole = facet.ops.get('gte')?.type === 'int'
  function apply() {
    // (read as in a form: a person whose numbers have a comma for the point types one, and it is asked for with a point)
    const [a = '', b = ''] = [from, to].map((typed) => decimalOf(typed, whole)?.text ?? typed.trim())
    const at = [...(a !== '' && !accepts(facet, 'gte', a) ? ['from' as const] : []), ...(b !== '' && !accepts(facet, upper, b) ? ['to' as const] : [])]
    const twice = whole ? [] : ([['from', from, tests.get('gte')], ['to', to, tests.get(upper)]] as const).flatMap(([end, typed, first = '']) => { const said = twoWays(typed, first); return said === undefined ? [] : [{ said, at: [end] }] })
    if (twice[0] !== undefined) setFault(twice[0])
    else if (at.length > 0) setFault({ said: t(whole ? 'filter.whole-number' : 'filter.number'), at })
    else if (a !== '' && b !== '' && Number(a) > Number(b)) setFault({ said: t('filter.order-number'), at: ['from', 'to'] })
    else {
      onChange({ gte: a, [upper]: b })
      onDone()
    }
  }
  const type = (set: (text: string) => void) => (event: { currentTarget: { value: string } }) => {
    set(event.currentTarget.value)
    setFault(undefined)
  }
  const input = { inputMode: keysOfNumber(whole, facet.minimum), autoComplete: 'off' } as const
  return (
    <>
      <Typed fault={fault?.said} id={id} onApply={apply}>
        <div className="flex gap-3">
          <Labelled label={t('filter.from-label')} name="from" value={from} onChange={type(setFrom)} {...input} {...saysWrong(fault, 'from', id)} />
          <Labelled label={t('filter.to-label')} name="to" value={to} onChange={type(setTo)} {...input} {...saysWrong(fault, 'to', id)} />
        </div>
      </Typed>
      <Emptiness {...props} />
    </>
  )
}

function Exact(props: EditorProps) {
  const { facet, query, onChange, onDone } = props
  const [text, setText] = useState(testsOf(facet, query).get('eq') ?? '')
  const id = useId()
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
      <Typed fault={fault} id={id} onApply={apply}>
        <Labelled
          label={t('filter.exactly', { field: facet.label })}
          value={text}
          autoComplete="off"
          {...(fault === undefined ? {} : { 'aria-invalid': true, 'aria-describedby': id })}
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
  const id = useId()
  const [fault, setFault] = useState<Wrong>()
  const [now] = useState(() => new Date())
  const spans = SPANS.map((span) => ({ ...span, from: dayOf(addDays(now, 1 - span.days)), to: dayOf(now) }))
  const [begin, end] = [startOf(from), startOf(to)]
  const [month, setMonth] = useState(begin ?? end ?? now)
  function apply(half: readonly End[]) {
    if (half.length > 0) setFault({ said: t('filter.whole-day', { day: TYPED_DAY }), at: half })
    else if (begin !== undefined && end !== undefined && begin > end) setFault({ said: t('filter.order-day'), at: ['from', 'to'] })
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
  const input = { type: 'date', max: '9999-12-31', className: cn('px-2', calendar && '[&::-webkit-calendar-picker-indicator]:hidden') } as const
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
      <Typed fault={fault?.said} id={id} onApply={apply}>
        <div className="flex gap-3">
          <Labelled label={t('filter.from-label')} name="from" value={from} onChange={(event) => { pick(event.currentTarget.value, to, event.currentTarget.value) }} {...input} {...saysWrong(fault, 'from', id)} />
          <Labelled label={t('filter.to-label')} name="to" value={to} onChange={(event) => { pick(from, event.currentTarget.value, event.currentTarget.value) }} {...input} {...saysWrong(fault, 'to', id)} />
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
