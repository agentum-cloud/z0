# Policy: who may do what

A policy answers one question for every request: which records may this actor see and change? z0 has no roles, no grants, no users and
no rule written in Go. A resource has a **permission table**: rows of `when` (a condition) and `then` (allow or deny), kept as data and
judged by one engine in core. What a team, a role or a grant is, is up to you: they are resources of your own that the rows read.

The actor is the id you give `z0.WithActor(ctx, id)` in a middleware of yours (`""` when you gave none). z0 does not
authenticate anyone (with `WithAuth`, [auth.md](auth.md), the actor is the token's, and a request with no token may be a visitor).

## The table

An app gives its first tables as a JSON list of `{"name", "resource", "table"}` to `z0.WithSeed(data)` (the examples keep it in
`policy/seed.json`); a table that does not check against the app stops the start. `WithSeed` may be given more than once (the app's own tables and those of a module that keeps a resource of its own, as `contrib/identity` does for `session`): the entries are taken in the order given, and a resource or a name given twice stops the start (exit 2), naming both entries. A seed is the first table of a resource only; a later change is a new version. This one lets anyone signed in read the published posts,
and an author read and change their own:

```json
[{"name": "posts", "resource": "post", "table": {"hit": "PRIORITY", "outputs": [{"name": "effect", "values": ["deny", "allow"]}], "default": {"effect": "deny"}, "rows": [
  {"key": "published", "when": {"all": [{"field": "$actor.present", "eq": true}, {"field": "$request.action", "in": ["get", "list"]}, {"field": "status", "eq": "published"}]}, "then": {"effect": "allow"}},
  {"key": "own", "when": {"all": [{"field": "$actor.present", "eq": true}, {"field": "author", "eq": {"ref": "$actor.id"}}]}, "then": {"effect": "allow"}}]}}]
```

- `hit` is `PRIORITY`, `outputs` the `effect` (`deny`, `allow`) and optionally `fields`, `default` `{"effect": "deny"}`. `inputs` is an ordered
  list of named values a row reads as `$input.name`: an expression, an aggregate of another resource or a list ([Conditions as
  data](#conditions-as-data)).
- A row is `{"key", "when", "then"}`. `when` is a condition (an atom, or `all` and `any` of them; left out: every request), `then` is
  `{"effect": "allow" | "deny"}`; an allow row may carry `fields`: what a get shows and a patch may change ([below](#the-fields-a-read-shows)).
- An atom names its source in the field: `$request.f` or `$actor.f` ([what a table sees of the request](#what-a-table-sees-of-the-request)),
  `$input.name`, `$old.f` and `$new.f` (the record before and after a write), or a field of the resource. The operators are `eq`, `ne`, `in`,
  `not_in`, `lt`, `lte`, `gt`, `gte`, `has` and `lacks`.
- A row is judged in three values, as SQL does. An allow row needs its condition TRUE; a deny row fires unless its condition is FALSE;
  a deny row wins over every allow row, and a request no row allows is denied (`default`). Write a condition that must hold as a deny row: a condition on an allow row is passed by any other row that allows.
- A condition on a field of the record is a filter: a list shows the records an allow row takes and a get of another is 404, as an absent id.
- A table is checked when it is saved, against the app: names, closed domains, the comparison each kind takes and the
  bounds ([What a policy does not do](#what-a-policy-does-not-do)). Every fault is in the error with its JSON pointer and a code.

A refusal of a table says why: the 403, over REST, `/batch` and `/mcp`, is the problem with `code` `forbidden` (`undetermined` when the table
could not be computed), `decision` (the table) and `row` (the row's key), and one line of the log (`z0: refused`) names them with the request
id and `version_id`, which the client never sees. They are public text, never a value of a record or of an input, so name a deny row for what the caller must do
(`needs-two-approvals`). A write to a record the actor cannot get is 404 and a visitor 401, whatever the row says.

A schema that still declares `Policy()`, `ReadGuard()` or `Public()` does not start: the error names the resource and says to write a
permission table. A table is the one judge, and nothing in Go ranks above it.

A check no table can say stays a [Hook](schema.md#hooks): its error is the 422 `hook_refused`, `z0.InsufficientScope` asks for a
scope, `z0.ErrAsRule` refuses a create, an update or a patch as the table does. A module asks the table a question with `z0.Allowed` and gets yes or no; a no that `errors.Is` `z0.ErrUndetermined` says no row decided (the rows are silent on the request, or the resource has no table in force) and one that is only `z0.ErrForbidden` says a deny row refused. The 403 of the API is the same either way.

## Closed by default

z0 does not know who may do what in your application: that is a table. A resource with **no table in force is closed**: it refuses every
request (403 `forbidden`), over REST, the batch, MCP and the named moves alike, whoever asks. An app with no table on a resource starts, and
every start says so with lines on stderr naming the closed resources; a test of z0 produces them:

```text
z0: closed, no rule: invoices, decisions, decision_versions, decision_approvals, flows, flow_versions, flow_runs, flow_steps, flow_waits
  every request to them is refused; to open them write a permission table for each (docs/policy.md, "Closed by default"; `<app> init --owner OWNER` puts the first tables in force)
```

Core's own resources (the three decision resources and the five flow resources) are named too: they are closed until a table of theirs is in force. `ddl`, `migrate` and `generate` serve
nothing and print nothing. A table that denies refuses as well: an application opts in resource by resource, and a forgotten one is
closed, not open. There is no switch that opens a resource with no table (`WithUnsafeOpenAccess` is removed, CHANGELOG). An app with a
table on some resources prints the same lines for the ones with none, for example:

```text
z0: closed, no rule: customers, decisions, decision_versions, decision_approvals, flows, flow_versions, flow_runs, flow_steps, flow_waits
  every request to them is refused; to open them write a permission table for each (docs/policy.md, "Closed by default"; `<app> init --owner OWNER` puts the first tables in force)
```

Reachable whatever the tables, as they are documents and transports, not resources: `/`, `/openapi.json`, `/_explorer`, `/healthz` and
the MCP `initialize` and `tools/list`.

## The first policy

z0 ships no policy templates. The first tables of an app are put in force once, while it has had no decision, from two
places: `z0.WithDecisionTables(owners, scopes...)` and `z0.WithSeed(data)`; the first start does it for the owners the code names, and
`<app> init --owner OWNER` (after `<app> ddl`, needs `DATABASE_URL`) does it for OWNER, with one row of `z0_operator_log`; it is refused
(exit 1) when a table of the three decision resources is already in force, and OWNER is the actor id as given unless a module turns it into
one (`z0.WithOwnerLookup`: `contrib/identity` finds or makes the verified user of an email address). `owners` are actor ids: they may manage
the three decision resources and the five of the flows ([flow.md](flow.md): the owners author and activate flows, start a run by hand and read what the engine writes) and nothing else, and no approval is asked of them (`z0 init` writes `z0.WithDecisionTables(nil)`, so until
`init --owner` has run nobody manages them and every resource is closed).
`scopes` are the words no operation names that a `$request.scopes` atom may test. Plain example tables are the `policy/seed.json` files of `examples/` and the files of `internal/decision/apptest/testdata/examples`; copy one and change the resources and the ids.

| Resource | What it is |
|---|---|
| `decision` | one decision table; with `resource` (unique, fixed) it is the permission table of that resource |
| `decision_version` | the table: `draft`, `active`, `retired` or `discarded`; moves `activate` and `discard`. Only a draft is edited |
| `decision_approval` | one actor's approval of a version with the `record_version` they read; never changed, deleting it withdraws it; 409 `stale_record` for other content |

After the first start a table changes through the API like any record: a draft is edited, approved and activated, and `activate` is
judged by the table in force before it, never by the candidate. The first tables of the three resources have these deny rows: a permission
table is never deleted (`keep-the-permission-tables`); only the creator of a version edits it (`only-its-creator-edits`); only a person or an
agent approves (`people-and-agents-approve`); only the creator of an approval withdraws it (`only-its-creator-withdraws`). One owner is enough. To make an activation need another actor, add the input
and the deny row of `internal/decision/apptest/testdata/examples/decisions-four-eyes.json` to the table of `decision_version`: an approval then counts only for the
content read, and only from another actor than the creator. Add it only when there is a second owner.

**The way back in.** `<app> policy force-activate -reason TEXT seed` puts the first tables (the three of the decisions and the five of the flows) back in force as new versions, for the owners,
with a row of `z0_operator_log`; other tables stay. It needs `DATABASE_URL`, and it is outside the API on purpose, so that a table that locks everyone out can be replaced.

**Evaluate.** `POST /decisions/{id}/evaluate` computes a table and writes nothing. It needs a token; who may ask is a row of the table of `decision`
on the action `evaluate` (a token whose scopes are checked needs `decisions:evaluate`). With no `version_id` it answers on the version in force:
`{"record_id", "action"}` for a permission table, `{"inputs"}` for a value table. With one it computes that version on what the body
gives (`action`, `record`, `old`, `new`, `inputs`), and reads no data. The answer is `{"effect", "version_id", "row"}`, or `{"outputs", ...}` for a value table; `row` is the key that decided, or `default`. A table that
cannot be computed is 422 `undetermined`. `$request.writers` is not read. Grant `evaluate` only to who may learn the outputs: the computed inputs read data as the real request
does, and an answer can tell something of records the caller cannot get.

What some rows must say, because the code asks them:

- **The trial row.** An allow row for a request with NO actor (`$actor.present` false) that is no visitor (`$request.anonymous` false)
  is the open door of a trial on one machine. An app with no login whose rows admit such a request listens only on
  loopback; elsewhere it refuses to start unless `Z0_ALLOW_NO_SIGN_IN=1` says so (the start check of [auth.md](auth.md) asks the rows).
- **Confirm by a person.** A row that wants a person who acts for themselves tests both the kind (`person`) and `$actor.direct` true,
  so a person acting through an agent, an agent, a service and a request with no actor are each refused. A kind row is not a proof of
  sign-in (see [what a table sees of the request](#what-a-table-sees-of-the-request)).
- **The reveal row** (an example the app writes, `examples/settings-approval`; no start check asks for it). An app that holds the settings resource and wants a Redacted value read only with a scope adds a deny row on `setting`: a record whose `redacted` is true is
  refused to a request whose token lacks the scope `settings:reveal` (a request with no token included). The app names the scopes
  its rows test in `z0.WithDecisionTables(owners, "settings:read", "settings:update", "settings:reveal")`; a table that names another is
  refused when it is saved. The column `redacted` is never written by a client: core stamps it on every row at each start from the
  declarations of that release, and the module at each write; true for a key that is Redacted or not declared.
- **The keys of `contrib/identity`.** The mint asks the rows of `api_key` by a dry run of a create of `api_keys` with the caller's own
  credentials, so the rows see the caller's kind, token and agent chain. Whatever the rows say, a key never makes a key, a caller
  reached through an agent never mints and a caller that is not a person mints only a key of its own kind (the code refuses it); the
  members of a key the verifier reads cannot be changed by a row (a Hook refuses it); a key is created only at `POST /keys`, never at
  `POST /api_keys`. The key limit is the deny row `key-limit`; the fresh login of a mint is the module's, a row `login-required` on `$request.auth_age` may only tighten it.
- **The OAuth clients and consent.** `trusted`, `pkce_required` false and the `person` ceiling of an `oauth_client` are never written
  through the API: the Hook refuses them with the field code `operator_only`, for every kind, whatever a row says, and the operator
  sets them with `z0identity client add` and `z0identity client set`. Consent is a create of `oauth_grants` asked with `z0.Allowed`,
  by the actor of the browser session, with the kind of that session lowered to the client's ceiling, before the consent page and
  before a trusted client skips it. What a token of the grant may be is the lower of the client's ceiling and the session's kind, taken
  by the provider at every issue, so a row cannot widen it. The rows of `examples/identity/testdata/seed.json` are an example.

## What each operation does

- **get, update, patch, delete, restore of an id**: the record is looked up and tested against what the table allows for that
  operation. A record outside it, one that is not there and, for update, patch and delete, one that is deleted
  all answer 404 with the same body: nobody learns that an invisible record exists. A visible record whose operation the
  table denies answers 403. Restoring a live record that is visible says ok and changes nothing. A write to an id reads the
  record first: an id with no record answers 404 and the table is not asked. A get of a deleted record asks the table twice, first as for a
  live one, then with `IncludeDeleted` set; a refusal of the second is a 404.
- **a refusal of a record the actor cannot get**: a write to an id that the table refuses (it denies, the new record is outside what it
  allows, or the merged record is not valid) answers 404, like an absent id, when the actor cannot
  *get* the record, which means that a GET of it would return it: the table is asked once more for a live record
  (as a get, without `IncludeDeleted`) and twice more for a deleted one (as a get, then with `IncludeDeleted`). It is a 403 (or the 400 of an invalid patch) only for a record the actor can get. A create
  has no record to hide and is always 403 (or the 422 of its hook, or the 403 `insufficient_scope` of a hook that asks for scopes).
- **list**: what the table allows is ANDed to the filters of the query before the page is cut, so a page is never short of the records
  it should hold. What a list returns, a get returns under the same table. The cursor is bound to the filters including the
  table's: when a table changes, the cursors made before it stop working.
- **create, update, patch**: the new record must satisfy what the table allows, else 403 and nothing is written. A
  user cannot put a record out of their own reach, or into another team's. For an update and a patch the new record is
  tested first, then the old one: a visible record that a patch would move out of reach answers 403, one whose old
  state is outside it answers 404.
- **every id a write names** (check A): a `Ref` must name a record the actor can *get*, under the table of the target's own
  resource. One they cannot get, a closed resource or an absent one all answer 400 `unknown_reference`, as if absent.
- `POST /batch` and the MCP `run` tool call the same code as the resource paths: a delete a table refuses is refused in a batch item
  (403, and the batch is rolled back) and through MCP as it is on `DELETE`.

## The fields a read shows

An allow row of a permission table may list `fields`: what a get of a record it allows shows. A record shows the union of the `fields`
of the get's allow rows true on it (a row with no `fields` gives every field; `created_by` and `updated_by` are fields a row may name),
and a field shown by none is absent from the answer, never `null`. The id, the version and the other stamps are always shown. The OpenAPI document is made before anyone asks, so the schema of an answer (`<name>`) requires no declared field, only `id`, `version`, `created_at` and `updated_at`; the body of a replace (`<name>_replace`) and of a create (`<name>_create`) require what the server needs the body to say: a field that is not Optional, has no Default and is set by no Hook (a Secret is required in a create only). The mask
is the get's on every read path: a list shows of each record what a get of it shows, an expanded edge is masked by its target's get (a
hidden edge expands nothing), the answer of a write shows what a get of the record shows now, and an idempotent replay is masked by the
get's rows at the replay, not by those of the first answer. The controls of a hypermedia document are probed on the masked record, so a
row whose condition reads a hidden field offers as if the field were empty.

The `patch` control of a hypermedia document also says which fields the person may change: `writable` ([hypermedia.md](hypermedia.md#6-controls)),
the fields a patch body may name (not a generated, immutable, hook-set, digest or strict field, nor a hint), in the order of the schema,
that a true allow row of the patch gives and the get shows (a row that lists no `fields` gives every one). It comes from the one
evaluation of the probe: no extra rule call, and at most one read per distinct limiting-row or mask condition that reads data, per record.
It is a hint, never a permission: the patch is judged again, so a deny row, a row that reads `$new` or a
hook can still refuse a listed field, and a field the list leaves out passes when nothing refuses it. The member is absent only when
nothing limits a field: a true allow row of the patch and one of the get list no `fields`, and the mask hides nothing on the record
(beside a mask that hides a field the member is a list, never absent). It is `[]` when the probe has no verdict (a row that cannot be
judged, a token without the scope, a step-up, a rule that failed): the control stays and offers no field. A control the probe denies for
sure is left out, with no member; a table that leaves a row undecided on the record keeps the control, with `[]`.

A hidden field reads as empty wherever a client names it, so neither a filter, a sort nor a cursor tests its value: a filter on it
matches no record that hides it (`?rank=3` finds none of them; nor does a prefix, `?name_prefix=a` on a `Search()` field: an empty page; the
filters on a hidden field are byte-safe, not timing-safe: the time of an answer may grow with the hidden records whose value starts with the
prefix), a sort places such a record as NULL (last ascending, first descending,
records of one value by id, on both stores), and a cursor made on such a record holds `null`, never the value. The mask is the same
condition in the statement of the list and in the answer, so pages over hidden values return every record once. A page's byte bound
weighs each record as masked, so how many records a page holds does not depend on a hidden value either. On PostgreSQL the list selects
a hidden value as NULL, so it never leaves the database; a mask condition not expressible in SQL hides its field on every record (fail
closed: no value is read to be judged after).

A row's condition may read a field that the row does not show: a row `rank eq 3` that shows only `title` lists exactly the records of
rank 3, so the list tells the rank it hides. The mask hides values from the answer and from the client's filters, not what the rows'
own conditions select (no Lean law covers this case): a field that must not be learned at all is read by no condition of a row that
may show the record.

## What a table sees of a write

A resource may declare a `Hook()` ([schema.md](schema.md#hooks)). It runs after the new record is built and before the table, so
the table sees the record the hook left: a hook that fills the owner from the actor is judged as filled.
A hook that returns an error refuses the write with a 422 `hook_refused` and its text, where the actor can get the record, and
with the 404 of any refusal where not (the text is then not sent). A hook that returns `z0.InsufficientScope` (wrapped or not)
refuses with the 403 `insufficient_scope`, the `scope` member and the challenge where the actor can get the record (and on a create),
the 404 where not; a scope the challenge cannot carry is the 403 `forbidden`, logged. The hook is not asked about an absent id. On a delete and a restore it is asked
too, to refuse only. A resource that is closed still runs its hook on a create, and the answer to a create its hook refuses is a 422, not the
403 of the closed resource. A record that fails its fields after the hook is the 400 `invalid_record` of any record that fails them (a 404 where the actor cannot get it).

A row reads the record as `$old.f` (as it is stored, read raw) and `$new.f` (what the write would leave):

| operation | `$old` | `$new` |
| --- | --- | --- |
| get, list | none | none |
| create | none | the new record, as the hook left it |
| update, patch | the live record | the new record: system fields stamped, a patch merged and checked, and left by the hook |
| delete | the live record | none |
| restore | the record, deleted or not | none |

A field of an absent record is NULL. The table is asked once for a write, after the record is found and the new one built. The values are
in the form a client sees: an `Int` is a number, a `Time` and a `Date` are strings, a `Ref` is the id as a string; `created_by` and
`updated_by` are there as for any record. A row that says what a locked record is:

```json
{"key": "locked-stays", "when": {"all": [{"field": "$request.action", "in": ["update", "patch", "delete"]}, {"field": "$old.locked", "eq": true}]}, "then": {"effect": "deny"}}
```

A table that reads another record in a write conflicts with a concurrent write of that record (the transaction runs again): that is the
invariant holding.

A Hook that writes other records through `z0.WriterFrom(ctx)` ([schema.md](schema.md#hooks)) makes each write be judged as a write of its own, by
the table of its resource, for the actor of the write that asked for it: a person who may submit an invoice and may not write the ledger gets the 403
of the line, and the submit writes nothing. No row can tell that a write was asked for by another (`z0.Request.Outer` is not an atom), and
the action of the inner write is its operation unless it is itself a move. The delete of an OAuth client of `contrib/identity` is the example: its Hook
deletes each grant of the client as an inner write, so a person who deletes a client needs a row of the grant's table that lets them delete those grants
(the rows cannot tell that the delete of a client asked for it), and with no such row the delete of the client is refused ([identity.md](identity.md), "A client's delete ends every live grant of it").

## The move and the request id

`$request.action` is the name of the move (`z0.MoveTo`, `z0.MoveAny`) when the write is one, else the operation (`get`, `list`, `create`,
`update`, `patch`, `delete`, `restore`): the route `POST /orders/{id}/pay` makes it `pay`, and so does a PATCH that makes the same edge, so a
row that gates `pay` cannot be skipped by `PATCH {"status":"paid"}`. It is set after the Hook, before the table, and it is the move the final record
makes (a declared MoveTo edge before a MoveAny), as a PATCH of the same body is: a MoveAny route `reopen` whose body ends in `paid`, where `pay` is a
declared edge, asks the table, the scope check and the outbox about `pay`, never `reopen`. The name of a route is only a check: a MoveTo route needs the record to be
in its `From`, a MoveAny route that the write changes the field; a Hook that turns the route's value into another leaves the route judged by that `From` alone,
and the move is the one the Hook's record makes. The version is judged after the table on every write, a move route too: a stale `If-Match` on a record whose table
denies the move is a 403, not a 412. The control of a move in a document is asked with the same action, `$new` equal to `$old` with the field set to where the move
goes and the input fields left out (an absent input is unknown: allow when some value would pass); only a denial, or a record the table leaves out, hides the control.
A write that is a move and edits another field asks the table twice, as the move and then as a patch, and both must allow. `Request.ID` is the id of the request (a UUID version 4),
the same for every item of a `/batch`, in `Event.RequestID` and the `X-Request-Id` header of the answer: one id from the request to the approval and the outbox event.
A move and an action share one namespace by design: a row names the act by one string, so a grant for a move called `list` would be the grant of the list. A move may therefore not
take the name of any action (`get list create update patch delete restore`), nor `read`, `search`, `batch`, `mcp` or `healthz`; the list is built from the action
constants, and a test fails when one is added and not reserved.

## The visitor

A request with no `Authorization` header is a **visitor** when the app gives `z0.WithAnonymous()` (it needs `WithAuth`; [auth.md](auth.md) "Anonymous reads").
Such a request has `$request.anonymous` true, no actor and no `Principal`; any other request has it false, and an empty actor alone is not a visitor (the
stdio `mcp` command and an app with no middleware have it too).

A visitor reads only through an allow row whose condition reads `$request.anonymous`. A row that does not mention visitors, even one with no condition,
admits a signed-in caller and never a visitor, so the opt-in is visible in the data; the three decision resources have no row that names one. A
table that does not admit the visitor answers 401 with the challenge, never 403. A visitor's write has no route (401); a module may ask one through `z0.Allowed` with the zero
`Principal` (identity's dynamic registration does), and only a row that reads `$request.anonymous` admits it. z0 ships no such row for a write. A row for the published posts of the
table above:

```json
{"key": "visitor-published", "when": {"all": [{"field": "$request.anonymous", "eq": true}, {"field": "$request.action", "in": ["get", "list"]}, {"field": "status", "eq": "published"}]}, "then": {"effect": "allow"}}
```

A record outside it is a 404 for a get, as for any actor, and the list leaves it out. `examples/policy/blog_test.go` runs it (a visitor lists the published post only
and gets 404 for a draft, a visitor's write is 401, a bad token is 401, an author lists their own drafts too).

## Scopes

z0 derives the scope names from the schema, so they are typed once: for each resource `<plural>:read`, `:create`, `:update`, `:delete`, `:restore`, and `:<name>` of every declared move (`orders:pay`) and of every name a schema's `ScopeActions() []string` lists (an action its module judges with `Allowed` as a move that changes nothing: `decisions:evaluate`). `z0.Scopes(schema.All)` lists them (the OpenAPI description of the bearer scheme does too); a module that mints tokens takes its allowed scopes from that list instead of a second typed one.

The check of a token's scopes by z0 is **off by default** (the scope names of an IdP are its own and would refuse every request). The verifier knows whose scope names its tokens carry, so it asks for the check by setting `Principal.CheckScopes` on the `Principal` it returns; an app that wants every token checked sets it in its verifier: `return z0.Principal{Actor: sub, Scopes: scopes, Audience: aud, CheckScopes: true}, nil`. A request with no `Principal` is not checked. It runs **after the table, and only when it allowed**: a denial is a `403 forbidden` and its control stays hidden, so the probe never offers a move to a token whose user the table refuses; a token that lacks the scope is refused with `403 insufficient_scope` naming those it lacks (and a record the actor cannot get is a 404, and the control stays in the document so a client can step up). A scope the schema does not derive (`openid`) counts for nothing. A row may also read the scopes of the token (`$request.scopes has`), checked or not.

- A write needs the scope of what it is: `create`, `update` (a PUT and a PATCH), `delete`, `restore`, and for a move its name, by the route or by a PATCH that makes the edge. A move and another edit need the move's scope and `update`.
- **One challenge names every scope.** A refusal names, once each, every built-in scope the token lacks, so one step-up is enough; the scopes a `Hook` asks for with `z0.InsufficientScope` come in a challenge of their own, because the hook runs before the table. If that is more than 32, it is a plain `403 forbidden`: a challenge is never cut short.
- A scope admits an operation only by its exact name `<plural>:<op>`: no scope implies another. A token that pays and reads an order holds `orders:pay` and `orders:read`; a create answers 201 with its record, and reading it again needs `<plural>:read`. A write to a record the token cannot read answers the 404 of an absent id when it is refused. No scope reads a Secret, which is in no answer.
- A key's scope narrows what the key may do **only when a row reads the scopes or the verifier sets `Principal.CheckScopes`**: with neither, a key with only `notes:read` can delete under a table that ignores scopes, because z0 carries `Principal.Scopes` and nothing else reads them.

## Conditions as data

A condition is a tree written as JSON, so that a flow, a grant or a table can hold it as data, check it before it is published and bind it to the values of one run: the `when` of every row is one. It is Experimental (`z0.Condition`, `z0.ParseCondition`, `Check`, `Bind`, `z0.Match`, `z0.Decl`, `z0.Env`, `z0.Slot`, `z0.ParseInputs`). There is one evaluator: `Bind` returns a `z0.Filter`, which the Go check of the memory store and the SQL compiler of PostgreSQL judge alike.

**The grammar.** One node is one object. An atom has the field and exactly one operator: `{"field": "amount", "gt": 500}`, with `eq`, `ne`, `in`, `not_in` (a list of 1 to 200 values), `gt`, `gte`, `lt`, `lte`, `has`, `lacks`. `"eq": null` asks that the field is empty and `"ne": null` that it holds a value. The field is a field of the record, `$old.f` or `$new.f` (the record before and after a write, NULL when absent), `$request.f` or `$actor.f` (a value of the environment), `$input.x` (a named input, below) or, inside the `where` of an aggregate, a field of the related record. `has` and `lacks` read a set, whose kind is `[]` and the kind of its members (`[]string`): only a slot holds one, no record field. `{"all": [...]}` and `{"any": [...]}` group nodes (never empty). A value is a JSON literal, `{"ref": "$trigger.amount"}`, `{"now": "-72h"}` or arithmetic, `{"+": [a, b]}` with `-`, `*` and `/` (two operands, each a value): numbers are exact (a decimal, never a float), a division is cut at 12 decimal places, `x / 0` cannot be computed and `x / null` is NULL; a comparison with a value that cannot be computed is NULL (never TRUE, even for `eq null`). One ceiling: a number past 1003 characters (what a `Decimal` takes, reached only by chains of multiplications) cannot be computed in Go, which a get and a write use, while PostgreSQL computes on, so a list may show a record that a get or a write refuses. A reference names a whole value of a slot (`$trigger.f`, `$actor.f`, `$input.f`, `$request.f`, `$steps.<name>.f`): no deeper path. `now` is the instant of the run plus a fixed duration of hours, minutes and seconds, and a day, a month or a year is refused, because they are not a fixed length. A decimal is read as a decimal, never a float (`1.0` and `1.00` are one value), an instant as an instant in any zone, a string as its bytes in Unicode NFC.

**Inputs and aggregates.** `z0.ParseInputs` reads an ordered list of named values, `[{"name": "approvals", "value": ...}]`, and `$input.approvals` reads one; an input reads only the inputs before it. A value is an expression, or one aggregate over another resource: `{"count": {"resource": "refund_approvals", "where": cond}}`, or `{"sum" | "min" | "max" | "mean" | "median": {"resource": r, "field": f, "where": cond}}`. An aggregate or a list (below) stands only in the value of an input, never in a row. In its `where` a plain field is a field of the related resource and `{"ref": "$record.f"}` a field of the record judged: `{"field": "refund_id", "eq": {"ref": "$record.id"}}` (the value of `eq`, `gt`, `gte`, `lt` or `lte` only; both fields declared, not Secret and of one kind; a NULL on either side matches nothing; an order needs an int, a decimal, a time or a date). It reads the live records of `resource` as the store holds them, not through the rule of that resource, and `where` is judged in three values for each record: FALSE leaves a record out, TRUE takes it, and a record whose `where` cannot be computed makes the whole aggregate not computable (never "no match"). `count` of nothing is 0; `sum`, `min`, `max`, `mean` and `median` of nothing, or over a NULL, cannot be computed (as in FEEL, not as in SQL); `mean` is the sum over the count and `median` the mean of the two middle values, cut at 12 places. Aggregates and lists count together in the bounds of a scope (["The ceiling of the core"](#what-a-policy-does-not-do)). Bind inlines each input, so a list and a get run an aggregate as a correlated subquery in the statement of the scope and a write on the stored and the new record in Go, one read of the transaction for each aggregate.

**Lists.** The value of an input may be a list of the records or ids of another resource. It is read in two places only: on the right of `in` or `not_in`, as `{"field": "folder", "in": {"ref": "$input.ancestors"}}` (not inside a literal list), and as the `from` of a later `path`. Anywhere else it is refused (`value_not_scalar`).

- `{"values": {"resource": r, "field": f, "where": cond}}` is the value of `f` in every live record of `r` that `where` takes, empty values left out. `f` is not Secret, a JSON or a file.
- `{"path": {"resource": r, "edge": e, "from": v}}` is `from` and every ancestor of it along the self edge `e` of `r`. `from` is an id (a value, such as `{"ref": "$record.folder"}`) or a list input of ids. A soft-deleted record is walked too: deleting a folder does not take away what is above it. With `"down": true` the path goes the other way: `from` and every descendant of it, the rows that point at one reached (`parent_id = id`), soft-deleted ones too; a self edge only, so `down` with a `key` is refused (`kind_mismatch`). `r` is in the downward walk from `x` exactly when `x` is in the upward walk from `r`; the lists differ only where a record's own field is empty: `department_id in $input.managed_down` is NULL when `department_id` is NULL (as `NULL in` any list with members), where the upward form counts the grants above it and reads 0 over nothing.
- With `"key": k` the resource is a join resource: a step goes from a row's `k` to its `edge`, both pointing to one resource, through live rows only, so deleting (unlinking) a row removes what came through it.

An empty `from` is the empty list. A `from` or a `values` that cannot be computed makes the list not computable, which is not the empty list: `in` and `not_in` are NULL. `NULL in` an empty list is FALSE and `NULL not_in` TRUE; against a list with members both are NULL. A cycle stops. A walk goes at most K steps from its start, K the setting `z0.policy.path_depth` (default 64, 1 to 1024, read at the start): a chain of exactly K steps is computed, and when the walk finds an id not seen before K + 1 steps away the whole list is not computable, never the shorter list: `in` and `not_in` are NULL, so a deny row refuses and an allow row grants nothing. A cycle within K computes. A table deeper than K, or a lower K later, fails closed on reads. A write that sets a self edge (a create, an update, a patch, a named move) is refused `422 chain_too_deep`, the detail naming the field and no number (the caller may not read the records above the new parent, and K or a depth would measure them; the refusal itself still tells that the sum passes K), when the walk from the deepest record of the subtree it moves would pass K: the steps above the new parent, plus one, plus the height of the subtree must be at most K, both read inside the write's SERIALIZABLE transaction (two moves that are each within K alone and together pass it are not both kept: one is retried and refused). With a cycle the sum is an upper bound, so a write may be refused whose walk would compute. A join resource (`key`) is checked the same way when it declares the unique pair of its two edges, `z0.Unique("child", "parent")` as the many-to-many recipe of [schema](schema.md) does: a create, a restore or a change of either edge that makes a live link is refused when the steps above its parent, plus one, plus the height below its child pass K (live links only; where walks meet, the sum is an upper bound too). A `path` with a `key` walks only a resource that declares that pair, in either order: over two edges to one resource with no unique pair, an event such as `transfers(from, to)`, the save refuses it `kind_mismatch`, the detail naming the `z0.Unique` to declare, so the depth check of a write covers every walk a table can make. Like an aggregate, a list reads the records as the store holds them, not through their rule, and `where` reads `$record` and the inputs before it, lists included.

```json
[
  {"name": "mine", "value": {"values": {"resource": "grant", "field": "folder_id", "where": {"all": [{"field": "user", "ne": null}, {"field": "user", "eq": {"ref": "$actor.id"}}]}}}},
  {"name": "up", "value": {"path": {"resource": "folder", "edge": "parent_id", "from": {"ref": "$record.folder_id"}}}}
]
```

The `ne null` matters: without it one live grant with no `user` leaves `mine` not computable for every request ("What makes a `where` uncomputable", below). A field declared required needs none.

**A path over a join resource needs an index on its key edge.** z0 declares one for every edge (`z0.To`), so a database that matches `migrate diff` has it, and the start only warns when it is missing. Without it every step of the walk scans the whole join table (measured on 10,000 links, a list of 1,000 records: 3.8 s against 31 ms). A walk goes by rounds and extends each id once, in the round that first meets it, so a dense graph reads each link once (100 nodes linked each to each, 9,900 links, K = 64: 3 ms, against 137 ms when an id was walked again at each depth); a chain 64 deep takes under 1 ms. A self edge walks up by the primary key, and down by the index z0 makes on the edge's column: a full one, since a walk and the depth check of a write read deleted rows too (with a live index alone every step scanned the table: 480 ms against 0.65 ms down 65 steps of 200,000 rows). After a bulk load, run `ANALYZE` on the walked table: with statistics from before the load PostgreSQL may scan the whole table at every step (a chain of 4,000: 910 ms against 3 ms), and under SERIALIZABLE such a scan conflicts with every write of the table.

**What makes a `where` uncomputable.** The `where` of an aggregate or of `values` is judged for every live record, in three values (below). One record for which it is neither TRUE nor FALSE makes the whole input not computable, a `count` and a list included; it is never "no match". A rule that reads it then refuses (an allow does not match, a deny fires). The usual causes:

- a field of the related record that is empty, compared with anything but `eq null` or `ne null`;
- a value compared with that is empty or cannot be computed: a field of `$record` that the record judged leaves empty, a division by zero, an input or a list that cannot be computed;
- `in` or `not_in` of a list holding a NULL that matches nothing, or of a list that cannot be computed.

FALSE still decides an `all` and TRUE an `any`. So `{"all": [{"field": "team_id", "ne": null}, {"field": "team_id", "eq": {"ref": "$record.team_id"}}]}` leaves out the rows with no team instead of refusing; it does not help when the record judged has no team. "Is there one" written as a `count` of 1 or more is refused by one such record too, even beside a record that matches.

**What a save refuses and what it warns.** A save of a decision version (a create, or an edit of a draft) checks the table against the app and either refuses it (422, every fault at its pointer) or keeps it with its warnings: `decision_version.warnings`, a list of `{code, pointer, detail}` that the save writes (a client's value is replaced) and a GET, a list, the explorer and MCP show.

- The bounds are counted for each action, at the worst the table can give it (["The ceiling of the core"](#what-a-policy-does-not-do)): 16 aggregates or lists that name the record judged (a correlated read), or read one that does.
- A read (an aggregate or `values`) that no index narrows: narrowed means a top-level conjunct of its `where` is `F eq v`, `v` a constant or a `$record` field, and `F` leads an index z0 declares (the id, an edge, a `Unique()`, a `Filter()` or `Sort()` field, the first name of an `Indexes()` entry, `z0.Fields` included); `in` does not narrow. A correlated one runs once for each record of a list, so it is refused `unindexed_read` at its input, the detail naming the resource and the field and how to declare the index (`z0.Fields(...)` in `Indexes()`). One that reads only the caller and the request runs once a request: a warning `unindexed_read`. The check asks the function the store narrows the SQL by, so the two agree. A `path` is narrowed by its walk; one with a `key` is refused unless the resource it walks declares the unique pair of its key and edge (above).
- `null_unguarded`, a warning only: a field that can be empty (an `Optional()` field with no `Default`, or a system column such as `created_via`) compared with anything but `eq null` or `ne null` in the `where` of a read (also a `$record.f` that can be empty) or in the `when` of a deny row, with nothing beside it that decides the empty case (`F ne null` in an `all` around it, `F eq null` in an `any`). A NULL never lifts a deny row (it refuses), so what is lost is access, without notice. An allow row is never warned. In the `where` of a read a deny row reads, `ne null` is no plain fix: it leaves the empty records out of the read and may lift the deny; the warning says so.

**What is refused when the document is read.** `ParseCondition` returns a `*z0.ConditionError` with every fault, not the first, each at the JSON Pointer of the member at fault. The refused: a document that is not JSON, a repeated member name, two operators in one node, an unknown member, `not` in any spelling (a condition says what is allowed, never what is not: put the other way in the other branch), an empty group or list, an `in` or `not_in` of over 200 values, a list, an object or `null` as a value (but the `null` of an `eq` or a `ne`), a nesting deeper than 4, more than 64 nodes, an `exists` (the node is gone: an unknown member, `unknown_key`), a document over 256 KiB. There is no function but the four operations and the aggregates, and no expression language: any other computed value is the output of a step of a flow, a `Generated()` field or a Hook, and the condition compares it. The canonical form `json.Marshal` gives (members in a fixed order, no space) parses to the same condition:

```json
{"all":[{"field":"amount","gt":{"ref":"$trigger.amount"}},{"field":"placed","gte":{"now":"-72h"}}]}
```

A bad document and the body that says why (a 400 `invalid_record` carries the same `errors`):

```json
{"errors":[{"field":"/all/0","code":"two_operators","detail":"a condition has one operator, not 2"},{"field":"/all/1/not","code":"not_refused","detail":"there is no not: a condition says what is allowed, never what is not"},{"field":"/all/1","code":"missing_operator","detail":"a condition has one of eq, ne, lt, lte, gt, gte, in, not_in, has, lacks, all or any"},{"field":"/all/2/gte/now","code":"calendar_unit","detail":"\"-3d\" has a calendar unit: use hours, minutes and seconds (a day is 24h only on some days)"}]}
```

The codes of a document: `invalid_json`, `too_large`, `too_deep`, `too_many_nodes`, `too_many_members`, `duplicate_key`, `unknown_key`, `two_operators`, `missing_operator`, `missing_field`, `not_refused`, `empty_group`, `empty_list`, `list_too_long`, `wrong_type`, `value_not_scalar`, `bad_reference`, `bad_duration`, `calendar_unit`, `bad_name`, `forbidden_character`.

**Check, at publish.** `c.Check(decl, inputs...)` says whether the condition can ever be judged. `Decl` maps a slot name (`"trigger"`, `"actor"`, `"input"`, `"request"`, `"steps.<name>"`; `z0.SubjectSlot` for the record the atoms test, `z0.ExistsSlot(resource)` for what an aggregate asks) to its `[]z0.FieldInfo`. Checked: every field and reference is declared (`unknown_path`), a reference has the kind of the field it is compared with (but `$actor.id`, a string, may be compared with a reference field) and the operator suits that kind (`kind_mismatch`: `in` and `not_in` on a record's field only if it is an id, a reference, an enum, `created_by`, `updated_by`, `created_kind` or `created_via`; `has` and `lacks` only on a set, and a set takes no other comparison but `eq null` and `ne null`; `gt`, `gte`, `lt`, `lte` only on an integer, an instant, a date or a decimal), a literal fits (`scale_exceeded`: a decimal literal of more fraction digits than the field's scale), a Secret field is neither tested nor referenced (`secret_field`). A flow passes no inputs, so it has no aggregate: it judges the record in hand and never reads the store (its `input` is its own slot).

**Bind, at run.** `c.Bind(env)` reads every reference from `env.Slots` and every `now` as `env.At` plus its offset, and returns a `z0.Filter` of constants (and of the aggregates of `env.Inputs`, inlined). `At` is the one instant of the request or of the transaction; a transaction that the database runs again keeps it, so a window `placed > now-72h AND placed <= now` has one edge. Bind it again for every judgement, in the transaction that judges: a bound filter is never kept. It refuses with a `*z0.ConditionError`, an error of the run that must stop and go to a person and never a filter that is false: an undeclared path (`unknown_path`), a value of another kind than the field's, checked again on the value found because a release may have changed a type (`kind_mismatch`), a Secret as the field or the reference, read from the declaration given now (`secret_field`), an object or a list as a value (`value_not_scalar`: a value is never read as a condition), a decimal literal with more fraction digits than the scale (`scale_exceeded`, never rounded; a value read from a reference is compared as the number it is). A reference to a step that did not run (skipped, disabled, or failed and continued: `Slot.Skipped` or the slot absent) is no fault: it is undetermined, a NULL, so inside `all` with a FALSE member the whole is FALSE, inside `any` with a TRUE member it is TRUE, and otherwise undetermined. A NULL is never the zero value of Go.

**Three values.** A condition is TRUE, FALSE or NULL, as in SQL, and a get, a list or a flow keeps what is TRUE. A comparison with an empty field or a NULL value is NULL (`eq null` and `ne null` are never NULL). `all` is FALSE if one part is, TRUE if all are, else NULL; `any` is TRUE if one part is, FALSE if all are, else NULL. `in` is TRUE if a value matches, else NULL if the list holds a NULL; `not_in` is its negation. `has` of an empty set is FALSE and `lacks` TRUE; of a NULL set both are NULL. `Bind` folds an atom on `$request` or `$actor` into a constant and simplifies `all` and `any`. On a deny row a NULL denies: only FALSE lets the record through.

What the caller must fill, which is the contract of `Env` and not this page's code: the trigger record read again through the table of its resource as the principal that runs, `$actor` with the principal's readable fields only, `$steps` with outputs that passed the table, `$input` from whoever started the run.

**Match.** `z0.Match(schema, filter, record)` judges one record of a schema with the Go check the memory store runs, so a bound filter can be tried on a record in hand (a flow's trigger) with no second evaluator. The record is in the Record form, as a store holds it: a string for text, a decimal, an instant, a date, an id and an enum, a `json.Number` for an Int, a bool. A value of another shape (a `float64`, an `int`, a `time.Time`, a list) is an error that names the field, never a panic. A filter that reads an aggregate or a list is refused: it needs a transaction. For a grant, `{"field": "region", "eq": {"ref": "$actor.region"}}` bound for an actor of region x is what an allow row says: only the orders of region x are listed or read, on both stores.
## An example

Who may read a document is data: a `grants` join resource, granted and revoked as records and judged by rows, with no rule in Go
(round table 56 #1). The owner of a doc grants it; a grantee may grant it on, and the child grant names its `parent`; a grant is
revoked by the move `revoke`, never deleted, and revoking one cuts every grant made from it, because a grant admits only while no
grant up its `path` is revoked (an actor id is whatever your middleware says it is).

```go
// Package policy is the grants example: who may read a document is data, granted and revoked as records and judged by the rows of
// seed.json, with no rule in Go. The owner of a doc grants it to a user; a grantee may grant it on (a child grant names its parent);
// revoking a grant cuts every grant derived from it; a grant is revoked, never deleted.
package policy

import (
	_ "embed"

	"github.com/agentum-cloud/z0"
)

// Seed is the permission tables of Doc and Grant (seed.json), for [z0.WithSeed].
//
//go:embed seed.json
var Seed []byte

// Doc is a document: its creator owns it; a user who holds a live grant of it, whose chain of parents holds no revoked grant, reads it.
type Doc struct{ z0.Schema }

// Fields lists the fields of a doc.
func (Doc) Fields() []z0.Field { return []z0.Field{z0.String("title").MaxLen(200)} }

// Grant gives a doc to a user (grantee). A grant made from another (parent) holds only while every grant up its chain is active.
type Grant struct{ z0.Schema }

// Fields lists the fields of a grant.
func (Grant) Fields() []z0.Field {
	return []z0.Field{
		z0.String("grantee").MaxLen(100).Immutable().Filter(),
		z0.Enum("status").Values("active", "revoked").Default("active").Strict().Filter(),
	}
}

// Edges: the doc granted, and the grant this one was made from (none for a grant of the owner).
func (Grant) Edges() []z0.Edge {
	return []z0.Edge{z0.To("doc", Doc{}).Immutable(), z0.To("parent", Grant{}).Optional().Immutable()}
}

// Moves: revoke ends a grant and, through the rows, every grant made from it.
func (Grant) Moves() []z0.Move {
	return []z0.Move{z0.MoveTo("revoke", "status", "revoked").From("active")}
}
```

The rows of `seed.json` that decide it. A doc admits a grantee through four inputs: `mine`, the actor's live grants of the doc;
`held`, how many; `up`, those grants and every grant above them along `parent` (a `path` from a list); `revoked`, how many of `up`
are revoked. The grant table refuses a delete and a restore with a deny row, so that no later allow row can take a grant away
except by `revoke`:

```json
{"key": "granted", "then": {"effect": "allow"}, "when": {"all": [
  {"field": "$request.action", "in": ["get", "list"]},
  {"field": "$input.held", "gte": 1},
  {"field": "$input.revoked", "eq": 0}]}}
{"name": "up", "value": {"path": {"resource": "grant", "edge": "parent_id", "from": {"ref": "$input.mine"}}}}
{"name": "revoked", "value": {"count": {"resource": "grant", "where": {"all": [
  {"field": "id", "in": {"ref": "$input.up"}}, {"field": "status", "eq": "revoked"}]}}}}
{"key": "never-deleted", "then": {"effect": "deny"}, "when": {"field": "$request.action", "in": ["delete", "restore"]}}
```

A grantee grants on (`grantee-grants-on`) only from a live grant of their own whose chain holds no revoked grant; only who made a
grant revokes it. An actor with two grants of one doc, one of them under a revoked grant, is refused: the count is over all of
them. As `examples/policy` runs it:

```text
ann grants her doc to bob: 201
bob grants it on to carol: 201
carol grants it as if she owned it: 403
carol reads it: 200
ann revokes bob's grant: 200
carol reads it: 404
ann deletes the grant: 403
```

Carol's `GET /docs/<ann's doc>` after the revoke answers 404, the answer for an id that does not exist.

**Four eyes.** A write that needs the approval of another actor is a deny row over a count of approvals: here a refund is paid
only once someone other than the payer approved the version being paid (`refund_approval` has the edge `refund` and the field
`refund_version`, which the approver sets to the version they read):

```json
{"name": "others", "value": {"count": {"resource": "refund_approval", "where": {"all": [
  {"field": "refund_id", "eq": {"ref": "$record.id"}},
  {"field": "refund_version", "eq": {"ref": "$old.version"}},
  {"field": "created_by", "ne": {"ref": "$actor.id"}}]}}}}
{"key": "needs-another-approval", "then": {"effect": "deny"}, "when": {"all": [
  {"field": "$request.action", "eq": "pay"}, {"field": "$input.others", "lt": 1}]}}
```

The `ne` with a reference in the `where` is what makes it another actor; `$old.version` binds the approval to the content approved,
so a change after the approval needs a new one. The deny row's key is what the caller reads in the 403.

## Own, shared or covered by a grant

"A user sees their own documents, the public ones and the ones a grant names" is three allow rows (an allow row takes the records it names; the
rows add up). A `Grant` that has the edge `To("doc", Doc{})` is a resource of your own; its records are the data of the grants, counted by an input of the table:

```json
{"hit": "PRIORITY", "outputs": [{"name": "effect", "values": ["deny", "allow"]}], "default": {"effect": "deny"},
 "inputs": [{"name": "grants", "value": {"count": {"resource": "grant", "where": {"all": [
  {"field": "doc_id", "eq": {"ref": "$record.id"}}, {"field": "grantee", "eq": {"ref": "$actor.id"}}]}}}}],
 "rows": [
  {"key": "own", "when": {"field": "owner", "eq": {"ref": "$actor.id"}}, "then": {"effect": "allow"}},
  {"key": "public", "when": {"all": [{"field": "$request.action", "in": ["get", "list"]}, {"field": "public", "eq": true}]}, "then": {"effect": "allow"}},
  {"key": "granted", "when": {"all": [{"field": "$request.action", "in": ["get", "list"]}, {"field": "$input.grants", "gte": 1}]}, "then": {"effect": "allow"}}]}
```

In a list and a get the scope is one SQL statement, with a correlated subquery of the live grants of each document for the aggregate. It holds no id: the
cursor of a page binds the shape of the scope, so a grant given to one reader never breaks the cursor of another.

- **Soft delete.** An aggregate reads live records only: a deleted `Grant` grants nothing, a restored one grants again.
- **A list is a scan.** A list the caller sees none of is answered by judging every record of the table: a path in the scope walks up to K
  steps for each. Measured on PostgreSQL (10,000 approvals, a caller who manages an unrelated department, K = 64): 0.05 s for a chain 5 deep
  and 0.6 s to 3.6 s for chains 64 deep, varying with the load of the machine (one walk of a record gives both its members and whether the
  chain is within K); one that sees them all, or a get, costs a few milliseconds. `z0.store.list_timeout` (5 s) cancels a read past it,
  answered 503 `timeout` with `Retry-After: 30`: the same read would time out again at once, so the caller narrows it or sends it later. Narrow the scope by a condition on an indexed field of the record (`z0.Fields` declares the index) so that the
  database reads few records. The numbers are tuning, not promised.
- **A write.** What the table allows of a create, an update and a patch is tested on the new record, and of a get, an update, a patch and a delete on the
  stored one (`$old`). Without an aggregate that is a comparison in Go with no read; each aggregate of the tree costs one read of the
  transaction (`Aggregate` over the live records that match its `where`), in the order of the tree and stopping at the first condition that
  decides it, so keep the aggregates of a write table few and put the cheap conditions first. The same holds for the controls of a
  document: the probe asks the table for each record of the page and each write control it would draw, so a page of 200 records with 4
  controls and a write scope of 16 aggregates (the bound) is up to 12,800 reads in one GET (a page of 50 with 3 controls and one aggregate, 150). The
  memo of a probe shares only equal reads (the same aggregate over the same filter), and the reads of an aggregate are of other records each time. Keep the write scope of a
  resource that is drawn in lists to one aggregate. There is no memo in a write: an item of `/batch` sees the grants the item before it wrote.
- **Raw.** An aggregate reads the records as the store holds them: the table of the counted resource does not apply, so a `Grant` the actor may not
  list still counts, and a `Grant` whose table hides it is not a hole.
- **Cost.** Index the `Ref` (`Filter()` on the edge's field gives the index `(doc_id, created_at, id)`) and the fields the filters name (the
  index `(grantee, created_at, id)`). On 100,000 documents and 100,000 grants (1,000 grantees), a reader's first page of 51 ran in 0.3 ms: the planner reads
  the grantee's grants into a hash and scans the documents in order. An `any` cannot use the index of one of its branches for the order, so a
  reader who sees almost nothing scans the whole table before it can say so: 8 ms at 100,000 rows, linear in the table.

## Separation of duties: the writers of a record

A resource whose schema has `Writers() bool` returning true keeps the distinct writers (`z0.Author{Actor, Via}`) that created or changed the record, or a part of it
(an edge with `Part()`: the lines of an order, the options of a line), and a row reads them as `$request.writers` on an update, a patch, a delete and a restore (NULL on a
create, a get and a list; the hook gets them as `Request.Writers`). When an AI agent acts for a person, the write is recorded as `{Actor: person, Via: agent}`, apart from the
person's own writes (`{Actor: person}`): the person is responsible and the agent is the instrument. `$request.writers` is the set of the ids of the writers and of the agents they acted through;
`$actor.writer` is the id of the requester and `$actor.writer_via` the last id of the chain they act through: the agent, for an agent's own request; for a flow run, the run's
starter (a person or an agent, the flow being the requester); the requester again when none. These two name only the first and the last id of a chain: the ids between them (an agent
behind a person who started a flow) are in `$actor.via` and the writers' set but this example does not test them: no source yet sets the whole chain against the writers.

**The default, strict.** An AI write counts as the write of the person it acts for. The approver is none of the writers: the person who had an agent
write is a writer, and another person approves. The agent that wrote is a writer too, and so is the agent the approver acts through:

```json
{"key": "four-eyes", "when": {"all": [{"field": "$request.action", "eq": "patch"}, {"field": "$new.status", "eq": "approved"},
  {"field": "$old.status", "ne": "approved"}, {"any": [{"field": "$request.writers", "has": {"ref": "$actor.writer"}},
  {"field": "$request.writers", "has": {"ref": "$actor.writer_via"}}]}]}, "then": {"effect": "deny"}}
```

`TestTheStrictRuleOfTheExample` runs it: Ana's agent drafts and submits, and Ana is refused, the agent is refused, Carol approves; Carol creates, Ana's
agent edits a line, Carol submits, Ana is refused and Dan approves. `TestTheApproversOwnAgentIsCountedByTheExample` runs the agent of the approver.
There is no row for a relaxation (the person who instructed an agent approving the agent's draft): the set cannot say that every writer is an agent of the approver.
A company of one person that lets a writer approve leaves the row out, and the set is still kept.

z0 takes the `Via` from `Principal.Via` (a string) and records no other fact of a principal; the kind is not stored. A row reads `$request.kind` and `$actor.via`; nothing here makes only a person approve, since z0 cannot tell a person from an AI that holds
the person's token ([auth.md](auth.md) "Who is calling"). An anonymous write (no actor) adds nobody. The set is the record of who wrote, not a promise that the
approval is bound to the lines: that is the version (`Part()`, [relations.md](relations.md#a-part-of-a-whole)), which an approval carries as its If-Match.

**Records written before the resource kept writers.** The set holds the writers from the moment the resource opted in (or a `Part()` edge
was added): an older row has NULL, and a NULL never lifts a deny row, so the row above refuses an approval of it to everyone. A table that needs the whole
history must not rely on the set for old records. Seed it once with the `created_by` and `updated_by` the row already has (it cannot know an agent, nor
the writers of lines written before `Part()`, who stay unknown):

```sql
UPDATE orders SET z0_writers = w.set
FROM (SELECT id, (SELECT jsonb_agg(jsonb_build_object('actor', a) ORDER BY o)
                  FROM (SELECT a, min(o) AS o FROM (VALUES (created_by, 1), (updated_by, 2)) v(a, o)
                        WHERE a IS NOT NULL GROUP BY a) d) AS set
      FROM orders) w
WHERE orders.id = w.id AND orders.z0_writers IS NULL;
```

## What a table sees of the request

A row can name these sources of a request, besides `action` (the move, else the operation), `anonymous`, `kind` (`person`, `agent`, `service` or `unknown`), `at` and `writers`:

- `$request.internal`: true for a request made through the `api` of a `Handler`, the engine's own bookkeeping ([outbox.md](outbox.md) "The engine's own writes"), and for a write a module makes as itself (`z0.Do` with `z0.AsModule`, "A module's rows" below), false for any other, never NULL. A row on it (`{"field": "$request.internal", "eq": true}`) lets a module write a resource that is closed to clients, but it opens the resource to every handler: name one with `$request.handler`.
- `$request.handler`: the Name of the handler whose `api` made the request, or the name of the module that wrote as itself, the empty string (not NULL) when there is none, never NULL (so a deny row on one handler does not refuse a person). The reference `{"ref": "$request.handler"}` is NULL when there is none, so a record field compared with it matches nothing, a stored `""` included. It takes the comparisons of a string (`eq`, `ne`, `in`, `not_in`), like `$actor.id`. The example `internal/decision/apptest/testdata/examples/flow-approval.json` has a row `engine` (`internal` true, `handler` `z0_flow`, the actions `get`, `list`, `create`, `update` and `patch`: it deletes and restores nothing) in its tables for `flow_run`, `flow_step` and `flow_wait`, so the bookkeeping of the flow engine is not buried by closed by default; a client, another handler and the effect of a flow `call` (sent without the mark) are not let in by it.

- `$request.token`: the kind of the token the request carries, one of `session`, `access`, `key`, `oauth`, `delegation` or `run`; NULL when there is no token, or the issuer set a kind outside the list (so a row that tests it fails closed). The kind is what z0's identity sets on its own tokens, or what a verifier sets on purpose; contrib/identity/oidc never copies a `token_kind` claim from an outside issuer, so an outside token reads NULL (and a deny row on it refuses).
- `$request.scopes`: the scopes of the token, a set. A token with no scopes has the known empty set; no token has NULL. The set takes `has` and `lacks` of ONE literal scope, and `eq null` and `ne null`; `has` and `lacks` stand only on a set; a scope must be one the catalogue knows: those of the operations of the schemas, and the ones the app names in `z0.WithDecisionTables(owners, scopes...)` (for example `settings:reveal`). An unknown scope name is refused when the version is saved.
- `$request.amr`: how the login of the token was proven (RFC 8176), a set of method names (contrib/identity writes `pwd`, `email`, `otp` and `mfa`); `has` and `lacks` of one name, and `eq null` and `ne null`. The names are closed by the modules that declare them with `z0.WithLoginMethods(names...)` (contrib/identity declares its four): a version that names another (`has "mfa "`, a typo) is refused at save, like a scope no resource declares, and one already in force that names one closes its resource at the next start. While no module declares any, the names are an open string (an app on an outside issuer alone: the methods are that issuer's own), so a version that names another is saved. NULL for a request with no token and for a token that says nothing of it (a key, an outside issuer's token); a `client_credentials` token has the known empty set. contrib/identity sets it on its login tokens and on the browser session the consent question is asked for.
- `$request.auth_age`: the whole seconds from the login of the token (`auth_time`) to the request, an int (`lt`, `lte`, `gt`, `gte`); NULL when the token has no `auth_time`. A `client_credentials` token has one, the time it was issued, so a row that means a person's fresh login asks `amr` or the kind too, never the age alone. `auth_time` is read as contrib/identity sets it (`int64`) and as an outside issuer's claim decodes from JSON (`float64`, `json.Number`; a fraction of a second is dropped); `amr` only as a `[]string`, so an outside token's decoded `amr` (`[]any`) is NULL and a verifier that means it sets that type. A move for a person with a fresh second factor is a row of data: `internal/decision/apptest/testdata/examples/confirm-mfa.json`.

**Step-up.** When a table refuses a request (`forbidden`, never `undetermined`) whose token has a non-empty `amr`, core asks the same
table again, on the same record, with one fact changed at a time: `amr` `pwd otp mfa`, then a login of age 0, then both. If one allows,
the answer is `401 insufficient_user_authentication` (RFC 9470) with the `decision` and the `row` of the refusal and a challenge that asks
for it (`acr_values="http://schemas.openid.net/pape/policies/2007/06/multi-factor"`, `max_age="0"`, or both); else the plain 403. The
re-ask only reads, and no table output asks for it. A key (`amr` NULL) and a `client_credentials` token (`amr` empty) never get a
challenge. A row on the request alone challenges a list and a get; a row on a record field is a filter (the record is absent from a list
and a get of it is 404, with no challenge); a write the re-ask lifts on a record the caller reads is the 401, and its control stays in
`_controls`. Over `/mcp` a lifted refusal stays the plain 403. To require MFA, write a row on the table of `session` (the login), never a
deny on every table: a deny on every table locks out keys and agents (they never carry `amr mfa`) and leaves a person with no factor no way
to enrol one, where a row on `session` makes the login ask for the enrolment ([identity.md](identity.md), "A forced enrolment"; the pages
show `mfa_enroll`). A row on `amr` without `auth_age` lets an agent through for the whole life of its token. A row on `otp` rather than on
`mfa` also accepts a mail login with a recovery code (`["email","otp"]`: mailbox plus a recovery code, no authenticator). A person who lost
the factor is let back by `z0identity mfa reset`; a table that shuts everyone out is replaced by `policy force-activate`.
- `$actor.id`: the id of the actor, NULL with no actor (then folded). It takes `eq`, `ne`, `in` and `not_in` (a list of 1 to 200 ids); against constants it is judged once.
- `$actor.via`: the ids an actor acts through, a set (`has` and `lacks`). A person acting for themselves has the empty set, a person acting through an agent has the agent's id; with no actor it is NULL.
  It is also the list of an `in` or a `not_in`: `{"field":"created_by","in":{"ref":"$actor.via"}}` ("the record was created by an agent this
  request came through"). As a list it is never NULL: with no agent, and with no actor, it is `[]`, where `in` is false and `not_in`
  true even on an empty field; on a non-empty list an empty field is neither (a deny row on it refuses). Both stores judge it alike.
- `$actor.chain` and `$actor.chain_len` (Not promised: they are the facts of the row z0 generates for a partitioned resource): the ids a request acts for, and how many. For a person or a service the chain is the actor alone; for an agent it is the actor and every id of its `Via` (the accounts it acts for). `$actor.chain` is a list of ids, read by `in` and `not_in` on a reference column (any other use is refused); `$actor.chain_len` counts every member, also one that is no id (an actor named `cli`, a subject of an outside issuer), which holds nothing and so is left out of the list. With no actor the chain is `[]` and `chain_len` is 0, never NULL. A condition that names them is refused at save unless the facts of the actor declare them.
- `$request.z0_partitions` (Not promised): the list of root ids the request may enter, which the generated row of a partitioned resource reads (`column not_in $request.z0_partitions` refuses a record of another partition). It is the meet of the chain: the roots every member of `$actor.chain` holds a live seat in, narrowed to the bound when there is one; a chain member that is no id empties it, and with no actor and no bound it is empty. z0 reads it from the seats in the transaction that is judged, once for each (chain, bound) of the attempt, and keeps it until a seat is written or deleted in that transaction (it is dropped at that write, before any Hook of it runs, so a Hook that writes a record in a partition whose seat was just revoked is refused, and one after a grant sees the new seat), so the next judgement sees the write; a retried transaction reads it again, and one actor never takes the list of another (the key holds the whole chain). It holds no NULL and no empty id. A list is present or absent explicitly (the `PartitionList` of the request, which only z0 makes: its members are unexported, so a caller cannot forge one): an empty list is a filter that leaves no record (404, an empty page), and a request that carries none is NULL, which the row refuses. `evaluate` (the decisions API) has no viewer and so no list: it answers 422 undetermined for the generated row of a partitioned resource. A transaction reads the list only when a plan it evaluates references it: a request on a resource the generated row judges, or on any resource whose table holds an aggregate or a list over a partitioned resource; a request on a Global resource of a partitioned app reads none. The list reaches the database as ONE array parameter whatever its length (no `MaxIn` bound: a service that is a member of 5,000 companies binds one value). A column that is NOT NULL (the partition column, the root's id) is read as the positive `column = ANY($n::uuid[])`. A list page of a resource partitioned by an edge, whose list names more than one distinct partition, is read in two steps. First the walk, the plain query with the list as one filter over the first 20 pages of the sort index, `FROM (SELECT * FROM t WHERE <live and the cursor> ORDER BY <sort>, id LIMIT <20 pages>) t WHERE <the list and the other filters> ORDER BY <sort>, id LIMIT <page>`: it reads at most 20 pages of index rows (1,000 for a page of 50), however few of them the list holds, and a full page is the answer, so a list that holds a good share of the table costs what the plain query costs (50 rows for a page of 50 when the list holds most of the rows). A short page is read again from the same cursor (two round trips, the second only after a short walk) as the merge of one index scan for each partition, `FROM unnest($n::uuid[]) AS p(id) CROSS JOIN LATERAL (SELECT ... WHERE column = p.id AND <the other filters and the cursor> ORDER BY <sort>, id LIMIT <page>) ORDER BY <sort>, id LIMIT <page>`, on the index `(column, <sort>, id)` of the partition column and the sort (`created_at`, `updated_at` or a `Sort()` field, ascending or descending): the merge reads at most one page of rows for each partition of the list (a partition of a page or two may be read whole). Inside the merge the cursor is compared as a row of that index, `(column, <sort>, id) > (p.id, <value>, <id>)`, so a sort column that holds the same value in many rows (the `updated_at` of one bulk update) is read by the index of the partition and never by the index of the sort over the table. So a page reads at most 20 pages of the sort index plus a page of each partition, whatever the data, never the table, however few rows the partitions of the list hold (a walk of the index with the list as a filter and no bound reads every row of the table until the page fills, when the partitions of the list hold less than a page). The plan is chosen by the shape of the query, not by statistics: a list of one partition (or a client that names the column itself, `?company_id=`) is the plain query on the one index range; so are a sort of a field whose value is masked and a nullable column. A list of several partitions with `include_deleted` has no walk (the sort indexes hold the live rows only): it is the merge alone, whose scan of each partition is two, the live rows by `(column, <sort>, id)` and the deleted rows by `(column, <sort>, id) WHERE deleted_at IS NOT NULL` (a small index, since it holds the deleted rows only), each limited to a page, so it reads at most a page of live rows and a page of deleted rows of each partition. A table that holds a deny row of its own beside the partition row is read the same way (the list is found inside the `any` of the denies). The price falls on a page the walk leaves short: the second statement, a probe of the index for each partition of the list and the merge of up to one page for each, so a page of a list of 5,000 partitions that all hold more than a page, of which the first 20 pages of the index hold less than a page, reads the 1,000 rows of the walk and up to 5,000 pages of index rows; the bound is the same for every shape of data. Measured on 200,000 rows: a list of 5,000 partitions that holds most of the rows, 50 rows and about 5 ms; a list of 30 partitions that hold five rows, 1,005 rows and about 1 ms; five partitions of one row among 5,000, 1,000 rows and about 9 ms. A nullable column (the stamp of a flow table) keeps the deny form `(column <> ALL($n)) IS FALSE`, since the rewrite is sound only for a column with no NULL. Every aggregate and list over a partitioned resource is kept to the list by its own `where` (`column ne null`, `column in $request.z0_partitions`), so an agent acting for a person counts the meet of both, and a request with no list counts nothing. The list has no cap: each member of the chain is read with one statement of the store (the distinct roots of its live seats), so the list costs one statement for each member of the chain (the actor and the persons it acts for: one for a person, two for an agent acting for one person), with no method of the store beside the reads it already has, and a service that belongs to 20,000 partitions gets all of them.
- `$request.z0_bound` and `$request.z0_bound_set` (Not promised): the one root id a request is bound to and whether it is bound. Only z0 sets them, and no header, claim or Principal field carries them.
- `$actor.present`: true when the request has an actor, false when it has none, never NULL; test it for "not signed in" (`$request.anonymous` says "a visitor").
- `$actor.direct`: true only when the actor acts for themselves: the chain of agents is empty AND the token kind is one a person's own login makes (`session`, `access`, `key`, `oauth`). It is false when an agent acts for them, and false whatever the chain for every other request: a flow run (token kind `run`, whose chain is empty when it has no starter), the engine's own reads (a principal with claims but no `token_kind`), a `delegation`, a kind outside the list and a request with no token kind (so the verifier of an app whose rows test `$actor.direct` sets `token_kind` on a login); NULL only when there is no actor, so a row on it with no actor is folded like the other sources (an allow row is not kept, a deny row fires). Test it where a person must act in person: `{"field": "$actor.direct", "eq": true}` beside `$request.kind eq person`, because the kind is the token's and a person who acts through an agent keeps it.

The kind of the caller is never NULL: a request with no kind reads as `unknown`. A row that allows `unknown` therefore also admits a caller with no sign-in, the anonymous visitor included; add an atom on `$request.anonymous` or `$actor.present` when a row is for the signed-in. Every one of these atoms is judged once in Go, never in SQL.

### A module's rows

A module is code of the app that writes core's resources as itself (`z0.Do(ctx, z0.AsModule(m), ...)`, [outbox.md](outbox.md) "A module's own writes"), and it has only the authority the rows give it, as a handler has. Its request has no actor, the kind `unknown`, `$request.internal` true and `$request.handler` the name the module was registered under, so a row that admits it names the handler and never the kind: a row on `$request.kind eq service` does not admit it, and a table that has no row for it refuses it. The app registers it with `z0.WithModule(name, needs...)`, which lists in `Need{Resource, Op}` each write the module makes (Op is a write operation, or the name of a move of the resource, which a row asks by that name: `Need{"invoice", "approve"}`; a name that is neither is refused at assembly); the start of the app (`New`, `Run`) asks the table in force of each Need and refuses to run, naming every one with no row, for example:

```text
the module "ledger" has no row: no row of the table of invoice admits it to create; write one for $request.handler = "ledger"
```

The row that fixes it, for a module `ledger` that creates and updates `invoice`:

```json
{"key": "ledger", "when": {"all": [{"field": "$request.internal", "eq": true}, {"field": "$request.handler", "eq": "ledger"}, {"field": "$request.action", "in": ["create", "update"]}]}, "then": {"effect": "allow"}}
```

The check reads the table without a record, so a row that needs one (a condition on a field) counts as present; a deny row that matches is reported as "denied". A write the rows refuse later (a row removed or a deny row added after the start) fails the `Do` with `ErrForbidden` and is logged with the module, the resource and the operation; on a record the rows do not let the module read it fails with `ErrNotFound` (as for a person: a caller who may not read a record is not told it exists) and is logged the same way, at warning level. A name is the module's alone: `WithHandler` of the same name, two modules of one name and the flow engine's name are refused at the start. A row on `$request.internal` alone admits every handler and every module: always name one.

The writes a Hook asks for (its `Writer`) inside a module's `Do` are the module's own: they keep its mark, are judged under the same rows, and have the write that asked for them as `Outer`. A Hook of another resource, a third party's too, that asks for a write the module has no row for is refused, and the `Do` fails with `ErrForbidden`. So write the rows of a module for each resource and each action it writes, never on `$request.handler` alone: a row on the handler alone lets every Hook that runs in its `Do` write anything the row covers. (The writes a Hook asks for inside a handler's `api` call are judged unmarked, as before.)

### The record in an aggregate

A condition in the `where` of an aggregate may compare with a field of the record asked, `{"field": "team_id", "eq": {"ref": "$record.team_id"}}`, so "a member of the team of this record" is an input of data: `{"name": "member", "value": {"count": {"resource": "membership", "where": {"all": [{"field": "team_id", "eq": {"ref": "$record.team_id"}}, {"field": "user", "eq": {"ref": "$actor.id"}}, {"field": "active", "eq": true}]}}}}`, read by the row as `{"field": "$input.member", "gte": 1}`. The reference is the value of a comparison (`eq`, `gt`, `gte`, `lt`, `lte`), the related field on the left, nothing else (not an `in`, a row or an input that reads no record); the field exists on the resource and is of the kind of the related field, and a Secret field is refused. An order needs an int, a decimal, a time or a date on both sides: `{"field": "approval_limit", "gte": {"ref": "$record.amount"}}` is "a seat whose limit covers this amount". Two decimals are compared as the numbers they are, whatever the scale of each column. A NULL on either side matches nothing: a record with no team is read by nobody, a membership with no team grants nothing, and a seat with no limit approves nothing. A list and a get run it as one correlated subquery in the statement of the scope, so a record the rule refuses can be neither counted, filtered nor ordered. A create judges the new record; an update, a patch and a named move judge the new record and the stored one (a patch is the stored record merged with the patch); a delete and a restore the stored one; each item of a `/batch` is judged on what the items before it wrote, in the same transaction, which is also where the related records are read. The aggregate counts as one in the bounds.

`{"ref": "$actor.id"}` is also the value of `eq` or `in` against a reference field, `id` included (`record.id eq $actor.id`: the record the actor is). An actor id that is a UUID is compared in lower case, as a reference is stored. One that is not a UUID names no record: it is bound as the nil UUID, which no record holds, so an allow row matches nothing and a deny row still fires on a NULL reference. A client may choose the id of a create, so `record.id eq $actor.id` names the actor's record only where create of that resource is the provisioner's, or its create row says `id eq $actor.id`.

## What stays code and why

A policy kept as data leaves no rule of who may do what in Go. What remains is mechanism, each part with the reason it cannot be a row:

- **Fail closed**: a resource with no table in force is closed (403 over every road); a table that cannot be computed refuses; a head that cannot be read refuses. The reason is that a missing or broken table must never read as permission. With no version in force every resource is closed, and the way in is the first tables or `policy force-activate`. The assembly gives every resource the one judge before the app serves, so no public way of building an app (`z0.New`, `z0.Run`, `z0.WithPublic`, the memory store, the batch, MCP and the named moves) reaches a resource with no table.
- **Attenuation of a key**: a key's scopes and audiences stay within its minter's at the mint, its kind is never above its minter's and never `person`, a minter reached through an agent never mints (the chain is not recorded on the key), and a key never makes a key. The rows of `api_key` say who may mint; the code only limits what a row can grant, because a row that could widen a key beyond its maker would make the mint a way round every other row. The fresh login of a mint (a login older than 10 minutes gets the 401 step-up) is the module's too.
- **The scope check of a settings write**: the Hook of the settings resource refuses a write whose token lacks the write scope of the key (and `settings:reveal` for a Redacted key) with the same 403 for every key. It is a mechanism like the token checks of the transport: the scopes are what the token carries, and the answer must not tell which keys are Redacted, which a row would.
- **The first tables and the order of an activation**: `activate` is judged by the table in force before it, never by the candidate, and the first tables are put in force by the seed at start or by `policy force-activate`; a table cannot say this about itself. `force-activate` is outside the API on purpose: the credentials of the database gate it, and the log of the operator records it.
- **The moves of other modules** (`confirm` and `reject` of a setting) are ordinary moves judged by the rows of their resource: `$request.action` is the move's name, whatever the route (the edits the hook makes with it are asked as the move), and a deny row that fires on it refuses it. Who may confirm, how many approvals count, who must be apart from whom and whether the caller is a person acting for themselves are rows (`examples/settings-approval/policy/seed.json`), never the module's code; the module keeps the proposal, a confirm that writes only the stored proposal, and the stale-proposal refusal. A deny row that cannot be decided (a NULL) denies; a resource no table names is closed, so with no table in force nobody confirms.
- **The start probe is a snapshot**: the check of a no-user request runs once at start, against the version then in force. A `force-activate`, or an activation, while a no-auth app is serving can open it with no restart; run an app that serves the public behind `WithAuth`.

## What a policy does not do

- **The ceiling of the core: a bounded tree of conditions, positive only.** What a table allows for an action is an AND of conditions, and `any` (OR) and
  `all` (AND) nest inside it, up to 4 levels, 327 conditions (every node of the tree, an `any` and an `all` too) and 16 aggregates or lists that name the record judged, or read one that does, for each action (a read of nothing but the actor and the request counts only its conditions; a read used in several places counts once, but one whose copies written out, each input it reads in full at each use, pass 327 nodes is refused too; a `path` walks at most K steps, `z0.policy.path_depth`, default 64; a permission table has no row limit: its rows are bounded by these, for each action, and its document by 256 KiB, a value table by 64 rows; within 256 KiB a table cannot bind PostgreSQL's 65,535 parameters of a statement (327 rows of a 200-value `in` take 284,136 bytes), and a statement over them, a scope with its filters, is refused 422 `too_many_parameters` by the store; this is the one statement of these bounds, and the numbers are tuning, not promises); a table that needs more is refused when it is saved. There is no `not`: a table says what
  is allowed, never what is not, so a list under it is the filter of the check over SQL's three-valued logic, a NULL is outside
  what it allows, and a deny-list is a deny row, which fires on a NULL too. There are no per-grant
  attributes either: "does grant A cover grant B" is a question for your own code, not a runtime need of the core. See "Own, shared
  or covered by a grant".
- **Accepted disclosures.** A delete counts every live record that names the one deleted, the ones the actor cannot see
  too, so a 409 `referenced` can tell that an invisible record exists (check B). A create that carries an id of its own,
  which exists outside the actor's reach, answers 409 `unique_conflict`. Both stay.
  A `Unique()` field, a one-to-one edge or a unique tuple (`Indexes()`) tells an actor the same: a create, an update, a patch or a
  restore with a value, or a pair, that a record they cannot see holds answers 409 `unique_conflict`, and any other value is
  accepted. A `Unique()` value is global. For a value that is unique within a company, declare a unique tuple that includes the company
  (`Indexes()` with the edge to it): it works today, and the per-company index costs little (30 MB against 21 MB at 1,000,000 rows, at the same speed).
  A record whose edge names a target that has left the actor's reach can still be read and deleted, but a PATCH of any field and a PUT
  answer 400 `unknown_reference` ([relations.md](relations.md#the-frozen-record)).
- **A table cannot tell a deleted record from a live one.** No row field says `include_deleted`, and `deleted_at` is not in the
  vocabulary of a resource: the rows that judge a live record judge a deleted one, by its other fields. So a list with
  `include_deleted` and a get agree on every record (what a list shows, a get answers 200, and what it leaves out, a get refuses
  as it refuses an absent id), and a table cannot hide the trash from an actor who may read the live records.
- **A write answers with the whole record.** A table that allows a write on more records than it allows a get lets the actor read what
  they changed: a patch of a record they cannot get answers 200 with it. Keep what a write is allowed inside what a get is allowed:
  otherwise the status of a write (200 or 400 against 404) gives the record away, not only the body it returns, and a
  record the actor cannot get is no longer indistinguishable from an absent id.
- **A closed resource answers GET 403 but a write to an id 404.** A resource with no table while another has one, and a table
  that denies everything, refuse a get, a list and a create with 403; a patch, an update, a delete or a restore of an id
  answers 404, since the actor can get nothing there (the same as an absent id).
- **A restore asks the table as a restore.** It is asked with the action `restore` and `IncludeDeleted` false, `$old` the deleted record
  and `$new` none; the record it makes live is not tested again. If the table refuses it, the answer is 403 when
  a GET of the deleted record would return it (the get with `IncludeDeleted` shows it), else 404, as for an id that is
  not there: a table that refuses every read of deleted records makes a deleted record as absent for a restore, an update, a
  patch and a delete. A restore that the table allows on a record the actor cannot read still reveals it (200 against 404):
  keep what a write is allowed inside what a get is allowed.
- **A table that reads can leak through its answer.** An aggregate reads raw: a table whose answer differs for a user
  because of a record that user cannot see (a membership of someone else's) shows that record's existence by the answer.
- **Malformed bodies are answered first.** A body that is not valid for the resource (a missing field, a value of the wrong
  type) is a 400 before any table is asked, also on a closed resource: the 403 is for a request that is valid.
- **A document offers a control only when the table would not deny it now.** For each record a hypermedia document draws (a get, a
  list, an `_embedded` target, and the answer of a write, in a snapshot taken after its commit), the table is asked, read-only and
  in the snapshot of the read, for each of its write controls: `update` and `patch` with `$new` equal to `$old` (a control that is
  absent means the table denies the unchanged write, so a row that denies by what `$new` changes may hide an edit it would
  allow), `delete` and `restore` as the table sees them, and `create` of the collection with no `$new`. A denial, or a record the table leaves out, leaves the control out; an error and `InsufficientScope` keep it, so a client that sends the request gets the 403 that carries the
  step-up. The offer is no promise: the probe runs no Hook, so a control that a hook would refuse (with a 422, or with the 403 of `z0.InsufficientScope`) is offered, and a hook, a unique index, a stale version or the clock can still
  refuse the write. The table is asked once for each control of each record, and each aggregate a row reads is a read. Measured
  on a local PostgreSQL 18 over HTTP on a laptop that was not idle (load average about 9), one run of `TestHypermediaListCost`
  (`-args -listcost=postgres`, internal/decision/apptest), a table of one allow row (the actor made the record) and a resource of six
  fields with three or four write controls per record: a hypermedia list of 20 records takes 11 ms and one of 200 takes 133 ms; the
  plain JSON list of the same test took 0.9 and 3.8 ms (the figures of one run on a loaded machine; the 200-row list was timed over
  10 runs and moved between 84 and 133 ms in two runs). In a CPU profile of the whole measured run, the one read of the stored record
  that the controls of a record share (a PostgreSQL round trip each, so it grows with the latency to the database) is about 29% of the
  samples and the field mask about 10%; the rest was not split further. The judge builds the vocabulary of a resource once, at
  assembly, not for each question: before that a list of 20 took 21 ms and one of 200 took 216 ms (the same test and machine; figures
  of other schemas, such as the 1.9 and 3.8 ms of an earlier plain JSON bench, are not comparable). A plain JSON read asks nothing, and a document with controls never answers 304 on its version tag. <!-- ponytail: one read per distinct peer record per list; a batched read of the peers would make it one per list -->
- **An idempotent replay shows only what a GET would.** A write repeated with the same `Idempotency-Key` of the
  same actor and the same request, its `If-Match` version included (a different one is `422 key_reused`, decided first) is sent its stored answer only if a
  GET of that record by the actor would be answered now: the table is asked once as a get (once for each resource of a
  `/batch`), a denial, an error, or a resource with no table is `403 forbidden`, and a stored
  record outside what it allows is `404`, the answer of a GET of an absent id. In a batch every record is tested by
  the table of its own resource and one refusal refuses the whole replay, without saying which item. A refusal keeps the key,
  so the replay answers again once the actor may get the record. The stored snapshot is tested, no row is read: a record that
  was deleted or moved since still replays its first answer, so that a client that lost the answer to a create does not create
  twice. The table asked is the get's, so under a table that allows the write and denies the get (a write-only resource)
  the replay of an answer that shows a record is `403` at once.
  An answer that shows no record is sent as it was kept: for the `204` of a delete asked in plain JSON the table is not asked,
  so an actor who may no longer get or delete the record still learns that their own delete was done. A token whose scopes
  are checked and that lacks the delete scope of the resource is `403 insufficient_scope`. The same delete asked in hypermedia shows the record and is tested as above. A delete inside a `/batch` keeps no
  record, and nothing is asked for it.
  No hook, field check or write row runs on a replay.
- **The anonymous actor has one key space.** Every unauthenticated client is the actor `""`, so two of them that send the
  same `Idempotency-Key` with the same request share one stored answer, if the table for `""` allows it.
- **A policy is not authentication.** The actor is what `WithActor` put in the context. An application that does not call it
  has the anonymous actor `""`, and its table decides what that means.

## What a partition costs on a write

An app that gives `WithPartitioning` ([schema.md](schema.md), "Partitions") pays on every insert of a partitioned resource. The cost
has two parts, and they are told apart here because only one of them has a switch (the whole option).

1. **The column and its indexes.** Every partitioned table gets `company_id` and the indexes `(company_id, created_at, id)`,
   `(company_id, updated_at, id)` and `(company_id, <field>, id)` for each `Sort()` field, so a list of one company's invoices is one
   ordered index scan in every order a list has, and a list of several companies is a merge of such scans (see `$request.z0_partitions`). This is needed for the speed of reads whatever else is chosen.
2. **The composite key.** An edge between two partitioned resources (`InvoiceLine` to `Invoice`) is written
   `(company_id, invoice_id) REFERENCES invoices (company_id, id)`, and `invoices` gets `UNIQUE (company_id, id)` for it to point at.
   It replaces the plain key on `invoice_id`, so a line insert still makes one probe of the parent. What it adds is one more index
   on the parent table, kept on every `Invoice` insert. What it buys is that the database itself refuses a line of company B that
   names an invoice of company A, also for SQL that does not go through z0.

The composite key is mandatory: z0 always generates it. There is no switch for it; the only switch is not to partition. If its own
share of an insert, measured below, is more than 15 percent at the median over the same schema with the plain key, the finding goes
to the owner and the key is not turned off quietly.

### The estimate, written before the run

Four shapes, the same rows: A today's tables (no column, plain key); B A plus the column and its index on both tables; C B with
the composite key and `UNIQUE (company_id, id)` on invoices; D the reference for the key, the shape of B built a second time (a plain
key, no column unique), so C against D is the key alone and B against D is the noise of the run.

- An `Invoice` insert writes the heap row and one entry in each index. In A the table has two indexes (the primary key and the
  partial unique on `number`). B adds the company index and one probe of the company (a row of a table of 100 rows that stays in
  memory), so one more index in three and one more probe: I expect B about 25 to 40 percent over A in the work of the server.
- C adds one index, `UNIQUE (company_id, id)`, to the invoice table that already has three: about 10 percent over D, in a range of 5
  to 15. This is the figure that can touch the 15 percent line.
- An `InvoiceLine` insert in C probes the parent through the new unique index instead of the primary key: the same one probe, so C
  against D is about 0 (within 3 percent).
- An invoice with its five lines, in one transaction, is therefore about 2 to 4 percent dearer in C than in D.
- What the client sees is smaller than what the server does: every statement is one round trip to the server, and the time of a
  statement is mostly that trip.

### Measured

Run of 2026-12-08: PostgreSQL 18.7 in Docker on an Apple M4 laptop (10 cores, 16 GB), the test database of the repository
(`fsync=off`, `synchronous_commit=off`), one connection, a client on the same machine. 20,000 invoices of five lines (100,000
lines) in each shape, 100 companies, UUID v4 ids, loaded in turns of 1,000 invoices with the order of the shapes rotating each turn.
Each statement is timed alone, in microseconds, as the client sees it (round trip included). The test is
`TestPartitionWriteCost` in `internal/postgres`; it runs only with `Z0_MEASURE=1`.

| shape | invoice insert p50 / p95 | line insert p50 / p95 | an invoice with its five lines and the commit, p50 / p95 |
|---|---|---|---|
| A today's tables | 80 / 211 | 83 / 211 | 658 / 1697 |
| B A plus the column and its index | 85 / 194 | 86 / 193 | 665 / 1576 |
| C B plus the composite key | 87 / 216 | 86 / 205 | 660 / 1623 |
| D B built again (the reference of the key) | 88 / 292 | 89 / 280 | 702 / 2229 |

- **The column and its index (B against A):** +6 percent at p50 on an invoice, +4 percent on a line, +1 percent on an invoice with
  its lines. The p95 is no higher (it varies from run to run by more than that).
- **The composite key (C against D):** -1 percent on an invoice, -3 percent on a line, -6 percent on an invoice with its lines, at p50.
  That is zero within the noise: B against D, the same schema twice, differs by +3.5 percent at p50 and by 40 to 50 percent at p95, so
  no p95 figure of this run says more than "not worse". The key is not over the 15 percent line by any distance: there is **no finding for
  the owner**, and the key stays mandatory.
- The estimate was right about the order and wrong about the size. The extra index of the key costs the server a few microseconds that
  vanish against the round trip (a statement takes 80 microseconds in all, the index work being a small part of it); B is nearer 5 than
  30 percent for the same reason. The run did not time the server alone, so the share of the server's own work is not known; on a
  database that is not on the same machine the round trip is longer and the share of the key smaller still.
- One run, one machine, no load besides it. The numbers say that the key is cheap, not what an insert costs in your system.
