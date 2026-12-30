// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The settings of the app, every one that the release declares and not the changed ones alone, which are the records of the list: what each is, what is in force,
// what it was before anybody touched it, and what it may be. Whoever may change one does it here.
import { use, useMemo } from 'react'
import { FactsContext } from '../logic/facts'
import { MCPSettings } from '../components/mcp-settings'
import { ProblemScreen } from '../components/problem'
import { Badge } from '../components/ui/badge'
import { Button } from '../components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '../components/ui/card'
import { WaitsFor } from '../components/waits'
import { t } from '../i18n'
import { cn } from '../lib/cn'
import type { Action } from '../logic/actions'
import { createOf, waitsOf } from '../logic/approvals'
import { useCatalogue } from '../logic/catalogue'
import { useHypermedia } from '../logic/client'
import { idOf, textOf } from '../logic/fields'
import { useLoad } from '../logic/load'
import { runnerOf } from '../logic/run'
import { type Setting, type SettingsRead, aboutOf, boundsText, fieldFor, groupOf, readSettings, titleOf, valueText } from '../logic/settings'
import { type Control, type Doc, type Hypermedia, type WriteMethod, isWrite } from '../sdk'
import { Loading, Page } from './rule'

const PLURAL = '/settings'

/** The question of a new value, in a form of its own; `control` makes the record of the setting, or changes it. */
function changeAction({ declared, key, value }: Setting, control: Control<WriteMethod>, { made, each, then }: { made: boolean; each: readonly string[] | undefined; then: () => void }): Action {
  const title = titleOf(key)
  const field = { ...fieldFor(declared, value), ...(aboutOf(declared) === '' ? {} : { description: aboutOf(declared) }) }
  const of = each === undefined ? [] : [{ name: 'of', label: t('setting.for-which'), type: 'string', required: true, options: each }]
  return {
    name: 'change',
    label: t('setting.change'),
    control,
    fields: [...of, field],
    asks: true,
    removes: false,
    says: { title: t('setting.change-ask', { name: title }), yes: t('setting.save'), done: t(declared.live ? 'setting.changed' : 'setting.changed-later', { name: title }), lines: [...(value === undefined ? [] : [t('setting.previous', { value: valueText(declared, value) })]), ...(declared.live ? [] : [t('setting.restart')])] },
    makes: {
      wrap: (given) => {
        const { value: next, of: which } = given as { readonly value?: unknown; readonly of?: string }
        return { ...(made ? {} : { key: which === undefined ? key : `${key}@${which}` }), value: JSON.stringify(next) }
      },
    },
    then,
  }
}

const backAction = ({ declared, key }: Setting, control: Control<WriteMethod>, then: () => void): Action => ({
  name: 'delete',
  label: t('setting.back'),
  control,
  fields: [],
  asks: true,
  removes: false,
  says: { title: t('setting.back-ask', { name: titleOf(key) }), of: titleOf(key), yes: t('setting.back'), done: t('setting.back-done', { name: titleOf(key) }), lines: [declared.sealed ? t('setting.back-sealed') : t('setting.back-what', { value: valueText(declared, declared.default) }), ...(declared.live ? [] : [t('setting.restart')])] },
  then,
})

/** The record as its own page has it: what waits for others is said there and not in the list. */
const readOne = async (hm: Hypermedia, path: string, signal: AbortSignal) => hm.get(path, { signal })

/** What of a changed setting waits for a second person: that can be asked for when it goes back to the default, and is only said of a change. */
function Waits({ setting, again }: { setting: Setting & { readonly record: Doc }; again: () => void }) {
  const loaded = useLoad(`${PLURAL}/${idOf(setting.record) ?? ''}`, readOne)
  if (loaded.state !== 'ready') return null
  const { data: doc } = loaded
  const target = { doc, fields: [] }
  const back = waitsOf(doc).filter(({ name }) => name === 'delete')
  return (
    <>
      {(doc._approvable ?? []).some(({ name }) => name === 'patch') && <p className="text-muted-foreground">{t('setting.second')}</p>}
      <WaitsFor all={back.map((waits) => ({ target, waits, act: (control) => backAction(setting, control, again) }))} />
    </>
  )
}

function OfSetting({ setting, create, each, here, again }: { setting: Setting; create: Control<WriteMethod> | undefined; each: readonly string[]; here: boolean; again: () => void }) {
  const { press } = runnerOf(useHypermedia())
  const { declared, key, record, state, value } = setting
  const controls = record?._controls ?? {}
  const patch = controls['patch'] ?? controls['update']
  const isEach = declared.each && record === undefined
  // (which kinds of record there are is read beside the settings: until then there is none to choose)
  const [change, remove] = [record === undefined ? (isEach && each.length === 0 ? undefined : create) : patch !== undefined && isWrite(patch) ? patch : undefined, controls['delete']]
  const open = state !== 'pinned'
  const doc: Doc = record ?? { _links: { self: { href: `${PLURAL}#${key}` } } }
  const bounds = state === 'sealed' ? undefined : boundsText(declared)
  const act = (action: Action) => (event: { detail: number; currentTarget: HTMLButtonElement }) => {
    // (the form begins with what is in force; the text it is stored as is nobody's to read)
    if (event.detail < 2) press({ doc: { _links: doc._links, ...(value === undefined || isEach ? {} : { value }) }, fields: [] }, action, event.currentTarget)
  }
  return (
    <div id={key} ref={here ? (row) => { row?.scrollIntoView({ block: 'center' }) } : undefined} className={cn('grid gap-x-6 gap-y-3 py-5 text-sm first:pt-0 last:pb-0 md:grid-cols-[1fr_auto]', here && 'rounded-md bg-accent px-3 first:pt-3 last:pb-3')}>
      <div className="flex min-w-0 flex-col gap-1.5 wrap-anywhere">
        <h3 className="font-medium">
          <bdi>{titleOf(key)}</bdi>
        </h3>
        <p className="text-muted-foreground">
          <bdi>{aboutOf(declared)}</bdi>
        </p>
        <p className="flex flex-wrap items-baseline gap-x-2 gap-y-1">
          <span className="text-base font-medium">
            <bdi>{state === 'sealed' || state === 'untold' ? t('setting.sealed') : state === 'pinned' ? t('setting.pinned') : isEach ? t('setting.unless', { value: valueText(declared, value) }) : valueText(declared, value)}</bdi>
          </span>
          {state === 'changed' && valueText(declared, value) !== valueText(declared, declared.default) && <span className="text-muted-foreground">{t('setting.default', { value: valueText(declared, declared.default) })}</span>}
          {state === 'refused' && <Badge variant="outline">{t('setting.refused')}</Badge>}
        </p>
        {state === 'pinned' && <p className="text-muted-foreground">{t('setting.pinned-why')}</p>}
        {state === 'refused' && <p className="text-muted-foreground">{t('setting.refused-why')}</p>}
        {open && (bounds !== undefined || !declared.live) && <p className="text-xs text-muted-foreground">{[bounds, declared.live ? undefined : t('setting.restart')].filter((part) => part !== undefined).join(' ')}</p>}
        {open && record !== undefined && (change === undefined || remove === undefined) && <Waits setting={{ ...setting, record }} again={again} />}
      </div>
      {open && (change !== undefined || remove !== undefined) && (
        <div className="flex flex-wrap items-start gap-2 md:justify-end">
          {remove !== undefined && isWrite(remove) && (
            <Button variant="ghost" size="sm" aria-label={t('setting.name-of', { action: t('action.asks', { action: t('setting.back') }), name: titleOf(key) })} onClick={act(backAction(setting, remove, again))}>
              {t('action.asks', { action: t('setting.back') })}
            </Button>
          )}
          {change !== undefined && (
            <Button variant="outline" size="sm" aria-label={t('setting.name-of', { action: t('action.asks', { action: t(isEach ? 'setting.add' : 'setting.change') }), name: titleOf(key) })} onClick={act(changeAction(setting, change, { made: record !== undefined, each: isEach ? each : undefined, then: again }))}>
              {t('action.asks', { action: t(isEach ? 'setting.add' : 'setting.change') })}
            </Button>
          )}
        </div>
      )}
    </div>
  )
}

/** What was set under a key that nothing has any more: by its key alone, for nobody can say what it was. */
function GoneSetting({ doc, again }: { doc: Doc; again: () => void }) {
  const { press } = runnerOf(useHypermedia())
  const [key, remove] = [textOf(doc, 'key'), doc._controls?.['delete']]
  if (remove === undefined || !isWrite(remove)) return <bdi>{key}</bdi>
  const yes = t('setting.take-away')
  const action: Action = { name: 'delete', label: yes, control: remove, fields: [], asks: true, removes: false, says: { title: t('setting.take-away-ask', { name: key }), of: key, yes, done: t('setting.taken-away', { name: key }), lines: [t('setting.gone-why')] }, then: again }
  return (
    <div className="flex flex-wrap items-center justify-between gap-2 wrap-anywhere">
      <bdi>{key}</bdi>
      <Button
        variant="outline"
        size="sm"
        aria-label={t('setting.name-of', { action: t('action.asks', { action: yes }), name: key })}
        onClick={(event) => {
          if (event.detail < 2) press({ doc: { _links: doc._links }, fields: [] }, action, event.currentTarget)
        }}
      >
        {t('action.asks', { action: yes })}
      </Button>
    </div>
  )
}

function Groups({ read: { settings, gone, listing }, here, again }: { read: SettingsRead; here: string | undefined; again: () => void }) {
  const catalogue = useCatalogue()
  const resources = useMemo(() => (catalogue === undefined || catalogue === 'failed' ? [] : [...catalogue.resources.keys()].sort()), [catalogue])
  const create = createOf(listing.controls)
  // (z0's own first, which every app has and this page has words for; then those of the modules, each by what its release says of it)
  const isOwn = ({ key }: Setting) => key.startsWith('z0.')
  const visible = use(FactsContext).server?.mounted === false ? settings.filter((one) => !one.key.startsWith('z0.mcp.')) : settings
  const sorted = [...visible.filter(isOwn), ...visible.filter((one) => !isOwn(one))]
  const groups = [...new Set(sorted.map(({ key }) => groupOf(key)))].map((title) => ({ title, of: sorted.filter(({ key }) => groupOf(key) === title) }))
  return (
    <>
      <MCPSettings settings={settings} incomplete={listing.more !== undefined} />
      {groups.map(({ title, of }) => (
        <Card key={title}>
          <CardHeader>
            <CardTitle>
              <h2>
                <bdi>{title}</bdi>
              </h2>
            </CardTitle>
          </CardHeader>
          <CardContent className="flex flex-col divide-y">
            {of.map((setting) => (
              <OfSetting key={setting.key} setting={setting} create={create} each={resources} here={setting.key === here} again={again} />
            ))}
          </CardContent>
        </Card>
      ))}
      {gone.length > 0 && (
        <Card>
          <CardHeader>
            <CardTitle>
              <h2>{t('setting.gone')}</h2>
            </CardTitle>
          </CardHeader>
          <CardContent className="flex flex-col gap-3 text-sm">
            <p className="text-muted-foreground">{t('setting.gone-why')}</p>
            {gone.map((doc) => (
              <GoneSetting key={textOf(doc, 'id')} doc={doc} again={again} />
            ))}
          </CardContent>
        </Card>
      )}
    </>
  )
}

/** Every setting; `id` is the record of the one that the address names. */
export function SettingsView({ title, id }: { plural: string; title: string; id?: string }) {
  const loaded = useLoad(PLURAL, readSettings)
  switch (loaded.state) {
    case 'loading':
      return <Loading />
    case 'failed':
      return <ProblemScreen problem={loaded.problem} again={loaded.again} />
    case 'ready': {
      const here = loaded.data.settings.find(({ record }) => record !== undefined && idOf(record) === id)?.key
      return (
        <Page name={title} about={t('setting.about')}>
          <Groups read={loaded.data} here={here} again={loaded.again} />
        </Page>
      )
    }
  }
}
