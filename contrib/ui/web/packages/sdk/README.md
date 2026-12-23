# `@z0/sdk`

The TypeScript client of a z0 API, with no React and no DOM. It is the only code of the UI (`@z0/ui`) that talks to the API: a screen never
calls `fetch` and never joins a URL; it asks this package. Its one entry is `src/index.ts`; the pnpm root, the lockfile and the checks are those
of [contrib/ui/web](../../README.md). It is not published.

| File of `src/` | What it is |
|---|---|
| `__fixtures__/` | The documents the tests run on, recorded from the running service: `openapi.json` and `exchanges.json` (the orders example, by `go test -run TestTheUIFixtures` in `examples/orders`), `members.json` (a resource that declares every member, by `go test -run TestTheMembersOfFieldsAndControlsArePinned` in the root module), all written under `Z0_UI_FIXTURES=1`. `api.d.ts` is the types of `openapi.json` (`pnpm run types`), for the tests only: the library exports no types of any app. `replay.ts` plays the exchanges back. |
| `transport.ts` | `createTransport({baseUrl, fetch?})`: where the API is (`/app/api` in the browser) and the injected `fetch`; every call goes out with `credentials: 'same-origin'` and `redirect: 'manual'`. `resolveHref` puts a document's `href` behind the base and refuses anything that is not a path of the service. |
| `client.ts` | `createApiClient<paths>(transport, {onUnauthorized?})`: the typed client over the plain JSON (`openapi-fetch`). Paths, parameters and answers are checked by the compiler, against the `paths` the app generated from its own `/openapi.json`. `onUnauthorized` is called once for each answer that is the `unauthorized` case below (the same decision as the hypermedia client's), so the shell can send the person to the login. |
| `hypermedia.ts`, `documents.ts` | `createHypermedia(transport, {onUnauthorized?})`: `get`, `list` (follows `next`, stops at a page cap), `run(control, body, draft, {confirmed})`; `onUnauthorized` is called when a call's result is `unauthorized`, whatever the call. The documents of `application/vnd.z0+json`: `Doc`, `Control`, `FieldDoc`, `searchHref`. |
| `draft.ts` | `newDraft()`: one intended change and its `Idempotency-Key`. |
| `result.ts`, `problem.ts` | What a call gives back and the problem it can be refused with. |

When `onUnauthorized` is wired to `location.reload()`, it needs a loop guard: a navigation that is admitted while the API keeps answering 401 would otherwise reload the page forever.

## Rules

- **Hrefs.** An `href` of a document is a path of the service (`/orders/…`). Give it to the SDK as it is; the transport adds the base. Never write
  `'/orders/' + id`: follow `self`, `next`, the edge's link or a control's `href`. A `search` control's query is built by `searchHref`.
- **Results, not exceptions.** `get`, `list` and `run` return `Result<T>` for everything the server may answer: `ok: true` with `data`, `etag`,
  `location`, `replayed`; or `ok: false` with `kind`:
  - `conflict` (412): the record changed since the version the caller saw. The answer holds no record: read the record again from its `self` and merge.
  - `step-up` (401 `insufficient_user_authentication`): `maxAge` (a whole number of seconds) and `acrValues` say how fresh a login must be; send the person to sign in again.
  - `unauthorized` (any other 401, a redirect the SDK did not follow, a 200 page of HTML in front of the service): no session; the shell reloads to the login.
  - `problem`: every other refusal, and an answer that is no document of the service (`code` `unreadable`); branch on `problem.code`
    (`KNOWN_CODES` is a hint, a service may send others). `fields` holds the faults of the body by JSON Pointer, several for one field; `pointer('total')` is `/total`.
  A success with no body (a 204) has `data` undefined, and `run` types it so. The typed client answers the same cases the same way: a redirect or a
  page of HTML becomes a 401 whose `error` is a problem with `code` `unreadable` (`response.status` 401), never a throw.
- **Errors the SDK throws.** What the server never answers, so a bug or an offline browser, not a result: `ForeignHrefError` (an href that is not a path
  under the base), `DraftChangedError` (a draft sent twice with another body), `UnsupportedMethodError` (`run` of a control that is no POST, PUT,
  PATCH or DELETE), `HighImpactNotConfirmedError` (see High impact below), `RangeError` (`pages` is not a whole number from 1 to `MAX_PAGES`), and the
  network error of `fetch`.
- **High impact.** `run` refuses a `high_impact` control unless the call says `{ confirmed: true }`. The screen owes the person's confirmation first
 ; a screen that passes the flag without asking has no excuse the SDK can see.
- **Versions.** A control of a record carries `If-Match` with the version of the document it came from, and `run` sends every header a control lists,
  except `Accept`, `Content-Type` and `Idempotency-Key`, which are the SDK's. After a `conflict`, read the record again and run the control of what you read.
- **Drafts.** Make a draft when a form is drawn and keep it until the change is saved. A double submit or a resend after a lost answer sends the same
  `Idempotency-Key`, so the server writes once and answers `replayed: true`. A draft carries one request (its method, href and body, keys in any order):
  a changed body needs a new draft. `newDraft` uses `crypto.randomUUID`, which a browser offers on a secure context only; the session cookie (`__Host-`)
  needs HTTPS anyway.
- **Masks.** A field the person may not read is absent from a record, so every member but `id`, `version`, `created_at` and `updated_at` is optional in
  the types. Never assert it away (`!`, `as`): check it. `_fields` still lists a masked field, and `_controls` is empty when nothing may be done.
  A field of `_fields` with `readOnly` is never written by the client (a form skips it before `required`); `writeOnly` is written and never shown back.
- **Types.** The library has no types of an app: generate them from the assembled service,
  `openapi-typescript <service>/openapi.json -o api.d.ts --default-non-nullable false`, and give them as `createApiClient<paths>`. Without
  `--default-non-nullable false` a field that has a `default` would be typed present, and a mask can hide it. After the server's schema changes, record
  the fixtures again and run `pnpm run types`: `pnpm run test` fails while `api.d.ts` differs from `__fixtures__/openapi.json`, the Go test of the
  example fails while that document or an exchange differs from what the app answers, and `members.test.ts` fails when a field or a control carries a
  member the SDK does not list.
