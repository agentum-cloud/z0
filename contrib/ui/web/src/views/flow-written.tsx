// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What of a flow is changed as its text: the whole of it, a step, the start, or a value that is any JSON.
import { ChevronRight } from 'lucide-react'
import { use, useId, useRef, useState } from 'react'
import { Fault } from '../components/fault'
import { Button } from '../components/ui/button'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '../components/ui/collapsible'
import { Textarea } from '../components/ui/textarea'
import { t } from '../i18n'
import { read, slotOf } from '../logic/form'
import { jsonAt, putJsonAt } from '../sdk'
import { PendingJson, useBuild } from './flow-build'

/** What of a definition is changed as its text. What is no JSON, or has a member twice, is not taken. */
export function AsWritten({ at, label, isOpen = false }: { at: string; label: string; isOpen?: boolean }) {
  const { text, onText } = useBuild()
  const now = jsonAt(text, at) ?? ''
  return <Written at={at} now={now} label={label} isOpen={isOpen} onTake={(next) => { const whole = at === '' ? next : putJsonAt(text, at, next); if (whole !== undefined) onText(whole) }} />
}
const WRITTEN = slotOf({ name: 'definition', type: 'json', required: true })
export function Written({ at, now, label, isOpen, onTake }: { at: string; now: string; label: string; isOpen: boolean; onTake: (text: string) => void }) {
  const id = useId()
  const pending = use(PendingJson)
  if (pending === undefined) throw new Error('JSON edits belong to a flow page')
  const key = JSON.stringify([at, now])
  const held = pending.edits.get(key) ?? now
  const setHeld = (next: string) => { pending.write(key, next === now ? undefined : next) }
  const [fault, setFault] = useState<string>()
  const [open, setOpen] = useState(isOpen || held !== now)
  const box = useRef<HTMLTextAreaElement>(null)
  if (held === now && fault !== undefined) setFault(undefined)
  return (
    <Collapsible open={open} onOpenChange={setOpen} className="flex min-w-0 flex-col items-start gap-2 border-t pt-4">
      <CollapsibleTrigger asChild>
        <Button type="button" variant="link" size="sm" className="group/written px-0 has-[>svg]:px-0">
          {t('edit.exactly')}
          <ChevronRight aria-hidden="true" className="transition-transform group-data-[state=open]/written:rotate-90" />
        </Button>
      </CollapsibleTrigger>
      <CollapsibleContent className="flex w-full min-w-0 flex-col gap-2">
        <Textarea ref={box} aria-label={label} aria-invalid={fault !== undefined} aria-describedby={fault === undefined ? undefined : id} spellCheck={false} className="max-h-96 min-h-32 font-mono text-xs" value={held} onChange={(event) => { setHeld(event.currentTarget.value); setFault(undefined) }} />
        {fault !== undefined && <Fault id={id}>{fault}</Fault>}
        <div className="flex flex-wrap gap-2">
          <Button type="button" variant="outline" size="sm" aria-disabled={held === now} className="aria-disabled:opacity-50" onClick={() => {
            if (held === now) return
            const found = read(WRITTEN, held)
            if (found.fault !== undefined) setFault(found.fault)
            else { setHeld(now); onTake(held) }
          }}>{t('edit.take')}</Button>
          {held !== now && <Button type="button" variant="ghost" size="sm" onClick={() => { setHeld(now); setFault(undefined); box.current?.focus() }}>{t('edit.leave-it')}</Button>}
        </div>
      </CollapsibleContent>
    </Collapsible>
  )
}
