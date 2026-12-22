# The life of a record

A purchase order is made, approved, paid, shipped, and sometimes cancelled. This page follows one order through what z0 says
about each moment, in the order you meet them. It holds no detail: each section points to the page that does.

In plain words: an order has a **status** that changes only by steps you named; a **table** of rows says who may take each step; the
page a client reads shows a step only when that client may take it now; a stranger can read a public page without logging in;
two clerks writing at once do not corrupt each other; and when the write has committed, your program is told, once or more, so
it can charge a card.

## 1. A status that changes only by named steps

```text
z0.Enum("status").Values("new", "paid", "shipped", "cancelled").Default("new").Strict()

func (Order) Actions() []z0.Action {
	return []z0.Action{
		z0.Act("pay").Sets("status", "paid").From("new"),
		z0.Act("ship").Sets("status", "shipped").From("paid"),
		z0.Act("cancel").Sets("status", "cancelled").From("new", "paid").Input("cancel_reason"),
		z0.Act("reopen").Sets("status"),
	}
}
```

A record starts at `new` (a create with another status is a 400 `action_refused`). With `Strict()` the status changes only by a
declared edge. An **action** is one such step: `Sets` names one target and the values it leaves from, or with no target any edge. It is a
route (`POST /orders/{id}/pay`), a control, a `/batch` operation and an MCP tool, and a plain PATCH that makes the same edge
**is** that action. So a PATCH `{"status":"shipped"}` on a `new` order makes an edge only `reopen` declares (a `Sets` with no target is every
edge): the table's row for `reopen` decides, an admin gets 200 and a clerk 403. Without `reopen` no action has that edge, and the same PATCH
is a 400 `action_refused`.

To the table, an action is a write whose `$request.action` is `pay`: "a manager approves" is a row on that name. To the outbox it is
`Event.Action`. To the scope check it is the scope `orders:pay`. See [schema.md](schema.md) "Actions", [policy-reference.md](policy-reference.md) "The
action and the request id" and "Scopes".

## 2. Controls that show what you may do now

A client never builds a URL: it reads `_controls` and runs one. z0 asks the table, read-only, for each control it would draw, and
leaves out the ones it denies. If the table lets a manager approve and a clerk only cancel, the manager's page of a `new` order shows `pay` and the clerk's does not; a reader who may not write sees none.
That is the **probe**. It is an offer, not a promise: a stale version, a hook or the clock can still refuse the write, and a
action the actor may not take is hidden as a control and still a 403 when posted. See [policy-reference.md](policy-reference.md) (a document offers a
control only when the table would not deny it now) and [hypermedia.md](hypermedia.md).

## 3. Reading without a token

A public status page needs readers with no account. Two keys open it: the app says `z0.WithAnonymous()` (it needs `WithAuth`),
and the table of the resource has an allow row marked `"anonymous": true` that allows a get. A request with no `Authorization` header is
then a visitor, and that row decides which records. A visitor never writes and never sees a write
control, and a refusal is 401 with the challenge, never 403. A resource with no such row stays closed to a visitor whatever its other rows say.
See [auth.md](auth.md) "Anonymous reads: the visitor" and [policy-reference.md](policy-reference.md) "The visitor".

## 4. A write that does not collide

A write of a record runs at SERIALIZABLE; isolation is chosen per case, and two tables are written below it because no SERIALIZABLE
transaction reads them: `z0_outbox` (the runner's claim, end and purge: [outbox.md](outbox.md)) and the identity throttle's `attempt` rows
(blind inserts, [the throttle](../contrib/identity/README.md#the-throttle)), each at READ COMMITTED. When two writers cannot both succeed, PostgreSQL aborts one, and z0 runs it again on the state
the other left, with a short pause, for a budget of 2 seconds (never past the request's deadline). Most clashes end there, and
the client never sees them. Four answers can still reach the client:

- **412** the `If-Match` is stale: read the record again and decide.
- **409 `contention`**: the budget ran out over several tries. Send the request again.
- **503 `timeout`**: the first try alone spent the budget (a lock wait, a slow rule), so it is slow, not contended. Send the request again after the `Retry-After`, with the same `Idempotency-Key`.
- **503 `outcome_unknown`**: the connection was lost while the write was committed, so it may or may not have happened. Read the
  record, or send the request again **with the same `Idempotency-Key`**: a write that did happen answers with its first answer.

An action needs `If-Match` (428 without), so an approval that was read at version 3 cannot approve an order that is now at version 4.
See [stability.md](stability.md) "The retry budget of a write", [operating.md](operating.md) "Behind a pooler" and [hypermedia.md](hypermedia.md).

## 5. After the commit

Charging the card is not part of the write: if the program does it before the commit and the write rolls back, the customer
paid for nothing. `_, opt := z0.WithPlugin(z0.Plugin{Name: "charge", Handler: z0.Handler{Func: h, Resources: []string{"order"}}})` (and `opt` given to `Run`) leaves one message in the transaction of each write and delivers it to `h` from
the running app, again after a back-off if `h` fails, at least once. The `Event` holds ids, the `Op`, the action (`Action`) and the
version, not the record: `h` reads it through the app's own `api`.

Give `WithPlugin` several times and each handler gets each event; the message is done when all return nil, and when one fails
**all** get it again. So a handler must do each **step** (one external effect) once per event: key it
`Event.ID:<Name>:<step>`, send that key to the provider, and keep the key and the answer in your own table. Not `Event.ID`
alone: a second step with the same key looks like a replay of the first. See [outbox.md](outbox.md) "One key for each step".

Something that must happen **in the same commit** is not a message but a write: a hook may write other records through
`z0.WriterFrom(ctx)` (submitting an invoice writes its ledger lines, or neither exists). Those writes go through the table, the
scope and the actions of the record they touch, as the same actor, and one refusal undoes the whole write. See [schema.md](schema.md) "Hooks".

## I want... use...

| I want | Use | Page |
|---|---|---|
| a status that changes only by steps I name | `Enum(...).Default(...).Strict()` and `Actions()` | [schema.md](schema.md) |
| only a manager to approve, not the person who made the order | a row on `$request.action` and `created_by` | [policy.md](policy.md) |
| a client to see only the steps it may take | nothing: `_controls` follow the table | [policy.md](policy.md) |
| any state to be reachable by an admin | an action with `Sets(field)` and no target, and a row on its name | [schema.md](schema.md) |
| a public page with no login | `WithAnonymous()` and an allow row with `"anonymous": true` | [auth.md](auth.md) |
| a token limited to one step | `Principal.CheckScopes`, scope `orders:pay` | [policy.md](policy.md) |
| a retry of a lost request that never repeats | `Idempotency-Key` | [hypermedia.md](hypermedia.md) |
| to charge a card, send mail, call a provider | `WithPlugin` and a key per step | [outbox.md](outbox.md) |
| two modules to react to one write | `WithPlugin` twice | [outbox.md](outbox.md) |
| a second record written in the same commit | `z0.WriterFrom(ctx)` in a Hook | [schema.md](schema.md) |
| to write back the answer of the provider | `api` with the actor and the step's key | [outbox.md](outbox.md) |
