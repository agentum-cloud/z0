// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { useCommandState } from 'cmdk'
import { CommandEmpty } from './ui/command'

/**
 * That no choice of a Command is left, beside its list and not in it (a list of options holds options). It is said by an element that always stands there: a
 * screen reader passes over one that comes with its text in it. `busy`: the choices are not those of the text yet.
 */
export function NoneFound({ text, busy = false }: { text: string; busy?: boolean }) {
  const count = useCommandState((state) => state.filtered.count)
  return (
    <>
      {!busy && <CommandEmpty aria-hidden="true"><span className="block px-4 text-balance">{text}</span></CommandEmpty>}
      <output className="sr-only">{!busy && count === 0 ? text : ''}</output>
    </>
  )
}
