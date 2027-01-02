// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The steps of a flow as they are done, from what starts it to the last: a list in the document, with the lines between drawn by the style sheet. A "+" between two steps, and in
// each arm of an "if", puts one there. What is chosen is changed in its form (flow-step.tsx), which stands beside the list, or under its step where there is no room.
import { ArrowDown, ArrowUp, Calculator, CircleAlert, Clock, GitBranch, type LucideIcon, Plus, SquareCode, TimerReset, Trash2, Zap } from 'lucide-react'
import { type ReactNode, createContext, use, useId, useMemo, useRef } from 'react'
import { Draw, Notes } from '../components/drawn'
import { ChangingContext } from '../components/rule-value'
import { Button } from '../components/ui/button'
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from '../components/ui/dropdown-menu'
import { t } from '../i18n'
import { cn } from '../lib/cn'
import { type Arm, type Here, type Slot, addElse, freeName, insertStep, moveCase, readersOf, removeArm } from '../logic/flow-edit'
import { kindOf } from '../logic/flow-faults'
import { type Step, startOf, stepWords, stepsOf } from '../logic/flow-words'
import { treeOf } from '../logic/words'
import { type Build, type Makes, START, calledKey, doesOf, faultsAt, firstNew, made, readsAt, useBuild } from './flow-build'

const KINDS: Readonly<Record<Makes, { readonly icon: LucideIcon; readonly label: string; readonly what: string }>> = {
  call: { icon: SquareCode, label: 'build.add-call', what: 'build.add-call-what' },
  compute: { icon: Calculator, label: 'compute.add', what: 'compute.what' },
  wait: { icon: TimerReset, label: 'build.add-wait', what: 'build.add-wait-what' },
  delay: { icon: Clock, label: 'build.add-delay', what: 'build.add-delay-what' },
}
export const KIND_NAMES = ['call', 'compute', 'wait', 'delay'] as const

/** A new step of this kind in its place, which is chosen then. */
function put(build: Build, slot: Slot, kind: Makes): void {
  const { definition, app, onEdit } = build
  const what = made(definition, kind)
  const stepId = freeName(definition, doesOf(what, app.terms))
  onEdit(insertStep(definition, slot, { stepId, ...what }), { chosen: stepId, aim: { to: 'form' } })
}

/** What may be put between two steps. */
function Add({ slot, label }: { slot: Slot; label: string }) {
  const build = useBuild()
  const why = useId()
  const isInArm = slot.arm !== undefined
  const plus = useRef<HTMLButtonElement>(null)
  /** What was chosen is done once the menu is gone: it keeps the keyboard until then. */
  const chosen = useRef<() => void>(undefined)
  return (
    <div className="relative flex h-12 items-center justify-center [li:last-child>&]:before:bottom-1/2 before:absolute before:inset-y-0 before:left-1/2 before:border-l-2 before:border-border">
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button ref={plus} type="button" variant="outline" size="icon-sm" className="relative z-1 bg-background dark:bg-background dark:hover:bg-accent pointer-coarse:size-11" aria-label={label} data-plus>
            <Plus aria-hidden="true" />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent
          align="center"
          className="w-80 max-w-[calc(100vw-2rem)]"
          onCloseAutoFocus={(event) => {
            const run = chosen.current
            if (run === undefined) return
            event.preventDefault()
            chosen.current = undefined
            plus.current?.focus()
            run()
          }}
        >
          {KIND_NAMES.map((kind) => {
            const { icon: Picture, label: name, what } = KINDS[kind]
            return (
              <DropdownMenuItem key={kind} className="items-start gap-3 py-2" onSelect={() => { chosen.current = () => { put(build, slot, kind) } }}>
                <Picture aria-hidden="true" className="mt-0.5" />
                <span className="min-w-0"><span className="block font-medium">{t(name)}</span><span className="block text-xs text-muted-foreground">{t(what)}</span></span>
              </DropdownMenuItem>
            )
          })}
          <DropdownMenuItem className="items-start gap-3 py-2 aria-disabled:opacity-60" aria-disabled={isInArm} aria-describedby={isInArm ? why : undefined} onSelect={(event) => { if (isInArm) event.preventDefault(); else chosen.current = () => { build.onBox({ to: 'branch', part: slot.part }) } }}>
            <GitBranch aria-hidden="true" className="mt-0.5" />
            <span className="min-w-0"><span className="block font-medium">{t('build.add-if')}</span><span id={why} className="block text-xs text-muted-foreground">{t(isInArm ? 'build.no-if-in-arm' : 'build.add-if-what')}</span></span>
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
    </div>
  )
}

/** The form of what is chosen, where it stands under that. */
const UnderContext = createContext<ReactNode>(null)
function Under({ of }: { of: string }): ReactNode {
  const under = use(UnderContext)
  return useBuild().chosen === of ? under : null
}

/** What is chosen and can be: its name, and what it does. */
function Card({ of, icon: Picture, number, name, what, children }: { of: string; icon: LucideIcon; number?: number; name: string; what: string; children?: ReactNode }) {
  const { chosen, onChoose } = useBuild()
  const isChosen = chosen === of
  return (
    <>
      <div id={`build-${of}`} data-card data-chosen={isChosen} className="min-w-0 scroll-mt-24 rounded-xl border bg-card shadow-xs data-[chosen=true]:border-primary data-[chosen=true]:ring-1 data-[chosen=true]:ring-primary">
        <button type="button" aria-current={isChosen ? 'step' : undefined} className="flex w-full min-w-0 cursor-pointer items-start gap-3 rounded-xl p-3 text-left hover:bg-accent focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring" onClick={() => { onChoose(of, { to: 'form' }) }}>
          <span className="flex size-9 shrink-0 items-center justify-center rounded-lg bg-muted"><Picture aria-hidden="true" className="size-4" /></span>
          <span className="min-w-0 flex-1 wrap-anywhere">
            <span className="block font-medium"><bdi>{number === undefined ? name : t('build.numbered', { n: number, name })}</bdi></span>
            {what !== '' && what !== name && <span className="block text-sm text-muted-foreground"><bdi>{what}</bdi></span>}
          </span>
        </button>
        {children}
      </div>
      <Under of={of} />
    </>
  )
}

/** What is still to be said there, or is wrong, as it is seen from afar. */
function Marks({ at }: { at: string }) {
  const { faults } = useBuild()
  const mine = faultsAt(faults, at).filter(({ is }) => is !== 'note')
  const wrong = mine.filter(({ is }) => is === 'wrong')
  if (mine.length === 0) return null
  return (
    <div className="flex min-w-0 items-start gap-1.5 border-t px-3 py-2 text-sm wrap-anywhere">
      <CircleAlert aria-hidden="true" className={wrong.length > 0 ? 'mt-0.5 size-4 shrink-0 text-destructive' : 'mt-0.5 size-4 shrink-0 text-warning'} />
      <div className="min-w-0">{(wrong.length > 0 ? wrong : mine.slice(0, 1)).map(({ at: place, detail }) => <p key={`${place} ${detail}`}>{detail}</p>)}</div>
    </div>
  )
}

function Conditions({ said, when, of }: { /** Over the condition of a step; that of an arm stands under its name. */ said?: string; when: unknown; of: Parameters<typeof readsAt>[1] }) {
  const build = useBuild()
  const { place } = useMemo(() => readsAt(build, of), [build, of])
  if (when === undefined) return null
  return <div className={cn('flex min-w-0 flex-col gap-1 text-sm wrap-anywhere', said === undefined ? 'px-2' : 'border-t px-3 py-2')}>{said !== undefined && <p className="text-xs text-muted-foreground">{said}</p>}<div><ChangingContext value={undefined}><Draw of={treeOf(place, when)} /></ChangingContext></div></div>
}

const ICONS = { compute: Calculator, call: SquareCode, wait: TimerReset, delay: Clock, open: CircleAlert } as const
function StepCard({ here }: { here: Here }) {
  const { definition, app } = useBuild()
  const kind = kindOf(here.step, app)
  const words = stepWords(definition, stepsOf(definition)[here.index] as Step, app.terms)
  const what = kind === 'open' || here.step['operationId'] === '' ? t('build.choose-what') : words.title
  // (what it waits for, and what it gives: the record it is about, and when it is done, stand elsewhere)
  const brief = words.notes.filter(({ name }) => / (until|at-most|body .+|cell .+)$/.test(name) || (kind === 'call' && / expects \d+$/.test(name)) || (kind === undefined && !/ when$/.test(name)))
  return (
    <Card of={here.key} icon={kind === undefined ? SquareCode : ICONS[kind]} number={here.index + 1} name={calledKey(here.key)} what={what}>
      {brief.length > 0 && <div className="border-t px-3 py-2 text-sm wrap-anywhere"><ChangingContext value={undefined}><Notes of={brief} /></ChangingContext></div>}
      <Conditions said={t('flow.only-when')} when={here.when} of={useMemo(() => ({ to: 'when', key: here.key }), [here.key])} />
      {words.steps.length > 0 && <ol aria-label={t('flow.steps-of', { name: words.name })} className="border-t px-3 py-2 text-sm wrap-anywhere">{words.steps.map((one) => <li key={one.id}><bdi>{one.name}</bdi> <bdi className="text-muted-foreground">{one.title}</bdi>{one.notes.some(({ name }) => name.includes(' cell ')) && <Notes of={one.notes} />}</li>)}</ol>}
      <Marks at={`/steps/${String(here.index)}`} />
    </Card>
  )
}

/** What a flow is asked before an arm goes, with its steps. */
function askToTake(build: Build, arm: Arm, steps: readonly Here[]): void {
  const { definition, onAsk, onEdit } = build
  const ids = steps.map(({ step }) => String(step['stepId']))
  const readers = readersOf(definition, ids)
  onAsk({
    title: t('build.take-arm', { arm: t(`build.arm-${arm.is}`) }),
    body: [t('build.take-arm-steps', { count: steps.length, names: steps.map(({ key }) => `“${calledKey(key)}”`).join(', ') }), ...(readers.length === 0 ? [] : [t('build.read-by', { names: readers.map((id) => `“${calledKey(id)}”`).join(', ') })])],
    yes: t('build.take-away'),
    run: () => { onEdit(removeArm(definition, arm), { chosen: START, aim: { to: 'card' }, said: t('build.arm-gone') }) },
  })
}

/** A button of an arm that is a picture alone. */
const OnArm = ({ name, label, icon: Picture, isIdle = false, by, onPress }: { name: string; label: string; icon: LucideIcon; isIdle?: boolean; /** The way it moves the arm. */ by?: 1 | -1; onPress: () => void }) => (
  <Button type="button" variant="ghost" size="icon" className="size-8 aria-disabled:cursor-default aria-disabled:opacity-40 pointer-coarse:size-11" aria-disabled={isIdle} data-move={by} aria-label={`${label}: ${name}`} title={label} onClick={(event) => { if (!isIdle && event.detail < 2) onPress() }}>
    <Picture aria-hidden="true" />
  </Button>
)

function ArmOf({ arm, steps }: { arm: Arm; steps: readonly Here[] }) {
  const build = useBuild()
  const { definition, onEdit, onChoose, chosen } = build
  const name = t(`build.arm-${arm.is}`)
  const last = arm.of - (arm.hasElse ? 2 : 1)
  const of = useMemo(() => ({ to: 'case', key: arm.key }) as const, [arm.key])
  // (the arm is known by its first step, which goes with it)
  const move = (by: 1 | -1) => { onEdit(moveCase(definition, arm, by), { chosen: arm.key, aim: { to: 'move', by }, said: t('build.arm-moved', { n: arm.n + 1 + by }) }) }
  return (
    <section aria-label={t('build.arm-of', { arm: name, n: arm.n + 1 })} className="min-w-0 rounded-xl border bg-muted/40 p-3">
      <div id={`build-${arm.key}`} data-card data-chosen={chosen === arm.key} className="flex min-w-0 flex-col gap-2 rounded-lg data-[chosen=true]:ring-1 data-[chosen=true]:ring-primary">
        <div className="flex min-w-0 items-center justify-between gap-2">
          <button type="button" aria-current={chosen === arm.key ? 'step' : undefined} className="flex min-h-9 min-w-0 cursor-pointer items-center gap-2 rounded-lg px-2 font-medium hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring" onClick={() => { onChoose(arm.key, { to: 'form' }) }}>
            <GitBranch aria-hidden="true" className="size-4 shrink-0" />
            {name}
          </button>
          <div className="flex">
            {arm.is !== 'else' && <><OnArm name={name} label={t('build.move-up')} icon={ArrowUp} by={-1} isIdle={arm.n === 0} onPress={() => { move(-1) }} /><OnArm name={name} label={t('build.move-down')} icon={ArrowDown} by={1} isIdle={arm.n >= last} onPress={() => { move(1) }} /></>}
            <OnArm name={name} label={t('build.take-away')} icon={Trash2} onPress={() => { askToTake(build, arm, steps) }} />
          </div>
        </div>
        <Conditions when={arm.when} of={of} />
      </div>
      <Under of={arm.key} />
      <ol aria-label={t('build.steps-in', { arm: name })} className="mt-2 flex min-w-0 flex-col">
        <li><Add slot={{ part: arm.part, arm: arm.n, n: 0 }} label={t('build.add-first', { arm: name })} /></li>
        {steps.map((here, n) => (
          <li key={here.key}>
            <StepCard here={here} />
            <Add slot={{ part: arm.part, arm: arm.n, n: n + 1 }} label={t('build.add-after', { name: calledKey(here.key) })} />
          </li>
        ))}
      </ol>
    </section>
  )
}
/** `under`: the form of what is chosen, where it stands under that and not beside the list. */
export function Steps({ under }: { under: ReactNode }) {
  const build = useBuild()
  const { items, definition, app, onBox, onEdit } = build
  const starts = startOf(definition, app.terms)
  return (
    <UnderContext value={under}>
      <ol aria-label={t('build.steps')} className="flex min-w-0 flex-col">
        <li>
          <Card of={START} icon={Zap} name={starts.starts} what={t('flow.starts')}>
            {starts.notes.length > 0 && <div className="border-t px-3 py-2 text-sm wrap-anywhere"><ChangingContext value={undefined}><Notes of={starts.notes} /></ChangingContext></div>}
            <Marks at="/trigger" />
          </Card>
          <Add slot={{ part: 0 }} label={t('build.add-at-start')} />
        </li>
        {items.map((item) => {
          const isCard = 'here' in item
          const [first] = isCard ? [] : item.arms
          return (
            <li key={isCard ? item.here.key : (first?.arm.key ?? '')}>
              {isCard ? <StepCard here={item.here} /> : (
                <fieldset aria-label={t('build.add-if')} data-branch className="flex min-w-0 flex-col gap-2 rounded-2xl border border-dashed p-2">
                  {item.arms.map(({ arm, steps }) => <ArmOf key={arm.key} arm={arm} steps={steps} />)}
                  <div className="flex flex-wrap gap-2">
                    <Button type="button" variant="outline" size="sm" onClick={() => { onBox({ to: 'else-if', part: item.part }) }}><Plus aria-hidden="true" />{t('build.add-else-if')}</Button>
                    {first?.arm.hasElse === false && <Button type="button" variant="outline" size="sm" onClick={() => { const edit = addElse(definition, item.part); onEdit(edit, firstNew(items, edit)) }}><Plus aria-hidden="true" />{t('build.add-else')}</Button>}
                  </div>
                </fieldset>
              )}
              <Add slot={{ part: item.part + 1 }} label={isCard ? t('build.add-after', { name: calledKey(item.here.key) }) : t('build.add-after-if')} />
            </li>
          )
        })}
        {items.length === 0 && (
          <li className="flex flex-col items-center gap-3 rounded-xl border border-dashed p-4 text-center text-sm text-muted-foreground">
            {t('build.empty')}
            <div className="flex flex-wrap justify-center gap-2">
              {KIND_NAMES.map((kind) => { const { icon: Picture, label } = KINDS[kind]; return <Button key={kind} type="button" variant="outline" size="sm" onClick={() => { put(build, { part: 0 }, kind) }}><Picture aria-hidden="true" />{t(label)}</Button> })}
              <Button type="button" variant="outline" size="sm" onClick={() => { onBox({ to: 'branch', part: 0 }) }}><GitBranch aria-hidden="true" />{t('build.add-if')}</Button>
            </div>
          </li>
        )}
      </ol>
    </UnderContext>
  )
}
