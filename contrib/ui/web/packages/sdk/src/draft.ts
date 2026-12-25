// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// One intended change, and the one Idempotency-Key it may carry (docs/hypermedia.md section 6: a request sent again with the same key and
// If-Match gets the first answer and writes nothing).

/** A request that is not the one this draft was made for: the server would refuse the key (`key_reused`), so the client does first. */
export class DraftChangedError extends Error {
  constructor() {
    super('a draft carries one request; a changed request needs a new draft')
    this.name = 'DraftChangedError'
  }
}

/**
 * A second try of a control whose route takes no key (`idempotent: false`), after it was done or its answer was lost: it would be done again. Read the record,
 * and make a new draft when it is still wanted.
 */
export class SentOnceError extends Error {
  constructor() {
    super('this control takes no key: sent again, it is done again. Read the record first; a new draft is a new change')
    this.name = 'SentOnceError'
  }
}

export class Draft {
  /** A UUID version 4, made once when the draft is made and sent with every try of its request. */
  readonly key: string
  #request: string | undefined

  constructor(key: string) {
    this.key = key
  }

  /** Fixes the request of the draft at its first use; a different request afterwards throws, and so does the same one when it goes with no key (`keyed` false). */
  bind(request: string, keyed: boolean): void {
    if (!keyed && this.#request === request) throw new SentOnceError()
    this.#request ??= request
    if (this.#request !== request) throw new DraftChangedError()
  }

  /** Lets go of the request, which the service has refused with nothing done: `run` calls it for one that went with no key, so that the draft may be sent again. */
  free(): void {
    this.#request = undefined
  }
}

/**
 * Make one when the form is drawn (or a button is pressed) and keep it until the change is saved or the person changes the draft:
 * a double click or a resend after a lost answer then writes once. After any change of the body, make a new one. `key` is that of a draft whose request
 * was sent before the page was loaded again, so that the same request is still that one.
 */
export function newDraft(key: string = crypto.randomUUID()): Draft {
  return new Draft(key)
}
