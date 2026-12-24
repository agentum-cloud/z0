// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { CircleAlert, FileQuestion, Lock, LogIn } from 'lucide-react'
import { t } from '../i18n'
import { problemTitle, wayOut } from '../logic/problem'
import type { Problem } from '../sdk'
import { Link } from './link'
import { Notice } from './notice'
import { Alert, AlertDescription, AlertTitle } from './ui/alert'
import { Button } from './ui/button'

/** The words of the server about a problem, and its status for whoever is asked for help. */
function Words({ problem }: { problem: Problem }) {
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

/** The way back in: a page load, not a step of the router: the server sends a page with no session to the login, and back to this address after it. */
function SignIn() {
  return (
    <Button asChild>
      <a href={window.location.pathname + window.location.search}>{t('problem.sign-in')}</a>
    </Button>
  )
}

/** What the API refused with beside what is already on screen (a next page that did not come), as it said it: its title and detail are the server's words. */
export function ProblemPanel({ problem }: { problem: Problem }) {
  return (
    <Alert>
      <CircleAlert aria-hidden="true" />
      <AlertTitle className="line-clamp-none">
        <bdi>{problemTitle(problem)}</bdi>
      </AlertTitle>
      <AlertDescription>
        <Words problem={problem} />
        {problem.status === 401 && (
          <>
            <p>{t('problem.hint.sign-in')}</p>
            <SignIn />
          </>
        )}
      </AlertDescription>
    </Alert>
  )
}

/** The screen of a page that could not be read: what the API said, and the one thing to do about it (sign in, go to a page of one's own, read again). */
export function ProblemScreen({ problem, again, level }: { problem: Problem; again: () => void; level?: 1 | 2 }) {
  const way = wayOut(problem)
  const icon = way === 'sign-in' ? LogIn : problem.status === 403 ? Lock : problem.status === 404 ? FileQuestion : CircleAlert
  const action = {
    'sign-in': <SignIn />,
    leave: (
      <Button asChild variant="outline">
        <Link to="/">{t('page.first')}</Link>
      </Button>
    ),
    again: <Button onClick={again}>{t('problem.again')}</Button>,
  }[way]
  return (
    <Notice icon={icon} title={problemTitle(problem)} action={action} alert {...(level === undefined ? {} : { level })}>
      <Words problem={problem} />
      {problem.status === 401 && <p>{t('problem.hint.sign-in')}</p>}
      {problem.status === 403 && <p>{t('problem.hint.forbidden')}</p>}
      {problem.status === 404 && <p>{t('problem.hint.missing')}</p>}
    </Notice>
  )
}
