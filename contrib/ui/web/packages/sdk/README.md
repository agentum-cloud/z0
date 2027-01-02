# `@agentum-cloud/z0-sdk`

The TypeScript client of a [z0](https://github.com/agentum-cloud/z0) API. Use it to write your own user interface, a command line tool or a
service that talks to a z0 app. It has no React and no DOM: it runs in Node 22 or later and in a browser, and it only needs `fetch`.

z0 answers a read with the record, its links and the changes this caller may make now. The SDK follows those links and runs those changes, so
your code builds no URL and guesses no permission.

For a web app, [Your own front end](https://github.com/agentum-cloud/z0/blob/main/docs/frontend.md) says where to run it and how people sign in.

## Install

```sh
pnpm add @agentum-cloud/z0-sdk
pnpm add -D typescript@5 @types/node openapi-typescript@7
pnpm pkg set type=module
```

The version is that of the z0 release the package ships with. Before v1.0.0 its names and types may change in any release, each time with a line in the
[CHANGELOG](https://github.com/agentum-cloud/z0/blob/main/CHANGELOG.md), so keep the version pinned in your lockfile.

`openapi-typescript` 7 does not run on TypeScript 7, so the line above names TypeScript 5. The examples below compile with this file:

```jsonc
// tsconfig.json
{
  "compilerOptions": {
    "target": "ES2023",
    "lib": ["ES2023"],
    "types": ["node"],
    "module": "NodeNext",
    "strict": true
  }
}
```

## Make the types

The SDK knows no app. The types come from the OpenAPI document of your own service, and you make them again when its schema changes:

```sh
curl -f -H "Authorization: Bearer $Z0_TOKEN" https://<your service>/openapi.json -o openapi.json
pnpm exec openapi-typescript openapi.json -o api.d.ts --default-non-nullable false
```

A service with a sign-in shows this document only to a caller it knows, so the first line sends a token.

Keep `--default-non-nullable false`. Without it a field that has a default is typed as always present, and z0 may hide it from this caller.

## A client

The code below is one small program, for a service that has orders. It is compiled and run by the tests of this package.

### Connect with a token

`createTransport` says where the service is. A program that is not a browser holds a token, and adds it in the `fetch` it gives:

```ts
// client.ts
import {
  type ApiClient,
  type BatchOperation,
  type Doc,
  type Failure,
  type FlowStep,
  type Hypermedia,
  type Result,
  createApiClient,
  createHypermedia,
  createTransport,
  isWrite,
  newDraft,
  readBranches,
  writeBranches,
} from '@agentum-cloud/z0-sdk'
import type { components, paths } from './api.js'

export type Order = components['schemas']['order']

export function connect(baseUrl: string, token: string, send: typeof fetch = fetch) {
  const transport = createTransport({
    baseUrl, // absolute in Node: https://shop.example.com/api
    fetch: (input, init) => {
      const request = new Request(input, { ...init, credentials: 'omit' })
      request.headers.set('Authorization', `Bearer ${token}`)
      return send(request)
    },
  })
  return { z0: createHypermedia(transport), api: createApiClient<paths>(transport) }
}
```

Create a client for each signed-in session. Pass that session's API access token to `connect`. Keep it out of shared process state.
The example omits cookies and follows no redirects. Use a trusted absolute API URL for `baseUrl`.

### Connect with a browser session

Use the app's actual API prefix, for example `/workspace/app/api`. The browser sends the same-origin session cookie.
The callback can offer sign-in. A request for a stronger or more recent sign-in comes back to the caller as a step-up.

```ts
export function connectBrowser(baseUrl: string, onUnauthorized: () => void, send: typeof fetch = fetch) {
  const transport = createTransport({ baseUrl, fetch: send })
  return { z0: createHypermedia(transport, { onUnauthorized }), api: createApiClient<paths>(transport, { onUnauthorized }) }
}
```

### Read

`list` follows `next` to the last page, 20 pages at most if you do not say. When it stops before the end, `more` holds the link of the next page.
A field this caller may not read is absent, so the compiler makes
you handle that:

```ts
export async function orderLines(z0: Hypermedia, href = '/orders'): Promise<string[]> {
  const orders = await z0.list<Order>(href)
  if (!orders.ok) throw new Error(explain(orders))
  const lines = orders.data.items.map(line)
  return orders.data.more === undefined ? lines : [...lines, '(there are more)']
}

export function line(order: Order): string {
  return `${order.number ?? '(hidden)'}: ${order.total ?? '(hidden)'}`
}
```

### Write

A record lists the changes it allows in `_controls`. A draft is one intended change. This example retries a lost answer once with the
same draft only for a control that accepts an idempotency key. For a control without a key, check the record before deciding what to do.

```ts
export async function change(z0: Hypermedia, order: Doc<Order>, values: components['schemas']['order_patch']): Promise<Result<Doc<Order> | undefined>> {
  const patch = order._controls?.patch
  if (patch === undefined || !isWrite(patch)) throw new Error('this caller may not change this order now')
  const draft = newDraft()
  const send = () => z0.run<Order>(patch, values, draft)
  try {
    return await send()
  } catch (error) {
    if (!(error instanceof TypeError) || patch.idempotent === false) throw error // `fetch` throws a TypeError when the network fails
    return await send()
  }
}
```

### Several changes as one

The entry of the service has a control `batch`. `batch` sends it up to 100 writes, which are all done or none. `dry_run` asks what it would answer: every check and
every rule runs, and nothing is kept.

```ts
export async function wouldDo(z0: Hypermedia, operations: readonly BatchOperation[]): Promise<string[]> {
  const entry = await z0.get('/')
  if (!entry.ok) throw new Error(explain(entry))
  const control = entry.data._controls?.batch
  if (control === undefined || !isWrite(control)) throw new Error('this service takes no batch')
  const asked = await z0.batch(control, operations, { dry_run: true })
  if (asked.ok) return asked.data.map(({ op, status }) => `${op}: ${status}`)
  if (asked.problem.errors === undefined) throw new Error(explain(asked)) // nobody knows what it would answer: no session, no answer, or one that was no dry run
  return asked.problem.errors.map(({ index, field, code }) => [`operation ${index}`, field, code].filter(Boolean).join(', '))
}
```

Pass `{ draft: newDraft() }` in place of `{ dry_run: true }` to have it done. The same draft sends the same batch again after a lost answer. With neither, `batch` throws.
A batch of actions on [outbox rows](https://github.com/agentum-cloud/z0/blob/main/docs/outbox.md) takes no key, so it can be tried here and not done: run those one by one.

### What a result can be

A refusal is a value, not an exception. When `ok` is true, `data` is what you asked for. When it is false, `kind` says what to do:

```ts
export function explain(failure: Failure): string {
  switch (failure.kind) {
    case 'conflict': // 412
      return 'the record changed since it was read: read it again and change what you read'
    case 'step-up': // 401, the login is too old or too weak
      return ['sign in again', failure.acrValues, failure.maxAge === undefined ? '' : `maximum age ${failure.maxAge} seconds`].filter(Boolean).join(' · ')
    case 'unauthorized': // any other 401, or a sign-in page in front of the service
      return 'check your sign-in and verify any pending change before trying again'
    case 'problem': // everything else: branch on the code
      return [failure.problem.code, failure.problem.detail ?? failure.problem.title, ...failure.fields.keys()].join(' ')
  }
}
```

### Plain JSON

`createApiClient` calls an operation by its path. The compiler checks the path, the parameters and the answer against your `api.d.ts`:

```ts
export async function orderNumber(api: ApiClient<paths>, id: string): Promise<string | undefined> {
  const { data, error } = await api.GET('/orders/{id}', { params: { path: { id } } })
  if (error !== undefined) throw new Error(`refused: ${error.code}`)
  return data.number
}
```

`error` is the problem the service answered, and `code` says which. When something in front of the service answered instead of it, `code` is
`unreadable`. Your document does not list that one, so read `response.status` if you must tell it apart.

A successful JSON answer containing a number that JavaScript would round raises a `RangeError`. Its `response` is still readable.
Read that response as text without repeating the request. For documents with arbitrary JSON, request `parseAs: 'text'` from the start,
keep the original text, and use `parseJson`. If the runtime cannot retain the digits, show the original read-only.

### Checking a local draft

These read a draft in the runtime. They make no request and confer no permission to save, activate or run. Let the server validate the complete document.

- `readFlow(text)` lists what each step of a draft reads of the others, with JSON pointers: in `when` and `end`, in a calculation, in the values a call sends, in a wait, in an `each`
  and its body, and in what undoes a step. A draft with faults is read too: each of its `reads` that the save would refuse has the `code` of that, and `unread` lists the places that read in a way
  the package does not know. A text that is no JSON, or has a member or a `stepId` twice, gives undefined.
- Try `rename("ask", "quote")` on the result. Review the returned `edits` before replacing the draft with its `text`.
  A name that is taken or not allowed, or a place in `unread` that may read the step, leaves the rename unavailable. Literals, texts in a condition, JSON keys,
  extractor paths and the spelling of numbers are preserved.
- `renameCell("fee", "total", "amount")` on that draft returns the revised text, including the references to the cell.
  It returns `undefined` if the rename is unsafe. Review the text before replacing the draft.
- `computeFields(step, scope, sample?)` takes a `ComputeStep` with its `stepId` and `compute` map. Give it the fields available **before** that step,
  each with `field` (full reference), `kind` and any `list` or `among`. Each returned `ComputeCell` has its name, full reference, kind and sample result.
  An empty kind means the expression or source was not understood. Pass samples keyed by full reference. The result is JSON text, including quotes
  for strings, or `unknown` (no sample, run time or search fold), `hidden` (unavailable source or explicit `undefined`) or `error`.
- `ranBefore(i, when)` of the result names the steps that are done for certain where the step at `i` is done with that condition, so a form offers what is there.
- `rewriteFlow(text, definition)` writes a changed definition over its text. What is the same keeps every byte, and steps are known by their `stepId`.
  `jsonAt(text, pointer)` is the text of one place, and `putJsonAt(text, pointer, value)` the whole with that place replaced by `value`, or undefined where there is no such place. It does not look at `value`: check first that it is JSON.
- `inspectCondition(when)` checks the numeric guard of a step of a flow. Its `trySample` takes
  numbers by full reference, or null for a nullable sample. It distinguishes true, false, unknown and invalid samples.
  A trial supplies hypothetical values and cannot verify a resource schema. A rule is tried by the service, with `evaluate`.
  It covers comparisons, null tests, all, any, not and the four basic arithmetic operators. Unsupported shapes return undefined.

### If, else if, else

A definition has no branch: [cases are plain steps](https://github.com/agentum-cloud/z0/blob/main/docs/flow.md#if-else-if-else) whose `when` are `c1`, `all[not c1, c2]` and
`all[not c1, not c2]`. `readBranches(steps)` gives the steps of a definition, or of the body of an `each`, as parts in their order: a plain step, or a branch with its `cases` and the steps
of its else, `otherwise`. `writeBranches(parts)` writes every `when` of a branch anew:

```ts
export function putFirst(steps: readonly FlowStep[], when: FlowStep, step: FlowStep): FlowStep[] | undefined {
  const parts = readBranches(steps)
  return parts && writeBranches(parts.map((part) => ('step' in part ? part : { ...part, cases: [{ when, steps: [{ step, also: [] }] }, ...part.cases] })))
}
```

- A case is taken away, moved or changed in the same way. A step keeps in `also` what it asks beside the condition of its case, and the first step of a case or an else asks nothing more.
- Only this form is a branch. Steps that are one node off are plain steps, and so is a branch in a branch. Reading and writing again changes nothing.
- `writeBranches` is undefined for parts that would be read as others: a case with no step, or a condition of a case that reads `now` or a step of the branch itself.
- A branch left with one case and no else becomes plain steps with that condition.
- The service takes a condition of four levels. So one of a case nests at most two where another case follows, and three with an else alone, and `also` adds the level of its `all`.
  `writeBranches` does not count them: the save answers `too_deep`.

### A rule, tried as somebody else

`evaluate` asks what a rule says of a request that nobody makes. Nothing is written. Pass the control `evaluate` of the rule's decision, and the
request: the action, a stored record or one that is made up, as it is before, and who asks.

```ts
export async function wouldApprove(z0: Hypermedia, rule: string, table: Record<string, unknown>, invoice: string, bob: string): Promise<string> {
  const decision = await z0.get(rule)
  if (!decision.ok) throw new Error(explain(decision))
  const control = decision.data._controls?.evaluate
  if (control === undefined || !isWrite(control) || z0.evaluate === undefined) throw new Error('you may not try this rule')
  const trial = await z0.evaluate(control, {
    table, // a rule that is not saved; `version_id` for a saved one, and neither for the one in force
    action: 'approve',
    record_id: invoice,
    facts: { '$actor.id': bob, '$actor.owner': false, '$request.kind': 'person' },
  })
  if (trial.ok) return `${trial.data.effect}: ${trial.data.row}`
  return [trial.problem.code, trial.problem.field, ...(trial.problem.errors ?? []).map(({ field }) => field)].filter(Boolean).join(' ')
}
```

A success has the `effect`, the `row` that decided, `near` (the line that comes nearest, and the pointers of the conditions that are not met),
`approvable`, `state`, `hook_set` and the `fields` that Bob would see.
`allow` says that the rules let it through, and no more: the service may refuse the write for another reason.

- A 400 lists in `problem.errors` what the rule reads and the body does not say, each at its place: ask the person, and send it again.
- A 422 `not_shown` names in `problem.field` the condition that reads a field they are not shown: make a `record` up.
  `list_not_shown` names one that reads a list they may not see whole: a `record` does not help, and nobody can tell them.
- A 422 `undetermined` is a rule that cannot be computed: the real request would be refused, unless the application itself fills in what is missing (`hook_set`).
- Without `facts` the caller is tried.

### A numeric result in a value table

Read one decision through Hypermedia. Pass the current `_controls.evaluate` to `expressionCapability`. An absent or unknown capability leaves the
formula read-only. Resolve it again when the viewer, version or application changes. The descriptor covers only `decision.first.number`.
Other kinds of expression need their own declarations. It grants no right to create or activate a version.

`previewNumber` checks one result cell with named numeric inputs. For example, pass `{"/":[{"ref":"$input.total"},2]}`,
`[{ref:"$input.total",type:"int"}]` and `{"$input.total":21}`. A success carries the exact text `10.5`. Errors give the phase
(`definition`, `sample` or `runtime`), code and JSON pointer. This trial does not choose a winning row.

To try the saved table, call the Hypermedia client's `evaluate` when present, with the offered control and
`{version_id: version.id, inputs: {total: 21}}`. The server checks the caller again. The client checks the returned version, row and output count.
Pass `{requiredOutputs: ['price']}` as the third argument to check that every named column is present. Take these names from the version you read.
Only the version ID and input values go to the server, and only the inputs that have a type: the others are computed.

Check the output types against that version before using them.
Keep raw JSON numbers intact across draft changes with `parseJson(JSON.stringify(value))`. A JavaScript structured clone may lose them.

### Scope descriptions

For a page served by z0 UI, use its authenticated hypermedia client and the optional `server.scopeDescriptions` path relative to the API base.
Import `scopeDescriptions` from `@agentum-cloud/z0-sdk` and pass the response data and the issuer's existing `server.scopes` list.
The result is a read-only map keyed by code. Display the code and any `label` and `description` as plain text.
A missing or conflicting entry leaves the code usable. Keep these hints local to the current viewer and issuer. They grant no access.

### Run it

```ts
// main.ts
import { connect, orderLines } from './client.js'

const { Z0_URL, Z0_TOKEN } = process.env
if (Z0_URL === undefined || Z0_TOKEN === undefined) throw new Error('set Z0_URL and Z0_TOKEN')
for (const line of await orderLines(connect(Z0_URL, Z0_TOKEN).z0)) console.log(line)
```

```sh
pnpm exec tsc && Z0_URL=https://shop.example.com/api Z0_TOKEN=... node main.js
```

## Rules

- **Links.** An `href` of a document is a path: `/orders/…`, or `/app/api/orders/…` when the service is under the prefix `/app/api`. Give it to the SDK
  as it is: a path that is the base's or lies under it is taken as it stands, and any other, such as the `/orders` you begin with, goes behind the
  base. One case is not told apart: a service at `/notes` that has a resource `notes`. There `/notes` is the service, so begin with `/notes/notes`.
  Never write `'/orders/' + id`: follow `self`, `next`, the edge's link or a control's `href`. `link(doc, 'self')` reads one; `searchHref` builds the
  query of a `search` control.
- **Results.** `get`, `list`, `run`, `batch` and `upload` return `ok: true` with `data`, `etag`, `location` and `replayed`, or `ok: false` with `kind`, `problem` and `fields`:
  - `conflict` (412): the answer holds no record. Read the record again from its `self` and run the control of what you read.
  - `step-up` (401 `insufficient_user_authentication`): `maxAge` (a whole number of seconds) and `acrValues` say how fresh the login must be.
  - `unauthorized`: any other 401, a redirect the SDK did not follow, or a page of HTML where JSON was owed. The SDK never tries again without the
    credential. `createHypermedia` and `createApiClient` take `onUnauthorized`, called once for each such answer. If it reloads a page, guard it
    against a loop. After a write, a redirect or an HTML page gives no assurance that the write failed. Check the result before submitting again.
  - `problem`: every other refusal, and an answer that is no document of the service (`code` `unreadable`). `KNOWN_CODES` is a hint: a service may send
    others. `fields` holds the faults of the body by JSON Pointer, several for one field; `pointer('total')` is `/total`.
  - An answer with no body (a 204) has `data` undefined.
  - The typed client does not throw for a refusal either: `data` is undefined and `error` is the problem (a redirect or a page of HTML is a 401).
    A 401 can ask for a step-up in the header alone. Read `response.headers.get('WWW-Authenticate')` even when `error.code` is `unreadable`.
    The hypermedia client exposes this as `kind: 'step-up'` and keeps the original problem. Use `wasNotDone` on the original failure to check a write.
- **Errors the SDK throws.** A bug or a failed network, never an answer of the service: `ForeignHrefError` (an href that is not a path under the base,
  or a path parameter that is `.` or `..`),
  `DraftChangedError` (a draft sent again with another body), `SentOnceError` (a second try of a control that takes no key), `UnsupportedMethodError` (`run` of a control that is no POST, PUT, PATCH or DELETE),
  `HighImpactNotConfirmedError`, `RangeError` (`pages` is not a whole number from 1 to `MAX_PAGES`), and the error of `fetch`.
- **High impact.** `run` refuses a `high_impact` control unless you pass `{ confirmed: true }`. Ask the person first.
- **Versions.** A control of a record carries `If-Match` with the version you read. `run` sends every header a control lists, except `Accept`,
  `Content-Type` and `Idempotency-Key`, which are the SDK's.
- **A control that takes no key** says `idempotent: false` (an action that the route of a module serves). `run` sends it with none, so a lost answer stays
  unknown: a second `run` with the same draft throws `SentOnceError`. Read the record, and make a new draft only when the change is still wanted. After a
  refusal of the service nothing was done, and the same draft may be sent again: after a sign-in, or with the control of the record as it is now.
  `wasNotDone(failure)` says whether an answer is one: a 408, a 5xx and a 4xx with no code of the service (`unreadable`, of a proxy in front of it) are not.
- **What others have to approve** has no control. `_approvable` of a record lists it: `name`, the `operation` that an `approval_request` names, and the
  `fields` it takes; a refusal that votes would lift has `problem.approvable`. Once the request has its votes, read the record with
  `get(href, { approval: id })` and run the control you find: its `headers` cite the request.
- **A step that somebody else takes** has no control either. `_refused` of a record lists it: its `name`, the field it `sets`, and the `decision` and the `row` that
  refuse it, as the 403 names them. `row` is the key, for a program; `row_title`, there and in a problem, is what the row says to a person, where it has a title. A step that is not there may be refused too: the document says none whose reason the caller may not read.
- **Drafts.** Make a draft when a form is drawn and keep it until the change is saved. It carries one request (its method, href and body, keys in any
  order): a changed body needs a new draft. In a browser `newDraft` needs HTTPS (`crypto.randomUUID`). `newDraft(key)` is one whose request was sent before
  the page was loaded again: keep its `key` with what was typed.
- **Pages of plain JSON.** `json(href)` reads one that a document links to, such as the `catalogue` of the entry. What it holds is yours to check.
  `canonicalJson(value)` is a text that is the same for two values that say the same.
- **Files.** `upload(control, file, name)` sends the bytes of a `File` or a `Blob` to the control `upload_<field>` of a collection. The answer has the `id`
  that a create or a patch then gives the field. Look at `accept` and `maxSize` of the field first.
- **JSON values.** A number of a `json` field may be one that JavaScript cannot hold (`9007199254740993`). The SDK keeps it as an object that
  `JSON.stringify` writes back as it was (`JSON.rawJSON`; where the language has none, `keepsNumbers` is false and `parseJson` throws a `RangeError` for such a number). Read a text a
  person typed by `parseJson`, for the same reason. A `PATCH` merges inside the value: `mergePatch(before, after)` is what to send, and throws
  `NullMemberError` for a member that is to become null, which a merge patch cannot say.
- **Hidden fields.** Every member but `id`, `version`, `created_at` and `updated_at` is optional in the types. Check it; never assert it away (`!`,
  `as`). `_fields` still lists a hidden field, and `_controls` is empty when nothing may be done. A field of `_fields` with `readOnly` is never
  written by the client; `writeOnly` is written and never shown back.

The documents themselves are described in [docs/hypermedia.md](https://github.com/agentum-cloud/z0/blob/main/docs/hypermedia.md). Licence:
Apache-2.0.
