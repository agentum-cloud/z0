# Policy: who may do what

A policy answers one question for every request: which records may this actor see and change? z0 has no roles, no grants and
no users. It has one mechanism: a resource declares a **rule**, a function that gets the actor and the operation, may read
the database, and answers with a **scope**, a list of conditions the records must satisfy. What a team, a role or a grant
is, is up to you: they are resources of your own that the rule reads.

The actor is the id you give `z0.WithActor(ctx, id)` in a middleware of yours (`""` when you gave none). z0 does not
authenticate anyone (with `WithAuth`, [auth.md](auth.md), the actor is the token's, and a request with no token may be a visitor).

## The API

```text
func (Doc) Policy() z0.Rule
type Rule func(ctx context.Context, r z0.Reader, req z0.Request) (z0.Decision, error)
```

- `z0.Request` holds `Resource`, `Actor`, `Anonymous` (a visitor, [below](#the-visitor-in-a-rule)), `Op` (`OpGet`, `OpList`, `OpCreate`, `OpUpdate`, `OpPatch`, `OpDelete`, `OpRestore`)
  and `IncludeDeleted` (a get or a list that asks to see deleted records). A write also has `Old` and `New`, the record
  before and after it (see "What a rule sees of a write").
  `Kind` is the kind of the caller (`z0.KindPerson`, `KindAgent`, `KindService`, or `KindUnknown` when there is no principal or the token says none) and `Via` the agent
  behind the write, "" when none ([auth.md](auth.md) "Who is calling"): a Rule that needs a person writes `req.Kind != z0.KindPerson` and denies.
  `Writers` is the set of `z0.Author{Actor, Via}` that wrote the record of `Old`, or a part of it, for a resource that keeps one
  ([below](#separation-of-duties-the-writers-of-a-record)).
  `Outer` is nil for a client's write, and for a write a Hook made through its `Writer` the request of the write that hook belongs to
  ([below](#a-write-only-through-another-write)).
  `Internal` is true only for a request made through the `api` a `Handler` is given ([outbox.md](outbox.md) "The engine's own writes"): the
  engine's own bookkeeping, and `Handler` is then that handler's name ("" otherwise). Both are false and empty for a request of the network
  (a `/batch` or MCP call made through that `api` carries them), of a Hook's `Writer` (its `Outer` carries them) and for the question of
  `z0.Allowed`; no header, token, `WithPrincipal` or other caller can set them.
  `At` is the time of the request, one instant for every ask of the call. A rule may use it, and a control that a document offers
  may then be refused by the write (a grant that ends in between). Everything bound to the request reads it (the stamp of a write, the window of an Idempotency-Key), and a `/batch` item i is
  stamped `At` plus i microseconds (item 0 is `At`), so the stamps order the items inside one batch.
- `z0.Allow(filters...)` allows the records that satisfy every filter; `z0.Allow()` allows every record; `z0.Deny()` refuses.
  The zero `Decision` refuses too, so a rule that returns it by mistake is closed, not open.
- A filter is `z0.Eq(field, v)`, `z0.In(field, vs...)` (1 to 200 values; only `id`, a `Ref`, an `Enum`, `created_by` and `updated_by` can be
  in a list) or a range, `z0.Lt`, `z0.Lte`, `z0.Gt` and `z0.Gte(field, v)` (only an `Int`, a `Time`, a `Date` and a `Decimal` have an
  order; a record with no value for the field is outside the scope). `field` is `id`, `created_at`, `updated_at`,
  `created_by`, `updated_by` or any field of the resource, whether or not it is declared `Filter()`: a field without an
  index is scanned. `created_by` and `updated_by` are stamped from the actor, so a client cannot forge them; a record made with no actor has neither, so it is outside `In("created_by", ...)`, `""` included. A value of the wrong type is an error, never a guess. A client cannot make a filter.
- `z0.Reader` has `Get(resource, id)` and `List(resource, limit, filters...)` (limit 1 to 200, oldest first). It reads the
  transaction of the request, **raw**: no rule applies to it, so a rule reads memberships and grants whatever their own
  rules say. It sees live records only, not deleted ones.
  A store stops reading at the record that takes the list over 8 MiB (the cap of a page), so a list that has fewer records than the
  limit the rule asked for and weighs over 8 MiB may be cut there, and cannot be told from a complete one. It answers an error, as a
  database that fails does (5xx), and never a list cut short: a rule that decides on the absence of a record could be fooled by one. Keep what a rule lists small (a
  membership or grant record, a filter).

- `z0.Any(filters...)` is an OR and `z0.All(filters...)` an AND of filters, which may be `Any`, `All` and `Exists` themselves;
  `z0.Any()` allows no record and `z0.All()` every record. `z0.Exists(resource, refField, filters...)` is "a live record of
  `resource` whose `refField` (a Ref to this resource) holds this record's id and which satisfies the filters (of that resource)".
  Inside an `Any`, an `All` or an `Exists` an `In` with no value is false (the Lean law of the compiled list: an empty `IN` is
  false even for NULL), so `Any(In("id", ids...), Eq("owner", me))` with no ids is the owner's own records; at the top of a scope an `In`
  with no value is still an error. The bound of the tree (below) counts the conditions inside an `Any`, `All` or `Exists`; the filters
  of the top-level AND, as before, are not counted. See "Own, shared or covered by a grant".
- `z0.Unless(allow, deny)` keeps a record when `allow` holds and `deny` is definitely false: "the orders I may see, unless I
  created them" is `z0.Unless(z0.Eq("region", region), z0.Eq("created_by", req.Actor))`. A record whose deny field is empty (NULL)
  is denied. This is the one place a NULL is not "no match": a deny that cannot be judged fires. The deny side may be a condition, or an `Any` or
  an `All` of them, on the fields and nothing that reads another record: an `Exists` or another `Unless` there is refused when the
  scope is built, like any scope that does not fit. `allow` is any filter; `z0.All()` for it means every record. `Unless` may
  stand wherever a filter may, and both sides count in the bounds of the tree. A list runs it as SQL (`(A) AND ((D) IS FALSE)`),
  a get and a write in Go, with the same answer on every record.

A rule must be a **pure function** of its arguments and its reads: a serialization failure (PostgreSQL 40001) runs the
transaction again, and the rule with it. Do not count, log to a ledger or call another service in it.

The rule runs inside the transaction and the `Reader` takes no context, so a rule that blocks holds the transaction and the
timeout of the request does not reach it: wait on nothing but the Reader. A rule that panics is recovered and counts as a rule that
returns an error (next paragraph): the request is refused, nothing is written, and the panic is logged at error level with
the resource, never shown. (An answer that depended on a panic would tell a record the actor cannot see from an absent id.)
A get of a deleted record asks the
rule twice, first as for a live one, then with `IncludeDeleted` set; a refusal of the second is a 404.

An error the rule returns refuses the request: 403 (404 when the request is a write to a record the actor cannot get,
below), logged at error level with the resource whichever it is, never shown to the client (the body says only that a policy
refused it). The text of the error and the value of a panic go to the log as they are, so keep the data of a record out of
them. An error of the Reader is the database's and is not a refusal: it is returned as it is, so a
serialization failure is retried and a database that fails answers 5xx. Return the Reader's error, never `Deny()` for it.

## Closed by default

z0 does not know who may do what in your application: that is a rule, kept as data (contrib/policy, see "Templates") or written
as a `Policy` of the resource. A resource with **no rule is closed**: it refuses every request (403 `forbidden`), over REST, the batch,
MCP and the named moves alike, whoever asks and whatever else the app holds. An app with no rule on any resource starts, and every
start says so with lines on stderr naming the closed resources and the templates that give them a rule; a test of z0 produces them:

```text
z0: closed, no rule: invoices
  every request to them is refused; to open them install contrib/policy and seed a template: z0/owner-only, z0/person-only or z0/team (docs/policy.md, "Closed by default"; `z0 init` writes the seed)
```

`ddl`, `migrate` and `generate` serve nothing and print nothing. A resource whose rule denies refuses as well: an application opts in
resource by resource, and a forgotten one is closed, not open. There is no switch that opens a resource with no rule; the option
`WithUnsafeOpenAccess` of earlier releases is removed (CHANGELOG). An app with a rule on some resources prints the same lines for
the ones with none, for example:

```text
z0: closed, no rule: customers
  every request to them is refused; to open them install contrib/policy and seed a template: z0/owner-only, z0/person-only or z0/team (docs/policy.md, "Closed by default"; `z0 init` writes the seed)
```

**Many resources, one rule.** A resource has one `Policy()` method of its own, and a type that several resources embed gives
it to all of them, so the rule is written once and each resource says one word, as `Invoice` does in `type Invoice struct{
z0.Schema; Owned }`. A method of the resource itself wins over the embedded one, as in any Go type, so one resource can differ.
`z0 init` no longer writes it: it writes `policy/seed.json`, the same answers as data (the template `z0/owner-only`, see "Templates"). The Go rule stays as an escape hatch, with
`examples/policy` as its example: an app copies the file from here:

```go
package schema

import (
	"context"

	"github.com/agentum-cloud/z0"
)

// Owned is a rule to embed in a resource: type Invoice struct{ z0.Schema; Owned }.
// A signed-in user reads and changes only the records they created.
type Owned struct{}

// devNoLogin allows every request that has no user: right only while you try z0 locally with no login.
// It also lets through a request your own middleware passes without z0.WithActor and anything behind a proxy on
// localhost. It refuses the system (z0.KindSystem): a handler's write-back and the mcp command without Z0_ACTOR.
// A handler that writes back must be allowed in your own rule: if req.Kind == z0.KindSystem { ... }.
// Set it to false when you add a login (docs/identity.md). Records created while it is true have no owner,
// so after that no user sees them.
const devNoLogin = true

// Policy lets a user reach the records they created.
func (Owned) Policy() z0.Rule {
	return func(_ context.Context, _ z0.Reader, req z0.Request) (z0.Decision, error) {
		if req.Actor == "" {
			if devNoLogin && !req.Anonymous && req.Kind != z0.KindSystem {
				return z0.Allow(), nil
			}
			return z0.Deny(), nil
		}
		return z0.Allow(z0.Eq("created_by", req.Actor)), nil
	}
}
```

A signed-in user reads and changes only the records they created; another user's record answers 404, as an absent one.
`devNoLogin` is a constant in this Go rule, and is true so that a trial on one machine runs with no login: while it is true a request with
no user is allowed. That includes a request your own middleware passes without `z0.WithActor` and anything behind a proxy on
the same machine; a record such a request creates has no owner, so no signed-in user sees it. The system is refused: a handler's
write-back and the `mcp` command without `Z0_ACTOR` carry `z0.KindSystem`, so a handler that writes back must be allowed in your
own rule, for example `if req.Kind == z0.KindSystem { return z0.Allow(), nil }`; that line also admits the `mcp` command over stdio without `Z0_ACTOR`, which a rule cannot tell from the handler, so an app that wants only the handler sets `Z0_ACTOR` for `mcp` or has the handler use `WithActor` or `WithPrincipal` and allows that. **Set `devNoLogin` to false when you add a login** ([identity.md](identity.md)).
`serve` asks the rule at start and refuses to listen outside loopback while it lets a request with no user in ([auth.md](auth.md) "A rule that lets a request with no user in").
The probe calls your rule once for each operation and move with `Request{Actor: "", Anonymous: false}` and any `Allow`, even one that narrows to nothing, counts as open: a rule such as `Allow(Eq("created_by", req.Actor))` matches no record for the empty actor at run time, but the probe cannot know, so it says the rule *may* let a request in. Write `if req.Actor == "" { return z0.Deny(), nil }` first and the probe sees the rule closed. The probe asks with no record (`New`, `Old` and `IncludeDeleted` are empty), so a rule that lets a request with no user in only for some record is not seen, and only a rule that denies an empty actor first is reliably closed. A rule that fails or panics for the probe counts as open (the message says the rule could not be shown to deny a request with no user); an error of the database makes the start exit 1.
([auth.md](auth.md)) is never allowed by it.

Reachable whatever the rules, as they are documents and transports, not resources: `/`, `/openapi.json`, `/_explorer`,
`/healthz` and the MCP `initialize` and `tools/list`. Who may do what is always your rule: z0 has no roles of its own. A policy engine that keeps rules as data is planned and ships when its engines are complete (no version is promised); the `Policy()` of this page stays.

## What each operation does

- **get, update, patch, delete, restore of an id**: the record is looked up and tested against the scope the rule gives for
  that operation. A record outside the scope, one that is not there and, for update, patch and delete, one that is deleted
  all answer 404 with the same body: nobody learns that an invisible record exists. A visible record whose operation the
  rule denies answers 403. Restoring a live record that is visible says ok and changes nothing. A write to an id reads the
  record first: an id with no record answers 404 and the rule is not asked.
- **a refusal of a record the actor cannot get**: a write to an id that the rule refuses (it denies, it fails, the new
  record is outside the scope, or the merged record is not valid) answers 404, like an absent id, when the actor cannot
  *get* the record, which means that a GET of it would return it: the rule is asked once more for a live record
  (as a get, without `IncludeDeleted`) and twice more for a deleted one (as a get, then with `IncludeDeleted`), and the
  scope is tested against the stored record. It is a 403 (or the 400 of an invalid patch) only for a record the actor can get. A create
  has no record to hide and is always 403 (or the 422 of its hook, or the 403 `insufficient_scope` of a hook that asks for scopes).
- **a rule that asks for scopes** (`z0.InsufficientScope`, see [auth.md](auth.md)): a refusal like a denial, everywhere. Its reason
  (403 `insufficient_scope`, the `scope` member, the `WWW-Authenticate` challenge) is shown only after the rule above: a write to a
  record the actor cannot get answers 404 without it, so only a create shows it when the token lacks the read scope too. A get
  and a list ask the rule before any row is read, so a get rule that asks for scopes answers 403 for every id. When the 404 hides
  the refusal, the log says only that a rule or a hook asked for scopes for a record the actor cannot get: a rule may build its scopes from the record.
- **list**: the scope is ANDed to the filters of the query before the page is cut, so a page is never short of the records
  it should hold. What a list returns, a get returns under the same scope. The cursor is bound to the filters including the
  policy's: when a rule's answer changes, the cursors made before it stop working.
- **create, update, patch**: the new record must satisfy the scope of the operation, else 403 and nothing is written. A
  user cannot put a record out of their own reach, or into another team's. For an update and a patch the new record is
  tested first, then the old one: a visible record that a patch would move out of the scope answers 403, one whose old
  state is outside the scope answers 404.
- **every id a write names** (check A): a `Ref` must name a record the actor can *get*, under the rule of the target's own
  resource. One they cannot get, a closed resource or an absent one all answer 400 `unknown_reference`, as if absent. The
  scope of the write itself does not decide this.

## What a rule sees of a write

A resource may declare a `Hook()` ([schema.md](schema.md#hooks)). It runs after the new record is built and before the rule, so
the rule and its scope see the record the hook left: a hook that fills the owner from the actor is tested by the scope as filled.
A hook that returns an error refuses the write with a 422 `hook_refused` and its text, where the actor can get the record, and
with the 404 of any refusal where not (the text is then not sent). A hook that returns `z0.InsufficientScope` (wrapped or not)
refuses as a rule that asks for scopes does, with the same visibility: the 403 `insufficient_scope` with the `scope` member and the
challenge where the actor can get the record (and on a create), the 404 where not, with the log line of the rule; a scope the challenge cannot carry is the 403 `forbidden`, logged. The hook is not asked about an absent id. On a delete and a restore it is asked
too, to refuse only (`Request.Op` is `OpDelete` or `OpRestore`, see schema.md). A resource that is closed (a policy exists elsewhere, none here) still runs its hook on a create,
and the answer to a create its hook refuses is a 422, not the 403 of the closed resource (the 403 `insufficient_scope` of `z0.InsufficientScope` excepted). A record that fails its fields after
the hook is the 400 `invalid_record` of any record that fails them (a 404 where the actor cannot get it).

`req.Old` is the record as it is stored, read raw (before any scope), and `req.New` the record the write would leave:

| operation | `Old` | `New` |
| --- | --- | --- |
| get, list | nil | nil |
| create | nil | the new record, as the hook left it |
| update, patch | the live record | the new record: system fields stamped, a patch merged and checked, and left by the hook |
| delete | the live record | nil |
| restore | the record, deleted or not | nil |

The rule is asked once for a write, after the record is found and the new one built, before any scope is tested. The
records are copies: changing them changes nothing. Their values are in the form a client sees, not Go's: an `Int` is a
`json.Number` (never an `int64`), a `Time` and a `Date` are strings, a `Ref` is the id as a string; `created_by` and
`updated_by` are there as for any record. A value of `Old` or `New` goes into a filter as it is (`z0.Lte("amount", req.Old["amount"])`: an amount may not grow). A rule that does not look at them is as it was.

Rules that the scope alone cannot say (pieces of a rule, not a program):

```text
// An invoice that is locked is not changed again, not even to unlock it; locking it is allowed.
if req.Old != nil && req.Old["locked"] == true {
	return z0.Deny(), nil
}

// The lines of a locked invoice are not changed: the rule reads the invoice through the Reader, from the old line and the
// new one (a line may be moved from one invoice to another).
for _, line := range []map[string]any{req.Old, req.New} {
	if line == nil {
		continue
	}
	id, _ := line["invoice_id"].(string)
	inv, ok, err := r.Get("invoice", id)
	if err != nil {
		return z0.Deny(), err
	}
	if ok && inv["locked"] == true {
		return z0.Deny(), nil
	}
}

// An actor writes an amount of up to 100 (the new record must satisfy the scope); anyone reads.
if req.Op == z0.OpGet || req.Op == z0.OpList {
	return z0.Allow(), nil
}
return z0.Allow(z0.Lte("amount", 100)), nil

// A user changes what they created.
return z0.Allow(z0.Eq("created_by", req.Actor)), nil
```

A rule that reads another record in a write conflicts with a concurrent write of that record (the transaction runs again):
that is the invariant holding.

POST /batch and the MCP `run` tool call the same code as the resource paths: a delete a rule refuses is refused in a
batch item (403, and the batch is rolled back) and through MCP as it is on `DELETE`.

## The move and the request id

`Request.Move` is the name of the declared move (`z0.MoveTo`, `z0.MoveAny`) the write is, "" for none: the route `POST /orders/{id}/pay` sets it, and so does a PATCH that makes the same edge, so a Rule that gates `pay` cannot be skipped by `PATCH {"status":"paid"}`. It is set after the Hook, before the Rule, and it is the move the final record makes (a declared MoveTo edge before a MoveAny), as a PATCH of the same body is: a MoveAny route `reopen` whose body ends in `paid`, where `pay` is a declared edge, asks the Rule, the scope check and the outbox about `pay`, never `reopen`. The name of a route is only a check: a MoveTo route needs the record to be in its `From`, a MoveAny route that the write changes the field; a Hook that turns the route's value into another leaves the route judged by that `From` alone, and the move is the one the Hook's record makes. The version is judged after the Rule on every write, a move route too: a stale `If-Match` on a record whose Rule denies the move is a 403, not a 412. The control of a move in a document is asked with the same `Move`, `New` equal to `Old` with the field set to where the move goes and the input fields left out (an absent input is unknown: allow when some value would pass); only a denial, or a scope that leaves the record out, hides the control. A write that is a move and edits another field asks the Rule twice, with `Move` set and then with it empty, and the record must be in both scopes. `Request.ID` is the id of the request (a UUID version 4), the same for every item of a `/batch`, in `Event.RequestID` and the `X-Request-Id` header of the answer: one id from the request to the approval and the outbox event. A move and an action share one namespace by design: Casbin and a Rule name the act by one string (`Enforce(actor, resource, cmp.Or(req.Move, string(req.Op)))`), so a grant for a move called `list` would be the grant of the list. A move may therefore not take the name of any action (`get list create update patch delete restore`), nor `read`, `search`, `batch`, `mcp` or `healthz`; the list is built from the action constants, and a test fails when one is added and not reserved.

## The visitor in a rule

A request with no `Authorization` header is a **visitor** when the app gives `z0.WithAnonymous()` and the resource declares `Public() []z0.Op` (`OpGet`, `OpList`; both
keys, and the other rules of them, are in [auth.md](auth.md) "Anonymous reads"). Such a request has `Request.Anonymous` true, `Request.Actor` `""` and no `Principal`; any other
request has `Anonymous` false, and `Actor == ""` alone is not a visitor (the stdio `mcp` command and an app with no middleware have it too).

The order is **the gate, then the rule**. The gate (in z0, before the router, a body and the store) lets through only a get or a list of a resource that names it in `Public()`; the rule then says
which records. A rule that returns `z0.Allow()` for everyone does not open a resource with no `Public()`, and a resource that declares `Public()` must have a rule (`New` refuses it otherwise).
A rule of such a resource answers for the visitor first, which has no actor to filter by, and for everyone else as before:

```
func (Post) Public() []z0.Op { return []z0.Op{z0.OpGet, z0.OpList} }

func (Post) Policy() z0.Rule {
	return func(_ context.Context, _ z0.Reader, req z0.Request) (z0.Decision, error) {
		switch {
		case req.Anonymous: // a visitor: the published posts
			return z0.Allow(z0.Eq("status", "published")), nil
		case req.Op == z0.OpGet || req.Op == z0.OpList: // published OR mine
			return z0.Allow(z0.Any(z0.Eq("status", "published"), z0.Eq("author", req.Actor))), nil
		}
		return z0.Allow(z0.Eq("author", req.Actor)), nil
	}
}
```

`z0.Any` is how a rule says "published OR mine". A record outside the scope is a 404 for a get, as for any actor, and the list leaves it out. A rule that
reads `PrincipalFrom` must say what a visitor is, which has none: the rule above never asks it of a visitor. `examples/policy/blog_test.go` runs it (a visitor lists
the published post only and gets 404 for a draft, a visitor's write is 401, a bad token is 401, an author lists their own drafts too).
A rule that must not serve a visitor returns `z0.Deny()` for `req.Anonymous`: the answer is 401 with the challenge.

## Scopes

z0 derives the scope names from the schema, so they are typed once: for each resource `<plural>:read`, `:create`, `:update`, `:delete`, `:restore`, and `:<name>` of every declared move (`orders:pay`). `z0.Scopes(schema.All)` lists them (the OpenAPI description of the bearer scheme does too); a module that mints tokens takes its allowed scopes from that list instead of a second typed one.

The check of a token's scopes by z0 is **off by default** (the scope names of an IdP are its own and would refuse every request). The verifier knows whose scope names its tokens carry, so it asks for the check by setting `Principal.CheckScopes` on the `Principal` it returns; an app that wants every token checked sets it in its verifier: `return z0.Principal{Actor: sub, Scopes: scopes, Audience: aud, CheckScopes: true}, nil`. A request with no `Principal` is not checked. It runs **after the Rule, and only when no ask of the Rule denied**: a denial is a `403 forbidden` and its control stays hidden, so the probe never offers a move to a token whose user the Rule refuses; a token that lacks the scope is refused with `403 insufficient_scope` naming the one it lacks, as a Rule's `InsufficientScope` does (and, as there, a record the actor cannot get is a 404, and the control stays in the document so a client can step up). A scope the schema does not derive (`openid`) counts for nothing.

- A write needs the scope of what it is: `create`, `update` (a PUT and a PATCH), `delete`, `restore`, and for a move its name, by the route or by a PATCH that makes the edge. A move and another edit ask the Rule twice, and need the move's scope and `update`.
- **One challenge names every scope.** Every ask of the Rule is made before the token is checked, and a refusal names, once each, the scopes the Rule asked for (ask by ask) and then every built-in scope the token lacks, so one step-up is enough. If that is more than 32, it is a plain `403 forbidden`: a challenge is never cut short. This holds only if your Rule keeps two promises, which z0 cannot check: a non-empty `z0.InsufficientScope` names scopes with which the Rule then accepts the request, and a token with more scopes is never refused where one with fewer was allowed. A `Hook` runs before the Rule: the scopes it asks for come in a challenge of their own.
- Any scope of a resource gives `<plural>:read`, so a token that holds only `orders:pay` can read the order it pays; no second `orders:read` is needed. `<plural>:create` gives the read only of the records its actor created (`created_by`), so a clerk sees their own orders at once and not the others; with any other scope of the resource the read is whole. No scope reads a Secret, which is in no answer.
- `z0.HoldsScope(held, "orders:read")` is true for a holder of `orders:pay`: it answers whether ONE token satisfies ONE required scope, where the implied read counts. Do not use it to compare a key's scopes with the scopes of the token that mints it: a key may carry only scopes its maker holds exactly, or a maker refused the read would mint a key that reads.
- A key's scope narrows what the key may do **only when a Rule reads scopes or the verifier sets `Principal.CheckScopes`**: with neither, a key with only `notes:read` can delete under a Rule that ignores scopes, because z0 carries `Principal.Scopes` and nothing else reads them.

## Conditions as data

A [`z0.Filter`](#the-api) is Go code. A condition is the same tree written as JSON, so that a flow, a grant or a table can hold it as data, check it before it is published and bind it to the values of one run. It is Experimental (`z0.Condition`, `z0.ParseCondition`, `Check`, `Bind`, `z0.Match`, `z0.Decl`, `z0.Env`, `z0.Slot`, `z0.Mode`): the policy engine to come may still change it. There is one evaluator: `Bind` returns an ordinary `z0.Filter`, which the Go check of the memory store and the SQL compiler of PostgreSQL judge exactly as they judge any other filter.

**The grammar.** One node is one object. An atom has the field and exactly one operator: `{"field": "amount", "gt": 500}`, with `eq`, `in` (a list of 1 to 200 values), `gt`, `gte`, `lt`, `lte`. `{"all": [...]}` and `{"any": [...]}` group nodes (never empty). `{"exists": {"resource": "...", "field": "...", "where": [...]}}` asks another resource and is allowed in `ModeScope` only. `field` names the Ref of the related record that holds the id of the record asked; leave it out and the exists joins on nothing, and a condition of `where` may be `{"field": "team_id", "eq": {"ref": "$record.team_id"}}`: the related record's field equals a field of the record asked (`$record` is read in an `eq` inside an `exists` only, both fields declared, not Secret and of one kind; a NULL on either side matches nothing). A caller that binds a condition for a record in hand may declare the slot `record` with the record's values, and `$record.f` is then an ordinary reference. A value is a JSON literal, `{"ref": "$trigger.amount"}` or `{"now": "-72h"}`. A reference names a whole value of a slot (`$trigger.f`, `$actor.f`, `$input.f`, `$request.f`, `$steps.<name>.f`): no deeper path, no arithmetic. `now` is the instant of the run plus a fixed duration of hours, minutes and seconds, and a day, a month or a year is refused, because they are not a fixed length. A decimal is read as a decimal, never a float (`1.0` and `1.00` are one value), an instant as an instant in any zone, a string as its bytes in Unicode NFC.

**What is refused when the document is read.** `ParseCondition` returns a `*z0.ConditionError` with every fault, not the first, each at the JSON Pointer of the member at fault. The refused: a document that is not JSON, a repeated member name, two operators in one node, an unknown member, `not` in any spelling (a condition says what is allowed, never what is not: put the other way in the other branch), an empty group or list, an `in` of over 200 values, a list, an object or `null` as a value, a nesting deeper than 4, more than 64 nodes or 8 `exists`, a document over 256 KiB. There is no function, no arithmetic and no expression language: a computed value is the output of a step of a flow, a `Generated()` field or a Hook, and the condition compares it. The canonical form `json.Marshal` gives (members in a fixed order, no space) parses to the same condition:

```json
{"all":[{"field":"amount","gt":{"ref":"$trigger.amount"}},{"field":"placed","gte":{"now":"-72h"}}]}
```

A bad document and the body that says why (a 400 `invalid_record` carries the same `errors`):

```json
{"errors":[{"field":"/all/0","code":"two_operators","detail":"a condition has one operator, not 2"},{"field":"/all/1/not","code":"not_refused","detail":"there is no not: a condition says what is allowed, never what is not"},{"field":"/all/1","code":"missing_operator","detail":"a condition has one of eq, in, gt, gte, lt, lte, all, any or exists"},{"field":"/all/2/gte/now","code":"calendar_unit","detail":"\"-3d\" has a calendar unit: use hours, minutes and seconds (a day is 24h only on some days)"}]}
```

The codes of a document: `invalid_json`, `too_large`, `too_deep`, `too_many_nodes`, `too_many_exists`, `too_many_members`, `duplicate_key`, `unknown_key`, `two_operators`, `missing_operator`, `missing_field`, `not_refused`, `empty_group`, `empty_list`, `list_too_long`, `wrong_type`, `value_not_scalar`, `bad_reference`, `bad_duration`, `calendar_unit`, `bad_name`, `forbidden_character`.

**Check, at publish.** `c.Check(decl, mode)` says whether the condition can ever be judged. `Decl` maps a slot name (`"trigger"`, `"actor"`, `"input"`, `"request"`, `"steps.<name>"`; `z0.SubjectSlot` for the record the atoms test, `z0.ExistsSlot(resource)` for what an `exists` asks) to its `[]z0.FieldInfo`. Checked: every field and reference is declared (`unknown_path`), a reference has the kind of the field it is compared with (but `$actor.id`, a string, may be compared with a reference field) and the operator suits that kind (`kind_mismatch`: `in` only on an id, a reference, an enum, `created_by` or `updated_by`; `gt`, `gte`, `lt`, `lte` only on an integer, an instant, a date or a decimal), a literal fits (`scale_exceeded`: a decimal literal of more fraction digits than the field's scale), a Secret field is neither tested nor referenced (`secret_field`), and in `ModeFlow` there is no `exists` (`exists_in_flow`: a flow judges the record in hand and never reads the store).

**Bind, at run.** `c.Bind(env)` reads every reference from `env.Slots` and every `now` as `env.At` plus its offset, and returns a `z0.Filter` of constants. `At` is the one instant of the request or of the transaction; a transaction that the database runs again keeps it, so a window `placed > now-72h AND placed <= now` has one edge. Bind it again for every judgement, in the transaction that judges: a bound filter is never kept. It refuses with a `*z0.ConditionError`, an error of the run that must stop and go to a person and never a filter that is false: an undeclared path (`unknown_path`), a step that did not run, skipped, disabled or failed and continued (`step_not_run`: `Slot.Skipped` or the slot absent), a value of another kind than the field's, checked again on the value found because a release may have changed a type (`kind_mismatch`), a Secret as the field or the reference, read from the declaration given now (`secret_field`), an `exists` in `ModeFlow`, an object or a list as a value (`value_not_scalar`: a value is never read as a condition), a decimal literal with more fraction digits than the scale (`scale_exceeded`, never rounded; a value read from a reference is compared as the number it is). A NULL from a step that ran binds a condition that no record satisfies, and a NULL in an `in` list matches nothing, never the zero value of Go.

What the caller must fill, which is the contract of `Env` and not this page's code: the trigger record read again through the Rule as the principal that runs, `$actor` with the principal's readable fields only, `$steps` with outputs that passed the Rule, `$input` from whoever started the run.

**Match.** `z0.Match(schema, filter, record)` judges one record of a schema with the Go check the memory store runs, so a bound filter can be tried on a record in hand (a flow's trigger) with no second evaluator. The record is in the Record form, as a store holds it: a string for text, a decimal, an instant, a date, an id and an enum, a `json.Number` for an Int, a bool. A value of another shape (a `float64`, an `int`, a `time.Time`, a list) is an error that names the field, never a panic. A filter holding `Exists` is refused: it needs a transaction. For a grant, `{"field": "region", "eq": {"ref": "$actor.region"}}` bound in `ModeScope` for an actor of region x is returned by a Rule as `z0.Allow(filter)`: only the orders of region x are listed or read, on both stores.

## An example

A document belongs to a team, a member puts a user in a team, and a user acts on the documents of their teams. The rule of
`Doc` reads the members through the Reader. Only `"admin"` changes teams and members (an actor id is whatever your middleware
says it is).

```go
// Package policy declares documents that belong to teams: a user reads and writes the documents of the teams they are a member of.
package policy

import (
	"context"
	"errors"
	"strings"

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
func (Doc) Fields() []z0.Field {
	return []z0.Field{z0.String("title").MaxLen(200), z0.String("author").MaxLen(100).Optional()}
}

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

// Hook fills the author of a new doc from the actor and refuses a blank title (422). It runs before the rule, which sees the record
// it leaves. A field a hook fills is Optional: the body is checked before the hook runs.
func (Doc) Hook() z0.Hook {
	return func(_ context.Context, req z0.Request, rec map[string]any) error {
		if req.Op == z0.OpCreate {
			rec["author"] = req.Actor
		}
		if title, _ := rec["title"].(string); strings.TrimSpace(title) == "" {
			return errors.New("the title is blank")
		}
		return nil
	}
}

// Note is its owner's, or everyone's once it is shared: a scope that is an OR, which an AND of filters cannot say.
type Note struct{ z0.Schema }

// Fields lists the fields of a note.
func (Note) Fields() []z0.Field {
	return []z0.Field{z0.String("title").MaxLen(200), z0.String("owner").MaxLen(100).Filter(), z0.Bool("shared").Default(false).Filter()}
}

// Policy is the rule of Note: the actor reads and writes the notes they own and the ones shared with everyone.
func (Note) Policy() z0.Rule {
	return func(_ context.Context, _ z0.Reader, req z0.Request) (z0.Decision, error) {
		if req.Actor == "" {
			return z0.Deny(), nil
		}
		return z0.Allow(z0.Any(z0.Eq("owner", req.Actor), z0.Eq("shared", true))), nil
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
the hook set the author: true
alice creates a doc with a blank title: 422
alice lists her notes: 2
bob lists the shared one only: 1
```

Bob's `GET /docs/<alice's doc>` answers 404, the answer for an id that does not exist; his `PUT` and `DELETE` of it do too. A `Note` is its owner's or everyone's once `shared`: an `Any` of two filters, which an AND cannot say.

## Own, shared or covered by a grant

"A user sees their own documents, the public ones and the ones a grant names" is one scope (the rule below is the one the tests of the library run, as a `Folder` with a `Share`):

```
func (Doc) Policy() z0.Rule {
	return func(_ context.Context, _ z0.Reader, req z0.Request) (z0.Decision, error) {
		if req.Actor == "" {
			return z0.Deny(), nil
		}
		return z0.Allow(z0.Any(
			z0.Eq("owner", req.Actor),
			z0.Eq("public", true),
			z0.Exists("grant", "doc_id", z0.Eq("grantee", req.Actor)),
		)), nil
	}
}
```

A `Grant` that has the edge `To("doc", Doc{})` is a resource of your own; its rows are the data of the grants. In a list and a get
the scope is one SQL statement, `(owner = $1 OR public = $2 OR EXISTS (SELECT 1 FROM grants e1 WHERE e1.doc_id = docs.id AND
e1.deleted_at IS NULL AND e1.grantee = $3))`. It has no limit of 200 records (the `Reader` and `In` have), and it holds no id: the
cursor of a page binds the shape of the scope, so a grant given to one reader never breaks the cursor of another.

- **Soft delete.** An `Exists` counts live records only: a deleted `Grant` grants nothing, a restored one grants again.
- **A write.** The scope of a create, an update and a patch is tested on the new record, and one of a get, an update, a patch and a delete on the
  stored one (Old). Without an `Exists` that is a comparison in Go with no read; each `Exists` of the tree costs one read of the
  transaction (`List` of one record, indexed by the Ref), in the order of the tree and stopping at the first condition that
  decides it, so keep the `Exists` of a write rule few and put the cheap conditions first. The same holds for the controls of a
  document: the probe asks the rule for each record of the page and each write control it would draw, so a page of 200 records with 4
  controls and a write scope of 8 `Exists` is up to 6,400 reads in one GET (a page of 50 with 3 controls and one `Exists`, 150). The
  memo of a probe shares only equal reads, and the reads of an `Exists` are of other records each time. Keep the write scope of a
  resource that is drawn in lists to one `Exists`, or answer the question with one `List` of the actor's grants (limit 200) in the
  rule and an `In` of the result. There is no memo in a write: an item of
  `/batch` sees the grants the item before it wrote.
- **Raw.** The records of `resource` are read as the `Reader` reads them: its own `Rule` does not apply, so a `Grant` the actor may not
  list still counts, and a `Grant` whose rule hides it is not a hole.
- **Refused scope.** A resource that is not in the app, a field that is not a `Ref` to this resource, a field that is Secret, a tree
  beyond the bound: the request is refused (403) and the error is logged once.
- **Cost.** Index the `Ref` (`Filter()` on the edge's field gives the index `(doc_id, created_at, id)`) and the fields the filters name (the
  index `(grantee, created_at, id)`). On 100,000 documents and 100,000 grants (1,000 grantees), a reader's first page of 51 ran in 0.3 ms: the planner reads
  the grantee's grants into a hash and scans the documents in order. An `Any` cannot use the index of one of its branches for the order, so a
  reader who sees almost nothing scans the whole table before it can say so: 8 ms at 100,000 rows, linear in the table.

## Separation of duties: the writers of a record

A resource whose schema has `Writers() bool` returning true keeps the distinct writers (`z0.Author{Actor, Via}`) that created or changed the record, or a part of it
(an edge with `Part()`: the lines of an order, the options of a line), and a rule reads them as `req.Writers` on an update, a patch, a delete and a restore (nil on a
create, a get and a list; the hook gets it too). When an AI agent acts for a person, the write is recorded as `{Actor: person, Via: agent}`, apart from the
person's own writes (`{Actor: person}`): the person is responsible and the agent is the instrument.

**The default, strict.** An AI write counts as the write of the person it acts for. With the ceiling on, the approver is none of the writers: the person who had an agent
write is a writer, and another person approves. The agent that wrote is a writer too, and so is the agent the approver acts through:

```text
func (Order) Writers() bool { return true }

func (Order) Policy() z0.Rule {
	return func(ctx context.Context, r z0.Reader, req z0.Request) (z0.Decision, error) {
		if req.Op != z0.OpPatch || req.New["status"] != "approved" || req.Old["status"] == "approved" {
			return z0.Allow(), nil
		}
		me := []string{req.Actor} // the approver, and the agent they act through
		if p, ok := z0.PrincipalFrom(ctx); ok {
			if p.Via != "" {
				me = append(me, p.Via)
			}
		}
		wrote := func(w z0.Author) bool { return slices.Contains(me, w.Actor) || (w.Via != "" && slices.Contains(me, w.Via)) }
		if slices.ContainsFunc(req.Writers, wrote) {
			return z0.Deny(), nil // 403
		}
		return z0.Allow(), nil
	}
}
```

`TestTheStrictRuleOfTheExample` runs it: Ana's agent drafts and submits, and Ana is refused, the agent is refused, Carol approves; Carol creates, Ana's
agent edits a line, Carol submits, Ana is refused and Dan approves. `TestTheApproversOwnAgentIsCountedByTheExample` runs the agent of the approver.

**A relaxation a rule may pick: solo.** A company that does not want an agent's draft to block the person who instructed it can exempt that person, but only when EVERY writer of the record is
an agent of that person. Were the exemption per write, an edit routed through one's own agent would pass (Carol creates, Ana's agent raises the amount, Carol submits, Ana
approves). The approver must be a person, not one acting through an agent. Replace the last lines of the rule above by:

```text
		// solo: the approver is a person and every write was made by an agent of theirs
		solo := len(me) == 1 &&
			!slices.ContainsFunc(req.Writers, func(w z0.Author) bool { return w.Actor != req.Actor || w.Via == "" })
		if slices.ContainsFunc(req.Writers, wrote) && !solo {
			return z0.Deny(), nil // 403
		}
		return z0.Allow(), nil
```

`TestTheOversightRuleOfTheExample` runs its cases: Ana's agent drafts and submits, Ana approves: accepted. Carol creates, Ana's agent
edits a line, Carol submits, Ana approves: refused. Ana edits herself: refused. Ana's agent drafts, Carol submits, Ana approves: refused. Dan's agent creates, Ana's agent
adds a line, Dan's agent submits, Ana approves: refused (every write is an agent's, but not all of Ana's). `TestAnApproverActingThroughAnAgentIsNotExempt`: Ana through her agent is refused even on her agent's own draft.
The switch off is another rule: a company of one person that lets a writer approve returns `z0.Allow()` for the approval, and the set is still kept.

An app with a Go `Policy` writes the four-eyes rule itself, as above; a policy engine's writers cell would fire the deny row on an empty set (a create, a get, a list), so the rule is the app's.

z0 takes the `Via` from `Principal.Via` (a string) and records no other fact of a principal; the kind is not stored. The rule reads `req.Via` and `req.Kind`
(`PrincipalFrom(ctx)` as above reads the scopes and claims too); nothing here makes only a person approve, since z0 cannot tell a person from an AI that holds
the person's token ([auth.md](auth.md) "Who is calling"). An anonymous write (no actor) adds nobody. The set is the record of who wrote, not a promise that the
approval is bound to the lines: that is the version (`Part()`, [relations.md](relations.md#a-part-of-a-whole)), which an approval carries as its If-Match.

**Records written before the resource kept writers.** The set holds the writers from the moment the resource opted in (or a `Part()` edge
was added): an older row has NULL, the empty set, so a rule like the one above lets its creator and editors approve it. A rule that needs the whole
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

## A write only through another write

A Hook of a create, an update or a patch may write other records through `z0.WriterFrom(ctx)` ([schema.md](schema.md#hooks)). Each such write
asks its own Rule, as the actor of the write that asked for it, and the Rule sees that write as `req.Outer`: a `*z0.Request`, nil for a client's
write, else the outer request as its own Rule saw it (`Resource`, `Op`, `Move`, `Old`, `New`, and its own `Outer` up the chain, copies a Rule may
change without effect).
A ledger line may then be read by anyone the rest of the policy lets in, and written only through a submit: a direct `POST`, `PUT`,
`PATCH` or `DELETE` of `/ledger_lines` is refused:

```text
func (LedgerLine) Policy() z0.Rule {
	return func(_ context.Context, _ z0.Reader, req z0.Request) (z0.Decision, error) {
		if req.Op == z0.OpGet || req.Op == z0.OpList {
			return z0.Allow(), nil
		}
		if req.Outer != nil && req.Outer.Resource == "invoice" && req.Outer.Move == "submit" {
			return z0.Allow(), nil
		}
		return z0.Deny(), nil // 403: a write by a client, or by the hook of any other write
	}
}
```

The outer write was stored before its inner writes run, so the Rule can read it with its `Reader`. The actor needs the right to each
resource the hook writes: a person who may submit an invoice and may not write the ledger gets the 403 of the line, and the submit
writes nothing. A write of the hook is judged as a write of its own: it is not the move of the outer (`req.Move` is empty unless it is
itself a move).

## What a rule sees of the request

A table of `contrib/policy` can name these sources of a request, besides `action`, `anonymous`, `kind`, `at` and `writers`:

- `$request.internal`: true for a request made through the `api` of a `Handler`, the engine's own bookkeeping ([outbox.md](outbox.md) "The engine's own writes"), false for any other, never NULL. A row on it (`"internal": {"eq": true}`) lets a module write a resource that is closed to clients, but it opens the resource to every handler: name one with `$request.handler`.
- `$request.handler`: the Name of the handler whose `api` made the request, the empty string for any other request, never NULL (so a deny row on one handler does not refuse a person, and the lock-out check does not count it). A record field compared with it meets "" for a request through no handler. It takes `eq` and `in` of constants, like `$actor.id`. The shipped `z0/flow-approval` (version 3) has a row `engine` (`internal` true, `handler` `flow`, the actions `get`, `list`, `create`, `update` and `patch`: it deletes and restores nothing) in its tables for `flow_run`, `flow_step` and `flow_task`, so the bookkeeping of the flow engine is not buried by closed by default; a client, another handler and the effect of a flow `call` (sent without the mark) are not let in by it. The check never tries an internal request that is a visitor, a person or an agent, since none comes through a handler's `api`.

- `$request.token`: the kind of the token the request carries, one of `session`, `access`, `key`, `oauth`, `delegation` or `run` (`policy.TokenKinds`); NULL when there is no token, or the issuer set a kind outside the list (so a row that tests it fails closed). The kind is what z0's identity sets on its own tokens, or what a verifier sets on purpose; contrib/oidc never copies a `token_kind` claim from an outside issuer, so an outside token reads NULL (and a deny row on this column refuses it).
- `$request.scopes`: the scopes of the token, a set. A token with no scopes has the known empty set; no token has NULL. The set takes `has` and `lacks` of ONE literal scope (any other op is refused, and `has` and `lacks` on any other column too); a scope must be one the catalogue knows: those of the operations of the schemas, and the ones a module declares with `policy.WithScopes` (for example `settings:reveal`). An unknown scope name is refused when the version is saved.
- `$actor.id`: the id of the actor, NULL with no actor (then folded). It takes `eq` and `in` of a list of 1 to 200 constant ids, judged once, not `ne` or `not_in`.
- `$actor.via`: the ids an actor acts through, a set (`has` and `lacks`). A person acting for themselves has the empty set, a person acting through an agent has the agent's id; with no actor it is NULL.
- `$actor.present`: true when the request has an actor, false when it has none, never NULL; test it for "not signed in" (`$request.anonymous` says "a visitor").
- `$actor.direct`: true when the actor acts for themselves (the chain of agents is empty), false when an agent acts for them; NULL only when there is no actor, so a row on it with no actor is folded like the other sources (an allow row is not kept, a deny row fires). Test it where a person must act in person: `{"$actor.direct": {"eq": true}}` beside `kind eq person`, because the kind is the token's and a person who acts through an agent keeps it.

The kind of the caller is never NULL: a request with no kind reads as `unknown`. A row that allows `unknown`, or `ne system`, therefore also admits a caller with no sign-in, the anonymous visitor included; add a cell on `$request.anonymous` or `$actor.present` when a row is for the signed-in. Every one of these cells is judged once in Go, never in SQL. `Document.EvalWith` and `Compiled.DecideWith` take a `policy.Credential` (`CredentialFrom(ctx)` reads the one of a request): the token's kind and scopes, which a `z0.Request` does not carry.

### The record in an exists

An `exists` column named `resource` alone (not `resource.ref`) joins on nothing: its conditions say which related records count, and a condition may compare with a field of the record asked, `{"field": "team_id", "eq": {"ref": "$record.team_id"}}`, so "a member of the team of this record" is a row of data: `member: {"exists": [{"field": "team_id", "eq": {"ref": "$record.team_id"}}, {"field": "user", "eq": {"ref": "$actor.id"}}, {"field": "active", "eq": true}]}`. The reference is the value of a comparison (`eq`, `gt`, `gte`, `lt`, `lte`), the related field on the left, in the `where` of the outermost `exists` and nothing else (not an `exists` inside another, which would name the enclosing related record, not an `any`, not an `in`, a cell of another column or a deny row, which reads no data), the field exists on the resource and is of the kind of the related field, and a Secret field is refused. An order needs an int, a decimal, a time or a date on both sides, so an order on a string is refused: `{"field": "approval_limit", "gte": {"ref": "$record.amount"}}` is "a seat whose limit covers this amount". Two decimals are compared as the numbers they are, whatever the scale of each column. A NULL on either side matches nothing: a record with no team is read by nobody, a membership with no team grants nothing, and a seat with no limit approves nothing. A list and a get run it as one correlated `EXISTS` in the statement of the scope, so a record the rule refuses can be neither counted, filtered nor ordered. A create judges the new record; an update, a patch and a named move judge the new record and the stored one (a patch is the stored record merged with the patch); a delete and a restore the stored one; each item of a `/batch` is judged on what the items before it wrote, in the same transaction, which is also where the related records are read. The reference counts as one condition in the bounds. An `exists` column `resource.ref` joins on the id of the record as before.

`{"ref": "$actor.id"}` is also the value of `eq` or `in` against a reference field, `id` included (`record.id eq $actor.id`: the record the actor is). An actor id that is a UUID is compared in lower case, as a reference is stored. One that is not a UUID names no record: it is bound as the nil UUID, which no record holds, so an allow row matches nothing and a deny row still fires on a NULL reference. A client may choose the id of a create, so `record.id eq $actor.id` names the actor's record only where create of that resource is the provisioner's, or its create row says `id eq $actor.id`.

The check (`check`) does not report a possible self grant through an `exists` with an ordered comparison: its answer is opaque to the search.

## Templates

The policy engine of `contrib/policy` ships its common tables as data, not code: JSON files under `contrib/policy/templates`, each with parameters (`resources`, `resource`, `actions`, `field`, `relation`; a list is a set, at most 32 resources and 16 actions) and defaults. The table templates are `z0/closed`, `z0/owner-only`, `z0/public-read`, `z0/team`, `z0/settings-approval`, `z0/keys`, `z0/clients`, `z0/consent` and `z0/flow-approval`; the meta rows are `z0/person-only` (a person decides every change), `z0/four-eyes` (a change that widens or touches the meta rows needs two persons, none its writer: it takes three persons present to pass the lock-out test) and `z0/policy-admin` (only a person approves; an agent may draft, check and activate). A table whose resource is a list of resources is copied once per resource and its key is `<key>-<resource>`.

`policy.Expand` turns a list of `policy.Provenance` (name, version, parameters) into a document: pure, the same bytes for the same provenance in any order, the defaults filled in, a document `ParseDocument` reads (two provenances that make one key are refused), exactly one template of meta rows. The document keeps the provenance in its `templates` member, and the tables it expanded to are the truth: a person may edit a row, and `policy.TemplateDrift` lists where the tables differ from the templates (`/tables/<key>/rows/<row>: edited`, `removed` or `added`, `/tables/<key>: edited` or `removed`, `/meta: edited`; words and tables of the document's own are no drift). Drift informs, it never refuses. A shipped version is kept for good: a template that changes gets a new version, the old file moves to `contrib/policy/templates/previous` and its digest stays in `digests.json`, so a document stored by an earlier release (a version in force, a draft, a rollback candidate) still parses and runs; only a NEW save or seed of it is refused, and the message names the version this release ships. A change of words alone (a `title` or a `description`) keeps the version and the digest, which is taken over everything else; any other change is a new version. An upgrade is safe: a document stored by an earlier release keeps reading. A draft saved before the upgrade that names an older version can no longer be checked or activated (both answer 422 naming the current version: write it again at the current one); a version past draft activates. A downgrade is not safe once a document that names a newer template version is stored: the older binary does not ship that version, every resource is closed, and the way back is `policy force-activate` of an older document. A version is refused when it is saved if its provenance names a template or version this release does not ship or ships only as an older version, a parameter the template does not have, lacks a required one or gives one of the wrong type, or names two templates of meta rows.

`z0/public-read` lets every caller, a visitor or a signed-in one of any kind, get and list every record (the resource must also let a visitor read, `Public()`); with `z0/owner-only` the allows add up, so a signed-in caller reads every record and changes only their own, and a deny row of any table still wins.

A template says only what a row of a table can say. `z0/flow-approval` and `z0/settings-approval` want a person who acts for themselves: the token is of kind `person` and the request's chain is empty (`$actor.direct` is true), so a person acting through an agent, an agent, a service and a request with no actor are each refused where a person is wanted (`z0/flow-approval` keeps this to the activation of a high-impact flow, `z0/settings-approval` to confirm and reject, with two deny rows that beat any allow row another table adds where a table judges the move: a kind other than `person`, and `$actor.direct` not true, a NULL included, so a row that gives a service what a person has is not a way round it). Where each guarantee lives: the table rows judge a resource of your own whose moves are named `confirm` and `reject`, `Document.Eval` (the check) and a flow run's step; for the resource of `contrib/settings` the engine judges `settings.confirm` and `settings.reject` by the meta rows AND by the deny rows of the tables (see "The decision moves of other modules" below), so what keeps them to persons there is both the two deny rows and `person_only` of the meta rows (the shipped meta templates list both moves): an operator who edits the meta rows so that `person_only` no longer lists the two moves still has the deny rows refuse an agent, and the proposer of the current proposal, an agent included, may always withdraw it (the floor's alone, no deny row). A kind row is not a proof of sign-in (see "What a rule sees of the request"); every row of the shipped templates that tests `$request.kind` names `person` (or `person, agent`), so a visitor and a request with no sign-in never match it.

`z0/team` lets the active members of the team a record names act on it: parameters `resource`, `members` (the resource of the memberships), `team_field` (the field that names the team on the record and on the membership, default `team_id`), `person_field` (default `person`), `active_field` (default `active`) and `actions` (default `get, list, create, update, patch`); with `managers: true` a member whose `role_field` (default `role`) is `manager` also does `manager_actions` (default `delete, restore`). A signed-in request is required, a record or a membership with no team matches nothing, and a person acting through an agent is let in as the person the token names. The row is the `member` exists of "The record in an exists".

- **The trial row.** `z0/owner-only` with `dev_no_login: true` adds the row `trial`, the open door of a trial on one machine: it admits a request with NO actor (`$actor.present` false), that is no visitor (`$request.anonymous` false) and not the system. Default false, no row. An app with no login whose rows admit such a request listens only on loopback; elsewhere it refuses to start unless `Z0_ALLOW_NO_SIGN_IN=1` says so (the start check of "Closed by default" asks the rows, not the parameter).
- **The reveal row.** `z0/settings-approval` has a second table, `settings-reveal`, with a deny row `hide`: a record whose `redacted` is true is refused to a request whose token lacks the scope `settings:reveal` (a request with no token included). The app declares the scopes the rows test with `policy.WithScopes("settings:read", "settings:update", "settings:reveal")`; a catalogue without one refuses the version when it is saved. The column `redacted` is kept by the module (never by a client): the declaration of the key as of the last write of the row, true for a key that is Redacted or not declared.
- **The keys rows.** `z0/keys` lets a person mint a key with an `access` token, and (parameter `agents: true`, default false) an agent too, for a source whose agents are not keys (with `contrib/identity` an agent is a key and a key never mints, so that row takes no effect there); a session, a key or a service never mints, and a key declared for a person (`declared`) is refused to all. The mint of `contrib/identity` asks these rows itself, by a dry run of a create of `api_keys` with the caller's own credentials, so the rows see the caller's kind, token and agent chain; a key never makes a key, a caller reached through an agent never mints, a caller that is not a person mints only a key of its own kind, whatever the rows say (the code refuses it), and the members of a key the verifier reads cannot be changed by a row (a Hook refuses it). The owner of a key renames or deletes it (rows `own-rename` and `own-delete`, which need the scope `identity:keys`); a key is created only at `POST /keys`, never at `POST /api_keys`. The module's `Population` feeds the lock-out check with its live users (persons) and keys (agents and services).
- **The clients rows.** `z0/clients` (resource `oauth_client`) lets a person or an agent register a client whose ceiling is `agent` or `service` (the module makes the owner the requester and the client id at random), get and list their own, change the ones that are neither trusted nor of a person ceiling (the rows `own-change`, with the list of fields a client may change: the name, the scopes, the ceiling, the authentication method, `pkce_required` and `trusted`; the redirect addresses and the secret are not in the catalogue of a policy, a JSON field and a Secret one, so no row names them: a person who needs other addresses registers a new client), and delete their own. `trusted`, `pkce_required` false and the `person` ceiling are never written through the API: the Hook of the resource refuses them with the field code `operator_only`, for every kind, whatever a row says, and the operator sets them with `z0identity client add` and `z0identity client set` (the database access they already hold), which record `operator` in the fields `*_set_by_kind`. So these three values have no row and no who, and the owner of such a client cannot change its redirect addresses.
- **The consent rows.** `z0/consent` (resource `oauth_grant`) is the question the provider asks before it shows the consent page, and before a trusted client skips it: asked with `z0.Allowed`: a create of `oauth_grants` by the actor of the browser session, with the kind of that session lowered to the client's ceiling. A client whose ceiling is `service` is asked as a service, and no shipped row allows that kind, so it stays closed (an operator who wants service-kind consent writes the row). A person consents for themselves and an agent for itself; a service, the system, a request with no sign-in and a consent for another user are refused, and no row changes a grant (the provider writes it). At version 2 a person also lists, reads and ends the grants they gave and ends their own browser sessions (`person-reads-own` for `get` and `list`, `person-ends-own` for `delete`: the connected applications of docs/identity.md; a session is asked as a delete of a record with no client); an agent, a service and a request with no sign-in have no such row, and a document that names version 1 has none either. What a token of the grant may be is the lower of the client's ceiling and the session's kind, taken by the provider at every issue, so a row cannot widen it.
- **The admins.** The three templates of meta rows take `admins`, the ids of the principals that may draft, check, approve and activate a change of the policy: they are the `who` of the meta rows. An id that is not in the list is refused, even a person who signs in. Adding an admin is an ordinary change, judged by the meta rows in force. `admins` empty is refused when the document is made, unless the author writes `anyone: true`, an explicit widening (every person who signs in may rewrite the policy, only for a trial) that drops `who`. The lock-out check counts the admins, never every person present: `z0/four-eyes` with fewer admins than its need (three: two confirm and one writes) is refused at the seed and at every activation.

A new app gets its first policy from a file, not from Go. `z0 init` writes `policy/seed.json`: the expansion of `z0/owner-only` for the generated resource and one template of meta rows (`-meta person-only`, the default, `four-eyes` or `policy-admin`). It requires the owner (`-owner ID` or `Z0_OWNER`; exit 2 and nothing written without one) and writes it as the only admin (`-owner` repeated names more; `four-eyes` needs three, else exit 2): `-anyone` writes the explicit widening instead. The first start logs who may change the policy and says to add admins through a change approved by one of them. The first start puts it in force, only while the head and the trail are empty; after that the policy changes through the API like any version. With no seed and no version in force every resource is closed, and the start warning names the absolute path where the seed belongs: put one there and restart (`policy force-activate` cannot help, no version exists yet).

`z0 policy expand FILE` (or `-` for standard input) is offline: it reads the `templates` member of FILE (a spec such as `{"templates":[{"name":"z0/public-read","version":1,"parameters":{"resources":["invoice"]}},{"name":"z0/person-only","version":2}]}`, or a whole document) and prints the document those templates make, the bytes of `policy.Expand`. To import it, send it as the `document` of `POST /policy_versions`: an import is an ordinary draft, judged like any draft, and never activated. A trial with no sign-in is the parameter `dev_no_login` of `z0/owner-only` (above).

## Another engine

The rule is the seam: it may call any engine that runs in your process and turn its answer into `Allow(filters...)` or
`Deny()`. `contrib/casbin` (a module of its own, so that z0 does not depend on Casbin) does it for a Casbin enforcer. An
engine that decides one record at a time cannot filter a list; it must give filters, or the rule must ask it for the
attributes (the teams of the actor) and build them.

Who belongs to which team, and who manages it, is data of your app and not a role of z0: [who-is-who.md](who-is-who.md) shows it with `examples/memberships`.

## What stays code and why

A policy kept as data (contrib/policy) leaves no rule of who may do what in Go. What remains is mechanism, each part with the reason it cannot be a row:

- **The meta rows' floor**: a principal of kind `unknown` or `system` decides no move. A document cannot lift a floor it is judged by (a change would then authorise itself).
- **The lock-out test**: before a version is put in force the code counts who could still change it; a document nobody present could change is refused. It runs at the check too, reading only the document, the version in force, the catalogue and the population (what a later change written by each present principal in turn would leave, through their `Via` chain: an agent that acts for Ana is Ana), and again in the transaction of the activation, so it is code. The count reads the deny rows of the decision moves of other modules too: a document whose meta rows let some principal present confirm a setting but whose enforced deny rows refuse every one of them (the two questions the engine asks of a confirm: no deny row of the move fires, and the table shows the principal the record, so a deny row on `read` that fires for the principal, or a table none of whose allow rows of `read` can match the principal (each has a cell on the action, the kind, the actor, its chain or the token's kind that its request makes false), locks the confirmers out too, for every kind of token; judged by what the principal alone says of itself, its kind and its chain, and by the kind of its token when the row holds for every kind and for none, since a token's kind has a finite domain and a NULL denies; a row that needs the scopes, the instant or a record is not counted, the move is judged with it) is a `lock_out` at `/tables`, and a version that drops the row is the way back (`settings_force` outside the API). The seed counts it too: a seed whose deny rows refuse every principal present that its meta rows let confirm a setting is refused. A document that can be completed but that one more writer could lock out is a `may_lock_out` finding: it blocks the activation until it is acknowledged (next point). The meta rows say who may decide; the code only counts.
- **Fail closed**: a resource with no rule is closed (403 over every road); a rule that returns an error, or panics, refuses; a head that cannot be read refuses. The reason is that a missing or broken rule must never read as permission. The assembly gives every resource with no rule and no source the closed rule before the app serves, so no public way of building an app (`z0.New`, `z0.Run`, with or without `WithRules`, `WithPublic`, the memory store, the batch, MCP and the named moves) reaches a resource with no rule. The engine's own `Policy == nil` still means "no restriction", for its internal fixtures only: no public road reaches it (TestNoPublicRoadReachesAResourceWithNoRule), and the closed rule is what the assembly puts there.
- **Attenuation of a key**: a key's scopes and audiences stay within its minter's at the mint, its kind is never above its minter's and never `person` or `system`, a minter reached through an agent never mints (the chain is not recorded on the key), and a key never makes a key. The rows say who may mint (`z0/keys`); the code only limits what a row can grant, because a row that could widen a key beyond its maker would make the mint a way round every other row.
- **The scope check of a settings write**: the Hook of the settings resource refuses a write whose token lacks the write scope of the key (and `settings:reveal` for a Redacted key) with the same 403 for every key. It is a mechanism like the token checks of the transport: the scopes are what the token carries, and the answer must not tell which keys are Redacted, which a row would.
- **Nothing confirms with no engine**: the Hook of the settings resource refuses a confirm and a reject of a proposal unless the policy engine judges the moves of the resource (the answer `governed` of `z0.HighImpactIn`, which only a `WithHighImpact` source gives, and contrib/policy is the one that does), so an app's own rules that admit everyone cannot make a high-impact change confirmable by its proposer or by an agent. One source rules the app: `WithRules` or `WithHighImpact` given twice is a setup error (exit 2), so an app's own rules cannot replace the engine's and keep its answer. With no engine a proposal is made and stays a proposal (a first proposal may still be deleted). Fail closed: the code decides nothing about who, only that no judge means no confirm.
- **The confidentiality of a Redacted setting**: the settings resource has a `ReadGuard` (docs/schema.md) asked of every get and list after the rules (a policy's rows or an app's own source) allowed it: a reader without `settings:reveal` reads only the keys the release declares now and does not mark Redacted, never by the copy stamped in a row, so a row an older release stamped open, an undeclared key and a policy whose tables lack the reveal row still hide the value, over REST, the batch, MCP and expansions. It narrows and allows nothing: who may read is the rows. A guarantee about a field, so a row cannot lift it.
- **The head and the order of an activation**: the head is read in each request's own transaction and an activation writes the status, the trail row and the head in one transaction, in that order; a table cannot say this about itself. The activation does not run the whole check again when the report shows it need not: the report stores the digests of its inputs (the document, the version in force with the head of the trail, the catalogue, the principals present, the budget of the search, and the build of the checker: another release, another Go toolchain, another `golang.org/x/text`, or a build that cannot say what it is, runs the whole check), and when every one is the same now the stored verdict stands (the lock-out is still counted with the live population); any difference runs the whole check and refuses as before, and a report with no `population` digest (made by an earlier release) fails closed: the activation refuses until the version is checked again.
- **The high-impact keys of the settings.** The document has the member `high_impact`: a list of setting keys (at most 200, each 1 to 165 characters, no `@`, no repeat, the catalogue of the app names the keys it accepts with `policy.WithSettingKeys`). A change to one of those keys is a proposal that a person confirms, wherever the key is declared. The list only ADDS to the `HighImpact` flag of the Go declaration: a document that omits a key the declaration makes high impact leaves it high impact, so the document can never lower what the code says. A version that takes a key off the list is a change that widens (the check cannot show it to be a narrowing), unless the same version also changes the meta rows: it is then judged as a meta change; a version that adds a key narrows. With no version in force every key reads as high impact.
- **The decision moves of other modules**: `settings.confirm` and `settings.reject`, and the moves of the flow module (`flow.publish`, `flow.activate`, `flow.retire`, `flow.discard`, `flow.adopt`, `flow.renew` of a `flow_version`, `flow.resolve` of a `flow_task`; the class of each is what it does, see docs/flow.md; a renew narrows because the module never widens a renewal, and it extends only the time of an authority the same actor already holds by that actor's fresh request), are judged by the same evaluation as an activation, on the meta rows in force, AND by the enforced deny rows of the tables of the version in force: a deny row that fires on the move (its action is the move's, whatever the route; the edits the hook makes with it are asked as the move) refuses it, so the two deny rows of `z0/settings-approval` (no caller who is not a person acting for themselves confirms) are live whether or not `person_only` lists the move. A deny row only narrows: no allow row of a table ever allows a move the meta rows do not, and a missing row of the move's action refuses nothing. The proposer's withdrawal is the floor's alone, no deny row either. A deny row on a NULL source denies (`null_denies`), an audit row only logs (on a decision move too: `policy: audit rows would deny`, with the keys of the rows, as for any other request). The table also decides whether the caller can read the record (otherwise the 404 of an absent id; a resource no table names is closed): the code only names the resource whose moves they are and reads who proposed the pending change from its record; whether a person, an agent, who is apart from whom is the rows' and never the settings module's (a pending change of a setting is judged as a change that widens; a stored `settings.confirm.separate_person` ON (or a value that is not a boolean) still ADDS the `apart` to the meta rows' (it can only restrict, never loosen; the module no longer declares the key, so only a row of an earlier release holds it: set `apart` in the meta rows and the row can go); a class that asks two confirmers refuses the confirm until a pending change stores several). An app that holds the settings resource and the engine starts only when the version in force has the reveal row (see "Templates"; `z0/settings-approval` has it): with none, the settings stay closed and the start says which row to add. The Go reads of the module still apply under the engine: a get and a list of the settings must pass both the rows and the module's own filter, which reads the declaration of the running release, so a row whose stamped `redacted` is stale (written by an earlier release) is hidden from a token without `settings:reveal` all the same. The user and the api_key resources of `contrib/identity` stay refused under the engine until their own wiring.
- **The cases, the grid and the acknowledgement**: the check judges each case of the document by the compiled rule that would decide in force (a case that disagrees is `case_failed`, which refuses, 422, nothing stored) and writes a grid of decisions for each resource, action and kind of caller (at most 2,000 cells, then a `{"truncated": true}` cell). The findings that refuse are `lock_out` and `case_failed`; `may_lock_out` blocks. The activation names what it accepts: `POST /policy_versions/{id}/activate` with `{"acknowledge":["may_lock_out"]}`. A finding that refuses is never acknowledged; every check clears the list, no other move sets it, and the codes that the fresh report has as blocking findings are written on the trail row. The meta rows in force judge the acknowledgement through the move `policy.acknowledge` (who, how many, who apart, `person_only`); with no class that lists the move, an acknowledgement is refused. The same list holds the blocking findings of the widening search (`widens`, `may_widen`, `incomplete`): the activation reads the report's `widening` member too and fails closed (`pass` and `narrows` need nothing; a member that is missing or unknown counts as `incomplete`). The shipped meta templates list `policy.acknowledge` in every class and in `person_only`. No kind is hard-coded: the rows may name an agent.
- **The class of a change** (ordinary, narrows, widens, meta) is computed by the server from the two documents, and what it cannot show to be a narrowing is a widening. It is never taken from the request.
- **What shows a change a narrowing** is the widening search of the check, run when the `check` move stores the report. The search asks whether the new version admits a request the version in force refuses: it judges the requests the cells name (their values, every kind of principal and token, the chain, a NULL; for the scopes NULL, the empty set, each scope and each combination of the ones the cells name, and all the scopes of the catalogue) by both versions, and a request only the new version admits is a `widens` finding with that request as its witness. A row it cannot prove covered but finds no such request for is `may_widen` (a search that walked its whole grid over plain cells proves the row covered and says nothing); a search that used up its own budget (200,000 steps for each resource) is `incomplete`, and the finding is reported. The `widening` of the report is `pass`, `narrows`, `may_widen`, `incomplete` or `widens`; the last three keep the change from the class `narrows`: the change is judged as a widening, with the approvals the rows ask of one. A report made against an earlier version in force, or none, proves nothing and gives the same.
- **The break glass**: `policy force-activate` is outside the API on purpose, so that a policy that locks everyone out can still be replaced; the credentials of the database gate it, and the log of the operator records it.
- **The precedence**: once a version is in force it rules every resource of the app, over each one's own Go `Policy()`; a resource no table names is closed, so removing a table can only take authority away and the classifier's reading of it as a narrowing stays sound. A head that cannot be read is closed, never open. With no version in force every resource is closed too, even one whose Go `Policy()` allows everything: the Go `Policy()` rules only an app that does not wire the engine. The way in is the seed (`policy/seed.json`) or `policy force-activate`.
- **The start probe is a snapshot**: the check of a no-user request runs once at start, against the version then in force. A `force-activate`, or an activation, while a no-auth app is serving can open it with no restart, which a Go `Policy()` never could; run an app that serves the public behind `WithAuth`.

## What a policy does not do

- **The ceiling of the core: a bounded tree of conditions, positive only.** A scope is an AND of filters, and `z0.Any` (OR) and
  `z0.All` (AND) nest inside it, up to 4 levels, 64 conditions and 8 `Exists` (numbers of tuning, not promises); a rule that returns
  a larger tree is refused like any scope that does not fit (403, logged once, never a 500). There is no `Not`: a scope says what
  is allowed, never what is not, so a list under it is the filter of the check over SQL's three-valued logic, a NULL is outside
  the scope, and a deny-list cannot be said (it would open at the 201st record the Reader reads). There are no per-grant
  attributes either: "does grant A cover grant B" is a question for your own code, not a runtime need of the core. See "Own, shared
  or covered by a grant".
- **Accepted disclosures.** A delete counts every live record that names the one deleted, the ones the actor cannot see
  too, so a 409 `referenced` can tell that an invisible record exists (check B). A create that carries an id of its own,
  which exists outside the scope, answers 409 `unique_conflict`. Both stay.
  A `Unique()` field, a one-to-one edge or a unique tuple (`Indexes()`) tells an actor the same: a create, an update, a patch or a
  restore with a value, or a pair, that a record they cannot see holds answers 409 `unique_conflict`, and any other value is
  accepted. A `Unique()` value is global. For a value that is unique within a company, declare a unique tuple that includes the company
  (`Indexes()` with the edge to it): it works today, and the per-company index costs little (30 MB against 21 MB at 1,000,000 rows, at the same speed).
  A record whose edge names a target that has left the actor's scope can still be read and deleted, but a PATCH of any field and a PUT
  answer 400 `unknown_reference` ([relations.md](relations.md#the-frozen-record)).
- **A list that includes deleted records can disagree with a get.** A list with `include_deleted` asks the rule once, with
  `IncludeDeleted` set, and shows a live record by that answer; a get of a live record asks it without. A rule that treats
  the two differently lists a live record that a get refuses (403), or the reverse. For deleted records they agree. Answer
  the same scope in both cases unless the rule must tell them apart.
- **A write answers with the whole record.** A rule whose write scope is wider than its get scope lets the actor read what
  they changed: a patch of a record they cannot get answers 200 with it. Keep the write scope inside the get scope:
  otherwise the status of a write (200 or 400 against 404) gives the record away, not only the body it returns, and a
  record the actor cannot get is no longer indistinguishable from an absent id.
- **A closed resource answers GET 403 but a write to an id 404.** A resource with no rule while another has one, and a rule
  that denies everything, refuse a get, a list and a create with 403; a patch, an update, a delete or a restore of an id
  answers 404, since the actor can get nothing there (the same as an absent id).
- **A restore asks the rule as a restore.** It is asked with `OpRestore` and `IncludeDeleted` false, `Old` the deleted record
  and `New` nil; the record it makes live is not tested against the scope. If the rule refuses it, the answer is 403 when
  a GET of the deleted record would return it (the get scope with `IncludeDeleted` shows it), else 404, as for an id that is
  not there: a rule that refuses every read of deleted records makes a deleted record as absent for a restore, an update, a
  patch and a delete. A restore that the rule allows on a record the actor cannot read still reveals it (200 against 404):
  keep the write scope inside the get scope.
- **A rule that reads can leak through its answer.** The Reader is raw: a rule that returns a different scope for a user
  because of a record that user cannot see (a membership of someone else's) shows that record's existence by the answer.
- **Malformed bodies are answered first.** A body that is not valid for the resource (a missing field, a value of the wrong
  type) is a 400 before any rule runs, also on a closed resource: the 403 is for a request that is valid.
- **A document offers a control only when the rule would not deny it now.** For each record a hypermedia document draws (a get, a
  list, an `_embedded` target, and the answer of a write, in a snapshot taken after its commit), the rule is asked, read-only and
  in the snapshot of the read, for each of its write controls: `update` and `patch` with `New` equal to `Old` (a control that is
  absent means the rule denies the unchanged write, so a rule that denies by what `New` changes may hide an edit it would
  allow), `delete` and `restore` as the rule sees them, and `create` of the collection with `New` nil (a rule that reads `New` of
  a create must not fail on nil). A `Deny`, or a scope that leaves the record out, leaves the control out; an error, a panic
  (logged once per call) and `InsufficientScope` keep it, so a client that sends the request gets the 403 that carries the
  step-up. The offer is no promise: the probe runs no Hook, so a control that a hook would refuse (with a 422, or with the 403 of `z0.InsufficientScope`) is offered, and a hook, a unique index, a stale version or the clock can still
  refuse the write, so nothing here says that an offered control is accepted. A rule runs once for each control of each record,
  so a rule with a side effect has it on a read.
  Cost: each distinct row a rule reads is one round trip, so the cost of a list grows with the latency of the database. Measured
  on a local PostgreSQL 18 for a list of 200, a rule that reads the record's parent: 0.4 ms without the probe, 15 ms with it
  (200 sequential reads of about 70 us; the three controls of a record share one); at 1 ms of latency that is about 200 ms. A rule
  that reads nothing adds 0.14 ms (about 7% of the hypermedia list). Read what the rule needs about the actor once: one
  `Reader.List` of the actor's grants is shared by every ask of the call, and the rule then decides in memory for each record.
  A plain JSON read asks nothing, and a document with controls never answers 304 on its version tag. <!-- ponytail: one read per distinct peer record per list; a batched read of the peers would make it one per list -->
- **An idempotent replay shows only what a GET would.** A write repeated with the same `Idempotency-Key` of the
  same actor and the same request, its `If-Match` version included (a different one is `422 key_reused`, decided first) is sent its stored answer only if a
  GET of that record by the actor would be answered now: the rule is asked once as a get (once for each resource of a
  `/batch`), a denial, an error, a panic, or no rule on the resource while another has one is `403 forbidden`, and a stored
  record outside the scope the rule gives is `404`, the answer of a GET of an absent id. In a batch every record is tested by
  the rule of its own resource and one refusal refuses the whole replay, without saying which item. A refusal keeps the key,
  so the replay answers again once the actor may get the record. The stored snapshot is tested, no row is read: a record that
  was deleted or moved since still replays its first answer, so that a client that lost the answer to a create does not create
  twice. The rule asked is the get rule, so under a rule that allows the write and denies the get (a write-only resource)
  the replay of an answer that shows a record is `403` at once.
  An answer that shows no record is sent as it was kept: for the `204` of a delete asked in plain JSON the rule is not asked,
  so an actor who may no longer get or delete the record still learns that their own delete was done. A token whose scopes
  are checked and that lacks the delete scope of the resource is `403 insufficient_scope`. The same delete asked in hypermedia shows the record and is tested as above. A delete inside a `/batch` keeps no
  record, and nothing is asked for it.
  No hook, field check or write rule runs on a replay. With no policy in the app nothing is asked and the replay is
  unchanged.
- **The anonymous actor has one key space.** Every unauthenticated client is the actor `""`, so two of them that send the
  same `Idempotency-Key` with the same request share one stored answer, if the rule's scope for `""` holds it.
- **A policy is not authentication.** The actor is what `WithActor` put in the context. An application that does not call it
  has the anonymous actor `""`, and its rules decide what that means.
