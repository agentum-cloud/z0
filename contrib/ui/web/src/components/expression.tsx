// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Local editing only. The host owns the source version, the trial of the
// whole table, and the separate save. This dialog never sends a request.
import { Braces, Calculator, RotateCcw, Undo2 } from 'lucide-react'
import { useId, useRef, useState } from 'react'
import { t } from '../i18n'
import { parseFormula, typedSamples, type Samples, type Source, type Cell } from '../logic/expression'
import { words } from '../logic/fields'
import { canonicalJson, previewNumber, type ExpressionCapability } from '../sdk'
import { useCanBeRead } from './question'
import { Button } from './ui/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle, DialogTrigger } from './ui/dialog'
import { Input } from './ui/input'
import { Textarea } from './ui/textarea'

export interface Context {
  readonly cell: Cell
  readonly capability: ExpressionCapability
  readonly sources: readonly Source[]
  readonly version: string
}

export interface Draft {
  readonly text: string
  readonly samples: Samples
}

export function checkCell({ cell, capability, sources }: Context, { text, samples }: Draft) {
  const typed = typedSamples(sources, samples, capability)
  const parsed = parseFormula(text, capability)
  const preview = parsed.ok ? previewNumber(parsed.value, sources, typed.trial, cell.pointer, cell.type) : undefined
  const allowed = preview !== undefined && (preview.ok || preview.phase === 'sample' || (preview.phase === 'runtime' && text.includes('$input.')))
  return { ...typed, parsed, preview, allowed }
}

type Check = ReturnType<typeof checkCell>
export function CellResult({ check: { parsed, preview, invalid } }: { check: Check }) {
  const valid = preview?.ok && invalid.size === 0
  const fault = !parsed.ok
    ? t('expr.syntax', { position: parsed.at + 1 })
    : invalid.size > 0
      ? t('expr.sample-invalid')
      : preview === undefined || preview.ok
        ? ''
        : t(`expr.${preview.phase}`, { code: preview.code, pointer: preview.pointer })
  return (
    <div className="min-w-0 rounded-md border bg-muted/40 p-3 text-sm">
      <div className="text-muted-foreground">{t('expr.preview')}</div>
      <output className={valid ? 'block font-mono text-lg font-semibold wrap-anywhere' : 'block font-medium wrap-anywhere'} aria-live="polite">
        {valid ? preview.value : fault}
      </output>
    </div>
  )
}

interface SamplesProps {
  readonly sources: readonly Source[]
  readonly samples: Samples
  readonly invalid: ReadonlySet<string>
  readonly disabled?: boolean
  readonly change: (samples: Samples) => void
}

export function SampleInputs({ sources, samples, invalid, change, disabled }: SamplesProps) {
  if (!sources.length) return null
  return (
    <fieldset disabled={disabled} className="grid min-w-0 gap-3 sm:grid-cols-2">
      <legend className="mb-2 text-sm font-medium">{t('expr.samples')}</legend>
      {sources.map(({ ref, type }) => (
        <label key={ref} className="min-w-0 text-sm">
          <span className="mb-1 block font-mono text-xs wrap-anywhere">
            {ref} · {type}
          </span>
          <Input
            value={samples[ref] ?? ''}
            placeholder={t('expr.no-sample')}
            inputMode="decimal"
            aria-invalid={invalid.has(ref)}
            onChange={(event) => {
              change({ ...samples, [ref]: event.target.value })
            }}
          />
        </label>
      ))}
    </fieldset>
  )
}

interface EditorProps {
  readonly context: Context
  readonly initial: Draft
  readonly apply: (value: unknown, samples: Samples) => void
}

export function ExpressionEditor(props: EditorProps) {
  const [open, setOpen] = useState(false)
  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogTrigger asChild>
        <Button variant="outline">
          <Calculator aria-hidden="true" />
          {t('expr.open')}
        </Button>
      </DialogTrigger>
      {open && (
        <Editing
          {...props}
          close={() => {
            setOpen(false)
          }}
        />
      )}
    </Dialog>
  )
}

function Editing({ context, initial, apply, close }: EditorProps & { close: () => void }) {
  const { cell, capability, sources, version } = context
  const [history, setHistory] = useState([initial.text])
  const [samples, setSamples] = useState(initial.samples)
  const [search, setSearch] = useState('')
  const text = history.at(-1) ?? ''
  const change = (value: string) => {
    if (value !== text) setHistory([...history.slice(-49), value])
  }
  const check = checkCell(context, { text, samples })
  const { parsed } = check
  const ref = useRef<HTMLTextAreaElement>(null)
  const field = useId()
  const read = useCanBeRead()
  const insert = (value: string, wrap = false) => {
    const input = ref.current
    if (input === null) return
    const start = input.selectionStart
    const end = input.selectionEnd
    const argument = wrap ? text.slice(start, end) : ''
    const token = wrap ? `${value}(${argument}, ${value === 'round' ? '2' : ''})` : value
    change(text.slice(0, start) + token + text.slice(end))
    const caret = start + (wrap ? (argument === '' ? value.length + 1 : token.length - 1) : token.length)
    input.focus()
    requestAnimationFrame(() => {
      input.setSelectionRange(caret, caret)
    })
  }
  const visible = sources.filter((s) => s.ref.includes(search.toLowerCase().trim().replaceAll(' ', '_')))
  return (
    <DialogContent
      showCloseButton={false}
      className="flex max-h-[94dvh] flex-col gap-0 overflow-hidden p-0 sm:max-w-4xl"
      onOpenAutoFocus={(event) => {
        event.preventDefault()
        ref.current?.focus()
      }}
    >
      <DialogHeader className="min-w-0 border-b px-4 py-3 text-left sm:px-6">
        <DialogTitle className="wrap-anywhere">{t('expr.title', { row: cell.row, column: cell.name })}</DialogTitle>
        <DialogDescription className="wrap-anywhere">{t('expr.about', { version, type: cell.type })}</DialogDescription>
      </DialogHeader>
      <div className="grid min-h-0 gap-5 overflow-y-auto p-4 sm:px-6 md:grid-cols-[minmax(0,1fr)_minmax(0,16rem)]">
        <div className="flex min-w-0 flex-col gap-3">
          <label htmlFor={field} className="text-sm font-semibold">
            {t('expr.formula')}
          </label>
          <Textarea
            id={field}
            ref={ref}
            value={text}
            rows={3}
            spellCheck={false}
            autoCapitalize="none"
            className="min-h-24 font-mono break-all"
            aria-invalid={!check.allowed}
            onChange={(event) => {
              change(event.target.value)
            }}
          />
          <div className="flex flex-wrap gap-1">
            {capability.operators.map((op) => (
              <Button
                key={op}
                variant="outline"
                size="sm"
                className="font-mono"
                aria-label={t('expr.insert', { name: op })}
                onClick={() => {
                  insert(op, op.length > 1)
                }}
              >
                {op}
              </Button>
            ))}
            <Button
              variant="ghost"
              size="sm"
              disabled={history.length < 2}
              onClick={() => {
                setHistory(history.slice(0, -1))
              }}
            >
              <Undo2 aria-hidden="true" />
              {t('expr.undo')}
            </Button>
            <Button
              variant="ghost"
              size="sm"
              disabled={text === initial.text}
              onClick={() => {
                change(initial.text)
              }}
            >
              <RotateCcw aria-hidden="true" />
              {t('expr.reset')}
            </Button>
          </div>
          <CellResult check={check} />
          <SampleInputs sources={sources} samples={samples} invalid={check.invalid} change={setSamples} />
          {sources.length > 0 && (
            <Button
              className="self-start"
              variant="ghost"
              size="sm"
              onClick={() => {
                setSamples(initial.samples)
              }}
            >
              {t('expr.restore')}
            </Button>
          )}
          <details className="min-w-0 text-sm">
            <summary className="cursor-pointer font-medium">
              <Braces className="mr-1 inline size-4" aria-hidden="true" />
              {t('expr.compare')}
            </summary>
            <div className="my-2 font-mono text-xs wrap-anywhere">{cell.pointer}</div>
            <p>{t('expr.before')}</p>
            <pre className="overflow-x-auto rounded bg-muted p-2">{JSON.stringify(cell.value, null, 2)}</pre>
            {parsed.ok && (
              <>
                <p>{t('expr.after')}</p>
                <pre className="overflow-x-auto rounded bg-muted p-2">{JSON.stringify(parsed.value, null, 2)}</pre>
              </>
            )}
          </details>
        </div>
        <section className="min-w-0 space-y-3 rounded-lg bg-muted/40 p-3">
          <h3 className="text-sm font-semibold">{t('expr.sources')}</h3>
          {sources.length === 0 ? (
            <p className="text-sm text-muted-foreground">{t('expr.constant')}</p>
          ) : (
            <>
              <Input
                aria-label={t('expr.search')}
                placeholder={t('expr.search')}
                value={search}
                onChange={(event) => {
                  setSearch(event.target.value)
                }}
              />
              {visible.length === 0 && <p className="text-sm">{t('expr.no-match')}</p>}
              {visible.map((s) => (
                <Button
                  key={s.ref}
                  variant="outline"
                  className="h-auto w-full min-w-0 flex-col items-start gap-1 whitespace-normal"
                  onClick={() => {
                    insert(s.ref)
                  }}
                >
                  <span className="wrap-anywhere">{words(s.name)}</span>
                  <span className="font-mono text-xs text-muted-foreground wrap-anywhere">
                    {s.ref} · {s.type}
                  </span>
                </Button>
              ))}
              <p className="text-xs text-muted-foreground">{t('expr.insert-hint')}</p>
            </>
          )}
        </section>
      </div>
      <DialogFooter className="items-stretch border-t px-4 py-3 sm:items-center sm:px-6">
        <span className="mr-auto text-sm text-muted-foreground">{t(check.allowed ? 'expr.local' : 'expr.fix')}</span>
        <Button variant="outline" onClick={close}>
          {t('expr.cancel')}
        </Button>
        <Button
          disabled={!check.allowed || !read}
          onClick={() => {
            if (parsed.ok && check.allowed) {
              apply(canonicalJson(parsed.value) === canonicalJson(cell.value) ? cell.value : parsed.value, samples)
              close()
            }
          }}
        >
          {t('expr.apply')}
        </Button>
      </DialogFooter>
    </DialogContent>
  )
}
