// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// "Add a line": five questions of which a line of a rule is made (logic/questions.ts), with what it says so far at the top, in the words of the line itself. Each answer may
// wait: what is left out stands open in the line, and nothing is saved before it is said. Nothing is in the rule until the line is put there.
import { type ReactNode, use, useId, useMemo, useState } from 'react'
import { Actors } from '../components/actor'
import { Choices, Several } from '../components/choices'
import { SomeValues } from '../components/condition'
import { Fault } from '../components/fault'
import { Question } from '../components/question'
import { ICONS, Line, Notes, TONES, useTerms } from '../components/rule'
import { Button } from '../components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogTitle } from '../components/ui/dialog'
import { Input } from '../components/ui/input'
import { NativeSelect, NativeSelectOption } from '../components/ui/native-select'
import { t } from '../i18n'
import { cn } from '../lib/cn'
import { calledName, nameOf, valueWords } from '../logic/condition'
import { FactsContext } from '../logic/facts'
import { type Answers, type Asked as Known, BEGIN, type Does, type Listed, type Made, type Offer, byState, linesOf, numberIn, offerOf, votesIn } from '../logic/questions'
import { idsOfTable } from '../logic/rule'
import { isUnsaid, literalAt, partsOfLine, putAt, rowAt, sameTable, stillToSay, takeAt, unfinishedIn } from '../logic/rule-edit'
import { useTemplates } from '../logic/templates'
import { type Place, headOf, placeIn, rowsIn, sentence, tableWords } from '../logic/words'
import { Asked, ListOfPeople, Option } from './rule-choice'
import { calledAction, inOrder } from './rule-line'
import { type Changes, Small, doing } from './rule-parts'

interface AskProps {
  changes: Changes
  table: unknown
  answers: Answers
  onAnswer: (answers: Answers) => void
  onAdd: (made: Made) => void
  onLeave: () => void
  /** Gives the focus back. */
  onClosed: () => void
}

/** One of the questions, by its number. */
function Ask({ n, title, children }: { n: number; title: string; children: ReactNode }) {
  const id = useId()
  return (
    <section aria-labelledby={id} className="flex min-w-0 flex-col gap-3 border-t pt-4">
      <h3 id={id} className="font-semibold">{t('ask.question', { n, title })}</h3>
      {children}
    </section>
  )
}

/** The lines so far, each under its heading. Of a line that is not finished yet stand the conditions that are, and what is still to be said. */
function SoFar({ made, place }: { made: Made; place: Place }) {
  const rows = rowsIn(made.table)
  const open = unfinishedIn(made.table)
  const words = tableWords(made.table, place.ruled, place.terms)
  return made.keys.map((key) => {
    const i = rows.findIndex((row) => row['key'] === key)
    const row = words.rows[i]
    const unfinished = open.find((one) => one.key === key)
    if (row === undefined) return null
    const head = headOf(row)
    const Icon = ICONS[head]
    const isBare = unfinished?.needs.some((one) => one === 'who' || one === 'does') === true
    return (
      <div key={key} data-made className="flex min-w-0 gap-2">
        <Icon aria-hidden="true" className={cn('mt-0.5 size-4 shrink-0', TONES[head])} />
        <div className="flex min-w-0 flex-col gap-1 wrap-anywhere">
          <span className="text-xs text-muted-foreground">{t(`rule.${head}`)}</span>
          {isBare ? partsOfLine(made.table, i).conditions.map((at) => literalAt(made.table, at)).filter((node) => !isUnsaid(node)).map((node) => <Line key={JSON.stringify(node)} of={sentence(place, node)} />) : <Said made={made} i={i} place={place} />}
          {unfinished !== undefined && <p className="text-muted-foreground">{stillToSay(unfinished)}</p>}
        </div>
      </div>
    )
  })
}
/** The sentence of a line, without what of it is still to be said. */
function Said({ made, i, place }: { made: Made; i: number; place: Place }) {
  const bare = partsOfLine(made.table, i).conditions.toReversed().reduce<unknown>((table, at) => (isUnsaid(literalAt(table, at)) ? takeAt(table, at) : table), putAt(made.table, `${rowAt(i)}/title`, undefined))
  const row = tableWords(bare, place.ruled, place.terms).rows[i]
  return row === undefined ? null : <><Line of={row.words} /><Notes of={row.notes} /></>
}

const WHO = { is: 'who' } as const

/** The questions, once it is known what there is to answer. */
export const AddLine = ({ changes, ...props }: Omit<AskProps, 'changes'> & { changes: Changes | undefined }) => (changes === undefined ? null : <Questions changes={changes} {...props} />)

function Questions({ changes, table, answers, onAnswer, onAdd, onLeave, onClosed }: AskProps) {
  const { resource, names = [], actions, page, terms } = changes
  const { unknown } = use(FactsContext)
  const templates = useTemplates(resource)
  const view = templates.state === 'ready' ? templates.data : undefined
  const asked = useMemo((): Known => ({ resource, names, actions, steps: page.ruled.steps.map(({ name }) => name).filter((name) => actions.includes(name)), operations: page.operations, unknown, lists: (view?.people?.lists.length ?? 0) > 0 }), [resource, names, actions, page, unknown, view])
  const offer = offerOf(answers, asked)
  const scale = terms.fieldsOf(resource).find(({ name }) => name === offer.number?.field)?.scale
  const made = useMemo(() => linesOf(answers, asked, table, scale), [answers, asked, table, scale])
  const allTerms = useTerms(resource, useMemo(() => [made.table], [made]))
  const place = useMemo(() => placeIn(made.table, resource, allTerms ?? terms), [made, resource, allTerms, terms])
  const ids = useMemo(() => idsOfTable(tableWords(made.table, resource, allTerms ?? terms)), [made, resource, allTerms, terms])
  const [asking, setAsking] = useState(false)
  const [stopped, setStopped] = useState(false)
  const say = (some: Partial<Answers>) => {
    setStopped(false)
    onAnswer({ ...answers, ...some })
  }
  const leave = () => {
    if (sameTable(answers, BEGIN)) onLeave()
    else setAsking(true)
  }
  const number = numberIn(answers, offer, scale)
  const wrong = (number !== undefined && 'fault' in number) || (answers.does === 'yes' && votesIn(answers) === undefined)
  const parts = { answers, offer, place, asked, one: terms.oneOf(resource), say }
  return (
    <Actors ids={ids}>
      <Dialog open onOpenChange={leave}>
        <DialogContent
          showCloseButton={false}
          className="flex max-h-[calc(100dvh-2rem)] w-full flex-col gap-0 overflow-y-auto p-0 text-sm sm:max-w-2xl [@media(min-height:35rem)]:scroll-pt-72 [@media(min-height:35rem)]:scroll-pb-20"
          onCloseAutoFocus={(event) => { event.preventDefault(); onClosed() }}
          onInteractOutside={(event) => { event.preventDefault() }}
        >
          <div className="z-10 flex flex-col gap-2 border-b bg-background px-5 py-3 [@media(min-height:35rem)]:sticky [@media(min-height:35rem)]:top-0">
            <DialogTitle>{t('ask.title')}</DialogTitle>
            <DialogDescription>{t('ask.about')}</DialogDescription>
            <section aria-label={t('ask.so-far')} aria-live="polite" className="flex flex-col gap-2 rounded-lg bg-muted/60 p-3">
              {allTerms !== undefined && <SoFar made={made} place={place} />}
            </section>
          </div>
          <div className="flex flex-col gap-5 px-5 py-4">
            <WhoAsks {...parts} names={names} view={view} />
            <May {...parts} />
            <What {...parts} />
            <Which {...parts} many={terms.many(resource)} />
            {(offer.numbers.length > 0 || answers.does === 'yes') && <HowMuch {...parts} scale={scale} view={view} />}
            <Called {...parts} />
          </div>
          <div className="z-10 flex flex-wrap items-center justify-between gap-2 border-t bg-background px-5 py-3 [@media(min-height:35rem)]:sticky [@media(min-height:35rem)]:bottom-0">
            {stopped ? <p role="alert">{t('ask.wrong')}</p> : <p className="text-muted-foreground">{t('ask.not-yet')}</p>}
            <div className="ml-auto flex gap-2">
              <Button type="button" variant="outline" onClick={leave}>{t('edit.leave-it')}</Button>
              <Button type="button" onClick={(event) => { if (event.detail >= 2) return; if (wrong) setStopped(true); else onAdd(made) }}>{t('ask.add', { count: made.keys.length })}</Button>
            </div>
          </div>
        </DialogContent>
      </Dialog>
      {asking && <Question saying={{ title: t('box.leave'), body: t('ask.leave-what'), away: t('expr.stay'), next: { label: t('box.leave-yes'), removes: true, run: onLeave } }} onAway={() => { setAsking(false) }} />}
    </Actors>
  )
}

interface QuestionProps {
  answers: Answers
  offer: Offer
  place: Place
  asked: Known
  /** What one record is called. */
  one: string
  say: (some: Partial<Answers>) => void
}
type Lists = ReturnType<typeof useTemplates> extends infer T ? (T extends { state: 'ready'; data: infer V } ? V : never) : never

const listed = (people: Parameters<Parameters<typeof ListOfPeople>[0]['onPick']>[0], empty: readonly string[]): Listed | undefined => (people === undefined ? undefined : { ...people, empty })

function WhoAsks({ answers, offer, place, names, view, one, say }: QuestionProps & { names: NonNullable<Changes['names']>; view: Lists | undefined }) {
  const { who, does } = answers
  const actor = nameOf(names, '$actor.id')
  return (
    <Ask n={1} title={t('ask.who')}>
      <Asked titled question={t('ask.who')} value={who ?? ''} onPick={(next) => { say({ who: offer.whos.find((some) => some === next) }) }}>
        {offer.whos.map((value) => <Option key={value} value={value} title={t(value === 'all' && does !== 'allow' ? 'ask.who-all-deny' : `ask.who-${value}`, { one })} />)}
      </Asked>
      {who === 'some' && actor !== undefined && <SomeValues people name={actor} spot={WHO} values={answers.people} place={place} onTake={(people) => { say({ people: people.map(String) }) }} />}
      {who === 'list' && view !== undefined && <ListOfPeople resource={view} onPick={(people, empty) => { say({ list: listed(people, empty) }) }} />}
      {offer.kinds && who !== undefined && (
        <>
          <Choices label={t('ask.how')} value={offer.alone ? 'alone' : 'also'} onPick={(next) => { if (next !== undefined) say({ alone: next === 'alone' }) }} choices={['alone', 'also'].map((value) => ({ value, label: t(`ask.${value}`) }))} />
          <Small>{t(offer.alone ? 'ask.alone-what' : 'ask.also-what')}</Small>
        </>
      )}
    </Ask>
  )
}

const DOES: readonly Does[] = ['allow', 'deny', 'yes']
function May({ answers, say }: QuestionProps) {
  return (
    <Ask n={2} title={t('ask.may')}>
      <Asked titled question={t('ask.may')} value={answers.does} onPick={(next) => { const does = DOES.find((some) => some === next); if (does !== undefined) say({ does }) }}>
        {DOES.map((value) => <Option key={value} value={value} title={t(`ask.may-${value}`)}>{t(`ask.may-${value}-what`)}</Option>)}
      </Asked>
    </Ask>
  )
}

const ANY = 'any thing' // (no action has this name: theirs have no space)
function What({ answers, offer, asked, say }: QuestionProps) {
  const { may, chosen, seen, steps } = offer
  const all = [...asked.steps, ...inOrder(may.filter((name) => !asked.steps.includes(name)))]
  return (
    <Ask n={3} title={t('ask.what')}>
      <Several
        label={t('ask.what')}
        chosen={chosen ?? [ANY]}
        choices={[...all.map((value) => ({ value, label: calledAction(value) })), ...(answers.does === 'yes' ? [] : [{ value: ANY, label: t('line.anything') }])]}
        onPick={(value, on) => {
          if (value === ANY) say({ anything: on })
          else if (on) say({ anything: false, actions: [...(answers.anything ? [] : answers.actions), value], out: answers.out.filter((name) => name !== value) })
          else say({ actions: answers.actions.filter((name) => name !== value), out: [...answers.out, value] })
        }}
      />
      {chosen === undefined && <Small>{t(asked.steps.length === 0 ? 'line.anything-what' : 'line.anything-steps', { steps: asked.steps.map(calledAction).join(', ') })}</Small>}
      {seen.length > 0 && <Small>{t('ask.seen', { action: doing(steps.length > 0 ? steps : (chosen ?? []).filter((name) => !seen.includes(name))), names: seen.map((name) => `“${calledAction(name)}”`).join(', ') })}</Small>}
      {answers.does === 'yes' && <Small>{t('ask.yes-alone')}</Small>}
    </Ask>
  )
}

function Which({ answers, offer, place, asked, one, many, say }: QuestionProps & { many: string }) {
  const { which, states } = answers
  const values = (field: string) => offer.states.find((some) => some.field === field)?.values ?? []
  const called = (field: string) => { const name = nameOf(asked.names, field); return name === undefined ? field : calledName(place, name) }
  const isOffered = which === 'all' || which === 'box' || (which === 'own' && offer.own) || offer.states.some(({ field }) => byState(field) === which)
  return (
    <Ask n={4} title={t('ask.which', { many })}>
      <Asked titled question={t('ask.which', { many })} value={isOffered ? which : 'all'} onPick={(next) => { say({ which: next, states: [] }) }}>
        <Option value="all" title={t('ask.which-all')} />
        {offer.own && <Option value="own" title={t('ask.which-own')} />}
        {offer.states.map(({ field }) => <Option key={field} value={byState(field)} title={t('ask.which-state', { field: called(field) })} />)}
        <Option value="box" title={t('ask.which-box')}>{t('ask.which-box-what')}</Option>
      </Asked>
      {offer.states.filter(({ field }) => byState(field) === which).map(({ field }) => {
        const name = nameOf(asked.names, field)
        return name === undefined ? null : <Several key={field} label={called(field)} chosen={states} choices={values(field).map((value) => ({ value, label: valueWords(place, name, value) }))} onPick={(value, on) => { say({ states: on ? [...states, value] : states.filter((some) => some !== value) }) }} />
      })}
      {offer.notOwn && (
        <>
          <Several label={t('ask.own')} chosen={answers.own ? [] : ['not']} choices={[{ value: 'not', label: t(offer.writers ? 'ask.not-written' : 'ask.not-made') }]} onPick={(_, on) => { say({ own: !on }) }} />
          <Small>{t('ask.not-own-why', { action: doing(offer.steps), one })}</Small>
        </>
      )}
    </Ask>
  )
}

function HowMuch({ answers, offer, place, scale, view, one, say }: QuestionProps & { scale: number | undefined; view: Lists | undefined }) {
  const { numbers, number } = offer
  const { does } = answers
  const id = useId()
  const typed = numberIn(answers, offer, scale)
  const fault = typed !== undefined && 'fault' in typed ? typed.fault : undefined
  const isAllow = does === 'allow'
  const title = t(isAllow ? 'ask.most' : 'ask.least')
  return (
    <Ask n={5} title={number === undefined ? t('ask.votes') : title}>
      {number !== undefined && (
        <div className="flex flex-col gap-1">
          <div className="flex flex-wrap items-center gap-2">
            {numbers.length > 1 ? (
              <NativeSelect aria-label={t('ask.number')} value={number.field} onChange={(event) => { say({ number: event.target.value }) }}>
                {numbers.map((some) => <NativeSelectOption key={some.field} value={some.field}>{calledName(place, some)}</NativeSelectOption>)}
              </NativeSelect>
            ) : <span>{calledName(place, number)}</span>}
            <span>{t(isAllow ? 'ask.up-to' : 'ask.above')}</span>
            <Input className="w-40 tabular-nums" aria-label={`${calledName(place, number)} ${t(isAllow ? 'ask.up-to' : 'ask.above')}`} inputMode="decimal" autoComplete="off" value={answers.most} aria-invalid={fault !== undefined} aria-describedby={`${id}-${fault === undefined ? 'empty' : 'fault'}`} onChange={(event) => { say({ most: event.currentTarget.value }) }} />
          </div>
          {fault !== undefined ? <Fault id={`${id}-fault`}>{fault}</Fault> : answers.most.trim() === '' && <Small id={`${id}-empty`}>{t(isAllow ? 'ask.no-limit' : 'ask.no-least')}</Small>}
        </div>
      )}
      {does === 'yes' && (
        <div className="flex min-w-0 flex-col gap-3">
          <label className="flex flex-wrap items-center gap-2">
            {t('ask.votes')}
            <Input className="w-20 tabular-nums" inputMode="numeric" autoComplete="off" value={answers.votes} aria-invalid={votesIn(answers) === undefined} onChange={(event) => { say({ votes: event.currentTarget.value }) }} />
          </label>
          <p>{t('ask.votes-never')}</p>
          <Several
            label={t('ask.votes-whose')}
            chosen={[...(answers.writer ? [] : ['writer']), ...(answers.ai ? [] : ['ai'])]}
            choices={[...(offer.writers ? [{ value: 'writer', label: t('ask.votes-writer', { one }) }] : []), ...(offer.unknown ? [] : [{ value: 'ai', label: t('ask.votes-person') }])]}
            onPick={(value, on) => { say(value === 'writer' ? { writer: !on } : { ai: !on }) }}
          />
          {offer.whos.includes('list') && view !== undefined && (
            <>
              <Asked question={t('ask.voters')} value={answers.ofList ? 'list' : 'all'} onPick={(next) => { say({ ofList: next === 'list', voters: undefined }) }}>
                <Option value="all" title={t('ask.voters-all')} />
                <Option value="list" title={t('ask.voters-list')}>{t('ask.voters-list-what', { one })}</Option>
              </Asked>
              {answers.ofList && <ListOfPeople resource={view} onPick={(people, empty) => { say({ voters: listed(people, empty) }) }} />}
            </>
          )}
        </div>
      )}
    </Ask>
  )
}

/** What the line is called: whoever is refused reads it. */
function Called({ answers, say }: QuestionProps) {
  const id = useId()
  return (
    <div className="flex flex-col gap-1 border-t pt-4">
      <label htmlFor={id} className="font-medium">{t('edit.line-title')}</label>
      <Input id={id} value={answers.title} maxLength={120} autoComplete="off" placeholder={t(`ask.title-${answers.does}`)} onChange={(event) => { say({ title: event.currentTarget.value }) }} />
      {answers.does !== 'allow' && <Small>{t('edit.title-refused')}</Small>}
    </div>
  )
}
