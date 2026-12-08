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
import createClient from 'openapi-fetch'
import type { Transport } from './transport'

export type ApiClient<Paths extends object> = ReturnType<typeof createApiClient<Paths>>

export function createApiClient<Paths extends object>(transport: Transport) {
  return createClient<Paths, 'application/json'>({
    baseUrl: transport.baseUrl,
    fetch: (request) => transport.fetch(request),
    headers: { Accept: 'application/json' },
  })
}
