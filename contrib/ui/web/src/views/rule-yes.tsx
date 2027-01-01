// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What is said of a line that holds something back until others have said yes: that it lets nobody in by itself, and who may ask for that yes and who may give it, which two
// other rules say. A line for somebody is made ready in the draft of those rules, and whoever presses for it reads it there, saves it and puts it in force: nothing here does.
import { ArrowRight, Check, CircleAlert, Eye } from 'lucide-react'
import { use, useState } from 'react'
import { useComing } from '../components/coming'
import { Link } from '../components/link'
import { rowId } from '../components/rule'
import { WhoPicker } from '../components/rule-value'
import { Alert, AlertDescription } from '../components/ui/alert'
import { Button } from '../components/ui/button'
import { t } from '../i18n'
import { type ResourcePage, useResource } from '../logic/catalogue'
import { useHypermedia } from '../logic/client'
import { nameOf } from '../logic/condition'
import { PersonContext } from '../logic/drafts'
import { FactsContext, oneOf, titleOf } from '../logic/facts'
import { member } from '../logic/fields'
import { useLoad } from '../logic/load'
import { type Puts, REQUEST, VOTE, alsoDo, draftInto, mayMake, putAsks, putGives, putSees, toSee, undoneIn } from '../logic/rule-also'
import { literalAt, partsOfLine, rowAt } from '../logic/rule-edit'
import { RULES, readInForce } from '../logic/rule-read'
import { anyOf, cites, inputsIn, plain, rowsIn } from '../logic/words'
import { Missing, Part, type PartProps, Small, doing } from './rule-parts'

/** By what name a request calls these actions of a resource: `approve_invoice`. */
const operationsOf = (page: ResourcePage, actions: readonly string[] | undefined): readonly string[] => [...page.operations.values()].filter(({ name }) => actions?.includes(name) === true).map(({ id }) => id)

/** Who may ask for a yes to these operations, and who may give one, by the rules in force; undefined until they have been read. */
function useWhoMay(operations: readonly string[]) {
  const loaded = useLoad('/decisions#in-force', readInForce)
  if (loaded.state === 'loading') return undefined
  const of = (resource: string) => (loaded.state === 'ready' && loaded.data.has(resource) ? mayMake(member(loaded.data.get(resource) ?? {}, 'table'), operations) : 'unsure')
  return { asks: of(REQUEST), gives: of(VOTE) }
}

export function TheYes(props: PartProps) {
  const { changes: { names = [], onTable, page }, table, i } = props
  const { unknown } = use(FactsContext)
  const { acts } = partsOfLine(table, i)
  const undone = undoneIn(table, i)
  return (
    <Part title={t('line.does')}>
      <p>{t('yes.what')}</p>
      {undone.length > 0 && (
        <Missing
          says={t('yes.undone', { action: doing(undone) })}
          makes={t('yes.do-too')}
          icon={Check}
          onPress={() => {
            const more = alsoDo(table, i, { writers: nameOf(names, '$request.writers') !== undefined, unknown })
            onTable(more.table, rowId(more.key))
          }}
        />
      )}
      <WhoElse {...props} does={acts?.names ?? []} operations={operationsOf(page, acts?.names)} />
    </Part>
  )
}

const Somebody = ({ label, value, onPick }: { label: string; value: string; onPick: (id: string) => void }) => (
  <fieldset className="flex min-w-0 flex-col gap-1">
    <legend className="pb-1">{label}</legend>
    <WhoPicker people value={value} label={label} onChange={onPick} />
  </fieldset>
)

/** Somebody else who may ask, and somebody else who may say yes: each a line in another rule, which is made ready there. */
function WhoElse({ changes: { resource, actions, terms, onTable, onAway }, table, i, does, operations }: PartProps & { does: readonly string[]; operations: readonly string[] }) {
  const hm = useHypermedia()
  const person = use(PersonContext)
  const facts = use(FactsContext)
  const may = useWhoMay(operations)
  const [asker, setAsker] = useState('')
  const [giver, setGiver] = useState('')
  const [fault, setFault] = useState<string>()
  const [busy, setBusy] = useState(false)
  if (operations.length === 0) return null
  const one = terms.oneOf(resource)
  const what = { action: doing(does), one, a: plain(anyOf(one)) }
  const open = (into: string, lines: readonly Puts[]) => {
    if (busy) return
    setBusy(true)
    setFault(undefined)
    void draftInto(hm, person, into, lines)
      .then((made) => {
        if ('why' in made) setFault(t(made.why, { rule: titleOf(facts, into) }))
        else onAway(made.page)
      })
      .catch(() => { setFault(t('yes.may-not', { rule: titleOf(facts, into) })) })
      .finally(() => { setBusy(false) })
  }
  const rules = [
    { into: REQUEST, said: [...(asker === '' ? [] : [t('yes.says-asks', what)]), ...(giver === '' ? [] : [t('yes.says-sees', what)])], lines: [...(asker === '' ? [] : [putAsks(asker, operations, t('yes.title-asks', what))]), ...(giver === '' ? [] : [putSees(giver, operations, t('yes.title-sees', what))])] },
    { into: VOTE, said: giver === '' ? [] : [t('yes.says-gives', what)], lines: giver === '' ? [] : [putGives(giver, operations, t('yes.title-gives', what))] },
  ]
  // (whoever says yes reads what it is to)
  const sees = giver === '' ? undefined : toSee(table, i, giver, actions)
  return (
    <div className="flex min-w-0 flex-col gap-3 pt-2">
      <h4 className="font-medium">{t('yes.who-else')}</h4>
      {may !== undefined && <p>{t(may.asks === 'owners' && may.gives === 'owners' ? 'yes.owners' : may.asks === 'owners' ? 'yes.owners-ask' : may.gives === 'owners' ? 'yes.owners-give' : 'yes.others')}</p>}
      <div className="grid min-w-0 gap-3 @lg:grid-cols-2">
        <Somebody label={t('yes.asker')} value={asker} onPick={setAsker} />
        <Somebody label={t('yes.giver')} value={giver} onPick={setGiver} />
      </div>
      {rules.filter(({ lines }) => lines.length > 0).map(({ into, said, lines }) => (
        <div key={into} className="flex min-w-0 flex-col items-start gap-2 rounded-md border px-3 py-2">
          {said.map((line) => <p key={line}>{line}</p>)}
          <Button type="button" variant="outline" size="sm" aria-disabled={busy} className="h-auto min-h-8 max-w-full whitespace-normal" onClick={(event) => { if (event.detail < 2) open(into, lines) }}>
            {t('yes.open', { rule: titleOf(facts, into) })}
            <ArrowRight aria-hidden="true" />
          </Button>
        </div>
      ))}
      {rules.some(({ lines }) => lines.length > 0) && <Small>{t('yes.open-what')}</Small>}
      {sees !== undefined && <Missing says={t('yes.blind', what)} makes={t('line.see-too')} icon={Eye} onPress={() => { onTable(sees.table, rowId(sees.key)) }} />}
      {fault !== undefined && <p role="alert" className="text-destructive">{fault}</p>}
    </div>
  )
}

/** On the page of a version: what of it waits for a yes that nobody but an owner may ask for, or give. */
export function OwnersAlone({ table, resource }: { table: unknown; resource: string }) {
  const waits = rowsIn(table).flatMap((row, i) => (literalAt(table, `${rowAt(i)}/then/effect`) === 'deny' && cites(inputsIn(table), row) ? [partsOfLine(table, i).acts?.names ?? []] : [])).flat()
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
          <Link to={RULES} className="inline-block py-0.5 underline underline-offset-4">{t('yes.alone-where', { asks: titleOf(facts, REQUEST), gives: titleOf(facts, VOTE) })}</Link>
        </p>
      </AlertDescription>
    </Alert>
  )
}
