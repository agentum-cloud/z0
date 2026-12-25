# Policy: who may do what

A policy answers one question for every request: which records may this actor see and change? z0 has no roles, no grants, no users and
no rule written in Go. A resource has a **permission table**: rows kept as data and judged by one engine in core. A team, a role or a
grant is a resource of your own that the rows read.

The actor is the id a middleware of yours gives `z0.WithActor(ctx, id)`, or the token's with `WithAuth` ([auth.md](auth.md)).

This page teaches the model. Every list and rule is in [policy-reference.md](policy-reference.md).

## A permission table

A row is `{"key", "when", "then"}`: a condition and an effect, `allow` or `deny`. This table of `examples/policy` (`blog_test.go`) lets
anyone signed in read the published posts, and an author read and change their own:

```json
[{"name": "posts", "resource": "post", "table": {"hit": "PRIORITY", "outputs": [{"name": "effect", "values": ["deny", "allow"]}], "default": {"effect": "deny"}, "rows": [
  {"key": "published", "when": {"all": [{"field": "$actor.present", "eq": true}, {"field": "$request.action", "in": ["get", "list"]}, {"field": "status", "eq": "published"}]}, "then": {"effect": "allow"}},
  {"key": "own", "when": {"all": [{"field": "$actor.present", "eq": true}, {"field": "author", "eq": {"ref": "$actor.id"}}]}, "then": {"effect": "allow"}}]}}]
```

An atom reads a field of the record, `$old.f` or `$new.f` (the record before and after a write), `$request.f` or `$actor.f`, or
`$input.name` (a value the table computes, below). The judge has three values, as SQL does: TRUE, FALSE or NULL (an empty field, a
value that cannot be computed).

- An allow row needs its condition TRUE.
- A deny row fires unless its condition is FALSE: a NULL denies.
- A deny row wins over every allow row, and a request no row allows is denied.

So write a condition that must hold as a deny row: any other allow row passes a condition on one allow row. A condition on a field of
the record is a filter: a list shows the records an allow row takes, and a get of another is 404, as an absent id. A 403 names the
table and the row's key, so name a deny row for what the caller must do (`needs-two-approvals`).

The app gives its first tables to `z0.WithSeed`; an entry marked `"extend": true` adds its inputs and rows to the table a plugin or core
seeds for the same resource, a key given twice stopping the start ([reference](policy-reference.md#the-table)). After that a table changes
through the API: a new `decision_version`, put in force by the `activate` action of its `decision`. A version is never edited; a rollback activates an older one.

## Closed by default

A resource with no table in force refuses every request, over every road, and every start names it on stderr. No switch opens it: a
forgotten resource is closed, not open. A table in force that names what a release took away (a field, an action) closes its resource too: the
start warns of it, and a start that is refused says so with its error. So before you take a field away, put tables in force that do not name it.

## The first policy

z0 ships no policy templates (`z0 init` writes one first table, for its example resource). The deploy declares the owners (`Z0_OWNER`, or `<app> init --owner OWNER`). They may manage core's
decision, flow and approval resources and nothing else; every other table is the app's.

## Scopes

Scopes and rows are two layers. A scope says which operation a token may ask for: one exact name per operation, derived from the
schema (`orders:read`, `orders:pay`; `z0.Scopes` lists them). A row says who may act on which records. The scope check runs after the
table, only when it allowed, and only for a token that holds a name of the catalogue or whose verifier sets `Principal.CheckScopes`
(a key of contrib/identity always is, and so is every token of an outside IdP under `contrib/identity/oidc`, except one issued to the app's login
client, `oidc.WithLoginClient`): such a token without the scope gets `403 insufficient_scope`. A token that holds none of those names and is not
checked (a person's own login) is judged by the rows alone. A scope never grants what the table denies, and no scope implies another.

## Reads: the rows filter, the fields mask

A get and a list are judged by the same rows: what a list shows, a get answers. A visitor (no `Authorization` header, with
`z0.WithAnonymous`) reads only through an allow row marked `"anonymous": true`.

An allow row may list `fields`, an output the table declares beside `effect` (`{"name": "fields", "type": "list"}`): what a get of a
record it allows shows. A record shows the union of the `fields` of its true allow rows (a row with none shows every field); a hidden
field is absent, never `null`:

```json
{"key": "clerk-reads", "when": {"field": "$request.action", "in": ["get", "list"]}, "then": {"effect": "allow", "fields": ["name", "city"]}}
```

The mask is the get's on every read: a list, an expanded edge, the answer of a write. A client's filter, sort and cursor read a hidden
field as empty. The mask hides values, not what the rows select: a row `rank eq 3` that shows only `title` tells the rank by the records
it lists.

## Writes: field lists, Strict and the hidden field

A write is judged on the record it would leave (`$new`) and, for an update, a patch and a delete, on the stored one (`$old`), so a user
cannot put a record out of their own reach:

```json
{"key": "locked-stays", "when": {"all": [{"field": "$request.action", "in": ["update", "patch", "delete"]}, {"field": "$old.locked", "eq": true}]}, "then": {"effect": "deny"}}
```

- **Field lists.** An allow row of an update, a patch or an action may list `fields`: the write may change no other field. The field an
  action sets and its `Input` are not counted, nor a hook-set field.
- **Actions.** `$request.action` is the action's name (`z0.Act`) for its route and for a PATCH that makes its edge, so a row on `pay`
  cannot be skipped by a PATCH.
- **Strict.** A `Strict()` field changes only by an action ([schema.md](schema.md), "Actions").
- **A hidden field.** A guarded field (one whose stored value a check of a write reads: Strict, Immutable, HookSet, a moved Enum...)
  that the caller's mask hides is outside their write: a body that names it is the 400 `unknown_field`, and a PUT that leaves it out
  keeps it. So a GET then a PUT of what it showed is not refused for it, and no answer
  tells a value the caller cannot read. A Secret, and a digest or its hint that z0 makes, are kept too when a write leaves them out.
  Any other hidden field is one the caller may write.
- **PUT and PATCH.** A PUT writes every hidden field the caller may write (one it leaves out takes its Default). So a caller whose
  update row lists fields, and whose mask hides such a field the list leaves out, can never PUT the record, only PATCH it. A kept field
  (guarded, a Secret, a digest) does not block a PUT.

A write to a record the actor cannot get is 404, whatever the row says: nobody learns that an invisible record exists.

## Hooks

A resource's `Hook()` ([schema.md](schema.md#hooks)) runs before the table, so the table judges the record the Hook left: a Hook that
fills the owner from the actor is judged as filled. A Hook that writes other records through `z0.WriterFrom(ctx)` makes each a write of its own, judged by its resource's table for the same
actor: a person who may submit an invoice and may not write the ledger gets the 403 of the ledger line, and nothing is written.

## An example

A row reads other records through the table's `inputs`, named values it reads as `$input.name`: a `count` (or `sum`, `min`, `max`,
`mean`, `median`) of another resource, the `values` of a field, or a `path` up a self edge. There is no `exists`: "is there one" is a
`count` of 1 or more.

In `examples/policy`, who may read a document is data: a `grant` join resource. The owner of a doc grants it; a grantee may grant it on,
the child grant naming its `parent`; a grant is revoked by the action `revoke`, never deleted, and revoking one cuts every grant made
from it, because a grant admits only while no grant up its `path` is revoked.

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

// Actions: revoke ends a grant and, through the rows, every grant made from it.
func (Grant) Actions() []z0.Action {
	return []z0.Action{z0.Act("revoke").Sets("status", "revoked").From("active")}
}
```

In `seed.json` a doc admits a grantee through four inputs: `mine`, the actor's live grants of the doc; `held`, how many; `up`, those
grants and every grant above them along `parent` (a `path` from a list); `revoked`, how many of `up` are revoked. A deny row refuses a
delete and a restore of a grant, so no allow row can end one but by `revoke`:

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

A grantee grants on (`grantee-grants-on`) only from a live grant whose chain holds no revoked grant; only who made a grant revokes it.
As `examples/policy` runs it:

```text
ann grants her doc to bob: 201
bob grants it on to carol: 201
carol grants it as if she owned it: 403
carol reads it: 200
ann revokes bob's grant: 200
carol reads it: 404
ann deletes the grant: 403
```

An input reads records as the store holds them, not through their table, so a `sum` sees the records the caller cannot read, and a `sum`
of no record is 0 (a `count` too; `min`, `max`, `mean` and `median` of none cannot be computed). One record whose `where` cannot be computed makes the
whole input unknown: an allow row that reads it does not match, a deny row fires.

## Approvals

A write that needs another actor's approval is a deny row over a count of votes. An `approval_request` names one operation, its record
and its input; an `approval` is a vote on it. A run cites the request with the header `Approval-Request: <id>`; core checks, in the
write's transaction, that the request is open and is this write, binds it as `$request.approval_request`, and marks it `used` when the
write commits. The four-eyes rows on `activate` of a `decision`:

```json
{"name": "votes", "value": {"count": {"resource": "approval", "where": {"all": [
  {"field": "approval_request_id", "eq": {"ref": "$request.approval_request"}},
  {"field": "verdict", "eq": "approve"}, {"field": "by_author", "eq": false}]}}}}
{"key": "needs-approval", "then": {"effect": "deny"}, "when": {"all": [
  {"field": "$request.action", "in": ["activate"]},
  {"any": [{"field": "$request.approval_request", "eq": null}, {"field": "$input.votes", "lt": 1}]}]}}
```

The `eq null` atom makes an uncited run a 403 `needs-approval`, not a 403 `undetermined`. The citation widens nothing.

A person whom the votes would let in is told so: the record has the write in `_approvable`, and the 403 says `"approvable": true`
([policy-reference.md](policy-reference.md#approvals)). z0 UI asks for the approval, shows it to the others and offers the write once they
have given it ([ui.md](ui.md#rules-and-approvals)).

## Modules and overrides

A module's handler writes as itself with `z0.Do(ctx, z0.AsHandler(m), ...)`: no actor, and `$request.handler` names it. A row that admits it
names the handler and the actions, never the handler alone:

```json
{"key": "ledger", "when": {"all": [{"field": "$request.handler", "eq": "ledger"}, {"field": "$request.action", "in": ["create", "update"]}]}, "then": {"effect": "allow"}}
```

The start refuses to run while a `Need` of a registered handler has no row, and an activation that would leave one without a row is
refused. A plugin's route that overrides an action of its `Handler.Only` ([plugins.md](plugins.md)) writes through `z0.Do`, so the rows
judge it; it runs on its route and on MCP, not in `/batch`, and an `Approval-Request` binds its first write
([policy-reference.md](policy-reference.md), "Approvals").

## What a save refuses and warns

A save checks a version against the app: a fault refuses it (422, each at its JSON pointer), and a likely mistake is kept with a
warning in `decision_version.warnings` (`null_unguarded`: a deny row on an optional field, which an empty value makes refuse).
`POST /decisions/{id}/evaluate` computes a version and writes nothing: try a table before you activate it.
