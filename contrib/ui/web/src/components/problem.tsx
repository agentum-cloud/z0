// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { CircleAlert, FileQuestion, Lock, LogIn } from 'lucide-react'
import { t } from '../i18n'
import { ANOTHER_PERSON } from '../logic/client'
import { problemTitle, wayOut } from '../logic/problem'
import { type StepUp, useStepUp } from '../logic/step-up'
import type { Problem } from '../sdk'
import { Link } from './link'
import { type ListOf, NotOpen, useNotOpen } from './not-open'
import { Notice } from './notice'
import { Alert, AlertDescription, AlertTitle } from './ui/alert'
import { Button } from './ui/button'

/** The words of the server about a problem, and its status for whoever is asked for help. */
function Words({ problem }: { problem: Problem }) {
  if (isAnother(problem)) return null // the page says it in its own words
  return (
    <>
      {problem.detail !== undefined && (
        <p>
          <bdi>{problem.detail}</bdi>
        </p>
      )}
      {problem.status > 0 && <p className="text-xs">{t('problem.status', { status: problem.status })}</p>}
    </>
  )
}

/** The way to the login: a page load, not a step of the router, because the login is a page of the server, which comes back to this address after it. */
function SignIn({ href, children }: { href: string; children: string }) {
  return (
    <Button asChild>
      <a href={href}>{children}</a>
    </Button>
  )
}

/** This page, loaded again: with no session the server sends it to the login by itself, and to another person it gives their own. */
export function SignInHere({ problem }: { problem: Problem }) {
  return <SignIn href={window.location.pathname + window.location.search}>{t(isAnother(problem) ? 'fault.reload' : 'problem.sign-in')}</SignIn>
}

const isAnother = (problem: Problem): boolean => problem.code === ANOTHER_PERSON
const titleOf = (problem: Problem): string => (isAnother(problem) ? t('problem.another.title') : problemTitle(problem))
/** What to do about a 401, beside its button. */
const hintOf = (problem: Problem): string => t(isAnother(problem) ? 'problem.another.hint' : 'problem.hint.sign-in')

function SignInAgain({ step }: { step: StepUp }) {
  return <SignIn href={step.href}>{t('problem.step-up.action')}</SignIn>
}

/** Why the sign-in of the person is not enough, and that nothing was done; not in `doubt`, when a try before this one may have been. */
function Why({ step, doubt = false }: { step: StepUp; doubt?: boolean }) {
  return (
    <>
      <p>{step.factor ? t('problem.step-up.factor') : t('problem.step-up.fresh')}</p>
      <p>
        {!doubt && t('problem.step-up.nothing')} {t('problem.step-up.after')}
      </p>
    </>
  )
}

/** What the API refused with beside what is already on screen (a next page that did not come), as it said it: its title and detail are the server's words. */
export function ProblemPanel({ problem, doubt = false }: { problem: Problem; doubt?: boolean }) {
  const step = useStepUp(problem)
  if (step !== undefined) {
    return (
      <Alert>
        <LogIn aria-hidden="true" />
        <AlertTitle className="line-clamp-none">{t('problem.step-up.title')}</AlertTitle>
        <AlertDescription>
          <Why step={step} doubt={doubt} />
          <SignInAgain step={step} />
        </AlertDescription>
      </Alert>
    )
  }
  return (
    <Alert>
      <CircleAlert aria-hidden="true" />
      <AlertTitle className="line-clamp-none">
        <bdi>{titleOf(problem)}</bdi>
      </AlertTitle>
      <AlertDescription>
        <Words problem={problem} />
        {problem.status === 401 && (
          <>
            <p>{hintOf(problem)}</p>
            <SignInHere problem={problem} />
          </>
        )}
      </AlertDescription>
    </Alert>
  )
}

/**
 * The screen of a page that could not be read: what the API said, and the one thing to do about it (sign in, sign in again, go to a page of one's own, read again).
 * `list` is the list that the page is of: when nobody may use it yet, that is what is said.
 */
export function ProblemScreen({ problem, again, level, list }: { problem: Problem; again: () => void; level?: 1 | 2; list?: ListOf }) {
  const step = useStepUp(problem)
  const notOpen = useNotOpen(problem, list)
  if (list !== undefined && notOpen) return <NotOpen list={list} byRule={problem.decision !== undefined} {...(level === undefined ? {} : { level })} />
  if (step !== undefined) {
    return (
      <Notice icon={LogIn} title={t('problem.step-up.title')} action={<SignInAgain step={step} />} alert {...(level === undefined ? {} : { level })}>
        <Why step={step} />
      </Notice>
    )
  }
  const way = wayOut(problem)
  const icon = way === 'sign-in' ? LogIn : problem.status === 403 ? Lock : problem.status === 404 ? FileQuestion : CircleAlert
  const action = {
    'sign-in': <SignInHere problem={problem} />,
    leave: (
      <Button asChild variant="outline">
        <Link to="/">{t('page.first')}</Link>
      </Button>
    ),
    again: <Button onClick={again}>{t('problem.again')}</Button>,
  }[way]
  return (
    <Notice icon={icon} title={titleOf(problem)} action={action} alert {...(level === undefined ? {} : { level })}>
      <Words problem={problem} />
      {problem.status === 401 && <p>{hintOf(problem)}</p>}
      {problem.status === 403 && <p>{t('problem.hint.forbidden')}</p>}
      {problem.status === 404 && <p>{t('problem.hint.missing')}</p>}
    </Notice>
  )
}
