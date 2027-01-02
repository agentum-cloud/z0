// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// When a line of a rule counts, where the line is open: each condition that a few words say is a card with its boxes, what the line is offered stands under them
// (logic/questions.ts), and whatever else is written in the box of the conditions (condition-box.tsx).
import { Plus, SlidersHorizontal } from 'lucide-react'
import { useEffect, useEffectEvent, useId, useRef } from 'react'
import { useNamed } from '../components/actor'
import { Several } from '../components/choices'
import { OpenCondition } from '../components/condition'
import { Line } from '../components/sentence'
import { Button } from '../components/ui/button'
import { t } from '../i18n'
import { type Piece, calledAction, openPiece, orNone, piecesOf } from '../logic/cells'
import { type Never, calledAlone, calledName, isChange, neverIn, openedOf } from '../logic/condition'
import { mayHaveNone, offersOf, sameFor, withNone, withOffer } from '../logic/questions'
import { addCondition, isUnsaid, literalAt, mayNest, partsOfLine, putAt, rowAt, takeAt } from '../logic/rule-edit'
import { type Place, actionWords, besideOf, fieldWord, isObject, joined, operand, plain, rowsIn, sentence } from '../logic/words'
import { Advanced, Empties, Part, type PartProps, Small, TakeIt } from './rule-parts'

/** Whether one of the actions of a line changes a record: what is read of it is then meant as it is and as it will be. */
export const isOfChange = (table: unknown, i: number, actions: readonly string[]): boolean => (partsOfLine(table, i).acts?.names ?? actions).some(isChange)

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

interface WhenProps extends PartProps {
  line: string
  place: Place
  isFlow: boolean
}

/** A card with its boxes: how it is compared and with what. What the page has no boxes for is read, and changed in the box of the conditions. */
function CardOf({ changes: { names = [], page, actions, onTable, onBox, turn }, table, i, line, place, piece }: Omit<WhenProps, 'isFlow'> & { piece: Piece }) {
  const { at, node, is } = piece
  const called = useNamed()
  const id = useId()
  const none = orNone(node)
  const [inner, innerAt] = [none?.node ?? node, `${at}${none?.at ?? ''}`]
  const opened = is === 'card' ? openedOf(inner, names, place) : undefined
  const mine = partsOfLine(table, i).acts?.names ?? actions
  const title = opened === undefined ? plain(sentence(place, node), (one) => called(one).text) : calledAlone(place, opened.name)
  const field = opened?.name.field ?? ''
  const isNumber = opened !== undefined && !('whole' in opened.way) && ['gt', 'gte', 'lt', 'lte', 'eq'].includes(opened.way.op) && ['int', 'decimal'].includes(opened.name.kind)
  const turned = withNone(table, i, piece, none === undefined)
  const mayNone = none !== undefined || mayNest(table, turned, i)
  const effect = literalAt(table, `${rowAt(i)}/then/effect`)
  return (
    <li data-card data-piece={at}>
      <fieldset aria-label={title} className="flex min-w-0 flex-col gap-2 rounded-md border bg-card px-3 py-2">
        <div className="flex min-w-0 items-start justify-between gap-2">
          <div className="min-w-0 flex-1">
            {opened !== undefined ? (
              <OpenCondition
                key={turn}
                called={title}
                node={inner}
                names={names}
                place={place}
                mayRead={(name) => !name.refused.some((action) => mine.includes(action))}
                isOfChange={isOfChange(table, i, actions)}
                onChange={(next, isTyped) => {
                  // (that it is empty, or is not, is not said beside "or none")
                  const isWhole = none !== undefined && isObject(next) && Object.values(next).includes(null)
                  onTable(putAt(table, isWhole ? at : innerAt, next), isTyped === true ? innerAt : undefined)
                }}
              />
            ) : is === 'card' ? (
              <div className="flex min-w-0 flex-wrap items-center gap-2 leading-7 wrap-anywhere">
                <Line of={sentence(place, node)} />
                <Button type="button" variant="ghost" size="sm" aria-label={`${t('line.change')}: ${title}`} onClick={() => { onBox(line, at) }}>{t('line.change')}</Button>
              </div>
            ) : (
              <div className="flex min-h-9 min-w-0 flex-col justify-center wrap-anywhere">
                <p className="font-medium">{t(`cell.${is}`)}</p>
                <div className="text-xs text-muted-foreground"><Line of={sentence(place, node)} /></div>
              </div>
            )}
          </div>
          <TakeIt said={is === 'card' ? title : t(`cell.${is}`)} onPress={() => { onTable(takeAt(table, at)) }} />
        </div>
        {isNumber && (none !== undefined || mayHaveNone(names, field)) && (
          <>
            <Several label={t('line.none')} chosen={none === undefined ? [] : ['none']} choices={[{ value: 'none', label: t('line.none-too', { field: calledName(place, opened.name).toLocaleLowerCase() }), why: mayNone ? undefined : `${id}-deep` }]} onPick={() => { onTable(turned) }} />
            {!mayNone && <Small id={`${id}-deep`}>{t('line.none-deep')}</Small>}
          </>
        )}
        <NeverSo never={neverIn(node, table, i, actions, page.operations)} place={place} onBefore={(before) => { onTable(putAt(table, at, before)) }} />
        {!isUnsaid(node) && none === undefined && <Empties node={node} names={names} place={place} effect={effect} />}
      </fieldset>
    </li>
  )
}

/** Conditions in short, for a press that takes all of them over. */
function useShort(place: Place): (nodes: readonly unknown[]) => string {
  const called = useNamed()
  return (nodes) => nodes.map((node) => plain(sentence(place, node), (id) => called(id).text)).join(', ')
}

export function WhenPart(props: WhenProps) {
  const { changes, table, i, line, place, isFlow } = props
  const { names, asked, actions, page, onTable, onBox, freshOf, nameOf } = changes
  const id = useId()
  const short = useShort(place)
  const pieces = piecesOf(table, i).filter(({ cell }) => cell === 'when')
  const open = openPiece(pieces, 'when')
  const cards = pieces.filter(({ is }) => is === 'card' || is === 'own' || is === 'not-own')
  const { acts } = partsOfLine(table, i)
  const isSaid = acts?.names.length !== 0
  const offers = names === undefined || !isSaid ? [] : offersOf(table, i, asked, isFlow)
  const refused = offers.filter((one) => one.refused.length > 0)
  const given = offers.filter((one) => one.isGiven === true && one.refused.length === 0)
  const isAllow = literalAt(table, `${rowAt(i)}/then/effect`) === 'allow'
  const fresh = freshOf(line)
  const origin = fresh?.beside === undefined ? -1 : rowsIn(table).findIndex((row) => row['key'] === fresh.beside)
  const same = open === undefined || origin < 0 || names === undefined ? [] : sameFor(table, origin, names)
  const steps = asked.steps.filter((name) => acts === undefined || acts.names.includes(name))
  const isOwnOpen = isAllow && !isFlow && fresh !== undefined && steps.length > 0 && isSaid && !cards.some(({ is }) => is !== 'card') && offers.some(({ is }) => is === 'not-own')
  const box = useRef<HTMLDivElement>(null)
  /** The card that was just put there, whose first box the keyboard goes on at. */
  const added = useRef<string>(undefined)
  const point = useEffectEvent(() => {
    const at = added.current
    added.current = undefined
    const card = [...(box.current?.querySelectorAll<HTMLElement>('[data-piece]') ?? [])].find((one) => one.getAttribute('data-piece') === at)
    ;(card?.querySelector<HTMLElement>('input, fieldset fieldset button') ?? card?.querySelector<HTMLElement>('button'))?.focus()
  })
  const was = useRef(table)
  useEffect(() => {
    if (was.current !== table && added.current !== undefined) point()
    was.current = table
  }, [table])
  const called = (offer: (typeof offers)[number]): string => (offer.is === 'state' || offer.is === 'number' ? calledAlone(place, offer.name) : t(`cell.${offer.is}`))
  const put = (node: unknown) => {
    const next = withOffer(table, i, node)
    added.current = next.at
    onTable(next.table)
  }
  return (
    <Part title={t('cell.when')}>
      <div ref={box} className="flex min-w-0 flex-col gap-2">
        {open !== undefined && (
          <div data-piece={open.at} className="flex min-w-0 flex-col items-start gap-2">
            <p>{t('line.needs-which')}</p>
            <div className="flex flex-wrap gap-2">
              <Button type="button" variant="outline" size="sm" className="h-auto min-h-8 whitespace-normal" onClick={() => { onTable(takeAt(table, open.at)) }}>{t('line.which-all')}</Button>
              {same.length > 0 && (
                <Button type="button" variant="outline" size="sm" className="h-auto min-h-8 max-w-full text-left whitespace-normal" onClick={() => { onTable(same.slice(1).reduce((next, node) => addCondition(next, i, node), putAt(table, open.at, same[0]))) }}>
                  {t('line.which-same', { name: nameOf(fresh?.beside ?? ''), what: short(same) })}
                </Button>
              )}
            </div>
          </div>
        )}
        {pieces.length === 0 && <p className="text-muted-foreground">{t('cell.always')}</p>}
        {cards.length > 0 && (
          <ul aria-label={t('cell.when')} className="flex min-w-0 flex-col gap-2">
            {cards.map((piece) => <CardOf key={piece.at} {...props} piece={piece} />)}
          </ul>
        )}
        <Advanced changes={changes} table={table} line={line} pieces={pieces.filter(({ is }) => is === 'advanced')} place={place}>
          {({ at, node }) => <NeverSo never={neverIn(node, table, i, actions, page.operations)} place={place} onBefore={(before) => { onTable(putAt(table, at, before)) }} />}
        </Advanced>
        {isOwnOpen && <Small>{t('line.not-own-why', { action: steps.map(calledAction).join(', '), one: place.terms.oneOf(place.ruled) })}</Small>}
        {isFlow && isAllow && cards.some(({ is }) => is === 'not-own' || is === 'own') && <Small>{t('line.flow-own')}</Small>}
        {names === undefined ? <Small>{t('line.unread')}</Small> : (
          <fieldset aria-label={t('line.add-condition')} className="flex min-w-0 flex-wrap gap-2">
            {offers.map((offer) => {
              const why = offer.refused.length > 0 ? `${id}-refused` : offer.isGiven === true ? `${id}-given` : undefined
              return (
                <Button key={offer.key} type="button" variant="outline" size="sm" aria-disabled={why !== undefined} aria-describedby={why} className="pointer-coarse:h-11 aria-disabled:cursor-default aria-disabled:opacity-50" onClick={(event) => { if (why === undefined && event.detail < 2) put(offer.node) }}>
                  <Plus aria-hidden="true" />
                  {called(offer)}
                </Button>
              )
            })}
            <Button type="button" variant="outline" size="sm" data-condition="" className="pointer-coarse:h-11" onClick={() => { onBox(line, open?.at) }}>
              <SlidersHorizontal aria-hidden="true" />
              {t('line.advanced')}
            </Button>
          </fieldset>
        )}
        {names !== undefined && !isSaid && <Small>{t('line.choose-first')}</Small>}
        {refused.length > 0 && <Small id={`${id}-refused`}>{t('line.cannot-compare', { names: refused.map((one) => `“${called(one)}”`).join(', '), actions: plain(joined(actionWords([...new Set(refused.flatMap((one) => one.refused))]), 'or')) })}</Small>}
        {given.length > 0 && <Small id={`${id}-given`}>{t('line.given', { names: given.map((one) => `“${called(one)}”`).join(', ') })}</Small>}
      </div>
    </Part>
  )
}
