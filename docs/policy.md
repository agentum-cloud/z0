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
- `z0.Refuse(decision, row, code, versionID)` (Experimental) refuses and says why, for a rule that reads a decision table. The 403, over REST,
  `/batch` and `/mcp`, is the problem with `code` (`forbidden`, or `undetermined` when the table could not be computed; any other
  is answered as `forbidden`; `evaluate` of contrib/policy answers `undetermined` with 422), `decision` and `row`, and one line of the log (`z0: refused`) names the resource, the request id,
  the table, the row and `version_id` (`versionID`, the version of the table; the client never sees it). The client sees `decision`
  and `row` as they are: they are public text, never a value of a record or of an input. A write to a record the actor cannot get is still 404, a visitor still 401, and `z0.Allowed` says only no.
  Row keys and table names are therefore text for the caller to read: name a deny row for what the caller must do
  (`needs-two-approvals`). contrib/policy keeps such tables as records and computes one without writing (`POST /decisions/{id}/evaluate`,
  [contrib/policy/README.md](../contrib/policy/README.md), "Decisions" and "Evaluate").
  The zero `Decision` refuses too, so a rule that returns it by mistake is closed, not open.
- `z0.Explain(allow, why)` (Experimental): the record of a create, the record a write leaves and the record of a restore are refused
  by core against the scope, since a rule cannot test a record that is not stored. With `Explain` that 403 says why: core asks the
  rule again and calls `why` with `holds`, which says whether the record meets a filter, and `why` answers a `z0.Refuse`. A record
  the actor cannot get is still 404. A restore of a record outside an explained scope is that 403 where the actor can get it
  (without `Explain`: 404).
- A filter is `z0.Eq(field, v)`, `z0.In(field, vs...)` (1 to 200 values; only `id`, a `Ref`, an `Enum`, `created_by`, `updated_by`, `created_kind` and `created_via` can be
  in a list) or a range, `z0.Lt`, `z0.Lte`, `z0.Gt` and `z0.Gte(field, v)` (only an `Int`, a `Time`, a `Date` and a `Decimal` have an
  order; a record with no value for the field is outside the scope). `field` is `id`, `created_at`, `updated_at`,
  `created_by`, `updated_by` or any field of the resource, whether or not it is declared `Filter()`: a field without an
  index is scanned. `created_by` and `updated_by` are stamped from the actor, and `created_kind` and `created_via` from the principal of the create, so a client cannot forge them; a record made with no actor has neither, so it is outside `In("created_by", ...)`, `""` included. A value of the wrong type is an error, never a guess. A client cannot make a filter.
- `z0.Reader` has `Get(resource, id)` and `List(resource, limit, filters...)` (limit 1 to 200, oldest first). It reads the
  transaction of the request, **raw**: no rule applies to it, so a rule reads memberships and grants whatever their own
  rules say. It sees live records only, not deleted ones.
  A store stops reading at the record that takes the list over 8 MiB (the cap of a page), so a list that has fewer records than the
  limit the rule asked for and weighs over 8 MiB may be cut there, and cannot be told from a complete one. It answers an error, as a
  database that fails does (5xx), and never a list cut short: a rule that decides on the absence of a record could be fooled by one. Keep what a rule lists small (a
  membership or grant record, a filter).

- `z0.Any(filters...)` is an OR and `z0.All(filters...)` an AND of filters, which may be `Any` and `All` themselves;
  `z0.Any()` allows no record and `z0.All()` every record. A record of another resource is read by an aggregate (`count`, `sum`, ...)
  of a named input of a [`Condition`](#conditions-as-data), bound and returned as a filter; there is no `z0.Exists` (removed in v0.5.0).
  Inside an `Any` or an `All` an `In` with no value is false (the Lean law of the compiled list: an empty `IN` is
  false even for NULL), so `Any(In("id", ids...), Eq("owner", me))` with no ids is the owner's own records; at the top of a scope an `In`
  with no value is still an error. The bound of the tree (below) counts the conditions inside an `Any` or an `All`; the filters
  of the top-level AND, as before, are not counted. See "Own, shared or covered by a grant".
- `z0.Unless(allow, deny)` keeps a record when `allow` holds and `deny` is definitely false: "the orders I may see, unless I
  created them" is `z0.Unless(z0.Eq("region", region), z0.Eq("created_by", req.Actor))`. A record whose deny field is empty (NULL)
  is denied. This is the one place a NULL is not "no match": a deny that cannot be judged fires. The deny side may be a condition, or an `Any` or
  an `All` of them, on the fields (or an aggregate of an input) and no other `Unless`: an `Unless` there is refused when the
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

z0 does not know who may do what in your application: that is a rule, kept as data (contrib/policy, see "The first policy") or written
as a `Policy` of the resource. A resource with **no rule is closed**: it refuses every request (403 `forbidden`), over REST, the batch,
MCP and the named moves alike, whoever asks and whatever else the app holds. An app with no rule on any resource starts, and every
start says so with lines on stderr naming the closed resources and how to give them a rule; a test of z0 produces them:

```text
z0: closed, no rule: invoices, decisions, decision_versions, decision_approvals
  every request to them is refused; to open them install contrib/policy and seed a policy (docs/policy.md, "Closed by default"; `z0 init` writes the seed)
```

Core's three decision resources are named too: they are closed until a table of theirs is in force. `ddl`, `migrate` and `generate` serve nothing and print nothing. A resource whose rule denies refuses as well: an application opts in
resource by resource, and a forgotten one is closed, not open. There is no switch that opens a resource with no rule; the option
`WithUnsafeOpenAccess` of earlier releases is removed (CHANGELOG). An app with a rule on some resources prints the same lines for
the ones with none, for example:

```text
z0: closed, no rule: customers, decisions, decision_versions, decision_approvals
  every request to them is refused; to open them install contrib/policy and seed a policy (docs/policy.md, "Closed by default"; `z0 init` writes the seed)
```

**Many resources, one rule.** A resource has one `Policy()` method of its own, and a type that several resources embed gives
it to all of them, so the rule is written once and each resource says one word, as `Invoice` does in `type Invoice struct{
z0.Schema; Owned }`. A method of the resource itself wins over the embedded one, as in any Go type, so one resource can differ.
`z0 init` no longer writes it: its `main.go` wires `policy.Decisions`, and the same answers are data (see "The first policy"). The Go rule stays as an escape hatch
(`examples/policy` is the grants example, all rows, below): an app copies the file from here:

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
// localhost. It refuses a handler's write-back (req.Handler is its name).
// A handler that writes back must be allowed in your own rule: if req.Handler == "send_invoice" { ... }.
// Set it to false when you add a login (docs/identity.md). Records created while it is true have no owner,
// so after that no user sees them.
const devNoLogin = true

// Policy lets a user reach the records they created.
func (Owned) Policy() z0.Rule {
	return func(_ context.Context, _ z0.Reader, req z0.Request) (z0.Decision, error) {
		if req.Actor == "" {
			if devNoLogin && !req.Anonymous && req.Handler == "" {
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
the same machine; a record such a request creates has no owner, so no signed-in user sees it. A handler's
write-back is refused: it has no actor, the kind `z0.KindService` and `req.Handler` set to the handler's name, so a handler that writes
back must be allowed in your own rule, for example `if req.Handler == "send_invoice" { return z0.Allow(), nil }`. **Set `devNoLogin` to false when you add a login** ([identity.md](identity.md)).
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

## The fields a read shows

An allow row of a permission table may list `fields`: what a get of a record it allows shows. A record shows the union of the `fields`
of the get's allow rows true on it (a row with no `fields` gives every field; `created_by` and `updated_by` are fields a row may name),
and a field shown by none is absent from the answer, never `null`. The id, the version and the other stamps are always shown. The mask
is the get's on every read path: a list shows of each record what a get of it shows, an expanded edge is masked by its target's get (a
hidden edge expands nothing), the answer of a write shows what a get of the record shows now, and an idempotent replay is masked by the
get's rows at the replay, not by those of the first answer. The controls of a hypermedia document are probed on the masked record, so a
row whose condition reads a hidden field offers as if the field were empty. A Go rule gives no mask.

A hidden field reads as empty wherever a client names it, so neither a filter, a sort nor a cursor tests its value: a filter on it
matches no record that hides it (`?rank=3` finds none of them), a sort places such a record as NULL (last ascending, first descending,
records of one value by id, on both stores), and a cursor made on such a record holds `null`, never the value. The mask is the same
condition in the statement of the list and in the answer, so pages over hidden values return every record once. A page's byte bound
weighs each record as masked, so how many records a page holds does not depend on a hidden value either. On PostgreSQL the list selects
a hidden value as NULL, so it never leaves the database; a mask condition not expressible in SQL hides its field on every record (fail
closed: no value is read to be judged after).

A row's condition may read a field that the row does not show: a row `rank eq 3` that shows only `title` lists exactly the records of
rank 3, so the list tells the rank it hides. The mask hides values from the answer and from the client's filters, not what the rows'
own conditions select (no Lean law covers this case): a field that must not be learned at all is read by no condition of a row that
may show the record.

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

`Request.Move` is the name of the declared move (`z0.MoveTo`, `z0.MoveAny`) the write is, "" for none: the route `POST /orders/{id}/pay` sets it, and so does a PATCH that makes the same edge, so a Rule that gates `pay` cannot be skipped by `PATCH {"status":"paid"}`. It is set after the Hook, before the Rule, and it is the move the final record makes (a declared MoveTo edge before a MoveAny), as a PATCH of the same body is: a MoveAny route `reopen` whose body ends in `paid`, where `pay` is a declared edge, asks the Rule, the scope check and the outbox about `pay`, never `reopen`. The name of a route is only a check: a MoveTo route needs the record to be in its `From`, a MoveAny route that the write changes the field; a Hook that turns the route's value into another leaves the route judged by that `From` alone, and the move is the one the Hook's record makes. The version is judged after the Rule on every write, a move route too: a stale `If-Match` on a record whose Rule denies the move is a 403, not a 412. The control of a move in a document is asked with the same `Move`, `New` equal to `Old` with the field set to where the move goes and the input fields left out (an absent input is unknown: allow when some value would pass); only a denial, or a scope that leaves the record out, hides the control. A write that is a move and edits another field asks the Rule twice, with `Move` set and then with it empty, and the record must be in both scopes. `Request.ID` is the id of the request (a UUID version 4), the same for every item of a `/batch`, in `Event.RequestID` and the `X-Request-Id` header of the answer: one id from the request to the approval and the outbox event. A move and an action share one namespace by design: a Rule names the act by one string (`cmp.Or(req.Move, string(req.Op))`), so a grant for a move called `list` would be the grant of the list. A move may therefore not take the name of any action (`get list create update patch delete restore`), nor `read`, `search`, `batch`, `mcp` or `healthz`; the list is built from the action constants, and a test fails when one is added and not reserved.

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
A visitor's write has no route (401); a module may ask one through `z0.Allowed` with the zero `Principal` (identity's dynamic registration does).
Only an allow row whose condition reads `$request.anonymous` admits it (a row that does not mention visitors, even one with no condition,
admits a signed-in caller and never a visitor's write, so the opt-in is visible in the data): a rule written in Go (a `Policy()`, a `WithRules` source) is never asked
about a visitor's write and refuses it, and z0 ships no such row, so it stays closed until an operator writes one.

## Scopes

z0 derives the scope names from the schema, so they are typed once: for each resource `<plural>:read`, `:create`, `:update`, `:delete`, `:restore`, and `:<name>` of every declared move (`orders:pay`) and of every name a schema's `ScopeActions() []string` lists (an action its module judges with `Allowed` as a move that changes nothing: `decisions:evaluate`). `z0.Scopes(schema.All)` lists them (the OpenAPI description of the bearer scheme does too); a module that mints tokens takes its allowed scopes from that list instead of a second typed one.

The check of a token's scopes by z0 is **off by default** (the scope names of an IdP are its own and would refuse every request). The verifier knows whose scope names its tokens carry, so it asks for the check by setting `Principal.CheckScopes` on the `Principal` it returns; an app that wants every token checked sets it in its verifier: `return z0.Principal{Actor: sub, Scopes: scopes, Audience: aud, CheckScopes: true}, nil`. A request with no `Principal` is not checked. It runs **after the Rule, and only when no ask of the Rule denied**: a denial is a `403 forbidden` and its control stays hidden, so the probe never offers a move to a token whose user the Rule refuses; a token that lacks the scope is refused with `403 insufficient_scope` naming those it lacks, as a Rule's `InsufficientScope` does (and, as there, a record the actor cannot get is a 404, and the control stays in the document so a client can step up). A scope the schema does not derive (`openid`) counts for nothing.

- A write needs the scope of what it is: `create`, `update` (a PUT and a PATCH), `delete`, `restore`, and for a move its name, by the route or by a PATCH that makes the edge. A move and another edit ask the Rule twice, and need the move's scope and `update`.
- **One challenge names every scope.** Every ask of the Rule is made before the token is checked, and a refusal names, once each, the scopes the Rule asked for (ask by ask) and then every built-in scope the token lacks, so one step-up is enough. If that is more than 32, it is a plain `403 forbidden`: a challenge is never cut short. This holds only if your Rule keeps two promises, which z0 cannot check: a non-empty `z0.InsufficientScope` names scopes with which the Rule then accepts the request, and a token with more scopes is never refused where one with fewer was allowed. A `Hook` runs before the Rule: the scopes it asks for come in a challenge of their own.
- A scope admits an operation only by its exact name `<plural>:<op>`: no scope implies another. A token that pays and reads an order holds `orders:pay` and `orders:read`; a create answers 201 with its record, and reading it again needs `<plural>:read`. A write to a record the token cannot read answers the 404 of an absent id when it is refused. No scope reads a Secret, which is in no answer.
- A key's scope narrows what the key may do **only when a Rule reads scopes or the verifier sets `Principal.CheckScopes`**: with neither, a key with only `notes:read` can delete under a Rule that ignores scopes, because z0 carries `Principal.Scopes` and nothing else reads them.

## Conditions as data

A [`z0.Filter`](#the-api) is Go code. A condition is the same tree written as JSON, so that a flow, a grant or a table can hold it as data, check it before it is published and bind it to the values of one run. It is Experimental (`z0.Condition`, `z0.ParseCondition`, `Check`, `Bind`, `z0.Match`, `z0.Decl`, `z0.Env`, `z0.Slot`, `z0.ParseInputs`): the policy engine to come may still change it. There is one evaluator: `Bind` returns an ordinary `z0.Filter`, which the Go check of the memory store and the SQL compiler of PostgreSQL judge exactly as they judge any other filter.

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

**Bind, at run.** `c.Bind(env)` reads every reference from `env.Slots` and every `now` as `env.At` plus its offset, and returns a `z0.Filter` of constants (and of the aggregates of `env.Inputs`, inlined). `At` is the one instant of the request or of the transaction; a transaction that the database runs again keeps it, so a window `placed > now-72h AND placed <= now` has one edge. Bind it again for every judgement, in the transaction that judges: a bound filter is never kept. It refuses with a `*z0.ConditionError`, an error of the run that must stop and go to a person and never a filter that is false: an undeclared path (`unknown_path`), a step that did not run, skipped, disabled or failed and continued (`step_not_run`: `Slot.Skipped` or the slot absent), a value of another kind than the field's, checked again on the value found because a release may have changed a type (`kind_mismatch`), a Secret as the field or the reference, read from the declaration given now (`secret_field`), an object or a list as a value (`value_not_scalar`: a value is never read as a condition), a decimal literal with more fraction digits than the scale (`scale_exceeded`, never rounded; a value read from a reference is compared as the number it is). A NULL is never the zero value of Go.

**Three values.** A condition is TRUE, FALSE or NULL, as in SQL, and a get, a list or a flow keeps what is TRUE. A comparison with an empty field or a NULL value is NULL (`eq null` and `ne null` are never NULL). `all` is FALSE if one part is, TRUE if all are, else NULL; `any` is TRUE if one part is, FALSE if all are, else NULL. `in` is TRUE if a value matches, else NULL if the list holds a NULL; `not_in` is its negation. `has` of an empty set is FALSE and `lacks` TRUE; of a NULL set both are NULL. `Bind` folds an atom on `$request` or `$actor` into a constant and simplifies `all` and `any`. On the deny side of an `Unless` a NULL denies: only FALSE lets the record through.

What the caller must fill, which is the contract of `Env` and not this page's code: the trigger record read again through the Rule as the principal that runs, `$actor` with the principal's readable fields only, `$steps` with outputs that passed the Rule, `$input` from whoever started the run.

**Match.** `z0.Match(schema, filter, record)` judges one record of a schema with the Go check the memory store runs, so a bound filter can be tried on a record in hand (a flow's trigger) with no second evaluator. The record is in the Record form, as a store holds it: a string for text, a decimal, an instant, a date, an id and an enum, a `json.Number` for an Int, a bool. A value of another shape (a `float64`, an `int`, a `time.Time`, a list) is an error that names the field, never a panic. A filter that reads an aggregate or a list is refused: it needs a transaction. For a grant, `{"field": "region", "eq": {"ref": "$actor.region"}}` bound for an actor of region x is returned by a Rule as `z0.Allow(filter)`: only the orders of region x are listed or read, on both stores.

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
			grantFilter(req), // "the count of my grants of this document is at least 1": a Condition bound with an input
		)), nil
	}
}
```

A `Grant` that has the edge `To("doc", Doc{})` is a resource of your own; its rows are the data of the grants. `grantFilter` is the
condition `{"field": "$input.grants", "gte": 1}` with the input `{"name": "grants", "value": {"count": {"resource": "grant", "where":
{"all": [{"field": "doc_id", "eq": {"ref": "$record.id"}}, {"field": "grantee", "eq": {"ref": "$actor.id"}}]}}}}`, parsed with
`z0.ParseCondition` and `z0.ParseInputs`, checked and bound with `Condition.Bind` (see "Conditions as data"). In a list and a get
the scope is one SQL statement, with a correlated subquery of the live grants of each document for the aggregate. It has no limit of 200 records (the `Reader` and `In` have), and it holds no id: the
cursor of a page binds the shape of the scope, so a grant given to one reader never breaks the cursor of another.

- **Soft delete.** An aggregate reads live records only: a deleted `Grant` grants nothing, a restored one grants again.
- **A list is a scan.** A list the caller sees none of is answered by judging every record of the table: a path in the scope walks up to K
  steps for each. Measured on PostgreSQL (10,000 approvals, a caller who manages an unrelated department, K = 64): 0.05 s for a chain 5 deep
  and 0.6 s to 3.6 s for chains 64 deep, varying with the load of the machine (one walk of a record gives both its members and whether the
  chain is within K); one that sees them all, or a get, costs a few milliseconds. `z0.store.list_timeout` (5 s) cancels a read past it,
  answered 503 `timeout` with `Retry-After: 30`: the same read would time out again at once, so the caller narrows it or sends it later. Narrow the scope by a condition on an indexed field of the record (`z0.Fields` declares the index) so that the
  database reads few records. The numbers are tuning, not promised.
- **A write.** The scope of a create, an update and a patch is tested on the new record, and one of a get, an update, a patch and a delete on the
  stored one (Old). Without an aggregate that is a comparison in Go with no read; each aggregate of the tree costs one read of the
  transaction (`Aggregate` over the live records that match its `where`), in the order of the tree and stopping at the first condition that
  decides it, so keep the aggregates of a write rule few and put the cheap conditions first. The same holds for the controls of a
  document: the probe asks the rule for each record of the page and each write control it would draw, so a page of 200 records with 4
  controls and a write scope of 16 aggregates (the bound) is up to 12,800 reads in one GET (a page of 50 with 3 controls and one aggregate, 150). The
  memo of a probe shares only equal reads (the same aggregate over the same filter), and the reads of an aggregate are of other records each time. Keep the write scope of a
  resource that is drawn in lists to one aggregate, or answer the question with one `List` of the actor's grants (limit 200) in the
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

An app with a Go `Policy` writes the four-eyes rule itself, as above; a policy engine's atom on `$request.writers` would fire the deny row on an empty set (a create, a get, a list), so the rule is the app's.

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

A row of a table of `contrib/policy` can name these sources of a request, besides `action`, `anonymous`, `kind`, `at` and `writers`:

- `$request.internal`: true for a request made through the `api` of a `Handler`, the engine's own bookkeeping ([outbox.md](outbox.md) "The engine's own writes"), false for any other, never NULL. A row on it (`{"field": "$request.internal", "eq": true}`) lets a module write a resource that is closed to clients, but it opens the resource to every handler: name one with `$request.handler`.
- `$request.handler`: the Name of the handler whose `api` made the request, the empty string (not NULL) when there is none, never NULL (so a deny row on one handler does not refuse a person). The reference `{"ref": "$request.handler"}` is NULL when there is none, so a record field compared with it matches nothing, a stored `""` included. It takes the comparisons of a string (`eq`, `ne`, `in`, `not_in`), like `$actor.id`. The example `contrib/policy/testdata/examples/flow-approval.json` has a row `engine` (`internal` true, `handler` `flow`, the actions `get`, `list`, `create`, `update` and `patch`: it deletes and restores nothing) in its tables for `flow_run`, `flow_step` and `flow_task`, so the bookkeeping of the flow engine is not buried by closed by default; a client, another handler and the effect of a flow `call` (sent without the mark) are not let in by it.

- `$request.token`: the kind of the token the request carries, one of `session`, `access`, `key`, `oauth`, `delegation` or `run` (`policy.TokenKinds`); NULL when there is no token, or the issuer set a kind outside the list (so a row that tests it fails closed). The kind is what z0's identity sets on its own tokens, or what a verifier sets on purpose; contrib/identity/oidc never copies a `token_kind` claim from an outside issuer, so an outside token reads NULL (and a deny row on it refuses).
- `$request.scopes`: the scopes of the token, a set. A token with no scopes has the known empty set; no token has NULL. The set takes `has` and `lacks` of ONE literal scope, and `eq null` and `ne null`; `has` and `lacks` stand only on a set; a scope must be one the catalogue knows: those of the operations of the schemas, and the ones a module declares with `policy.WithScopes` (for example `settings:reveal`). An unknown scope name is refused when the version is saved.
- `$request.amr`: how the login of the token was proven (RFC 8176), a set of method names (contrib/identity writes `pwd`, `email`, `otp` and `mfa`); `has` and `lacks` of one name, and `eq null` and `ne null`. The names are an open string: core lists none, so a version that names another is saved. NULL for a request with no token and for a token that says nothing of it (a key, an outside issuer's token); a `client_credentials` token has the known empty set. contrib/identity sets it on its login tokens and on the browser session the consent question is asked for.
- `$request.auth_age`: the whole seconds from the login of the token (`auth_time`) to the request, an int (`lt`, `lte`, `gt`, `gte`); NULL when the token has no `auth_time`. A `client_credentials` token has one, the time it was issued, so a row that means a person's fresh login asks `amr` or the kind too, never the age alone. `auth_time` is read as contrib/identity sets it (`int64`) and as an outside issuer's claim decodes from JSON (`float64`, `json.Number`; a fraction of a second is dropped); `amr` only as a `[]string`, so an outside token's decoded `amr` (`[]any`) is NULL and a verifier that means it sets that type. A move for a person with a fresh second factor is a row of data: `contrib/policy/testdata/examples/confirm-mfa.json`.

**Step-up.** When a table refuses a request (`forbidden`, never `undetermined`) whose token has a non-empty `amr`, core asks the same
table again, on the same record, with one fact changed at a time: `amr` `pwd otp mfa`, then a login of age 0, then both. If one allows,
the answer is `401 insufficient_user_authentication` (RFC 9470) with the `decision` and the `row` of the refusal and a challenge that asks
for it (`acr_values="http://schemas.openid.net/pape/policies/2007/06/multi-factor"`, `max_age="0"`, or both); else the plain 403. The
re-ask only reads, and no table output asks for it. A key (`amr` NULL) and a `client_credentials` token (`amr` empty) never get a
challenge. A row on the request alone challenges a list and a get; a row on a record field is a filter (the record is absent from a list
and a get of it is 404, with no challenge); a write the re-ask lifts on a record the caller reads is the 401, and its control stays in
`_controls`. Over `/mcp` a lifted refusal stays the plain 403. To require MFA, write a row on the table of `session` (the login), never a
deny on every table. A row on `amr` without `auth_age` lets an agent through for the whole life of its token. `otp` instead of `mfa`
also accepts a mail login with a recovery code (`["email","otp"]`). A person who lost the factor is let back by `z0identity mfa reset`;
a table that shuts everyone out is replaced by `policy force-activate`.
- `$actor.id`: the id of the actor, NULL with no actor (then folded). It takes `eq`, `ne`, `in` and `not_in` (a list of 1 to 200 ids); against constants it is judged once.
- `$actor.via`: the ids an actor acts through, a set (`has` and `lacks`). A person acting for themselves has the empty set, a person acting through an agent has the agent's id; with no actor it is NULL.
  It is also the list of an `in` or a `not_in`: `{"field":"created_by","in":{"ref":"$actor.via"}}` ("the record was created by an agent this
  request came through"). As a list it is never NULL: with no agent, and with no actor, it is `[]`, where `in` is false and `not_in`
  true even on an empty field; on a non-empty list an empty field is neither (a deny row on it refuses). Both stores judge it alike.
- `$actor.present`: true when the request has an actor, false when it has none, never NULL; test it for "not signed in" (`$request.anonymous` says "a visitor").
- `$actor.direct`: true when the actor acts for themselves (the chain of agents is empty), false when an agent acts for them; NULL only when there is no actor, so a row on it with no actor is folded like the other sources (an allow row is not kept, a deny row fires). Test it where a person must act in person: `{"field": "$actor.direct", "eq": true}` beside `$request.kind eq person`, because the kind is the token's and a person who acts through an agent keeps it.

The kind of the caller is never NULL: a request with no kind reads as `unknown`. A row that allows `unknown`, or `ne system`, therefore also admits a caller with no sign-in, the anonymous visitor included; add an atom on `$request.anonymous` or `$actor.present` when a row is for the signed-in. Every one of these atoms is judged once in Go, never in SQL. `Document.EvalWith` and `Compiled.DecideWith` take a `policy.Credential` (`CredentialFrom(ctx)` reads the one of a request): the token's kind and scopes, which a `z0.Request` does not carry.

### The record in an aggregate

A condition in the `where` of an aggregate may compare with a field of the record asked, `{"field": "team_id", "eq": {"ref": "$record.team_id"}}`, so "a member of the team of this record" is an input of data: `{"name": "member", "value": {"count": {"resource": "membership", "where": {"all": [{"field": "team_id", "eq": {"ref": "$record.team_id"}}, {"field": "user", "eq": {"ref": "$actor.id"}}, {"field": "active", "eq": true}]}}}}`, read by the row as `{"field": "$input.member", "gte": 1}`. The reference is the value of a comparison (`eq`, `gt`, `gte`, `lt`, `lte`), the related field on the left, nothing else (not an `in`, a row or an input that reads no record); the field exists on the resource and is of the kind of the related field, and a Secret field is refused. An order needs an int, a decimal, a time or a date on both sides: `{"field": "approval_limit", "gte": {"ref": "$record.amount"}}` is "a seat whose limit covers this amount". Two decimals are compared as the numbers they are, whatever the scale of each column. A NULL on either side matches nothing: a record with no team is read by nobody, a membership with no team grants nothing, and a seat with no limit approves nothing. A list and a get run it as one correlated subquery in the statement of the scope, so a record the rule refuses can be neither counted, filtered nor ordered. A create judges the new record; an update, a patch and a named move judge the new record and the stored one (a patch is the stored record merged with the patch); a delete and a restore the stored one; each item of a `/batch` is judged on what the items before it wrote, in the same transaction, which is also where the related records are read. The aggregate counts as one in the bounds.

`{"ref": "$actor.id"}` is also the value of `eq` or `in` against a reference field, `id` included (`record.id eq $actor.id`: the record the actor is). An actor id that is a UUID is compared in lower case, as a reference is stored. One that is not a UUID names no record: it is bound as the nil UUID, which no record holds, so an allow row matches nothing and a deny row still fires on a NULL reference. A client may choose the id of a create, so `record.id eq $actor.id` names the actor's record only where create of that resource is the provisioner's, or its create row says `id eq $actor.id`.

## The first policy

z0 ships no policy templates: a policy is decision tables (contrib/policy), written by hand and put in force by the first start or by a
version of the API. Plain example tables are the `policy/seed.json` files of `examples/` and the files of
`contrib/policy/testdata/tables`. Copy one and change the resources and the ids.

A new app gets its first tables at the first start, not from Go rules: `policy.Decisions(schema.All, policy.WithOwners(...))` puts three
first tables in force while the app has no decision, for the owners: they manage the decisions and
nothing else, and no approval is asked of them. `policy.WithSeedFile(path)` adds the app's own first tables, a JSON list of
`{"name","resource","table"}`, read only while the app has no decision. After that a table changes through the API like any record: a draft
is edited, approved and activated, and the activation is judged by the table in force before it. With no version in force every resource is
closed (`policy force-activate -reason TEXT seed` puts the first tables back). A second owner can make an activation need another actor: see
contrib/policy/README.md, "Decisions".

What some rows must say, because the code asks them:

- **The trial row.** An allow row for a request with NO actor (`$actor.present` false) that is no visitor (`$request.anonymous` false)
  and not the system is the open door of a trial on one machine. An app with no login whose rows admit such a request listens only on
  loopback; elsewhere it refuses to start unless `Z0_ALLOW_NO_SIGN_IN=1` says so (the start check of "Closed by default" asks the rows).
- **Confirm by a person.** A row that wants a person who acts for themselves tests both the kind (`person`) and `$actor.direct` true,
  so a person acting through an agent, an agent, a service and a request with no actor are each refused. A kind row is not a proof of
  sign-in (see "What a rule sees of the request").
- **The reveal row** (an example the app writes, `examples/settings-approval`; no start check asks for it). An app that holds the settings resource and wants a Redacted value read only with a scope adds a deny row on `setting`: a record whose `redacted` is true is
  refused to a request whose token lacks the scope `settings:reveal` (a request with no token included). The app declares the scopes
  the rows test with `policy.WithScopes("settings:read", "settings:update", "settings:reveal")`; a catalogue without one refuses the
  version when it is saved. The column `redacted` is never written by a client: core stamps it on every row at each start from the
  declarations of that release, and the module at each write; true for a key that is Redacted or not declared.
- **The keys of `contrib/identity`.** The mint asks the rows of `api_key` by a dry run of a create of `api_keys` with the caller's own
  credentials, so the rows see the caller's kind, token and agent chain. Whatever the rows say, a key never makes a key, a caller
  reached through an agent never mints and a caller that is not a person mints only a key of its own kind (the code refuses it); the
  members of a key the verifier reads cannot be changed by a row (a Hook refuses it); a key is created only at `POST /keys`, never at
  `POST /api_keys`.
- **The OAuth clients and consent.** `trusted`, `pkce_required` false and the `person` ceiling of an `oauth_client` are never written
  through the API: the Hook refuses them with the field code `operator_only`, for every kind, whatever a row says, and the operator
  sets them with `z0identity client add` and `z0identity client set`. Consent is a create of `oauth_grants` asked with `z0.Allowed`,
  by the actor of the browser session, with the kind of that session lowered to the client's ceiling, before the consent page and
  before a trusted client skips it. What a token of the grant may be is the lower of the client's ceiling and the session's kind, taken
  by the provider at every issue, so a row cannot widen it. The rows of `examples/identity/testdata/seed.json` are an example.

## Another engine

The rule is the seam: it may call any engine that runs in your process and turn its answer into `Allow(filters...)` or
`Deny()`. An
engine that decides one record at a time cannot filter a list; it must give filters, or the rule must ask it for the
attributes (the teams of the actor) and build them.

Who belongs to which team, and who manages it, is data of your app and not a role of z0: [who-is-who.md](who-is-who.md) shows it with `examples/memberships`.

## What stays code and why

A policy kept as data (contrib/policy) leaves no rule of who may do what in Go. What remains is mechanism, each part with the reason it cannot be a row:

- **Fail closed**: a resource with no rule is closed (403 over every road); a rule that returns an error, or panics, refuses; a head that cannot be read refuses. The reason is that a missing or broken rule must never read as permission. The assembly gives every resource with no rule and no source the closed rule before the app serves, so no public way of building an app (`z0.New`, `z0.Run`, with or without `WithRules`, `WithPublic`, the memory store, the batch, MCP and the named moves) reaches a resource with no rule. The engine's own `Policy == nil` still means "no restriction", for its internal fixtures only: no public road reaches it (TestNoPublicRoadReachesAResourceWithNoRule), and the closed rule is what the assembly puts there.
- **Attenuation of a key**: a key's scopes and audiences stay within its minter's at the mint, its kind is never above its minter's and never `person`, a minter reached through an agent never mints (the chain is not recorded on the key), and a key never makes a key. The rows of `api_key` say who may mint; the code only limits what a row can grant, because a row that could widen a key beyond its maker would make the mint a way round every other row.
- **The scope check of a settings write**: the Hook of the settings resource refuses a write whose token lacks the write scope of the key (and `settings:reveal` for a Redacted key) with the same 403 for every key. It is a mechanism like the token checks of the transport: the scopes are what the token carries, and the answer must not tell which keys are Redacted, which a row would.
- **The first tables and the order of an activation**: `activate` is judged by the table in force before it, never by the candidate, and the first tables are put in force by the seed at start or by `policy force-activate`; a table cannot say this about itself.
- **The moves of other modules** (`confirm` and `reject` of a setting; `publish`, `activate`, `retire`, `discard`, `adopt` and `renew` of a `flow_version`; `resolve` of a `flow_task`) are ordinary moves judged by the rows of their resource: `$request.action` is the move's name, whatever the route (the edits the hook makes with it are asked as the move), and a deny row that fires on it refuses it. Who may confirm, how many approvals count, who must be apart from whom and whether the caller is a person acting for themselves are rows (`examples/settings-approval/policy/seed.json`, `examples/flow`), never the module's code; the module keeps the proposal, a confirm that writes only the stored proposal, and the stale-proposal refusal. A deny row that cannot be decided (a NULL) denies; a resource no table names is closed, so with no table in force nobody confirms.
- **The break glass**: `policy force-activate -reason TEXT seed` is outside the API on purpose, so that a policy that locks everyone out can still be replaced; the credentials of the database gate it, and the log of the operator records it.
- **The precedence**: once a version is in force it rules every resource of the app, over each one's own Go `Policy()`; a resource no table names is closed, so removing a table can only take authority away. A head that cannot be read is closed, never open. With no version in force every resource is closed too, even one whose Go `Policy()` allows everything: the Go `Policy()` rules only an app that does not wire the engine. The way in is the first tables (`policy.Decisions`, `WithSeedFile`) or `policy force-activate`.
- **The start probe is a snapshot**: the check of a no-user request runs once at start, against the version then in force. A `force-activate`, or an activation, while a no-auth app is serving can open it with no restart, which a Go `Policy()` never could; run an app that serves the public behind `WithAuth`.

## What a policy does not do

- **The ceiling of the core: a bounded tree of conditions, positive only.** A scope is an AND of filters, and `z0.Any` (OR) and
  `z0.All` (AND) nest inside it, up to 4 levels, 327 conditions (every node of the tree, an `Any` and an `All` too) and 16 aggregates or lists that name the record judged, or read one that does, for each action (a read of nothing but the actor and the request counts only its conditions; a read used in several places counts once, but one whose copies written out, each input it reads in full at each use, pass 327 nodes is refused too; a `path` walks at most K steps, `z0.policy.path_depth`, default 64; a permission table has no row limit: its rows are bounded by these, for each action, and its document by 256 KiB, a value table by 64 rows; within 256 KiB a table cannot bind PostgreSQL's 65,535 parameters of a statement (327 rows of a 200-value `in` take 284,136 bytes), and a statement over them, a scope with its filters, is refused 422 `too_many_parameters` by the store; this is the one statement of these bounds, and the numbers are tuning, not promises); a rule that returns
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
