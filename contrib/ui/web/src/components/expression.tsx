// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Local editing only. The host owns the source version, trial and save.
import { Braces, Calculator, RotateCcw, Undo2 } from 'lucide-react'
import { type ReactNode, useId, useRef, useState } from 'react'
import { t } from '../i18n'
import { functions, type parseFormula, type Samples } from '../logic/expression'
import { SUMS } from '../logic/words'
import { canonicalJson } from '../sdk'
import { useCanBeRead } from './question'
import { Button } from './ui/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle, DialogTrigger } from './ui/dialog'
import { Input } from './ui/input'
import { Textarea } from './ui/textarea'

interface EditorProps {
  label: string
  title: string
  about: string
  at?: string
  value: unknown
  operators: readonly string[]
  sources: readonly { ref: string; name: string; detail: string; group: string }[]
  initial: string
  samples: Samples
  check: (text: string, samples: Samples, change: (samples: Samples) => void) => { parsed: ReturnType<typeof parseFormula>; allowed: boolean; result: ReactNode }
  apply: (value: unknown, samples: Samples) => void
}

export function FormulaEditor(props: EditorProps) {
  const [open, setOpen] = useState(false)
  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogTrigger asChild>
        <Button type="button" size="sm" variant="outline" aria-label={props.label}><Calculator aria-hidden="true" />{t('expr.open')}</Button>
      </DialogTrigger>
      {open && <Editing {...props} close={() => { setOpen(false) }} />}
    </Dialog>
  )
}

function Editing({ initial, apply, close, label, at, title, about, value, sources, operators, samples: first, check }: EditorProps & { close: () => void }) {
  const [history, setHistory] = useState([initial])
  const [samples, setSamples] = useState(first)
  const [search, setSearch] = useState('')
  const text = history.at(-1) ?? ''
  const change = (next: string) => { if (next !== text) setHistory([...history.slice(-49), next]) }
  const { parsed, allowed, result } = check(text, samples, setSamples)
  const ref = useRef<HTMLTextAreaElement>(null)
  const field = useId()
  const read = useCanBeRead()
  const insert = (tokenName: string) => {
    const input = ref.current
    if (!input) return
    const start = input.selectionStart
    const end = input.selectionEnd
    const arity = functions.get(tokenName)
    const argument = text.slice(start, end)
    const tail = tokenName === 'round' ? ', 2' : tokenName === 'date' ? ', "UTC"' : tokenName === 'split_part' ? ', " ", 1' : arity === 2 ? ', ' : ''
    const token = arity ? `${tokenName}(${argument || (tokenName === 'now' ? '"0s"' : '')}${tail})` : SUMS[tokenName] ?? tokenName
    change(text.slice(0, start) + token + text.slice(end))
    const caret = start + (arity && !argument && tokenName !== 'now' ? tokenName.length + 1 : token.length - Number(tail === ', '))
    input.focus()
    requestAnimationFrame(() => { input.setSelectionRange(caret, caret) })
  }
  const visible = sources.filter(s => [s.name, s.group, s.detail].some(part => part.toLowerCase().includes(search.toLowerCase().trim())))
  return (
    <DialogContent showCloseButton={false} className="flex max-h-[94dvh] flex-col gap-0 overflow-hidden p-0 sm:max-w-6xl"
      onInteractOutside={event => { if (text !== initial) event.preventDefault() }}
      onOpenAutoFocus={event => { event.preventDefault(); ref.current?.focus() }}>
      <DialogHeader className="min-w-0 border-b px-4 py-3 text-left sm:px-6">
        <DialogTitle className="wrap-anywhere">{title || label}</DialogTitle>
        <DialogDescription className="wrap-anywhere max-sm:sr-only">{about}</DialogDescription>
      </DialogHeader>
      <div className="grid min-h-0 gap-4 overflow-y-auto p-4 sm:px-6 lg:grid-cols-[minmax(0,1fr)_minmax(0,1.65fr)_minmax(0,1fr)] lg:grid-rows-[auto_1fr]">
        <div className="min-w-0 space-y-2 lg:col-start-2">
          <label htmlFor={field} className="text-sm font-semibold">{t('expr.formula')}</label>
          <Textarea id={field} ref={ref} value={text} rows={3} spellCheck={false} autoCapitalize="none" className="max-h-48 min-h-24 font-mono wrap-anywhere" aria-invalid={!allowed} onChange={event => { change(event.target.value) }} />
        </div>
        <div className="flex min-w-0 flex-col gap-3 lg:col-start-3 lg:row-span-2 lg:row-start-1">
          {result}
          {sources.length > 0 && <Button variant="ghost" size="sm" onClick={() => { setSamples(first) }}>{t('expr.restore')}</Button>}
        </div>
        <div className="min-w-0 space-y-3 lg:col-start-2 lg:row-start-2">
          <div className="flex flex-wrap gap-1">
            {[...operators, '(', ')', ','].map(op => (
              <Button key={op} variant="outline" size="sm" className="font-mono" aria-label={t('expr.insert', { name: SUMS[op] ?? op })} onClick={() => { insert(op) }}>{SUMS[op] ?? op}</Button>
            ))}
            <Button variant="ghost" size="sm" disabled={history.length < 2} onClick={() => { setHistory(history.slice(0, -1)) }}><Undo2 aria-hidden="true" />{t('expr.undo')}</Button>
            <Button variant="ghost" size="sm" disabled={text === initial} onClick={() => { change(initial) }}><RotateCcw aria-hidden="true" />{t('expr.reset')}</Button>
          </div>
          <details className="min-w-0 text-sm">
            <summary className="cursor-pointer font-medium"><Braces className="mr-1 inline size-4" aria-hidden="true" />{t('expr.compare')}</summary>
            {at && <div className="my-2 font-mono text-xs wrap-anywhere">{at}</div>}
            <p>{t('expr.before')}</p>
            <pre className="overflow-x-auto rounded bg-muted p-2">{JSON.stringify(value, null, 2)}</pre>
            {parsed.ok && <><p>{t('expr.after')}</p><pre className="overflow-x-auto rounded bg-muted p-2">{JSON.stringify(parsed.value, null, 2)}</pre></>}
          </details>
        </div>
        <section className="min-w-0 space-y-3 lg:col-start-1 lg:row-span-2 lg:row-start-1">
          <h3 className="text-sm font-semibold">{t('expr.sources')}</h3>
          {sources.length === 0 ? <p className="text-sm text-muted-foreground">{t('expr.constant')}</p> : <>
            <Input aria-label={t('expr.search')} placeholder={t('expr.search')} value={search} onChange={event => { setSearch(event.target.value) }} />
            {visible.length === 0 && <p className="text-sm">{t('expr.no-match')}</p>}
            {[...new Set(visible.map(s => s.group))].map(group => (
              <div key={group}>
                <h4 className="mb-1 text-sm font-medium wrap-anywhere">{group}</h4>
                {visible.filter(s => s.group === group).map(s => (
                  <Button key={s.ref} aria-label={`${s.name} ${s.detail}`} variant="ghost" className="h-auto min-h-9 w-full justify-between px-1 text-left font-normal whitespace-normal" onClick={() => { insert(s.ref) }}>
                    <span className="min-w-0 wrap-anywhere">{s.name}</span>
                    <span className="text-xs text-muted-foreground">{s.detail}</span>
                  </Button>
                ))}
              </div>
            ))}
            <p className="text-xs text-muted-foreground">{t('expr.insert-hint')}</p>
          </>}
        </section>
      </div>
      <DialogFooter className="items-stretch border-t px-4 py-3 sm:items-center sm:px-6">
        <span className="mr-auto text-sm text-muted-foreground">{t(allowed ? 'expr.local' : 'expr.fix')}</span>
        <Button variant="outline" onClick={close}>{t('expr.cancel')}</Button>
        <Button disabled={!allowed || !read} onClick={() => {
          if (parsed.ok && allowed) {
            apply(canonicalJson(parsed.value) === canonicalJson(value) ? value : parsed.value, samples)
            close()
          }
        }}>{t('expr.apply')}</Button>
      </DialogFooter>
    </DialogContent>
  )
}
