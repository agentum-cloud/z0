// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// A document read through the SDK for a screen: loading, the document, or the problem the API answered with. It is one read, started when the
// address changes and given up when the screen goes (`AbortSignal`), the one effect a screen needs to synchronise with the server.
import { useCallback, useEffect, useState } from 'react'
import { t } from '../i18n'
import type { Failure, Hypermedia, Problem, Result } from '../sdk'
import { useHypermedia } from './client'
import { reloadToSignIn } from './reload'

export type Loaded<T> =
  | { readonly state: 'loading' }
  /** `again` reads once more: after something was done that the document does not say itself, and the way out of a failure that may pass. */
  | { readonly state: 'ready'; readonly data: T; readonly again: () => void }
  | { readonly state: 'failed'; readonly problem: Problem; readonly again: () => void }

/** What a screen says when the service could not be reached at all (the SDK throws for that, and only for that). */
export function unreachable(): Problem {
  return { code: 'unreadable', status: 0, title: t('problem.network'), detail: t('problem.retry') }
}

// Screens take a problem. The SDK also recognises a step-up from the Bearer challenge alone.
export function displayProblem(failure: Failure): Problem {
  if (failure.kind !== 'step-up') return failure.problem
  return {
    ...failure.problem,
    code: 'insufficient_user_authentication',
    ...(failure.acrValues === undefined ? {} : { acr_values: failure.acrValues }),
    ...(failure.maxAge === undefined ? {} : { max_age: failure.maxAge }),
  }
}

type Outcome<T> = Result<T> | 'unreachable'

/**
 * `path` is a path the app builds (`/orders/<id>`), which the SDK puts behind the base of the API; `read` is async, so a path the SDK refuses is a
 * failed screen, not a throw in the effect. `read` must be the same function at every render (declare it outside the component): a new one
 * would read again.
 *
 * A 401 of this read, the one the screen is for, loads the page again: with no session the server then sends the person to the login and back here, and
 * when somebody else has signed in (`ANOTHER_PERSON`) it gives their page.
 * It does so once in ten seconds (`reloadToSignIn`); a second 401 is shown. A read beside it (the name of a Ref, the choices of a filter) never reloads.
 *
 * `kept` is the document when the page still has it (a list one comes back to): it is ready at once, and read again behind that. What the read gives
 * takes its place, a refusal too: the session may have ended meanwhile.
 */
export function useLoad<T>(path: string, read: (hm: Hypermedia, path: string, signal: AbortSignal) => Promise<Result<T>>, kept?: T): Loaded<T> {
  const hm = useHypermedia()
  const [attempt, setAttempt] = useState(0)
  const [done, setDone] = useState<{ readonly path: string; readonly attempt: number; readonly outcome: Outcome<T> }>()
  const again = useCallback(() => {
    setAttempt((n) => n + 1)
  }, [])
  useEffect(() => {
    const control = new AbortController()
    const settle = (outcome: Outcome<T>) => {
      if (control.signal.aborted) return
      if (outcome !== 'unreachable' && !outcome.ok && outcome.kind === 'unauthorized' && reloadToSignIn()) return
      setDone({ path, attempt, outcome })
    }
    read(hm, path, control.signal).then(settle, () => {
      settle('unreachable')
    })
    return () => {
      control.abort()
    }
  }, [hm, path, attempt, read])
  // (read again, it stays in sight until the new one has come)
  if (done?.path !== path || (done.attempt !== attempt && (done.outcome === 'unreachable' || !done.outcome.ok))) return kept === undefined ? { state: 'loading' } : { state: 'ready', data: kept, again }
  const { outcome } = done
  if (outcome === 'unreachable') return { state: 'failed', problem: unreachable(), again }
  return outcome.ok ? { state: 'ready', data: outcome.data, again } : { state: 'failed', problem: displayProblem(outcome), again }
}
