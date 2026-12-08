# The SDK

The only module of the UI that talks to the API. A screen never calls `fetch` and never joins a URL; it asks this module.

| File | What it is |
|---|---|
| `api.d.ts` | Types generated from the OpenAPI document of the service (`pnpm run types`). Do not edit. |
| `__fixtures__/` | `openapi.json` and `exchanges.json`, recorded from the orders example by `go test -run TestTheUIFixtures` in `examples/orders` (`Z0_UI_FIXTURES=1` records). `replay.ts` plays the exchanges back in tests. |
| `transport.ts` | `createTransport({baseUrl, fetch?})`: where the API is (`/app/api` in the browser) and the injected `fetch`. `resolveHref` puts a document's `href` behind the base and refuses anything that is not a path of the service. |
| `client.ts` | `createApiClient(transport)`: the typed client over the plain JSON (`openapi-fetch`). Paths, parameters and answers are checked by the compiler. |
| `hypermedia.ts`, `documents.ts` | `createHypermedia(transport)`: `get`, `list` (follows `next`, stops at a page cap), `run(control, body, draft)`. The documents of `application/vnd.z0+json`: `Doc`, `Control`, `FieldDoc`, `searchHref`. |
| `draft.ts` | `newDraft()`: one intended change and its `Idempotency-Key`. |
| `result.ts`, `problem.ts` | What a call gives back and the problem it can be refused with. |

## Rules

- **Hrefs.** An `href` of a document is a path of the service (`/orders/…`). Give it to the SDK as it is; the transport adds the base. Never write
  `'/orders/' + id`: follow `self`, `next`, the edge's link or a control's `href`. A `search` control's query is built by `searchHref`.
- **Results, not exceptions.** `get`, `list` and `run` return `Result<T>`: `ok: true` with `data`, `etag`, `location`, `replayed`; or `ok: false` with
  `kind`:
  - `conflict` (412): the record changed since the version the caller saw. The answer holds no record: read the record again from its `self` and merge.
  - `step-up` (401 `insufficient_user_authentication`): `maxAge` and `acrValues` say how fresh a login must be; send the person to sign in again.
  - `unauthorized` (any other 401): no session; the shell reloads to the login.
  - `problem`: every other refusal; branch on `problem.code`. `fields` holds the faults of the body by JSON Pointer; `pointer('total')` is `/total`.
  A network failure, a foreign href and a changed draft throw: they are bugs or an offline browser, not answers.
- **Versions.** A control of a record carries `If-Match` with the version of the document it came from, and `run` sends every header a control lists.
  After a `conflict`, read the record again and run the control of what you read.
- **Drafts.** Make a draft when a form is drawn and keep it until the change is saved. A double submit or a resend after a lost answer sends the same
  `Idempotency-Key`, so the server writes once and answers `replayed: true`. A draft carries one request: a changed body needs a new draft.
- **Masks.** A field the person may not read is absent from a record, so every member but `id`, `version`, `created_at` and `updated_at` is optional in
  the types. Never assert it away (`!`, `as`): check it. `_fields` still lists a masked field, and `_controls` is empty when nothing may be done.
- **Types.** After the server's schema changes, record the fixtures again and run `pnpm run types`. `pnpm run test` fails while `api.d.ts` differs from
  `__fixtures__/openapi.json`, and the Go test of the example fails while that document differs from what the app answers.
  The types are generated with `--default-non-nullable false`: with the default a field that has a `default` would be typed present, and a mask can hide it.
