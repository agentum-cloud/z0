# Policy: who may do what

A policy answers one question for every request: which records may this actor see and change? z0 has no roles, no grants and
no users. It has one mechanism: a resource declares a **rule**, a function that gets the actor and the operation, may read
the database, and answers with a **scope**, a list of conditions the records must satisfy. What a team, a role or a grant
is, is up to you: they are resources of your own that the rule reads.

The actor is the id you give `z0.WithActor(ctx, id)` in a middleware of yours (`""` when you gave none). z0 does not
authenticate anyone.

## The API

```text
func (Doc) Policy() z0.Rule
type Rule func(ctx context.Context, r z0.Reader, req z0.Request) (z0.Decision, error)
```

- `z0.Request` holds `Resource`, `Actor`, `Op` (`OpGet`, `OpList`, `OpCreate`, `OpReplace`, `OpPatch`, `OpDelete`, `OpRestore`)
  and `IncludeDeleted` (a get or a list that asks to see deleted records).
- `z0.Allow(filters...)` allows the records that satisfy every filter; `z0.Allow()` allows every record; `z0.Deny()` refuses.
  The zero `Decision` refuses too, so a rule that returns it by mistake is closed, not open.
- A filter is `z0.Eq(field, v)` or `z0.In(field, vs...)` (1 to 200 values; only `id`, a `Ref` and an `Enum` can be in a
  list). `field` is `id`, `created_at`, `updated_at` or any field of the resource, whether or not it is declared `Filter()`: a
  field without an index is scanned. A value of the wrong type is an error, never a guess. A client cannot make a filter.
- `z0.Reader` has `Get(resource, id)` and `List(resource, limit, filters...)` (limit 1 to 200, oldest first). It reads the
  transaction of the request, **raw**: no rule applies to it, so a rule reads memberships and grants whatever their own
  rules say. It sees live records only, not deleted ones.

A rule must be a **pure function** of its arguments and its reads: a serialization failure (PostgreSQL 40001) runs the
transaction again, and the rule with it. Do not count, log to a ledger or call another service in it.

The rule runs inside the transaction and the `Reader` takes no context, so a rule that blocks holds the transaction and the
timeout of the request does not reach it: wait on nothing but the Reader. A rule that panics writes nothing; on the REST path
net/http aborts the connection with no answer, and through `/mcp` the call answers 500. A get of a deleted record asks the
rule twice, first as for a live one, then with `IncludeDeleted` set; a refusal of the second is a 404.

An error the rule returns refuses the request: 403, logged at error level, never shown to the client (the body says only
that a policy refused it). An error of the Reader is the database's and is not a refusal: it is returned as it is, so a
serialization failure is retried and a database that fails answers 5xx. Return the Reader's error, never `Deny()` for it.

## Closed once any policy exists

With no `Policy` anywhere, nothing changes: every resource is open. As soon as one resource declares a rule, a resource
**without** one refuses every request (403 `forbidden`), and so does a rule that denies. An application opts in resource by
resource, and a forgotten one is closed, not open.

## What each operation does

- **get, replace, patch, delete, restore of an id**: the record is looked up and tested against the scope the rule gives for
  that operation. A record outside the scope, one that is not there and, for replace, patch and delete, one that is deleted
  all answer 404 with the same body: nobody learns that an invisible record exists. A visible record whose operation the
  rule denies answers 403. Restoring a live record that is visible says ok and changes nothing.
- **list**: the scope is ANDed to the filters of the query before the page is cut, so a page is never short of the records
  it should hold. What a list returns, a get returns under the same scope. The cursor is bound to the filters including the
  policy's: when a rule's answer changes, the cursors made before it stop working.
- **create, replace, patch**: the new record must satisfy the scope of the operation, else 403 and nothing is written. A
  user cannot put a record out of their own reach, or into another team's.
- **every id a write names** (check A): a `Ref` must name a record the actor can *get*, under the rule of the target's own
  resource. One they cannot get, a closed resource or an absent one all answer 400 `unknown_reference`, as if absent. The
  scope of the write itself does not decide this.

POST /batch and the MCP `run` tool call the same code as the resource paths: a delete a rule refuses is refused in a
batch item (403, and the batch is rolled back) and through MCP as it is on `DELETE`.

## An example

A document belongs to a team, a member puts a user in a team, and a user acts on the documents of their teams. The rule of
`Doc` reads the members through the Reader. Only `"admin"` changes teams and members (an actor id is whatever your middleware
says it is).

```go
// Package policy declares documents that belong to teams: a user reads and writes the documents of the teams they are a member of.
package policy

import (
	"context"

	"github.com/agentum-cloud/z0"
)

// Team groups users. Anyone may read teams; only the actor "admin" changes them.
type Team struct{ z0.Schema }

// Fields lists the fields of a team.
func (Team) Fields() []z0.Field { return []z0.Field{z0.String("name").MaxLen(100)} }

// Policy is the rule of Team.
func (Team) Policy() z0.Rule {
	return func(_ context.Context, _ z0.Reader, req z0.Request) (z0.Decision, error) {
		if req.Actor == "admin" || req.Op == z0.OpGet || req.Op == z0.OpList {
			return z0.Allow(), nil
		}
		return z0.Deny(), nil
	}
}

// Member puts a user in a team. A user reads their own memberships; only "admin" changes them.
type Member struct{ z0.Schema }

// Fields lists the fields of a member.
func (Member) Fields() []z0.Field { return []z0.Field{z0.String("user").MaxLen(100).Filter()} }

// Edges names the team of a member.
func (Member) Edges() []z0.Edge { return []z0.Edge{z0.To("team", Team{})} }

// Policy is the rule of Member.
func (Member) Policy() z0.Rule {
	return func(_ context.Context, _ z0.Reader, req z0.Request) (z0.Decision, error) {
		switch {
		case req.Actor == "admin":
			return z0.Allow(), nil
		case req.Op == z0.OpGet || req.Op == z0.OpList:
			return z0.Allow(z0.Eq("user", req.Actor)), nil
		}
		return z0.Deny(), nil
	}
}

// Doc belongs to a team.
type Doc struct{ z0.Schema }

// Fields lists the fields of a doc.
func (Doc) Fields() []z0.Field { return []z0.Field{z0.String("title").MaxLen(200)} }

// Edges names the team of a doc.
func (Doc) Edges() []z0.Edge { return []z0.Edge{z0.To("team", Team{})} }

// Policy is the rule of Doc: the actor acts on the docs of the teams that a member record puts them in. The rule reads the
// members through the Reader, as they are, whatever the rule of Member says.
func (Doc) Policy() z0.Rule {
	return func(_ context.Context, r z0.Reader, req z0.Request) (z0.Decision, error) {
		if req.Actor == "" {
			return z0.Deny(), nil
		}
		members, err := r.List("member", 200, z0.Eq("user", req.Actor))
		if err != nil || len(members) == 0 {
			return z0.Deny(), err // an error of the Reader is not a refusal: it is returned as it is
		}
		teams := make([]any, len(members))
		for i, m := range members {
			teams[i] = m["team_id"]
		}
		return z0.Allow(z0.In("team_id", teams...)), nil
	}
}
```

With alice a member of team a and bob of team b, as `examples/policy` runs it:

```text
alice creates a doc of team a: 201
alice creates a doc of team b: 403
alice lists: 1
bob lists: 0
carol, in no team, lists: 403
```

Bob's `GET /docs/<alice's doc>` answers 404, the answer for an id that does not exist; his `PUT` and `DELETE` of it do too.

## Another engine

The rule is the seam: it may call any engine that runs in your process and turn its answer into `Allow(filters...)` or
`Deny()`. `contrib/casbin` (a module of its own, so that z0 does not depend on Casbin) does it for a Casbin enforcer. An
engine that decides one record at a time cannot filter a list; it must give filters, or the rule must ask it for the
attributes (the teams of the actor) and build them.

## What a policy does not do

- **The ceiling of the core: an AND of filters.** A scope has no OR and no per-grant attributes. "A user sees the documents of
  their teams" is an `In` on the team; "a user sees what is shared with them or what they own" is two conditions that
  cannot be one scope. Model it as a resource of your own (a `Share` that names the document and the user) and let
  the rule read it; delegation and grants are such resources, not features.
- **Accepted disclosures.** A delete counts every live record that names the one deleted, the ones the actor cannot see
  too, so a 409 `referenced` can tell that an invisible record exists (check B). A create that carries an id of its own,
  which exists outside the scope, answers 409 `unique_conflict`. Both stay until partition keys exist.
  A `Unique()` field or a one-to-one edge tells an actor the same: a create or patch with a value that a record they cannot
  see holds answers 409 `unique_conflict`, and any other value is accepted. A unique value is global until partition keys exist.
- **A list that includes deleted records can disagree with a get.** A list with `include_deleted` asks the rule once, with
  `IncludeDeleted` set, and shows a live record by that answer; a get of a live record asks it without. A rule that treats
  the two differently lists a live record that a get refuses (403), or the reverse. For deleted records they agree. Answer
  the same scope in both cases unless the rule must tell them apart.
- **A write answers with the whole record.** A rule whose write scope is wider than its get scope lets the actor read what
  they changed: a patch of a record they cannot get answers 200 with it. Keep the write scope inside the get scope.
- **A rule that reads can leak through its answer.** The Reader is raw: a rule that returns a different scope for a user
  because of a record that user cannot see (a membership of someone else's) shows that record's existence by the answer.
- **Malformed bodies are answered first.** A body that is not valid for the resource (a missing field, a value of the wrong
  type) is a 400 before any rule runs, also on a closed resource: the 403 is for a request that is valid.
- **Hypermedia links are not filtered.** A record's `_links` and the explorer offer the controls of the resource; one the
  rule would refuse answers 403 when it is run.
- **An idempotent replay is not re-evaluated.** A POST or PATCH repeated with the same `Idempotency-Key` of the same actor
  returns the stored answer without asking the rule again.
- **A policy is not authentication.** The actor is what `WithActor` put in the context. An application that does not call it
  has the anonymous actor `""`, and its rules decide what that means.
