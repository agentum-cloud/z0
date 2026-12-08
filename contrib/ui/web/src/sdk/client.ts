// The typed client over the plain JSON of the API: paths, parameters and answers come from the OpenAPI document of the service
// (`api.d.ts`, made by `pnpm run types`). A masked field is optional in an answer, so the compiler makes the caller handle its absence.
// The client asks for `application/json` and its types hold that media type only: the hypermedia documents are read through `createHypermedia`.
import createClient from 'openapi-fetch'
import type { components, paths } from './api'
import type { Transport } from './transport'

export type Schemas = components['schemas']
export type ApiClient = ReturnType<typeof createApiClient>

export function createApiClient(transport: Transport) {
  return createClient<paths, 'application/json'>({
    baseUrl: transport.baseUrl,
    fetch: (request) => transport.fetch(request),
    credentials: 'same-origin',
    headers: { Accept: 'application/json' },
  })
}
