// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The typed client over the plain JSON of the API: paths, parameters and answers come from the OpenAPI document of the service. The app brings
// its own types, generated from the `/openapi.json` of its assembled service (`openapi-typescript`), and gives them as `Paths`:
//
//   import type { paths } from './api'   // made by `openapi-typescript <service>/openapi.json -o api.d.ts --default-non-nullable false`
//   const api = createApiClient<paths>(transport)
//
// `--default-non-nullable false` matters: a field with a default is still optional in an answer, because a mask can hide it, and the compiler
// then makes the caller handle its absence. The client asks for `application/json`, and a refusal is a problem (`application/problem+json`): its
// types hold these two, and the hypermedia documents are read through `createHypermedia`.
import createClient, { type Middleware } from 'openapi-fetch'
import { wouldRound } from './json.ts'
import { failure, isSignInResponse } from './result.ts'
import { type Transport, ForeignHrefError } from './transport.ts'

export type ApiClient<Paths extends object> = ReturnType<typeof createApiClient<Paths>>

/** The problem of an answer that is not the service's: the caller reads `error.code` of every refusal, whoever made it. */
function unreadable(status: number, title: string): Response {
  const body = { code: 'unreadable', status, title }
  return new Response(JSON.stringify(body), { status, statusText: title, headers: { 'Content-Type': 'application/problem+json' } })
}

// A redirect or a page of HTML is not an answer of the API: the caller gets the 401 the hypermedia client gives it as `unauthorized`,
// where openapi-fetch would throw on the page and give an empty error for a redirect. A refusal that is no problem document (the page of a
// gateway) is one too, with its own status. A 401 that is no step-up calls `onUnauthorized`, by the same function the hypermedia client uses.
const signIn = (onUnauthorized: (() => void) | undefined): Middleware => ({
  // a dot segment is not escaped in a path: it would take the call, and its credential, out of the base
  onRequest({ params }) {
    for (const value of Object.values(params.path ?? {})) if (value === '.' || value === '..') throw new ForeignHrefError(value)
  },
  async onResponse({ response, options }) {
    if (isSignInResponse(response)) {
      onUnauthorized?.()
      return unreadable(401, 'Unauthorized')
    }
    if (response.ok) {
      // A typed number cannot become a raw JSON object. Keep the original response
      // available even after a write, so recovering the digits takes no second request.
      if (options.parseAs === 'json' && response.body !== null && wouldRound(await response.clone().text())) {
        throw Object.assign(new RangeError('The JSON response needs an exact number. Read the original response as text.'), { response })
      }
      return undefined
    }
    const refused = failure(response, await response.clone().text())
    if (refused.kind === 'unauthorized') onUnauthorized?.()
    if (refused.problem.code !== 'unreadable') return undefined
    const normalized = unreadable(response.status, response.statusText)
    // A 401 may carry the whole step-up request in its challenge, even with no body.
    const challenge = response.headers.get('WWW-Authenticate')
    if (response.status === 401 && challenge !== null) normalized.headers.set('WWW-Authenticate', challenge)
    return normalized
  },
})

export function createApiClient<Paths extends object>(transport: Transport, options: { readonly onUnauthorized?: () => void } = {}) {
  const client = createClient<Paths, 'application/json' | 'application/problem+json'>({
    baseUrl: transport.baseUrl,
    fetch: (request) => transport.fetch(request),
    headers: { Accept: 'application/json' },
  })
  client.use(signIn(options.onUnauthorized))
  return client
}
