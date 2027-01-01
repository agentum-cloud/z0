// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What is said of a line that holds something back until others have said yes: that it lets nobody in by itself, and who may ask for that yes and who may give it, which two
// other rules say. A line for somebody is made ready in the draft of those rules, and whoever presses for it reads it there, saves it and puts it in force: nothing here does.
import { ArrowRight, Check, CircleAlert, Eye, FileClock } from 'lucide-react'
import { Fragment, use, useMemo, useState } from 'react'
import { Actors } from '../components/actor'
import { useComing } from '../components/coming'
import { Link } from '../components/link'
import { rowId } from '../components/rule'
import { WhoPicker } from '../components/rule-value'
import { Alert, AlertDescription } from '../components/ui/alert'
import { Button } from '../components/ui/button'
import { t } from '../i18n'
import { type ResourcePage, useResource } from '../logic/catalogue'
import { useHypermedia } from '../logic/client'
import { who } from '../logic/actors'
import { PersonContext, ruleDraftsBeside } from '../logic/drafts'
import { FactsContext, oneOf, titleOf } from '../logic/facts'
import { isTold, member, textOf } from '../logic/fields'
import { namedLines } from '../logic/line-names'
import { useLoad } from '../logic/load'
import { type Puts, REQUEST, type Ruled, VOTE, alsoDo, draftsInto, mayMake, putAsks, putGives, putHears, putSees, toSee, undoneIn } from '../logic/rule-also'
import { partsOfLine, waitsIn } from '../logic/rule-edit'
import { RULES, editOfRule, readInForce } from '../logic/rule-read'
import { anyOf, plain, rowsIn } from '../logic/words'
import { Missing, Part, type PartProps, Small, doing, ruledOf, useCalled } from './rule-parts'

/** By what name a request calls these actions of a resource: `approve_invoice`. */
const operationsOf = (page: ResourcePage, actions: readonly string[] | undefined): readonly string[] => [...page.operations.values()].filter(({ name }) => actions?.includes(name) === true).map(({ id }) => id)

type May = 'owners' | 'others' | 'untold'
/** Who may ask for a yes to these operations, and who may give one, by the rules in force, and the pages of those rules; undefined until they have been read. */
function useWhoMay(operations: readonly string[]) {
  const loaded = useLoad('/decisions#in-force', readInForce)
  if (loaded.state === 'loading') return undefined
  const ruleOf = (resource: string) => (loaded.state === 'ready' ? loaded.data.get(resource) : undefined)
  const of = (resource: string): May => { const version = ruleOf(resource); return version === undefined || !isTold(version, 'table') ? 'untold' : mayMake(member(version, 'table'), operations) }
  const pageOf = (resource: string): string => { const version = ruleOf(resource); return version === undefined ? RULES : `${RULES}/${textOf(version, 'decision_id')}` }
  return { asks: of(REQUEST), gives: of(VOTE), pages: { asks: pageOf(REQUEST), gives: pageOf(VOTE) } }
}

export function TheYes(props: PartProps) {
  const { changes, table, i } = props
  const { onTable, page, terms } = changes
  const ruled = ruledOf(changes, use(FactsContext).unknown)
  const called = useCalled()
  const { acts } = partsOfLine(table, i)
  const undone = undoneIn(table, i)
  const does = acts?.names ?? []
  return (
    <Part title={t('line.does')}>
      <p>{t('yes.what')}</p>
      <Small>{t('yes.no-stops-nothing')}</Small>
      {undone !== undefined && (
        <Missing
          says={t(undone.owners ? 'yes.undone-but-owners' : 'yes.undone', { action: doing(undone.names) })}
          makes={t('yes.do-too')}
          icon={Check}
          onPress={undone.mayAdd ? () => {
            const more = alsoDo(table, i, ruled, t('ask.title-allow'))
            onTable(namedLines(more.table, [more.key], terms, called), rowId(more.key))
          } : undefined}
        />
      )}
      <WhoElse {...props} ruled={ruled} does={does} operations={operationsOf(page, does)} />
    </Part>
  )
}

const Somebody = ({ label, value, onPick }: { label: string; value: string; onPick: (id: string) => void }) => (
  <fieldset className="flex min-w-0 flex-col gap-1">
    <legend className="pb-1">{label}</legend>
    <WhoPicker people value={value} label={label} onChange={onPick} />
  </fieldset>
)

type ElseProps = PartProps & { ruled: Ruled; does: readonly string[]; operations: readonly string[] }
/** Somebody else who may ask, and somebody else who may say yes: each a line in another rule, which is made ready there. */
function WhoElse(props: ElseProps) {
  const may = useWhoMay(props.operations)
  const [asker, setAsker] = useState('')
  const [giver, setGiver] = useState('')
  const ids = useMemo(() => [asker, giver].filter((id) => id !== '').map(who), [asker, giver])
  if (props.operations.length === 0) return null
  return (
    <div className="flex min-w-0 flex-col gap-3 pt-2">
      <h4 className="font-medium">{t('yes.who-else')}</h4>
      {may !== undefined && <p>{may.asks === 'owners' && may.gives === 'owners' ? t('yes.owners') : `${t(`yes.ask-${may.asks}`)} ${t(`yes.give-${may.gives}`)} ${t('yes.else')}`}</p>}
      <div className="grid min-w-0 gap-3 @lg:grid-cols-2">
        <Somebody label={t('yes.asker')} value={asker} onPick={setAsker} />
        <Somebody label={t('yes.giver')} value={giver} onPick={setGiver} />
      </div>
      <Actors ids={ids}>
        <Ready {...props} asker={asker} giver={giver} />
      </Actors>
    </div>
  )
}

/** The lines for those who were chosen, and the ways to the rules that they are in. The first press puts all of them in the drafts of both rules. */
function Ready({ changes: { resource, terms, onTable, onAway }, table, i, ruled, does, operations, asker, giver }: ElseProps & { asker: string; giver: string }) {
  const hm = useHypermedia()
  const person = use(PersonContext)
  const facts = use(FactsContext)
  const called = useCalled()
  const [fault, setFault] = useState<string>()
  const [busy, setBusy] = useState(false)
  const one = terms.oneOf(resource)
  const what = { action: doing(does), one, a: plain(anyOf(one)) }
  const titled = (key: string, id: string) => t(key, { ...what, who: called(id) ?? t('name.somebody') })
  const of = (id: string, lines: readonly (readonly [says: string, puts: Puts])[]) => (id === '' ? [] : lines)
  const rules = [
    { into: REQUEST, lines: [...of(asker, [['yes.says-asks', putAsks(asker, operations, titled('yes.title-asks', asker))]]), ...of(giver, [['yes.says-sees', putSees(giver, operations, titled('yes.title-sees', giver))]])] },
    { into: VOTE, lines: [...of(giver, [['yes.says-gives', putGives(giver, operations, titled('yes.title-gives', giver))]]), ...of(asker, [['yes.says-hears', putHears(asker, operations, titled('yes.title-hears', asker))]])] },
  ].filter(({ lines }) => lines.length > 0)
  const open = (into: string) => {
    if (busy) return
    setBusy(true)
    setFault(undefined)
    void draftsInto(hm, person, facts, rules.map(({ into: of_, lines }) => ({ resource: of_, lines: lines.map(([, puts]) => puts) })))
      .then((made) => {
        if ('why' in made) setFault(t(made.why, { rule: titleOf(facts, made.resource) }))
        else onAway(made.get(into) ?? RULES)
      })
      .catch(() => { setFault(t('yes.may-not', { rule: titleOf(facts, into) })) })
      .finally(() => { setBusy(false) })
  }
  // (whoever says yes reads what it is to)
  const sees = giver === '' ? undefined : toSee(table, i, giver, ruled, t('line.see-title'))
  return (
    <>
      {rules.map(({ into, lines }) => (
        <div key={into} className="flex min-w-0 flex-col items-start gap-2 rounded-md border px-3 py-2">
          {lines.map(([says]) => <p key={says}>{t(says, what)}</p>)}
          <Button type="button" variant="outline" size="sm" aria-disabled={busy} className="h-auto min-h-8 max-w-full whitespace-normal" onClick={(event) => { if (event.detail < 2) open(into) }}>
            {t('yes.open', { rule: titleOf(facts, into) })}
            <ArrowRight aria-hidden="true" />
          </Button>
        </div>
      ))}
      {rules.length > 0 && <Small>{t('yes.open-what')}</Small>}
      {sees !== undefined && <Missing says={sees === 'unsaid' ? `${t('yes.blind', what)} ${t('line.unsaid')}` : t('yes.blind', what)} makes={t('line.see-too')} icon={Eye} onPress={sees === 'unsaid' ? undefined : () => { onTable(namedLines(sees.table, [sees.key], terms, called), rowId(sees.key)) }} />}
      {fault !== undefined && <p role="alert" className="text-destructive">{fault}</p>}
    </>
  )
}

/** The rules that were changed in this tab and not saved, but the one of this page: a yes takes three of them, and a page that leads on says what still waits. */
export function StillWaiting({ rule }: { rule: string }) {
  const beside = ruleDraftsBeside(use(PersonContext), rule)
  if (beside.length === 0) return null
  return (
    <Alert role="note">
      <FileClock aria-hidden="true" />
      <AlertDescription className="text-foreground wrap-anywhere">
        <p>
          {t('yes.still')}{' '}
          {beside.map((one, n) => (
            <Fragment key={one.rule}>
              {n > 0 && ', '}
              <Link to={`${editOfRule(one.rule)}${one.line === '' ? '' : `#${encodeURIComponent(rowId(one.line))}`}`} className="inline-block py-0.5 underline underline-offset-4">{one.name === '' ? t('rule.one') : `“${one.name}”`}</Link>
            </Fragment>
          ))}
        </p>
      </AlertDescription>
    </Alert>
  )
}

/** On the page of a version: what of it waits for a yes that nobody but an owner may ask for, or give. */
export function OwnersAlone({ table, resource }: { table: unknown; resource: string }) {
  const waits = rowsIn(table).flatMap((_, i) => (waitsIn(table, i) ? (partsOfLine(table, i).acts?.names ?? []) : []))
  return waits.length === 0 ? null : <Alone actions={[...new Set(waits)]} resource={resource} />
}
function Alone({ actions, resource }: { actions: readonly string[]; resource: string }) {
  const facts = use(FactsContext)
  const page = useResource(resource)
  const may = useWhoMay(page === undefined || page === 'failed' ? [] : operationsOf(page, actions))
  useComing(may === undefined || page === undefined)
  if (may === undefined || page === undefined || (may.asks !== 'owners' && may.gives !== 'owners')) return null
  return (
    <Alert role="note">
      <CircleAlert aria-hidden="true" className="text-warning" />
      <AlertDescription className="text-foreground wrap-anywhere">
        <p>{t(may.asks !== 'owners' ? 'yes.alone-give' : may.gives !== 'owners' ? 'yes.alone-ask' : 'yes.alone', { action: doing(actions), a: plain(anyOf(oneOf(facts, resource))) })}</p>
        <p>
          {t('yes.alone-asks')} <Link to={may.pages.asks} className="inline-block py-0.5 underline underline-offset-4">{titleOf(facts, REQUEST)}</Link>. {t('yes.alone-gives')} <Link to={may.pages.gives} className="inline-block py-0.5 underline underline-offset-4">{titleOf(facts, VOTE)}</Link>.
        </p>
      </AlertDescription>
    </Alert>
  )
}
