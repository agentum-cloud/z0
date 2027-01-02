// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Whether whoever a line is for may, where the line is open: they may, they may not, or only once others have said yes. Of the last it is said that it lets nobody in by itself, and
// chosen how many have to say it and whose yes counts; who may ask for it and who may give it stands under that (rule-yes.tsx).
import { Check } from 'lucide-react'
import { use, useState } from 'react'
import { Choices, Several } from '../components/choices'
import { ChangingContext } from '../components/rule-value'
import { Line, Notes } from '../components/sentence'
import { Input } from '../components/ui/input'
import { t } from '../i18n'
import { calledAction, piecesOf, withMay } from '../logic/cells'
import { ONE_YES, type Yes, idsOf, throughYes, waitingFor, yesIn } from '../logic/questions'
import { undoneIn } from '../logic/rule-also'
import { literalAt, partsOfLine, rowAt, waitsIn } from '../logic/rule-edit'
import { useTemplates } from '../logic/templates'
import { type Place, notesOf, plain, sentence } from '../logic/words'
import { Asked, ListOfPeople, Option } from './rule-choice'
import { Advanced, Missing, Part, type PartProps, Small, doing } from './rule-parts'
import { WhoElse, operationsOf } from './rule-yes'

type MayProps = PartProps & { line: string; place: Place; isFlow: boolean }
export function MayPart({ isFlow, place, ...props }: MayProps) {
  const { changes: { asked, earlier, onLine }, changes, table, i, line } = props
  const waits = waitsIn(table, i)
  const pieces = piecesOf(table, i).filter(({ cell }) => cell === 'may')
  const effect = String(literalAt(table, `${rowAt(i)}/then/effect`))
  const value = waits ? 'yes' : effect
  // (where the yes it waits for stands among other things, the condition that says it is changed first)
  const isInside = waits && !pieces.some(({ is }) => is === 'yes')
  const loses = effect === 'allow' && (literalAt(table, `${rowAt(i)}/then/fields`) !== undefined || literalAt(table, `${rowAt(i)}/anonymous`) !== undefined)
  // (a step of a flow cites no request, so nobody's yes would ever open what waits for one)
  const offered = ['allow', 'deny', ...(isFlow && !waits ? [] : ['yes'])]
  return (
    <Part title={t('cell.may')}>
      <Choices
        label={t('cell.may')}
        value={value}
        onPick={(next) => {
          if (isInside) return
          if (next === 'allow' || next === 'deny') onLine(withMay(table, i, next, earlier), line, isFlow)
          else if (next === 'yes') onLine(waitingFor(table, i, ONE_YES, asked), line, isFlow)
        }}
        choices={offered.map((one) => ({ value: one, label: t(`line.${one}`) }))}
      />
      {waits ? <TheYes {...props} place={place} /> : (
        <Small>
          {t(`line.${effect}-what`)}
          {loses && ` ${t('line.deny-loses')}`}
        </Small>
      )}
      {isInside && <Small>{t('line.yes-inside')}</Small>}
      <Advanced changes={changes} table={table} line={line} pieces={pieces.filter(({ is }) => is === 'advanced')} place={place} />
    </Part>
  )
}

const MOST = /^[1-9]\d?$/
/** How many have to say yes, and whose yes counts. That of whoever asked never does. */
function Whose({ changes: { asked, resource, terms, turn, onTable }, table, i, yes }: PartProps & { yes: Yes }) {
  const [typed, setTyped] = useState(String(yes.n))
  const [isList, setIsList] = useState(yes.voters !== undefined)
  const templates = useTemplates(resource)
  const view = templates.state === 'ready' ? templates.data : undefined
  const one = terms.oneOf(resource)
  const put = (some: Partial<Yes>) => { onTable(waitingFor(table, i, { ...yes, ...some }, asked)) }
  const writers = asked.names.some(({ field }) => field === '$request.writers')
  const isWrong = !MOST.test(typed.trim())
  return (
    <div key={turn} className="flex min-w-0 flex-col gap-3">
      <label className="flex flex-wrap items-center gap-2">
        {t('line.votes')}
        <Input className="w-20 bg-background tabular-nums" inputMode="numeric" autoComplete="off" value={typed} aria-invalid={isWrong} onChange={(event) => { const next = event.currentTarget.value; setTyped(next); if (MOST.test(next.trim())) put({ n: Number(next) }) }} />
      </label>
      {isWrong && <p role="alert">{t('line.votes-wrong', { n: yes.n })}</p>}
      <p>{t('line.votes-never')}</p>
      <Several
        label={t('line.votes-whose')}
        chosen={[...(yes.writer ? [] : ['writer']), ...(yes.ai ? [] : ['ai'])]}
        choices={[...(writers ? [{ value: 'writer', label: t('line.votes-writer', { one }) }] : []), ...(asked.unknown ? [] : [{ value: 'ai', label: t('line.votes-person') }])]}
        onPick={(value, on) => { put(value === 'writer' ? { writer: !on } : { ai: !on }) }}
      />
      {(view?.people?.lists.length ?? 0) > 0 && view !== undefined && (
        <>
          <Asked question={t('line.voters')} value={isList ? 'list' : 'all'} onPick={(next) => { setIsList(next === 'list'); if (next !== 'list' && yes.voters !== undefined) put({ voters: undefined }) }}>
            <Option value="all" title={t('line.voters-all')} />
            <Option value="list" title={t('line.voters-list')}>{t('line.voters-list-what', { one })}</Option>
          </Asked>
          {isList && <ListOfPeople resource={view} onPick={(people, empty) => { if (people !== undefined) put({ voters: idsOf({ ...people, empty }) }) }} />}
          {isList && yes.voters === undefined && <p>{t('line.voters-open')}</p>}
        </>
      )}
    </div>
  )
}

function TheYes({ place, line, ...props }: Omit<MayProps, 'isFlow'>) {
  const { changes, table, i } = props
  const { onMore, page, names, asked, fields } = changes
  const { acts } = partsOfLine(table, i)
  const undone = undoneIn(table, i)
  const does = acts?.names ?? []
  const changing = use(ChangingContext)
  const yes = yesIn(table, i)
  const said = piecesOf(table, i).filter(({ is }) => is === 'yes').map(({ node }) => sentence(place, node))
  return (
    <>
      <p>{t('yes.what')}</p>
      {/* (how many it takes is said below, where the page has a box for it) */}
      <ChangingContext value={yes === undefined ? changing : undefined}>
        {said.map((of) => <div key={plain(of)} className="leading-7 text-muted-foreground"><Line of={of} /><Notes of={notesOf(place, of)} /></div>)}
      </ChangingContext>
      {yes !== undefined && <Whose {...props} yes={yes} />}
      <Small>{t('yes.no-stops-nothing')}</Small>
      {undone !== undefined && (
        <Missing
          says={t(`yes.undone-${undone.finds}`, { action: doing(undone.names) })}
          makes={t('yes.do-too', { action: undone.names.map(calledAction).join(', ') })}
          icon={Check}
          onPress={names === undefined ? undefined : () => { const made = throughYes(table, i, undone.names, asked, fields); onMore(made.table, made.key) }}
        />
      )}
      <WhoElse {...props} line={line} does={does} operations={operationsOf(page, does)} />
    </>
  )
}
