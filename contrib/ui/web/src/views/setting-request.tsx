// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// A request to change a setting, as whoever approves it reads it: what is in force and what would be, as the page of the settings says them, and never the text
// they are stored as. Of a sealed setting neither is said.
import { useEffect, useState } from 'react'
import { Exactly } from '../components/exact'
import { t } from '../i18n'
import type { Asked } from '../logic/approvals'
import { useHypermedia } from '../logic/client'
import { type Leaf, exactly } from '../logic/exact'
import { hasMember, textOf } from '../logic/fields'
import { type Declared, aboutOf, calledSetting, declarationOf, declaredIn, settingOf, valueText } from '../logic/settings'
import { PENDING, type Shown, type Side, blind, isVague, shownOf } from '../logic/shown'
import { type Doc, parseJson } from '../sdk'

interface SettingRequest {
  readonly question: string
  /** What the setting is for; empty while nobody can say it. */
  readonly about: string
  readonly shown: Shown
  /** Absent of a sealed one, whose values nobody is told. */
  readonly now?: Side
  readonly after?: Side
  /** What changes, exactly as it is written. */
  readonly leaves?: readonly Leaf[]
  readonly pending: boolean
}

const side = (text: string): Side => ({ text, named: new Map(), unseen: [], raw: false, pending: false })

function valueOf(text: unknown): unknown {
  try {
    return typeof text === 'string' ? parseJson(text) : undefined
  } catch {
    return undefined
  }
}

/** The declarations of the release; undefined while they are on their way, and `failed` when they could not be read. */
export function useDeclared(wanted: boolean): readonly Declared[] | 'failed' | undefined {
  const hm = useHypermedia()
  const [all, setAll] = useState<readonly Declared[] | 'failed'>()
  useEffect(() => {
    if (!wanted) return
    let here = true
    const put = (next: readonly Declared[] | 'failed') => {
      if (here) setAll(next)
    }
    declaredIn(hm)
      .get()
      .then(put, () => {
        put('failed')
      })
    return () => {
      here = false
    }
  }, [hm, wanted])
  return all
}

/** What a request may hold here: the key and the value, and what the module writes of a setting itself, which a request to make one has as it begins and no client can send. */
const KNOWN: ReadonlySet<string> = new Set(['key', 'value', 'status', 'base', 'redacted'])

/** What a request about a setting asks; `all` are the declarations, once they are read. */
export const settingQuestion = (operation: string, key: string, all: readonly Declared[] | undefined): string => t(operation === 'delete_setting' ? 'setting.request-back' : 'setting.request', { name: calledSetting(key, all) })

/** Undefined for a request that is about something else. */
export function useSettingRequest({ resource, operation, input }: Asked, record: Doc | undefined): SettingRequest | undefined {
  const is = resource === 'setting' && (record === undefined ? typeof input['key'] === 'string' : hasMember(record, 'redacted'))
  const all = useDeclared(is)
  if (!is) return undefined
  const key = record === undefined ? String(input['key']) : textOf(record, 'key')
  const back = operation === 'delete_setting'
  const read = all === 'failed' ? undefined : all
  const declared = read === undefined ? undefined : declarationOf(read, key)
  const said = { question: settingQuestion(operation, key, read), about: declared === undefined ? '' : aboutOf(declared) }
  if (all === undefined) return { ...said, shown: PENDING, pending: true }
  // (what this page has no word for would be done unread)
  if (declared === undefined || Object.keys(input).some((name) => !KNOWN.has(name)) || ('key' in input && input['key'] !== key)) return { ...said, shown: blind('operation'), pending: false }
  const setting = settingOf(declared, record, key)
  // (what is in force is not told of a record that leaves it out)
  if (setting.state === 'untold') return { ...said, shown: blind('unseen'), pending: false }
  // (what is sealed is said to be another value and no more, as every value that is hidden: whoever may approve it knows that much)
  if (setting.state === 'sealed' || input['value'] === true) return { ...said, shown: { state: 'shown' }, pending: false }
  const next = back ? declared.default : valueOf(operation === 'restore_setting' && record !== undefined ? textOf(record, 'value') : input['value'])
  if (next === undefined || setting.state === 'pinned') return { ...said, shown: blind('operation'), pending: false }
  const old = operation === 'restore_setting' ? declared.default : setting.value
  const leaves = exactly(old, next, ['value'])
  const [now, after] = [side(valueText(declared, old)), side(valueText(declared, next))]
  return { ...said, now, after, leaves, shown: shownOf([{ now, after, leaves }]), pending: false }
}

export function OfSetting({ of }: { of: SettingRequest }) {
  if (of.pending) return <output className="text-sm">{t('record.loading')}</output>
  return (
    <div className="flex flex-col gap-3 text-sm">
      {of.about !== '' && (
        <p className="text-muted-foreground wrap-anywhere">
          <bdi>{of.about}</bdi>
        </p>
      )}
      <Values of={of} />
    </div>
  )
}

function Values({ of: { now, after, leaves = [] } }: { of: SettingRequest }) {
  if (now === undefined || after === undefined) return <p>{t('approval.hidden')}</p>
  const sides = [{ when: 'now', text: now.text }, { when: 'after', text: after.text }]
  return (
    <>
      <dl className="grid gap-3 sm:grid-cols-2">
        {sides.map(({ when, text }) => (
          <div key={when} className={when === 'now' ? 'border-l-3 border-warning pl-3' : 'border-l-3 border-success pl-3'}>
            <dt className="text-xs text-muted-foreground">{t(`rule.${when}`)}</dt>
            <dd className="font-medium wrap-anywhere">
              <bdi>{text}</bdi>
            </dd>
          </div>
        ))}
      </dl>
      <Exactly of={leaves} open={isVague({ now, after, leaves })} />
    </>
  )
}
