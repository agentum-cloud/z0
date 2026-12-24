// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { formatValue, isEnum, words } from '../logic/fields'
import type { FieldDoc } from '../sdk'
import { Badge } from './ui/badge'

/** The value of a field as a person reads it: one of a fixed set of words is a badge, anything else is its text, kept in its own direction. */
export function Value({ field, value }: { field: FieldDoc; value: unknown }) {
  const text = formatValue(field, value)
  if (isEnum(field) && text !== '') {
    return (
      <Badge variant="secondary">
        <bdi>{words(text)}</bdi>
      </Badge>
    )
  }
  return <bdi>{text}</bdi>
}
