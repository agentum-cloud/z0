// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What a form says over its fields: what became of it, and what to do next.
import { CircleAlert, History } from 'lucide-react'
import type { ReactNode } from 'react'
import { t } from '../i18n'
import { ANOTHER_PERSON } from '../logic/client'
import { clip } from '../logic/fields'
import { type Trouble, isRefusal } from '../logic/run'
import type { Doc, FieldDoc } from '../sdk'
import { AsItIsNow } from './different'
import { ProblemPanel, SignInHere } from './problem'
import { Refused } from './refused'
import { Alert, AlertDescription, AlertTitle } from './ui/alert'
import { Button } from './ui/button'

export type FormNotice =
  /**
   * What was typed before the page went away is here again, but for the fields that are `left` out. `lost`: it was sent, and no answer came; the same
   * request can be sent again safely (`safe`), or it would be another one, and the person has to `look` first.
   */
  | { readonly kind: 'draft'; readonly left: readonly string[]; readonly lost?: 'safe' | 'look' | undefined }
  /** Somebody else has changed the record: what of it is in the form now (`taken`), the fields that both have changed, and whether the form is not offered any more. */
  | { readonly kind: 'joined'; readonly taken: readonly string[]; readonly clashes: readonly string[]; readonly over: boolean }
  | { readonly kind: 'nothing' }
  /** It was not done, or nobody knows; `rest` is what is wrong and belongs to no field that is drawn. */
  | { readonly kind: 'trouble'; readonly trouble: Trouble; readonly rest: readonly string[] }

/** Whether a link of the notice leads to the login and back to this form. With somebody else signed in it leads to their page, where nothing of this one is kept. */
export const keepsWhatWasTyped = (notice: FormNotice): boolean => notice.kind === 'trouble' && notice.trouble.problem.status === 401 && notice.trouble.problem.code !== ANOTHER_PERSON

interface NoticeOfFormProps {
  notice: FormNotice
  name: string
  /** The button that sends the form. */
  word: string
  /** The label of the step that the form is of; none for a record that is made or edited. */
  step: string | undefined
  isNew: boolean
  doc: Doc | undefined
  /** Every field the record is shown with. */
  shown: readonly FieldDoc[]
  /** The label of a field, by its name. */
  labelOf: (field: string) => string
  onStartOver: () => void
  /** Leads to a field. */
  onField: (field: string) => void
}

export function NoticeOfForm(props: NoticeOfFormProps) {
  const { notice } = props
  const { title, body } = saying(props)
  const Icon = notice.kind === 'draft' ? History : CircleAlert
  return (
    <Alert role={notice.kind === 'draft' ? 'note' : 'alert'}>
      <Icon aria-hidden="true" />
      <AlertTitle className="line-clamp-none">
        <bdi>{title}</bdi>
      </AlertTitle>
      {/* (a problem has a frame of its own, and one within another is a frame too many) */}
      {body !== undefined && <AlertDescription className="wrap-anywhere *:data-[slot=alert]:block *:data-[slot=alert]:border-0 *:data-[slot=alert]:bg-transparent *:data-[slot=alert]:p-0 [&_[data-slot=alert]>svg]:hidden">{body}</AlertDescription>}
    </Alert>
  )
}

function saying({ notice, name, word, step, isNew, doc, shown, labelOf, onStartOver, onField }: NoticeOfFormProps): { readonly title: string; readonly body?: ReactNode } {
  switch (notice.kind) {
    case 'nothing':
      return { title: t('form.unchanged') }
    case 'draft': {
      const { left, lost } = notice
      return {
        title: t('form.draft'),
        body: (
          <>
            {left.length > 0 && <p>{t('form.draft-left', { names: left.map(labelOf).join(', ') })}</p>}
            {lost !== undefined && <p>{t(lost === 'safe' ? 'form.draft-sent' : 'form.draft-doubt')}</p>}
            <Button type="button" variant="outline" size="sm" onClick={onStartOver}>
              {t('form.start-over')}
            </Button>
          </>
        ),
      }
    }
    case 'joined':
      return {
        title: t('trouble.changed', { name: clip(name, 80) }),
        body: (
          <>
            {notice.taken.length > 0 && <p>{t('form.joined-taken', { names: notice.taken.join(', ') })}</p>}
            {notice.clashes.length > 0 && (
              <div className="flex flex-wrap items-center gap-x-3">
                <p>{t('form.joined-both')}</p>
                {/* (on a phone they are below, out of sight) */}
                {notice.clashes.map((field) => (
                  <Button key={field} type="button" variant="link" size="sm" className="px-0 underline" onClick={() => { onField(field) }}>
                    <bdi>{labelOf(field)}</bdi>
                  </Button>
                ))}
              </div>
            )}
            <p>{notice.over ? t('trouble.changed-over', { action: word }) : t('form.joined-send', { action: word })}</p>
          </>
        ),
      }
    case 'trouble': {
      const { kind, problem, now, signIn } = notice.trouble
      if (kind === 'unknown') {
        return {
          title: t('trouble.unknown'),
          body: (
            <>
              <p>{t('form.unknown-why')}</p>
              {isRefusal(problem) && <ProblemPanel problem={problem} doubt />}
              {!isRefusal(problem) && signIn && <SignInHere problem={problem} />}
              <p>{t('form.unknown-again', { action: word })}</p>
              {isNew && <p>{t('form.unknown-changed')}</p>}
            </>
          ),
        }
      }
      if (kind === 'lost') {
        return {
          title: t('trouble.unknown'),
          body: (
            <>
              <p>{t('form.unknown-why')}</p>
              {doc !== undefined && <AsItIsNow fields={shown} before={doc} now={now} />}
              {problem.code === 'insufficient_user_authentication' && <ProblemPanel problem={problem} doubt />}
              {signIn && <SignInHere problem={problem} />}
              <p>{t('trouble.lost-look')}</p>
            </>
          ),
        }
      }
      if (kind === 'sign-in' && problem.code !== 'insufficient_user_authentication' && problem.code !== ANOTHER_PERSON) {
        return {
          title: t('form.signed-out'),
          body: (
            <>
              <p>{t('form.signed-out-hint')}</p>
              <SignInHere problem={problem} />
            </>
          ),
        }
      }
      const why = now === 'gone' ? <p>{t('trouble.gone')}</p> : kind === 'changed' ? <p>{t('form.changed-unread')}</p> : <Refused problem={problem} doc={doc} action={step} asked={false} />
      return { title: t('form.not-done'), body: notice.rest.length > 0 ? notice.rest.map((one) => <p key={one}>{one}</p>) : why }
    }
  }
}
