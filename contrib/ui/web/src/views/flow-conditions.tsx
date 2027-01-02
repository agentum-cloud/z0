// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The conditions of a flow: as they are drawn where they stand, and the box in which they are written, which is that of a line of a rule (condition-box.tsx) with the names of
// the flow. Nothing is in the flow until it is put there.
import { Pencil, Plus } from 'lucide-react'
import { type RefObject, useMemo } from 'react'
import { Draw } from '../components/drawn'
import { Button } from '../components/ui/button'
import { t } from '../i18n'
import { type Target, armsIn, heresIn, nests, stepsIn } from '../logic/flow-edit'
import { addCondition, literalAt, partsOfLine, sameTable } from '../logic/rule-edit'
import { treeOf } from '../logic/words'
import { type Boxed, Conditions } from './condition-box'
import { type Reading, readsAt, useBuild } from './flow-build'

/** The condition there is at a place. */
export function conditionAt({ definition, items }: Pick<Reading, 'definition' | 'items'>, { to, key }: Target): unknown {
  if (to === 'criteria') return literalAt(definition, '/trigger/criteria')
  if (to === 'case') return armsIn(items).find((one) => one.key === key)?.when
  const here = heresIn(items).find((one) => one.key === key)
  return to === 'when' ? here?.when : to === 'until' ? literalAt(stepsIn(definition)[here?.index ?? -1], '/wait/until') : undefined
}

const LINE = 'c'
const tableOf = (when: unknown) => ({ rows: [{ key: LINE, ...(when === undefined ? {} : { when }) }] })
/** What stands in the box of a condition when it is opened: one that is not written yet, where there is none. */
export function boxOf(when: unknown): Boxed {
  const table = when === undefined ? addCondition(tableOf(when), 0) : tableOf(when)
  return { line: LINE, table, at: partsOfLine(table, 0).conditions[0] }
}
export const isSameBox = (boxed: Boxed, when: unknown): boolean => sameTable(boxed.table, boxOf(when).table)

const NO_OPERATIONS = new Map<string, never>()
const NO_ACTIONS: readonly string[] = []
const TITLES = { when: 'build.only-when', case: 'build.when-arm', 'else-if': 'build.when-arm', branch: 'build.when-arm', criteria: 'build.only-start', until: 'build.until' } as const
const ABOUT = { when: 'build.about-when', case: 'build.about-arm', 'else-if': 'build.about-arm', branch: 'build.about-arm', criteria: 'build.about-start', until: 'build.about-until' } as const

export function FlowConditions({ of, target, boxed, pressed, onChange, onPut, onLeave }: { of: Reading; target: Target; boxed: Boxed; /** What has the focus again when it is left. */ pressed: RefObject<Element | null>; onChange: (boxed: Boxed) => void; onPut: (when: unknown) => void; onLeave: () => void }) {
  const { definition } = of
  const when = conditionAt(of, target)
  const base = useMemo(() => tableOf(when), [when])
  const { names, place } = useMemo(() => readsAt(of, target), [of, target])
  return (
    <Conditions
      boxed={boxed}
      i={0}
      base={base}
      place={place}
      names={names}
      actions={NO_ACTIONS}
      operations={NO_OPERATIONS}
      effect={target.to === 'until' || target.to === 'criteria' ? undefined : 'stops'}
      nests={(table) => nests(definition, target, literalAt(table, '/rows/0/when'))}
      title={t(TITLES[target.to])}
      about={t(ABOUT[target.to])}
      leaves={t('build.box-leaves')}
      says={t('build.box-not-yet')}
      puts={t(target.to === 'branch' ? 'build.add-branch' : target.to === 'else-if' ? 'build.add-else-if' : 'build.box-put')}
      linesOf={() => NO_ACTIONS}
      onChange={onChange}
      onPut={(table) => { onPut(literalAt(table, '/rows/0/when')) }}
      onLeave={onLeave}
      onClosed={() => {
        const from = pressed.current
        // (what was put there has the focus already, or takes it)
        if (from instanceof HTMLElement && from.isConnected && (document.activeElement === null || document.activeElement === document.body)) from.focus()
      }}
    />
  )
}

/** A condition as it stands in the flow, and the button that opens its box. */
export function ConditionOf({ target, at, none, taken }: { target: Target; /** Its place in the definition. */ at: string; /** What is said where there is none. */ none: string; /** Takes it away. */ taken?: (() => void) | undefined }) {
  const build = useBuild()
  const when = conditionAt(build, target)
  const { place } = useMemo(() => readsAt(build, target), [build, target])
  const isNone = when === undefined
  return (
    <div data-field={at} className="flex min-w-0 flex-col items-start gap-2">
      {isNone ? <p className="text-muted-foreground">{none}</p> : <div className="w-full min-w-0 leading-7 wrap-anywhere"><Draw of={treeOf(place, when)} /></div>}
      <div className="flex flex-wrap gap-2">
        <Button type="button" variant="outline" size="sm" onClick={() => { build.onBox(target) }}>
          {isNone ? <Plus aria-hidden="true" /> : <Pencil aria-hidden="true" />}
          {t(isNone ? 'line.add-condition' : 'build.change-condition')}
        </Button>
        {!isNone && taken !== undefined && <Button type="button" variant="ghost" size="sm" onClick={taken}>{t('build.take-condition')}</Button>}
      </div>
    </div>
  )
}
