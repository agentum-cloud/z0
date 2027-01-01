// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// "Add a line": five questions of which a line of a rule is made (logic/questions.ts), with what it says so far at the top, in the words of the line itself. Each answer may
// wait: what is left out stands open in the line, and nothing is saved before it is said. Nothing is in the rule until the line is put there.
import { type ReactNode, use, useId, useMemo, useState } from 'react'
import { Actors, useNamed } from '../components/actor'
import { Choices, Several } from '../components/choices'
import { SomeValues } from '../components/condition'
import { Fault } from '../components/fault'
import { Question } from '../components/question'
import { ICONS, Line, Notes, TONES, useTerms } from '../components/rule'
import { FLOWS, RecordPicker } from '../components/rule-value'
import { Button } from '../components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogTitle } from '../components/ui/dialog'
import { Input } from '../components/ui/input'
import { NativeSelect, NativeSelectOption } from '../components/ui/native-select'
import { t } from '../i18n'
import { cn } from '../lib/cn'
import { MeContext, who as whoIs } from '../logic/actors'
import { calledName, nameOf, valueWords } from '../logic/condition'
import { FactsContext } from '../logic/facts'
import { type Answers, type Asked as Known, type Does, type Listed, type Made, type Offer, byState, linesOf, numberIn, offerOf, votesIn } from '../logic/questions'
import { numberText } from '../logic/fields'
import { idsOfTable } from '../logic/rule'
import { nameOfLine, namedLines } from '../logic/line-names'
import { type Free, fieldsIn, freeIn, limitOf, refusesAI } from '../logic/rule-also'
import { isUnsaid, literalAt, partsOfLine, putAt, rowAt, sameTable, stillToSay, takeAt, unfinishedIn, waitsIn } from '../logic/rule-edit'
import { useTemplates } from '../logic/templates'
import { type Place, fieldWord, headOf, joined, placeIn, plain, rowsIn, sentence, tableWords } from '../logic/words'
import { Asked, ListOfPeople, Option } from './rule-choice'
import { calledAction, inOrder } from './rule-line'
import { type Changes, Small, doing, useNaming } from './rule-parts'

interface AskProps {
  changes: Changes
  table: unknown
  answers: Answers
  /** What was answered when they were opened. */
  begun: Answers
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

function Questions({ changes, table, answers: said, begun, onAnswer, onAdd, onLeave, onClosed }: AskProps) {
  const { resource, names = [], actions, page, terms } = changes
  const { unknown } = use(FactsContext)
  const { lists } = use(MeContext)
  const nameOfId = useNamed()
  // (the line beside which they were opened may name a flow, which is no person)
  const [only, ...others_] = said.who === 'some' ? said.people : []
  const isOfFlow = only !== undefined && others_.length === 0 && nameOfId(whoIs(only)).isFlow === true
  const given = useMemo((): Answers => (isOfFlow ? { ...said, who: 'flow', flow: only, people: [] } : said), [isOfFlow, only, said])
  const templates = useTemplates(resource)
  const view = templates.state === 'ready' ? templates.data : undefined
  const others = useMemo(() => fieldsIn(table, page.ruled.fields), [table, page])
  const asked = useMemo((): Known => ({ fields: others?.fields, resource, names, actions, steps: page.ruled.steps.map(({ name }) => name).filter((name) => actions.includes(name)), operations: page.operations, unknown, lists: (view?.people?.lists.length ?? 0) > 0, flows: lists.has(FLOWS) }), [resource, names, actions, page, unknown, view, others, lists])
  // the line that waits, which these may be to let somebody in by: where it wants a yes is an answer, and it is said what goes without one
  const waiting = rowsIn(table).findIndex((row, i) => row['key'] === given.beside && waitsIn(table, i))
  const held = (waiting < 0 || given.does !== 'allow' ? [] : (partsOfLine(table, waiting).acts?.names ?? [])).filter((name) => offerOf(given, asked).chosen?.includes(name) !== false)
  const limit = held.length === 0 ? undefined : limitOf(table, waiting, given, asked)
  const isLost = given.above === true && limit === undefined
  const answers = useMemo(() => (isLost ? { ...given, above: undefined, most: '' } : given), [isLost, given])
  const offer = offerOf(answers, asked)
  const scale = terms.fieldsOf(resource).find(({ name }) => name === offer.number?.field)?.scale
  const made = useMemo(() => linesOf(answers, asked, table, scale), [answers, asked, table, scale])
  const allTerms = useTerms(resource, useMemo(() => [made.table], [made]))
  const place = useMemo(() => placeIn(made.table, resource, allTerms ?? terms), [made, resource, allTerms, terms])
  const ids = useMemo(() => idsOfTable(tableWords(made.table, resource, allTerms ?? terms)), [made, resource, allTerms, terms])
  const free = held.length === 0 ? undefined : freeIn(made.table, waiting, made.keys, held)
  const [asking, setAsking] = useState(false)
  const [stopped, setStopped] = useState(false)
  const say = (some: Partial<Answers>) => {
    setStopped(false)
    onAnswer({ ...answers, ...some })
  }
  const leave = () => {
    if (sameTable(said, begun)) onLeave()
    else setAsking(true)
  }
  const number = numberIn(answers, offer, scale)
  const wrong = (number !== undefined && 'fault' in number) || (answers.does === 'yes' && votesIn(answers) === undefined)
  const open = answers.beside === undefined ? [] : unfinishedIn(made.table).filter(({ key }) => made.keys.includes(key)).flatMap(({ needs }) => needs.filter((need) => need === 'rest' || (need === 'which' && answers.which !== 'box')))
  const beside = answers.beside === undefined ? undefined : tableWords(table, resource, allTerms ?? terms).rows.find(({ key }) => key === answers.beside)
  const isOfMuch = offer.numbers.length > 0 || offer.given.length > 0 || answers.does === 'yes'
  const called = (fields: readonly string[]): string => plain(joined(fields.map((name) => [fieldWord(page.fields, name)]), 'and'))
  const parts = { answers, offer, place, asked, one: terms.oneOf(resource), say }
  return (
    <Actors ids={ids}>
      <Dialog open onOpenChange={leave}>
        <DialogContent
          showCloseButton={false}
          className={cn('flex max-h-[calc(100dvh-2rem)] w-full flex-col gap-0 overflow-y-auto p-0 text-sm sm:max-w-2xl [@media(min-height:35rem)]:scroll-pb-20', beside === undefined ? '[@media(min-height:35rem)]:scroll-pt-72' : '[@media(min-height:35rem)]:scroll-pt-96')}
          onCloseAutoFocus={(event) => { event.preventDefault(); onClosed() }}
          onInteractOutside={(event) => { event.preventDefault() }}
        >
          <div className="z-10 flex flex-col gap-2 border-b bg-background px-5 py-3 [@media(min-height:35rem)]:sticky [@media(min-height:35rem)]:top-0">
            <DialogTitle>{t('ask.title')}</DialogTitle>
            <DialogDescription>{t(beside === undefined ? 'ask.about' : 'ask.about-beside')}</DialogDescription>
            {beside !== undefined && allTerms !== undefined && (
              // eslint-disable-next-line jsx-a11y/no-noninteractive-tabindex -- it scrolls, and somebody without a mouse has to reach it
              <section aria-label={t('ask.beside')} tabIndex={0} className="flex flex-col rounded-lg border px-3 py-2 outline-none focus-visible:ring-2 focus-visible:ring-ring [@media(min-height:35rem)]:max-h-20 [@media(min-height:35rem)]:overflow-y-auto">
                <span className="text-xs text-muted-foreground">{t('ask.beside')}</span>
                <div className="wrap-anywhere"><Line of={beside.words} /></div>
              </section>
            )}
            {/* (its height is its own, so that no answer moves the questions under the hand) */}
            {/* eslint-disable-next-line jsx-a11y/no-noninteractive-tabindex -- it scrolls, and somebody without a mouse has to reach it */}
            <section aria-label={t('ask.so-far')} aria-live="polite" tabIndex={0} className="flex flex-col gap-2 rounded-lg bg-muted/60 p-3 outline-none focus-visible:ring-2 focus-visible:ring-ring [@media(min-height:35rem)]:h-40 [@media(min-height:35rem)]:overflow-y-auto">
              {allTerms !== undefined && <SoFar made={made} place={place} />}
            </section>
          </div>
          <div className="flex flex-col gap-5 px-5 py-4">
            <WhoAsks {...parts} names={names} view={view} table={table} />
            <May {...parts} />
            <What {...parts} />
            <Which {...parts} many={terms.many(resource)} />
            {isOfMuch && <HowMuch {...parts} scale={scale} view={view} limit={limit} />}
            {free !== undefined && <Without free={free} answers={answers} held={held} changes={changes} />}
            {others !== undefined && (answers.does === 'allow' || (answers.does === 'yes' && answers.same)) && (
              <Ask n={isOfMuch ? 6 : 5} title={t('ask.fields')}>
                <Asked titled question={t('ask.fields')} value={answers.every === true ? 'every' : 'same'} onPick={(next) => { say({ every: next === 'every' }) }}>
                  <Option value="same" title={t('ask.fields-same')}>{t('ask.fields-same-what', { name: lineCalled(place, table, others.key), fields: called(others.fields) })}</Option>
                  <Option value="every" title={t('ask.fields-every')}>{t('ask.fields-every-what', { fields: called(others.more) })}</Option>
                </Asked>
              </Ask>
            )}
            <NameOf {...parts} changes={changes} made={made} />
            {/* (in a low window the sentence has gone by, and is read again before the press) */}
            {allTerms !== undefined && <div className="flex flex-col gap-2 rounded-lg bg-muted/60 p-3 [@media(min-height:35rem)]:hidden"><SoFar made={made} place={place} /></div>}
          </div>
          <div className="z-10 flex flex-wrap items-center justify-between gap-2 border-t bg-background px-5 py-3 [@media(min-height:35rem)]:sticky [@media(min-height:35rem)]:bottom-0">
            {stopped ? <p role="alert">{t(wrong ? 'ask.wrong' : 'ask.here')}</p> : <p className="text-muted-foreground">{t('ask.not-yet')}</p>}
            <div className="ml-auto flex gap-2">
              <Button type="button" variant="outline" onClick={leave}>{t('edit.leave-it')}</Button>
              <Put made={made} changes={changes} onPut={(named) => { if (wrong || open.length > 0) setStopped(true); else onAdd(named) }} />
            </div>
          </div>
        </DialogContent>
      </Dialog>
      {asking && <Question saying={{ title: t('box.leave'), body: t('ask.leave-what'), away: t('expr.stay'), next: { label: t('box.leave-yes'), removes: true, run: onLeave } }} onAway={() => { setAsking(false) }} />}
    </Actors>
  )
}

/** What a line by its key is called on the page. */
const lineCalled = (place: Place, table: unknown, key: string): string => { const row = tableWords(table, place.ruled, place.terms).rows.find((one) => one.key === key); return row?.title ?? row?.name ?? '' }
/** That this lets somebody do without a yes what the line beside it holds back for more alone. */
function Without({ free, answers, held, changes }: { free: Free; answers: Answers; held: readonly string[]; changes: Changes }) {
  const { called } = useNaming(changes)
  const names = answers.who === 'some' ? answers.people.flatMap((id) => called(id) ?? []) : []
  const who = names.length === 0 || names.length < answers.people.length ? t('ask.them') : plain(joined(names.map((name) => [name]), 'and'))
  return <output className="rounded-md border border-warning/50 bg-warning/10 px-3 py-2 wrap-anywhere">{free === 'rest' ? t('ask.free-rest', { who, action: doing(held) }) : t('ask.free-up-to', { who, action: doing(held), n: numberText(JSON.stringify(free.n)) })}</output>
}

/** The press that ends it. A line that was given no name is called after what it says. */
function Put({ made, changes, onPut }: { made: Made; changes: Changes; onPut: (made: Made) => void }) {
  const naming = useNaming(changes)
  return (
    <Button type="button" onClick={(event) => { if (event.detail < 2) onPut({ ...made, table: namedLines(made.table, made.keys, naming) }) }}>
      {t('ask.add', { count: made.keys.length })}
    </Button>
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

function WhoAsks({ answers, offer, place, names, view, one, table, say }: QuestionProps & { names: NonNullable<Changes['names']>; view: Lists | undefined; table: unknown }) {
  const refusing = offer.alone ? [] : refusesAI(table, offer.steps)
  const rest = offer.steps.filter((name) => !refusing.some(({ names: refused }) => refused.includes(name)))
  const { who, does } = answers
  const actor = nameOf(names, '$actor.id')
  return (
    <Ask n={1} title={t('ask.who')}>
      <Asked titled question={t('ask.who')} value={who ?? ''} onPick={(next) => { say({ who: offer.whos.find((some) => some === next) }) }}>
        {offer.whos.map((value) => <Option key={value} value={value} title={t(value === 'all' && does !== 'allow' ? 'ask.who-all-deny' : `ask.who-${value}`, { one })} />)}
      </Asked>
      {who === 'some' && actor !== undefined && <SomeValues people name={actor} spot={WHO} values={answers.people} place={place} onTake={(people) => { say({ people: people.map(String) }) }} />}
      {who === 'flow' && <RecordPicker list={FLOWS} value={answers.flow ?? ''} label={t('ask.flow')} onChange={(flow) => { say({ flow }) }} />}
      {who === 'list' && view !== undefined && <ListOfPeople resource={view} onPick={(people, empty) => { say({ list: listed(people, empty) }) }} />}
      {offer.kinds && who !== undefined && (
        <>
          <Choices label={t('ask.how')} value={offer.alone ? 'alone' : 'also'} onPick={(next) => { if (next !== undefined) say({ alone: next === 'alone' }) }} choices={['alone', 'also'].map((value) => ({ value, label: t(`ask.${value}`) }))} />
          <Small>{refusing.length === 0 ? t(offer.alone ? 'ask.alone-what' : 'ask.also-what') : [...refusing.map(({ key, names: refused }) => t('ask.also-refused', { name: lineCalled(place, table, key), action: doing(refused) })), ...(rest.length === 0 ? [] : [t('ask.also-rest', { action: doing(rest) })])].join(' ')}</Small>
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
      <Asked titled question={t('ask.which', { many })} value={isOffered || which === '' ? which : 'all'} onPick={(next) => { say({ which: next, states: [] }) }}>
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

function HowMuch({ answers, offer, place, scale, view, limit, one, say }: QuestionProps & { scale: number | undefined; view: Lists | undefined; limit: ReturnType<typeof limitOf> }) {
  const { numbers, number } = offer
  const { does } = answers
  const id = useId()
  const typed = numberIn(answers, offer, scale)
  const fault = typed !== undefined && 'fault' in typed ? typed.fault : undefined
  const isAllow = does === 'allow'
  const title = t(isAllow ? 'ask.most' : 'ask.least')
  return (
    <Ask n={5} title={number === undefined ? t('ask.votes') : title}>
      {offer.given.length > 0 && <Small>{t('ask.given', { names: offer.given.map((some) => `“${calledName(place, some)}”`).join(', ') })}</Small>}
      {number !== undefined && (
        <div className="flex flex-col gap-1">
          <div className="flex flex-wrap items-center gap-2">
            {numbers.length > 1 ? (
              <NativeSelect aria-label={t('ask.number')} value={number.field} onChange={(event) => { say({ number: event.target.value, ...(answers.above === true ? { most: '', above: undefined } : {}) }) }}>
                {numbers.map((some) => <NativeSelectOption key={some.field} value={some.field}>{calledName(place, some)}</NativeSelectOption>)}
              </NativeSelect>
            ) : <span>{calledName(place, number)}</span>}
            <span>{t(isAllow ? 'ask.up-to' : 'ask.above')}</span>
            <Input className="w-40 tabular-nums" aria-label={`${calledName(place, number)} ${t(isAllow ? 'ask.up-to' : 'ask.above')}`} inputMode="decimal" autoComplete="off" value={answers.above === true ? '' : answers.most} aria-invalid={fault !== undefined} aria-describedby={fault !== undefined ? `${id}-fault` : answers.beside === undefined ? `${id}-empty` : undefined} onChange={(event) => { say({ most: event.currentTarget.value, above: undefined }) }} />
          </div>
          {offer.asksNone && answers.above !== true && fault === undefined && (
            <>
              <Several label={t('ask.none')} chosen={(answers.none ?? !isAllow) ? ['none'] : []} choices={[{ value: 'none', label: t(`ask.none-${does}`, { field: calledName(place, number).toLocaleLowerCase() }) }]} onPick={(_, on) => { say({ none: on }) }} />
              <Small>{t((answers.none ?? !isAllow) ? `ask.none-${does}-yes` : `ask.none-${does}-no`)}</Small>
            </>
          )}
          {fault !== undefined ? <Fault id={`${id}-fault`}>{fault}</Fault> : answers.most.trim() !== '' && answers.above !== true ? null : answers.beside !== undefined ? (
            <Several
              label={t('ask.unlimited')}
              chosen={answers.above === true ? ['yes'] : answers.unlimited === true ? ['none'] : []}
              choices={[...(limit === undefined ? [] : [{ value: 'yes', label: t('ask.only-yes', { n: numberText(JSON.stringify(limit.n)) }) }]), { value: 'none', label: t(isAllow ? 'ask.unlimited-allow' : 'ask.unlimited-above') }]}
              onPick={(value, on) => { say(value === 'yes' && on ? (limit?.answer ?? {}) : { most: '', above: undefined, none: undefined, unlimited: value === 'none' && on }) }}
            />
          ) : <Small id={`${id}-empty`}>{t(isAllow ? 'ask.no-limit' : 'ask.no-least')}</Small>}
        </div>
      )}
      {does === 'yes' && (
        <div className="flex min-w-0 flex-col gap-3">
          <label className="flex flex-wrap items-center gap-2">
            {t('ask.votes')}
            <Input className="w-20 tabular-nums" inputMode="numeric" autoComplete="off" value={answers.votes} aria-invalid={votesIn(answers) === undefined} onChange={(event) => { say({ votes: event.currentTarget.value }) }} />
          </label>
          <p>{t('ask.votes-never')}</p>
          <p>{t('yes.no-stops-nothing')}</p>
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
          <Asked question={t('ask.then')} value={answers.same ? 'same' : 'nobody'} onPick={(next) => { say({ same: next === 'same' }) }}>
            <Option value="nobody" title={t('ask.then-nobody')} />
            <Option value="same" title={t('ask.then-same')}>{t('ask.then-same-what')}</Option>
          </Asked>
        </div>
      )}
    </Ask>
  )
}

/** What the line is called: whoever is refused reads it. Where nothing is said it stands there already, made of the answers. */
function NameOf({ answers, made, changes, say }: QuestionProps & { made: Made; changes: Changes }) {
  const id = useId()
  const named = nameOfLine(made.table, rowsIn(made.table).findIndex((row) => row['key'] === made.keys[0]), useNaming(changes))
  return (
    <div className="flex flex-col gap-1 border-t pt-4">
      <label htmlFor={id} className="font-medium">{t('edit.line-title')}</label>
      <Input id={id} value={answers.title} maxLength={120} autoComplete="off" placeholder={answers.title.trim() === '' ? named : undefined} onChange={(event) => { say({ title: event.currentTarget.value }) }} />
      {answers.does !== 'allow' && <Small>{t('edit.title-refused')}</Small>}
    </div>
  )
}
