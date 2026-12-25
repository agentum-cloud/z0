# Policy, an example: who may read a document

[policy.md](policy.md) teaches the model; this page is one example of a rule that reads other records.

A row reads them through the table's `inputs`, named values it reads as `$input.name`: a `count` (or `sum`, `min`, `max`,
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
