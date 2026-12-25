# Policy: who may do what

A policy answers one question for every request: which records may this actor see and change? z0 has no roles, no grants, no users and
no rule written in Go. A resource has a **permission table**: rows kept as data and judged by one engine in core. A team, a role or a
grant is a resource of your own that the rows read.

The actor is the id a middleware of yours gives `z0.WithActor(ctx, id)`, or the token's with `WithAuth` ([auth.md](auth.md)).

This page teaches the model. Every list and rule is in [policy-reference.md](policy-reference.md), a worked example in
[policy-example.md](policy-example.md).

## A permission table

A row is `{"key", "when", "then"}`: a condition and an effect, `allow` or `deny`. This table lets anyone signed in read the published posts, and
an author read and change their own:

```json
[{"name": "posts", "resource": "post", "table": {
  "hit": "PRIORITY", "outputs": [{"name": "effect", "values": ["deny", "allow"]}], "default": {"effect": "deny"},
  "rows": [
    {"key": "published", "then": {"effect": "allow"}, "when": {"all": [{"field": "$actor.present", "eq": true},
      {"field": "$request.action", "in": ["get", "list"]}, {"field": "status", "eq": "published"}]}},
    {"key": "own", "then": {"effect": "allow"}, "when": {"field": "author", "eq": {"ref": "$actor.id"}}}]}}]
```

The judge has three values, as SQL does: TRUE, FALSE or NULL (an empty field, a value that cannot be computed).

- An allow row needs its condition TRUE.
- A deny row fires unless its condition is FALSE: a NULL denies.
- A deny row wins over every allow row, and a request no row allows is denied.

So write a condition that must hold as a deny row: any other allow row passes a condition on one allow row. A condition on a field of
the record is a filter: a list shows the records an allow row takes, and a get of another is 404, as an absent id. A 403 names the
table and the row's key, so name a deny row for what the caller must do (`needs-two-approvals`).

The app gives its first tables to `z0.WithSeed`; an entry can add rows to the table a plugin or core seeds
([`extend`](policy-reference.md#the-table)). After that a table changes through the API: a new `decision_version`, put in force by the
`activate` action of its `decision`. A version is never edited; a rollback activates an older one.

## What a row may say

A condition is one test, `{"field": ..., "<operator>": <value>}`, or tests put together by `{"all": [...]}`, `{"any": [...]}` and `{"not": ...}`.

| The field | Is |
|---|---|
| `status` | a field of the record, `id`, `created_by` and `created_at` too |
| `$old.status`, `$new.status` | the record before and after a write |
| `$request.action` | `get`, `list`, `create`, `update`, `patch`, `delete`, `restore`, or the name of your action |
| `$request.kind` | `person`, `agent`, `service` or `unknown`: what the token says |
| `$request.writers` | everybody who wrote the record so far; the resource declares `Writers()` |
| `$actor.id`, `$actor.via` | who asks, and the agents they act through |
| `$actor.present`, `$actor.owner` | whether somebody is signed in, and whether they own the app |
| `$input.name` | a value the table computes from other records: a count, a sum, a list ([example](policy-example.md)) |

The operators: `eq`, `ne`, `in`, `not_in`, `gt`, `gte`, `lt`, `lte`; for sets `has`, `lacks`, `intersects`. A value is a literal, `null`,
`{"ref": "$actor.id"}` or `{"now": "-72h"}`. There is no `exists`, no `like` and no code. Three rows most apps need:

```json
{"key": "paid-stays", "then": {"effect": "deny"}, "when": {"all": [
  {"field": "$request.action", "in": ["update", "patch", "delete"]}, {"field": "$old.status", "eq": "paid"}]}}
{"key": "people-approve", "then": {"effect": "deny"}, "when": {"all": [
  {"field": "$request.action", "eq": "approve"}, {"field": "$request.kind", "ne": "person"}]}}
{"key": "not-your-own", "then": {"effect": "deny"}, "when": {"all": [{"field": "$request.action", "eq": "approve"},
  {"field": "$request.writers", "intersects": {"set": [{"ref": "$actor.id"}, {"ref": "$actor.via"}]}}]}}
```

Every field, operator and function: [conditions as data](policy-reference.md#conditions-as-data) and
[the request](policy-reference.md#what-a-table-sees-of-the-request).

## Closed by default

A resource with no table in force refuses every request, over every road, and every start names it on stderr. No switch opens it. A table
in force that names what a release took away (a field, an action) closes its resource too, and the start says so: before you take a field
away, put tables in force that do not name it.

## The first policy

z0 ships no policy templates. The deploy declares the owners (`Z0_OWNER`, or `<app> init --owner OWNER`). They may manage core's decision,
flow and approval resources and nothing else; every other table is the app's.

## Scopes

Scopes and rows are two layers. A scope says which operation a token may ask for: one exact name per operation, derived from the
schema (`orders:read`, `orders:pay`; `z0.Scopes` lists them). A row says who may act on which records. A key, and a token of an outside
provider, needs both: without the scope it gets `403 insufficient_scope`. A person's own login is judged by the rows alone. A scope never
grants what the table denies, and no scope implies another. Which tokens are checked: [reference](policy-reference.md#scopes).

## Reads: the rows filter, the fields mask

A get and a list are judged by the same rows: what a list shows, a get answers. A visitor (no `Authorization` header, with
`z0.WithAnonymous`) reads only through an allow row marked `"anonymous": true`.

An allow row may list `fields`, an output the table declares beside `effect` (`{"name": "fields", "type": "list"}`): what a get of a
record it allows shows. A record shows the union of the `fields` of its true allow rows (a row with none shows every field); a hidden
field is absent, never `null`:

```json
{"key": "clerk-reads", "when": {"field": "$request.action", "in": ["get", "list"]}, "then": {"effect": "allow", "fields": ["name", "city"]}}
```

The mask is the get's on every read: a list, an expanded edge, the answer of a write; a filter and a sort read a hidden field as empty. It
hides values, not what the rows select: a row `rank eq 3` that shows only `title` tells the rank by the records it lists.

## Writes: field lists, Strict and the hidden field

A write is judged on the record it would leave (`$new`) and, for an update, a patch and a delete, on the stored one (`$old`), so a user
cannot put a record out of their own reach.

- **Field lists.** An allow row of an update, a patch or an action may list `fields`: the write may change no other field. The field an
  action sets and its `Input` are not counted, nor a hook-set field.
- **Actions.** `$request.action` is the action's name (`z0.Act`) for its route and for a PATCH that makes its edge, so a row on `pay`
  cannot be skipped by a PATCH. A `Strict()` field changes only by an action ([schema.md](schema.md), "Actions").
- **A hidden field.** A body that names a field the caller's mask hides is a 400 `unknown_field` when a check reads that field's stored value,
  and a PUT that leaves it out keeps it. Which fields those are, and when a caller can only PATCH, is in the
  [reference](policy-reference.md#the-fields-a-read-shows).

A write to a record the actor cannot get is 404, whatever the row says.

## Hooks

A resource's `Hook()` ([schema.md](schema.md#hooks)) runs before the table, so the table judges the record the Hook left. What a Hook writes
through `z0.WriterFrom(ctx)` is judged by the table of its own resource, for the same actor
([reference](policy-reference.md#what-a-table-sees-of-a-write)).

## Approvals

A write that needs another actor's approval is a deny row over a count of votes. An `approval_request` names one operation, its record
and its input; an `approval` is a vote on it. A run cites the request with the header `Approval-Request: <id>`; core checks that it is open and
is this write, binds it as `$request.approval_request`, and marks it `used` when the write commits. The four-eyes rows on `activate` of a
`decision`:

```json
{"name": "votes", "value": {"count": {"resource": "approval", "where": {"all": [
  {"field": "approval_request_id", "eq": {"ref": "$request.approval_request"}},
  {"field": "verdict", "eq": "approve"}, {"field": "by_author", "eq": false}]}}}}
{"key": "needs-approval", "then": {"effect": "deny"}, "when": {"all": [
  {"field": "$request.action", "in": ["activate"]},
  {"any": [{"field": "$request.approval_request", "eq": null}, {"field": "$input.votes", "lt": 1}]}]}}
```

The `eq null` atom makes an uncited run a 403 `needs-approval`, not a 403 `undetermined`.

Core's first tables have one such row, `a-person-confirms`: an agent, a key or a service that puts a table or a flow in force cites a request that
a person approved, the owner it works for too. A person in person needs nobody ([the row](policy-reference.md#the-first-policy)).

A person whom the votes would let in is told so: the record has the write in `_approvable`, and the 403 says `"approvable": true`
([policy-reference.md](policy-reference.md#approvals)). z0 UI asks for the approval, shows it to the others and offers the write once they
have given it ([ui.md](ui.md#rules-and-approvals)).

## Modules and overrides

A module's handler writes as itself: no actor, and `$request.handler` names it. A row that admits it names the handler and the actions, never
the handler alone ([a sample](policy-reference.md#a-modules-rows)).
The start refuses to run while a `Need` of a registered handler has no row, and an activation that would leave one without a row is refused. What a
plugin's route may do is in [plugins.md](plugins.md).

## What a save refuses and warns

A save checks a version against the app: a fault refuses it (422, each at its JSON pointer), and a likely mistake is kept with a
warning in `decision_version.warnings` (`null_unguarded`: a deny row on an optional field, which an empty value makes refuse).
`POST /decisions/{id}/evaluate` computes a version and writes nothing: try a table before you activate it.
