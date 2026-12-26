// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { cn } from '../lib/cn'
import { formatValue, isEnum, isJSON, words } from '../logic/fields'
import type { FieldDoc } from '../sdk'
import { Badge } from './ui/badge'

/** The colours of the theme that a word can have (`ui.Tones` in Go): a dot, and a breath of it behind the word, which keeps the colour of the text. */
const TONES: Readonly<Record<string, string>> = {
  info: 'border-info/40 bg-info/10 before:bg-info',
  success: 'border-success/40 bg-success/10 before:bg-success',
  warning: 'border-warning/40 bg-warning/10 before:bg-warning',
  danger: 'border-destructive/40 bg-destructive/10 before:bg-destructive',
}

/** The value of a field as a person reads it: one of a fixed set of words is a badge, in the tone the application gives it (`toneOf`), anything else is its text, kept in its own direction. */
export function Value({ field, value, tone = '' }: { field: FieldDoc; value: unknown; tone?: string | undefined }) {
  const look = Object.hasOwn(TONES, tone) ? TONES[tone] : undefined
  if (isJSON(field, value)) return <pre className="rounded-md bg-muted p-3 font-mono text-xs break-words whitespace-pre-wrap">{JSON.stringify(value, null, 2)}</pre>
  const text = formatValue(field, value)
  if (isEnum(field) && text !== '') {
    return (
      <Badge variant={look === undefined ? 'secondary' : 'outline'} className={cn(look !== undefined && 'before:size-1.5 before:shrink-0 before:rounded-full', look)}>
        <bdi>{words(text)}</bdi>
      </Badge>
    )
  }
  return field.type === 'text' ? <bdi className="whitespace-pre-line">{text}</bdi> : <bdi>{text}</bdi> // (a long text was typed in lines)
}
