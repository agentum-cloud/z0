// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// For whom a line of a rule is, where the line is open: somebody by name, a flow, everybody, the owners or the people in a list; how they come; and whom it leaves out. What is
// chosen takes the place of whom the line named, and of nothing else of it (logic/cells.ts).
import { use, useState } from 'react'
import { useNamed } from '../components/actor'
import { Choices, Several } from '../components/choices'
import { FLOWS, WhoList } from '../components/rule-value'
import { Line, Notes } from '../components/sentence'
import { t } from '../i18n'
import { MeContext, who as whoIs } from '../logic/actors'
import { type Subject, leftOutBy, listIn, namedBy, openPiece, piecesOf, withHow, withLeftOut, withSubject } from '../logic/cells'
import { comesIn, countOf } from '../logic/questions'
import { refusesAI } from '../logic/rule-also'
import { literalAt, ofLine, rowAt, saysWho, waitsIn } from '../logic/rule-edit'
import { useTemplates } from '../logic/templates'
import { type Place, notesOf, sentence } from '../logic/words'
import { ListOfPeople } from './rule-choice'
import { Advanced, Part, type PartProps, Small, doing } from './rule-parts'

const capital = (text: string): string => text.charAt(0).toLocaleUpperCase() + text.slice(1)

/** That a line which says nobody is for all who sign in: said wherever its conditions stand, for a rule is opened to everybody by one press too many. */
export function Everybody({ table, i }: { table: unknown; i: number }) {
  if (saysWho(table, i)) return null
  const deny = literalAt(table, `${rowAt(i)}/then/effect`) === 'deny'
  const isAlways = ofLine(table, i).length === 0
  const isOfKind = ofLine(table, i).some((node) => JSON.stringify(node).includes('"$request.kind"'))
  const everybody = t(isOfKind ? 'line.everybody-kind' : deny ? 'line.everybody-deny' : literalAt(table, `${rowAt(i)}/anonymous`) === true ? 'line.everybody-too' : 'line.everybody')
  return <p className="font-medium">{isAlways ? t('line.always', { who: everybody }) : `${capital(everybody)}.`}</p>
}

/** Whether an id is that of a flow, as far as its name is known by now. */
export function useIsFlow(): (id: string) => boolean {
  const names = useNamed()
  return (id) => names(whoIs(id)).isFlow === true
}

type Kind = 'some' | 'flow' | 'all' | 'owners' | 'list'
/** What a list of it is open for: whom the line names, or whom it leaves out. */
type Opened = 'some' | 'flow' | 'list' | 'but' | 'but-flow'

export function WhoPart({ line, place, ...props }: PartProps & { line: string; place: Place }) {
  const { changes, table, i } = props
  const { resource, asked, onLine, nameOf, actions } = changes
  const { lists } = use(MeContext)
  const isFlowId = useIsFlow()
  const pieces = piecesOf(table, i)
  const [subject, ids, out] = [pieces.find(({ is }) => is === 'subject'), namedBy(pieces), leftOutBy(pieces)]
  const advanced = pieces.filter(({ cell, is }) => cell === 'who' && is === 'advanced')
  const isOpen = openPiece(pieces, 'who') !== undefined
  const how = comesIn(table, i)
  const isFlow = ids.length > 0 && ids.every(isFlowId)
  const isList = subject !== undefined && listIn(table, subject.node) !== undefined
  const kind: Kind | undefined = isOpen ? undefined : ids.length > 0 ? (isFlow ? 'flow' : 'some') : isList ? 'list' : subject !== undefined ? 'owners' : how === 'other' || advanced.length > 0 ? undefined : 'all'
  // (a name is what a new line begins with as often as not: its list is there at once)
  const [opened, setOpened] = useState<Opened | undefined>(isOpen ? 'some' : undefined)
  const templates = useTemplates(resource)
  const view = templates.state === 'ready' ? templates.data : undefined
  const isAllow = literalAt(table, `${rowAt(i)}/then/effect`) === 'allow'
  const hasFlows = lists.has(FLOWS)
  const offered: readonly Kind[] = ['some', ...(hasFlows ? (['flow'] as const) : []), 'all', 'owners', ...((view?.people?.lists.length ?? 0) > 0 ? (['list'] as const) : [])]
  const choose = (next: Subject, isOfFlow = false) => { onLine(withSubject(table, i, next, asked.unknown), line, isOfFlow) }
  const pressed = opened === 'some' || opened === 'flow' || opened === 'list' ? opened : kind
  const names = pieces.find(({ is }) => is === 'acts')
  const refusing = how === 'also' && isAllow ? refusesAI(table, actions.filter((name) => asked.steps.includes(name) && (names === undefined || JSON.stringify(names.node).includes(`"${name}"`)))) : []
  const ofFlow = kind === 'flow' && ids.length > 0
  return (
    <Part title={t('cell.who')}>
      <Several
        label={t('cell.who')}
        chosen={pressed === undefined ? [] : [pressed]}
        choices={offered.map((value) => ({ value, label: t(value === 'all' && !isAllow ? 'line.who-all-deny' : `line.who-${value}`) }))}
        onPick={(value) => {
          if (value === 'all' || value === 'owners') {
            setOpened(undefined)
            if (value !== kind) choose(value)
          } else if (value === 'some' || value === 'flow' || value === 'list') setOpened(opened === value ? undefined : value)
        }}
      />
      {opened === 'some' && <WhoList ids={kind === 'some' ? ids : []} label={t('line.who-some')} onChoose={(next) => { choose({ ids: next }) }} />}
      {opened === 'flow' && <WhoList isOfFlows ids={kind === 'flow' ? ids : []} label={t('line.who-flow')} onChoose={(next) => { choose({ ids: next, isFlow: true }, next.length > 0) }} />}
      {opened === 'list' && view !== undefined && <ListOfPeople resource={view} onPick={(people, empty) => { if (people !== undefined) choose({ count: countOf({ ...people, empty }) }) }} />}
      {isOpen && <p>{t('line.needs-who')}</p>}
      {isList && <div className="leading-7 text-muted-foreground"><Line of={sentence(place, subject.node)} /><Notes of={notesOf(place, sentence(place, subject.node))} /></div>}
      <Everybody table={table} i={i} />
      {isAllow && !asked.unknown && !isOpen && !ofFlow && how !== 'other' && (
        <>
          <Choices label={t('line.how')} value={how === 'any' ? undefined : how} onPick={(next) => { if (next !== undefined) onLine(withHow(table, i, next === 'alone'), line, false, true) }} choices={['alone', 'also'].map((value) => ({ value, label: t(`line.${value}`) }))} />
          <Small>{refusing.length === 0 ? t(`line.${how}-what`) : refusing.map(({ key, names: refused }) => t('line.also-refused', { name: nameOf(key), action: doing(refused) })).join(' ')}</Small>
        </>
      )}
      {!isOpen && (kind === 'all' || kind === 'owners' || kind === 'list' || kind === undefined || out.length > 0) && (
        <>
          <Several
            label={t('line.but')}
            chosen={opened === 'but' || opened === 'but-flow' ? [opened] : []}
            choices={[{ value: 'but', label: t('line.but-some') }, ...(hasFlows ? [{ value: 'but-flow', label: t('line.but-flow') }] : [])]}
            onPick={(value, on) => { setOpened(on ? (value === 'but' ? 'but' : 'but-flow') : undefined) }}
          />
          {(opened === 'but' || opened === 'but-flow') && <WhoList key={opened} isOfFlows={opened === 'but-flow'} ids={out} label={t(opened === 'but' ? 'line.but-some' : 'line.but-flow')} onChoose={(next) => { onLine(withLeftOut(table, i, next), line, isFlow) }} />}
        </>
      )}
      {advanced.length > 0 && <Small>{t('line.who-stays')}</Small>}
      <Advanced changes={changes} table={table} line={line} pieces={advanced} place={place} />
      {ofFlow && waitsIn(table, i) && <Small>{t('line.flow-yes')}</Small>}
    </Part>
  )
}
