// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The typed client over the plain JSON of the API: paths, parameters and answers come from the OpenAPI document of the service. The app brings
// its own types, generated from the `/openapi.json` of its assembled service (`openapi-typescript`), and gives them as `Paths`:
//
//   import type { paths } from './api'   // made by `openapi-typescript <service>/openapi.json -o api.d.ts --default-non-nullable false`
//   const api = createApiClient<paths>(transport)
//
// `--default-non-nullable false` matters: a field with a default is still optional in an answer, because a mask can hide it, and the compiler
// then makes the caller handle its absence. The client asks for `application/json` and its types hold that media type only: the hypermedia
// documents are read through `createHypermedia`.
import createClient, { type Middleware } from 'openapi-fetch'
import { failure, isSignInResponse } from './result.ts'
import type { Transport } from './transport.ts'

export type ApiClient<Paths extends object> = ReturnType<typeof createApiClient<Paths>>

// A redirect or a page of HTML is not an answer of the API: the caller gets the 401 the hypermedia client gives it as `unauthorized`
// (`error.code` is `unreadable`), where openapi-fetch would throw on the page and give an empty error for a redirect.
// A 401 that is no step-up is the same case for the shell (`onUnauthorized`), decided by the same function the hypermedia client uses.
const signIn = (onUnauthorized: (() => void) | undefined): Middleware => ({
  async onResponse({ response }) {
    if (isSignInResponse(response)) {
      onUnauthorized?.()
      const body = { code: 'unreadable', status: 401, title: 'Unauthorized' }
      return new Response(JSON.stringify(body), { status: 401, statusText: body.title, headers: { 'Content-Type': 'application/problem+json' } })
    }
    if (response.status === 401 && failure(response, await response.clone().text()).kind === 'unauthorized') onUnauthorized?.()
    return undefined
  },
})

export function createApiClient<Paths extends object>(transport: Transport, options: { readonly onUnauthorized?: () => void } = {}) {
  const client = createClient<Paths, 'application/json'>({
    baseUrl: transport.baseUrl,
    fetch: (request) => transport.fetch(request),
    headers: { Accept: 'application/json' },
  })
  client.use(signIn(options.onUnauthorized))
  return client
}
