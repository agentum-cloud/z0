// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { useId, useState, type ChangeEvent } from 'react'

const catalogue: Record<string, string> = { 'field.clear': 'Clear', 'field.search': 'Search' }
const t = (key: string): string => catalogue[key] ?? key

export function SearchField({ value, onChange, label }: { value: string; onChange: (value: string) => void; label: string }) {
  const id = useId()
  const [focused, setFocused] = useState(false)
  return (
    <div className={focused ? 'ring-2 ring-ring' : ''}>
      <label htmlFor={id}>{label}</label>
      <input
        id={id}
        value={value}
        placeholder={t('field.search')}
        onFocus={() => { setFocused(true) }}
        onBlur={() => { setFocused(false) }}
        onChange={(event: ChangeEvent<HTMLInputElement>) => { onChange(event.target.value) }}
      />
      <button type="button" aria-label={t('field.clear')} onClick={() => { onChange('') }}>
        {t('field.clear')}
      </button>
    </div>
  )
}
