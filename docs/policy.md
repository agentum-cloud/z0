# Policy: who may do what

A policy says which records this actor may see and change. z0 has no roles, grants, users or rules written in Go. A resource has a **permission table**: rows kept as data and judged by one engine in core. A team, a role or a
grant is a resource of your own that the rows read.

The actor is the id a middleware of yours gives `z0.WithActor(ctx, id)`, or the token's with `WithAuth` ([auth.md](auth.md)).

Every list and rule: [policy-reference.md](policy-reference.md). Examples: [grants](policy-example.md), [departments](policy-example.md#departments).

## A permission table

A row is `{"key", "when", "then"}`: a condition and an effect, `allow` or `deny`. This table lets anyone signed in read the published posts, and
an author read and change their own:

```json
[{"name": "posts", "resource": "post", "table": {
  "hit": "PRIORITY", "outputs": [{"name": "effect", "values": ["deny", "allow"]}], "default": {"effect": "deny"},
  "rows": [
    {"key": "published", "then": {"effect": "allow"}, "when": {"all": [{"field": "$actor.present", "eq": true},
      {"field": "$request.action", "in": ["get", "list"]}, {"field": "status", "eq": "published"}]}},
    {"key": "own", "then": {"effect": "allow"}, "when": {"all": [{"field": "author", "eq": {"ref": "$actor.id"}},
      {"field": "$request.action", "in": ["get", "list", "create", "patch", "delete"]}]}}]}}]
```

Name the operations in every row: one that names none also opens an action you add later.

The judge has three values, as SQL does: TRUE, FALSE or NULL (an empty field, a value that cannot be computed).

- An allow row needs its condition TRUE.
- A deny row fires unless its condition is FALSE: a NULL denies.
- A deny row wins over every allow row, and a request no row allows is denied.

So write what must hold as a deny row: another allow row passes a condition on one allow row. A condition on a field of
the record, or on an `$input`, is a filter: a list shows the records an allow row takes, and a get of another is 404, as an absent id. A 403 names the
table and the row's key, with [its title](policy-reference.md#the-title-of-a-row), so name a deny row for what the caller must do (`needs-two-approvals`). It also [tells what the row
counts](policy-reference.md#inputs-and-aggregates).

A table is data in the running app, in no file: a `decision_version`, saved through the API or MCP, and put in force by the `activate` action
of its `decision` ([how](policy-reference.md#changing-a-table)). No version is edited; a rollback activates an older one.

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
| `$actor.present`, `$actor.owner` | whether somebody is signed in, and owns the app |
| `$input.name` | a value the table computes from other records: a count, a sum, a list |

The operators: `eq`, `ne`, `in`, `not_in`, `gt`, `gte`, `lt`, `lte`; for sets `has`, `lacks`, `intersects`. A value is a literal, `null`,
`{"ref": "$actor.id"}` or `{"now": "-72h"}`. There is no `exists`, `like` or code. Four rows most apps need:

```json
{"key": "approved-stays", "then": {"effect": "deny"}, "when": {"all": [
  {"field": "$request.action", "in": ["update", "patch", "delete"]}, {"field": "$old.status", "in": ["approved", "paid"]}]}}
{"key": "people-approve", "then": {"effect": "deny"}, "when": {"all": [
  {"field": "$request.action", "eq": "approve"}, {"field": "$request.kind", "ne": "person"}]}}
{"key": "not-your-own", "then": {"effect": "deny"}, "when": {"all": [{"field": "$request.action", "eq": "approve"},
  {"field": "$request.writers", "intersects": {"set": [{"ref": "$actor.id"}, {"ref": "$actor.via"}]}}]}}
{"key": "approved-by-the-step-alone", "then": {"effect": "deny"}, "when": {"all": [
  {"field": "$request.action", "in": ["create", "update", "patch"]}, {"field": "$new.status", "eq": "approved"},
  {"any": [{"field": "$old.status", "eq": null}, {"field": "$old.status", "ne": "approved"}]}]}}
```

**`not-your-own` alone is a trap** where the approver may `patch`: they could send another amount with the approval, or after it. The first and the last row go with it.

All: [conditions](policy-reference.md#conditions-as-data), [the request](policy-reference.md#what-a-table-sees-of-the-request).

## Closed by default

A resource with no table in force refuses every request, over every road, and every start names it. No switch opens it. A table in force that
names what a release took away (a field, an action) closes its resource too: first put one in force that does not name it.

## The first policy

The deploy declares the owners (`Z0_OWNER`, or `<app> init --owner OWNER`), who may manage core's decision, flow and approval resources. A
resource of yours has no table until an owner chooses one: a [ready-made one on the screen](ui.md#choosing-who-may-use-a-resource), or one
[by hand](by-hand.md) or by an AI. Only z0's own modules bring [first tables](plugins.md#the-first-tables-of-a-plugin).

## Scopes

A scope says which operation a token may ask for: one exact name per operation, derived from the
schema (`orders:read`, `orders:pay`; `z0.Scopes` lists them). A key, and a token an application or an outside provider holds, needs it beside
the row, else `403 insufficient_scope`; a person's own login is judged by the rows alone ([more](policy-reference.md#scopes)).

## Reads: the rows filter, the fields mask

A get and a list are judged by the same rows: what a list shows, a get answers. A visitor (no `Authorization` header, with
`z0.WithAnonymous`) reads only through an allow row marked `"anonymous": true`.

An allow row may list `fields`, an output the table declares beside `effect` (`{"name": "fields", "type": "list"}`): what a get of a
record it allows shows. A record shows the union of the `fields` of its true allow rows (a row with none shows every field); a hidden
field is absent, never `null`:

```json
{"key": "clerk-reads", "when": {"field": "$request.action", "in": ["get", "list"]}, "then": {"effect": "allow", "fields": ["name", "city"]}}
```

The mask is the get's on every read: a list, an expanded edge, the answer of a write; a filter and a sort read a hidden field as empty.

## Writes: field lists, Strict and the hidden field

A write is judged on the record it would leave (`$new`) and, for an update, a patch and a delete, on the stored one (`$old`), so a user
cannot put a record out of their own reach.

- **Field lists.** An allow row of an update, a patch or an action may list `fields`: the write may change no other field. The field an
  action sets and its `Input` are not counted, nor a hook-set field.
- **Actions.** `$request.action` is the action's name (`z0.Act`) for its route and for a PATCH that makes its edge, so a row on `pay`
  cannot be skipped by a PATCH. A `Strict()` field changes only by an action ([schema.md](schema.md), "Actions").
- **A hidden field.** A body that names one may be a 400 `unknown_field`, and a PUT that leaves it out keeps it
  ([reference](policy-reference.md#a-write-that-names-a-hidden-field)).

A write to a record the actor cannot get is 404, whatever the row says.

## Hooks

A resource's `Hook()` ([schema.md](schema.md#hooks)) runs before the table, which judges the record it left. What a Hook writes is judged by the
table of its own resource, for the same actor ([reference](policy-reference.md#what-a-table-sees-of-a-write)).

## Approvals

A deny row can require votes. An `approval_request` names one operation, its record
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

Core's first tables have one such row, `a-person-confirms`: an agent, a key or a service that puts a table or a flow in force cites a request that
a person approved, the owner it works for too ([the row](policy-reference.md#a-person-confirms-what-an-ai-puts-in-force)).

Whom the votes would let in is told so ([reference](policy-reference.md#approvals)), and z0 UI asks for the approval ([ui.md](ui.md#rules-and-approvals)).

## Modules and overrides

A module's handler writes as itself: no actor, and `$request.handler` names it. A row that admits it names the handler and the actions
([a sample](policy-reference.md#a-modules-rows)). An unmet `Need` of your handler warns at the start, in `check` and at activation. For z0's own handlers it stops all three.

## What a save refuses and warns

A save checks a version against the app: a fault refuses it (422, each at its JSON pointer), and a likely mistake is kept with a
warning in `warnings` (`null_unguarded`: a deny row on an optional field, which an empty value makes refuse).
To try it: `POST /decisions/{id}/evaluate`.
