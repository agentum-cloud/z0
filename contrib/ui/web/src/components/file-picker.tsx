// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { LoaderCircle, Paperclip } from 'lucide-react'
import { type ComponentProps, useRef, useState } from 'react'
import { t } from '../i18n'
import { useHypermedia } from '../logic/client'
import { fieldLabel, formatValue } from '../logic/fields'
import { type Held, type Slot, fileFault } from '../logic/form'
import { problemTitle } from '../logic/problem'
import { type Failure, type Hypermedia, isWrite } from '../sdk'
import { Button } from './ui/button'
import { Input } from './ui/input'

/** Why the service did not take a file. */
function why(failure: Failure): string {
  if (failure.kind === 'step-up') return t(failure.acrValues === undefined ? 'problem.step-up.fresh' : 'problem.step-up.factor')
  if (failure.kind === 'unauthorized') return t('problem.hint.sign-in')
  return failure.problem.detail ?? problemTitle(failure.problem)
}

/** Sends the bytes to the control the list of the records has for the field, and gives what the service has stored, or why it has not. */
async function sent(hm: Hypermedia, collection: string, field: string, file: File): Promise<Held> {
  try {
    const list = await hm.list(`${collection}?limit=1`, { pages: 1 })
    if (!list.ok) return why(list)
    const control = list.data.controls[`upload_${field}`]
    if (control === undefined || !isWrite(control)) return t('trouble.forbidden')
    const answer = await hm.upload(control, file, file.name)
    return answer.ok ? answer.data : why(answer)
  } catch {
    return `${t('problem.network')}. ${t('problem.retry')}`
  }
}

interface FilePickerProps extends Pick<ComponentProps<'input'>, 'id' | 'aria-invalid' | 'aria-describedby' | 'required'> {
  slot: Slot
  /** The list of the records, which takes the file. */
  collection: string
  value: Held
  /** What the field held at first: a file that was not taken is put away for it. */
  first: Held
  /** Told the file once the service has it, or why it was not taken, as a text. */
  onChange: (held: Held) => void
  /** Told of the file that is on its way, for the form that waits for it. */
  onSending: (sending: Promise<void>) => void
  inputRef: (input: HTMLInputElement | null) => void
}

/** A file: it is looked at before it is sent, and sent as soon as it is chosen, so that the form itself is quick and what is wrong is said at once. */
export function FilePicker({ slot, collection, value, first, onChange, onSending, inputRef, ...input }: FilePickerProps) {
  const hm = useHypermedia()
  const [sending, setSending] = useState<string>()
  const turn = useRef(0) // another file may be chosen while one is on its way, or this one taken back
  const box = useRef<HTMLInputElement>(null)

  /** The field holds this from now on, and the input nothing, but for the file the field has from it: a browser says nothing when the file it holds is chosen again. */
  function hold(held: Held, ofInput = false) {
    turn.current++
    setSending(undefined)
    if (!ofInput && box.current !== null) box.current.value = ''
    onChange(held)
  }

  async function send(file: File): Promise<void> {
    const mine = ++turn.current
    setSending(file.name)
    const held = await sent(hm, collection, slot.field.name, file)
    if (mine === turn.current) hold(held, typeof held !== 'string')
  }

  function choose(file: File | undefined) {
    if (file === undefined) return
    const wrong = fileFault(slot, file)
    if (wrong === undefined) onSending(send(file))
    else hold(wrong)
  }

  const stored = typeof value !== 'string'
  const refused = !stored && value !== ''

  return (
    <div className="flex min-w-0 flex-col gap-2 text-foreground">
      <Input
        {...input}
        ref={(element) => {
          box.current = element
          inputRef(element)
        }}
        type="file"
        accept={slot.field.accept?.join(',')}
        onChange={(event) => {
          choose(event.currentTarget.files?.[0])
        }}
      />
      {sending !== undefined && (
        <output className="flex min-w-0 items-center gap-2 text-sm text-muted-foreground">
          <LoaderCircle aria-hidden="true" className="size-4 shrink-0 animate-spin" />
          <bdi className="min-w-0 truncate">{t('form.file-sending', { name: sending })}</bdi>
        </output>
      )}
      {sending === undefined && (stored || refused) && (
        <div className="flex min-w-0 items-center gap-2 text-sm">
          {stored && (
            <>
              <Paperclip aria-hidden="true" className="size-4 shrink-0 text-muted-foreground" />
              <bdi className="min-w-0 truncate">{formatValue(slot.field, value)}</bdi>
            </>
          )}
          {refused && typeof first !== 'string' ? (
            <Button type="button" variant="outline" size="sm" className="max-w-full min-w-0 shrink" onClick={() => { hold(first) }}>
              <bdi className="truncate">{t('form.file-keep', { name: first.name })}</bdi>
            </Button>
          ) : (
            (refused || slot.empty) && (
              <Button type="button" variant="outline" size="sm" aria-label={t('form.take-away', { field: fieldLabel(slot.field) })} onClick={() => { hold('') }}>
                {t('form.remove')}
              </Button>
            )
          )}
        </div>
      )}
    </div>
  )
}
