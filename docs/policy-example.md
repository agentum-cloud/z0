# Policy, three examples: who may read a document, departments, and a control group

[policy.md](policy.md) teaches the model; this page has three examples of a rule that reads other records: grants, [departments](#departments), and [the yes of a control group](#a-yes-of-the-control-group).

A row reads them through the table's `inputs`, named values it reads as `$input.name`: a `count` (or `sum`, `min`, `max`,
`mean`, `median`) of another resource, the `values` of a field, or a `path` up a self edge. There is no `exists`: "is there one" is a
`count` of 1 or more.

In `examples/policy`, who may read a document is data: a `grant` join resource. The owner of a doc grants it; a grantee may grant it on,
the child grant naming its `parent`; a grant is revoked by the action `revoke`, never deleted, and revoking one cuts every grant made
from it, because a grant admits only while no grant up its `path` is revoked.

```go
// Package policy is the grants example: who may read a document is data, granted and revoked as records and judged by the rows of
// two tables, with no rule in Go. The owner of a doc grants it to a user; a grantee may grant it on (a child grant names its parent);
// revoking a grant cuts every grant derived from it; a grant is revoked, never deleted.
package policy

import "github.com/agentum-cloud/z0"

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

The table of `Doc` admits a grantee through four inputs: `mine`, the actor's live grants of the doc; `held`, how many; `up`, those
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

## Departments

Accounting approves the expenses, and one over 1,000 wants a second yes. Who is in accounting is data too, the resource `Membership`:

- `person`, a `z0.String` that is not `Optional()`: one membership with no person would make the count of everybody uncomputable, and refuse them all;
- `department`, a `z0.Enum`.

The rule counts the memberships of who asks:

```json
[{"name": "membership", "resource": "membership", "table": {
  "hit": "PRIORITY", "outputs": [{"name": "effect", "values": ["deny", "allow"]}], "default": {"effect": "deny"},
  "rows": [
    {"key": "owners-seat-people", "then": {"effect": "allow"}, "when": {"field": "$actor.owner", "eq": true}},
    {"key": "own-reads", "then": {"effect": "allow"}, "when": {"all": [
      {"field": "$request.action", "in": ["get", "list"]}, {"field": "person", "eq": {"ref": "$actor.id"}}]}}]}},
 {"name": "expense", "resource": "expense", "table": {
  "hit": "PRIORITY", "outputs": [{"name": "effect", "values": ["deny", "allow"]}], "default": {"effect": "deny"},
  "inputs": [
    {"name": "accounting", "value": {"count": {"resource": "membership", "where": {"all": [
      {"field": "person", "eq": {"ref": "$actor.id"}}, {"field": "department", "eq": "accounting"}]}}}},
    {"name": "votes", "value": {"count": {"resource": "approval", "where": {"all": [
      {"field": "approval_request_id", "eq": {"ref": "$request.approval_request"}},
      {"field": "verdict", "eq": "approve"}, {"field": "by_author", "eq": false}]}}}}],
  "rows": [
    {"key": "own", "then": {"effect": "allow"}, "when": {"all": [
      {"field": "$request.action", "in": ["get", "list", "create", "update", "patch", "delete"]}, {"field": "created_by", "eq": {"ref": "$actor.id"}}]}},
    {"key": "accounting", "then": {"effect": "allow"}, "when": {"all": [
      {"field": "$request.action", "in": ["get", "list", "approve"]}, {"field": "$input.accounting", "gte": 1}]}},
    {"key": "approved-stays", "then": {"effect": "deny"}, "when": {"all": [
      {"field": "$request.action", "in": ["update", "patch", "delete"]}, {"field": "$old.status", "eq": "approved"}]}},
    {"key": "not-your-own", "then": {"effect": "deny"}, "when": {"all": [
      {"field": "$request.action", "eq": "approve"}, {"field": "created_by", "eq": {"ref": "$actor.id"}}]}},
    {"key": "large-needs-a-second-yes", "then": {"effect": "deny"}, "when": {"all": [
      {"field": "$request.action", "eq": "approve"}, {"field": "amount", "gt": 1000},
      {"any": [{"field": "$request.approval_request", "eq": null}, {"field": "$input.votes", "lt": 1}]}]}}]}}]
```

- **Whoever may write a membership decides who is in accounting.** A row that lets people write their own lets them seat themselves. Here the owners alone write one.
- **`own-reads` lets people read their own memberships**, and nobody else's. The rule counts them with that row or without it.
- **Without `own-reads` nobody is told that they can ask for an approval.** A clerk is refused by `large-needs-a-second-yes`, and neither the expense nor the 403 says that the yes of somebody else would let them in, so z0 UI has no "Ask for approval".
  To say it would tell them which department they are in, which nothing lets them read. A row that hides some of their own memberships, or the `department` of them, does the same ([the rule](policy-reference.md#what-waits-for-the-approval-of-others-is-said)).
- **A row of the memberships that asks an `$input` too takes the word away as well**, "who has left reads nothing" for one. Ask that in the table of the expense, where a count about the person is told.
- **`approved-stays` keeps what was approved as it was.** Without it whoever made the expense could raise the amount after the yes.
- **For a tree of departments** (a seat in this department or in one above it, by a `path`), whoever is to be told lists all the departments.

Who may ask and who may vote are rows of `approval_request` and `approval`, which are the owners' until you give more ([approvals](policy-reference.md#approvals)).

## A yes of the control group

A pay run goes out with the yes of at least one person in the control group. Who is in the group is data: a `controller` is a record that names a person by its edge `user`, and `release` is an action of the pay run.
The rule counts the votes on this run whose `created_by` is in the list of the group:

```json
{"inputs": [
  {"name": "control_group", "value": {"values": {"resource": "controller", "field": "user_id"}}},
  {"name": "yes_of_the_group", "value": {"count": {"resource": "approval", "where": {"all": [
    {"field": "approval_request_id", "eq": {"ref": "$request.approval_request"}},
    {"field": "verdict", "eq": "approve"}, {"field": "by_author", "eq": false},
    {"field": "created_by", "in": {"ref": "$input.control_group"}},
    {"field": "created_kind", "eq": "person"}, {"field": "created_via", "eq": null}]}}}}],
 "rows": [
  {"key": "needs-the-control-group", "then": {"effect": "deny"}, "when": {"all": [
    {"field": "$request.action", "eq": "release"},
    {"any": [{"field": "$request.approval_request", "eq": null}, {"field": "$input.yes_of_the_group", "lt": 1}]}]}}]}
```

- **`created_kind eq person` and `created_via eq null` keep it a person's own yes.** What an AI does for a controller has the controller in `created_by`, and `agent` in `created_kind`.
  A program that signed in for them and may act as a person has `person` there, and itself in `created_via`. Where the yes of a controller's AI is enough, leave the two out,
  and take `approve-person-only` out of the table of `approval`, which refuses such a vote.
- **Everybody else's vote counts for nothing**: a stranger's, that of a flow or of an AI with an account of its own, and one signed by a name that is no id. A group of nobody lets nothing out.
- **`by_author eq false`** leaves out the yes of whoever asked for the approval, a controller too.
- **Whoever may write a controller decides who is in the group**, themselves first. Keep that for an owner.
- **The group is read when the pay run goes out.** The vote of somebody who has left it counts no longer, and that of somebody who joined after they voted counts.
- **Whoever is refused is not told that a yes of the group would let them in**, so z0 UI has no "Ask for approval" there ([why](policy-reference.md#what-waits-for-the-approval-of-others-is-said)). The votes work.
- To stop the vote itself, and not only its count, put a deny row in the table of `approval`: a create by whoever is no controller.
- **The save warns twice, and both are as they should be**: `unindexed_read`, for the list of the group is read whole, once a request; and `null_unguarded`, for a vote with nobody's name on it refuses every release that cites its request.
  A `ne null` beside `created_by` lifts the second: such a vote is then left out of the count, and stops nothing.

Counted the other way round, the controllers whose `user_id` is in the list of who said yes, the rule says the same, but for a vote with nobody's name on it ([both ways](policy-reference.md#who-wrote-a-record-beside-a-list-of-people)).

The first tables of the approvals let the owners alone ask and vote. Whoever is to ask and is no owner needs a row of `approval_request` too: `create`, `get` and `list`, where `operation` is `release_pay_run` and `created_by` is `$actor.id`.

**One login only.** On protected databases the following additions are refused. The tables of approvals cannot read `controller`. Name people directly there. The pay run itself can still count votes as above.

The group votes by rows of its own. These additions let the group read the requests and votes of a pay run, and vote, and nothing of another operation.
An owner adds each set of inputs and rows to the table in force for the named resource, then saves and activates a new version of each table.

```json
[{"name": "controllers-vote", "resource": "approval", "table": {
  "inputs": [
   {"name": "of_a_pay_run", "value": {"count": {"resource": "approval_request", "where": {"all": [
     {"field": "id", "eq": {"ref": "$record.approval_request_id"}}, {"field": "operation", "eq": "release_pay_run"}]}}}},
   {"name": "controller", "value": {"count": {"resource": "controller", "where": {"field": "user_id", "eq": {"ref": "$actor.id"}}}}}],
  "rows": [{"key": "controllers-vote", "then": {"effect": "allow"}, "when": {"all": [
    {"field": "$request.action", "in": ["get", "list", "create", "delete"]}, {"field": "$input.controller", "gte": 1}, {"field": "$input.of_a_pay_run", "gte": 1}]}}]}},
 {"name": "controllers-read-requests", "resource": "approval_request", "table": {
  "inputs": [{"name": "controller", "value": {"count": {"resource": "controller", "where": {"field": "user_id", "eq": {"ref": "$actor.id"}}}}}],
  "rows": [{"key": "controllers-read-pay-runs", "then": {"effect": "allow"}, "when": {"all": [
    {"field": "$request.action", "in": ["get", "list"]}, {"field": "$input.controller", "gte": 1}, {"field": "operation", "eq": "release_pay_run"}]}}]}}]
```
