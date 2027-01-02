// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The exact list of what a change changes (logic/exact.ts), under the words that say it: how many values is always in sight, and the list behind it is open
// from the start where the words do not tell.
import { ChevronRight } from 'lucide-react'
import { type ReactNode, createElement, useState } from 'react'
import { t } from '../i18n'
import { type Leaf, textOfPlace, textOfValue } from '../logic/exact'
import { Button } from './ui/button'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from './ui/collapsible'

/** A text of the document. A long one goes on in the next line after a mark of it, and not inside a word. */
const Written = ({ children: text }: { children: string }) => (
  <code className="font-mono text-foreground">
    {createElement('bdi', null, ...text.split(/(?=[.[])/).flatMap((piece, i): ReactNode[] => (i === 0 ? [piece] : [createElement('wbr'), piece])))}
  </code>
)
const Value = ({ of }: { of: unknown }) => (of === undefined ? <span>{t('value.none')}</span> : <Written>{textOfValue(of)}</Written>)

function One({ of: { at, before, after, order, sealed, unsure } }: { of: Leaf }) {
  const place = order === true ? t('exact.order', { at: textOfPlace(at) }) : textOfPlace(at)
  // (all of it is new, or gone: there is no other side to say)
  if (at.length === 0 && (before === undefined || after === undefined)) return <Value of={before ?? after} />
  return (
    <>
      {place !== '' && <Written>{place}</Written>}
      {place !== '' && ': '}
      {sealed === true ? (
        t('approval.hidden')
      ) : (
        <>
          {unsure === true ? t('exact.unsure') : <Value of={before} />}
          {' → '}
          <Value of={after} />
        </>
      )}
    </>
  )
}

/** `open`: what is drawn over it does not say what changes. `unfound`: a name in it is not found, which is said, for the id alone stands there. */
export function Exactly({ of, open, unfound = false }: { of: readonly Leaf[]; open: boolean; unfound?: boolean }) {
  const [wanted, want] = useState<boolean>()
  if (of.length === 0) return null
  const whole = of.some(({ at, before, after }) => at.length === 0 && (before === undefined || after === undefined))
  return (
    <Collapsible open={wanted ?? open} onOpenChange={want} className="flex min-w-0 flex-col items-start gap-1 text-xs text-muted-foreground" data-exact>
      {unfound && <p>{t('exact.unfound')}</p>}
      <CollapsibleTrigger asChild>
        <Button variant="link" size="xs" className="group/exact px-0 font-normal text-muted-foreground has-[>svg]:px-0">
          {whole ? t('exact.whole') : t('exact.count', { count: of.length })}
          <ChevronRight aria-hidden="true" className="transition-transform group-data-[state=open]/exact:rotate-90" />
        </Button>
      </CollapsibleTrigger>
      <CollapsibleContent>
        <ul className="flex flex-col gap-1 border-l pl-3 wrap-anywhere">
          {of.map((leaf) => (
            <li key={`${leaf.order === true ? 'order ' : ''}${textOfPlace(leaf.at)}`}>
              <One of={leaf} />
            </li>
          ))}
        </ul>
      </CollapsibleContent>
    </Collapsible>
  )
}
