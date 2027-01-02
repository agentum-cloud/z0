# Outbox: change events, delivered

A write often has a consequence outside the database: send an email, call a provider, update a search index.
If the program does it after the commit and crashes between the two, the consequence is lost. If it does it before and the transaction rolls back, it was done for nothing.

The outbox settles it. With `_, opt := z0.WithPlugin(z0.Plugin{Name: "mail", Handler: z0.Handler{Func: h}})` and `z0.Run(schema.All, opt)`, **every successful write leaves one message in the same transaction as the write**.
z0 delivers each message to `h` from the running app, until `h` says it is done.

`Resources: []string{"order", "invoice"}` in the `Handler` does it for the writes of those resources only.

```text
func WithPlugin(h z0.Handler) (z0.Handler, z0.Option)
type Handler struct { Name string; Func func(ctx context.Context, api http.Handler, e z0.Event) error; Resources []string }
type Event struct { ID, Resource, RecordID string; Op z0.Op; Version int64; Actor string; At time.Time; Action, RequestID, InternalBy string; Kind z0.Kind; Via string }
```

Build an Event with keyed literals only (no positional ones), and do not compare Events with `==`: the struct is not comparable (a member that is a
slice later is no breaking change); compare `Event.ID`.

`Run` and `New` take the option. Nothing changes without it: no table, no message, no runner, and the output of `ddl` is the same as before.

- **A name that is no resource of the app is refused** (use the name, `order`, not the plural): `New` returns an error and `Run` exits 2. `serve` and `mcp` check it; `ddl` and `migrate` do not.
- The table `z0_outbox` is the same whatever the names: with a handler it exists, and a write of a resource that is not named leaves no row in it.
- A restore of a record that is not deleted writes nothing, named or not.
- A [Private](schema.md#private-resources) resource is never covered: a handler with no `Resources` leaves it out, and one that names it is refused.

## What is promised

- **Written with the write.** A create, update, patch, delete or restore that commits leaves exactly one message. One that is refused (a 4xx, a policy refusal, a conflict) or rolled back leaves none.
  - A transaction that PostgreSQL asks to run again (40001) leaves one. `POST /batch` of n changes leaves n messages in its one transaction.
  - A request repeated with the same `Idempotency-Key` writes nothing, so it leaves nothing.
  - A write a Hook makes through its `Writer` leaves its own message in the same commit, with the `RequestID` of the write that asked for it.
  - A delete is the op `delete` and its undoing is `restore`.
- **At least once.** A message is delivered until `h` returns nil, so `h` may be called twice for one message: it finished but the app died before the message was marked, or it ran longer than its lease.
  **`h` must do each effect once per event**: key every step by `Event.ID:<Name>:<step>` (see "One key for each step"). z0 cannot give exactly once at the provider.
- **A lease.** A runner claims the messages of its handler, each under a claim id of its own, for the handler's `Lease` (60 seconds unless `Handler.Lease` says otherwise), and `h`'s context ends then. After that another claim, in this app or another instance on the same database, may take it again.
  That is how a message whose app was killed is recovered. See "The clocks of a lease", below.
- **A success is never lost.** When `h` returns nil the message is delivered, even if its lease ended meanwhile and another runner holds it, has put it back to `pending` or has buried it.
  So a `dead` message can still become `delivered` by a late success, and whatever counts, alerts on or runs again `dead` messages must expect that.
  A failure of a claim that lost its lease changes nothing: the message is the new holder's to end.
- **Back-off, then dead.** When `h` returns an error (or panics), the message goes back to `pending`, due again `attempts^4` seconds after: about 1 s, 16 s, 81 s, 4 min, ...
  After the last attempt (the tenth unless `Handler.Attempts` says otherwise) it is `dead` and never claimed again.
  - The wait is 10 % more or less at random: the messages that failed together, every one of a provider that was down, do not all come back at one instant.
  - The back-off has no cap, so the attempts set how long a failing message lives: 10 attempts keep it about 4 hours (the sum of the waits, k⁴ seconds), 20 about 6.5 days, 100 about 62 years.
  - Each failure and each dead message is one `slog` line at error level with the message id and the attempt.
  - **The error text (500 characters at most) is kept in `last_error`**: it is the text of your error, so keep record data out of it.
- **No order.** Messages are taken earliest due first, but delivery order across messages is not guaranteed: a failed message is retried after the ones behind it, and instances race.
- **Housekeeping.** The runner deletes `delivered` messages older than 7 days, hourly, 1,000 rows a transaction, and asks again until fewer go. The Idempotency-Keys are purged by the app.
  `dead` messages are never deleted (they are what you look at and run again), so a handler that fails for good makes the table grow. Discard them yourself when you have read them (`discard` of `outbox_message`, below).

### What an event holds

**Ids and metadata only, never the record's data.** `h` reads the record through the app if it needs it; the record may have changed, or been deleted, since.

| Member | What it is |
|---|---|
| `Resource`, `RecordID`, `Op` | the resource, the record id, the op |
| `Version` | the version of the record after the write |
| `Actor`, `At` | the actor, the time |
| `Action` | the name of the action the write was, "" for none |
| `RequestID` | the id of the request, the `X-Request-Id` of the answer |
| `Kind` | the kind of the principal that wrote: `person`, `agent`, `service`, "" for unknown |
| `Via` | the agent it acted through, "" for none |
| `InternalBy` | the handler or plugin behind the write, `application` for the application's code, "" for a direct request |

`Kind` and `Via` are the two that [audit.md](audit.md) records beside the actor.
A handler using its `api` or `Do` as a person still leaves its name in `InternalBy` and in the trail. A route's `Do` does too.
The outbox keeps this attribution for 7 days after delivery.

### The clocks of a lease

Any number of instances on one database may run; each message is held by one claim at a time within its lease. `h`'s context ends no later than the end of the lease the claim wrote (the lease less the time since the claim).

The lease is timed by the clocks of the instances: a claim writes the end of the lease from its own clock, and another instance compares it with its own.
So a clock that runs ahead shortens the lease and makes a second delivery more frequent. Each step of `h` must be safe to run again (see "One key for each step").

**PostgreSQL's clock must not run ahead of the clock of a claiming runner by more than the lease's margin**, the time a handler leaves unused before its lease ends.
The discard of an orphan (below) compares the end of a lease, written from the runner's clock, with the database's `now()`. A database clock that is further ahead lets it delete the row of a handler that is still inside its lease.

### What a handler is given

**No actor in the context, and the API to write back through.** `h` runs with a context that holds no actor.
`api` is the handler of the app's own API, `/openapi.json` and (except under `<app> mcp` and with `WithoutMCP`) `/mcp` included. A write through it is a request like any other: the guard of the policy, the version check, the Idempotency-Key and the outbox all apply.

- **It has no standing of its own.** It is the handler's own authority (`z0.AsHandler`) unless `h` sets another with `z0.WithAuthority(ctx, z0.As(p))` on the request it makes (`z0.WithActor` is not read there), and then the policy decides what that may do.
  A policy that refuses the id answers the write-back 403, and `h` gets that status: decide whether it is a failure to retry or not.
- **What requests from outside have, it has not**: the Host check, the 30-second deadline and the `WithMiddleware` functions (the handler is your program, not a client to authenticate).
  What such a middleware puts in the context of a request, a tenant or any value of your own, is therefore **not** there for a write-back. `h` sets what the rows need, the authority with `z0.WithAuthority` and the rest with its own context values.
- **There is no `Reader` for the handler**: a read is a `GET` through `api`, under the same policy.
- **When the app stops** (`Close`, or the signal of `Run`), the handler in flight has 30 seconds to end. After that the message stays claimed until its lease ends and another runner takes it.
  The handler's context is not cancelled at `Close`: a handler that is still running goes on, with the lease as its only deadline.

## CloudEvents

To pass an event on (a queue, a webhook), marshal it: `json.Marshal(e)` is the JSON format of [CloudEvents 1.0](https://github.com/cloudevents/spec/blob/v1.0.2/cloudevents/formats/json-format.md).

```json
{"specversion":"1.0","id":"0b0f...","source":"/refund_request","type":"refund_request.approve","subject":"7c2a...",
 "time":"2026-12-04T09:30:00.000005Z","data":{"version":2,"actor":"ann","action":"approve","request_id":"5d1e..."}}
```

- `id` is `Event.ID`, the same on every delivery, so `source` with `id` is one event. Two handlers of one write get the same `id`; their `tags` may differ.
- `source` is `/<resource>`, the resource name: a relative reference, not the path of the API. `subject` is the record id; `time` is `At` in UTC.
- `type`, also `Event.Type()`, is `<resource>.<action>` for a declared action and `<resource>.<op>` for every other write (`refund_request.create`). An action may not be named like an op, so the two never meet. It has no reverse-DNS prefix.
- `data` holds `version`, `actor`, `kind`, `via`, `action`, `request_id`, `internal_by` and `tags`, each left out when empty; never the record's data. The op of an action's write is not in it.
- `Attempt` is the state of a delivery and is not in the JSON.
- There is no `datacontenttype` (JSON is implied). z0 writes the format and does not read it back: `json.Unmarshal` into a `z0.Event` is an error.

## Several handlers

`WithPlugin` may be given more than once, so that two modules each react to a write:

```text
_, billingOpt := z0.WithPlugin(z0.Plugin{Name: "billing", Handler: z0.Handler{Func: billing}})
_, searchOpt := z0.WithPlugin(z0.Plugin{Name: "search", Handler: z0.Handler{Func: search, Resources: []string{"order"}}})
z0.Run(schema.All, billingOpt, searchOpt)
```

The first result is the Handler with its registration: a plugin whose handler acts as itself keeps it for `z0.AsHandler` (below); a handler with a Func that only reacts drops it with `_`.

**A write leaves one row for each handler** whose resources include its own (all when it named none), all of the same `Event`, in the transaction of the write. Each handler has its own runners, back-off, lease and attempts.

- One that fails (error or panic) is called again alone, later (the back-off above), and no other handler of that event is called again.
- A slow handler does not delay another; a handler that keeps failing buries only its own row.
- Each handler still does each step once per event, since its own delivery may be repeated.

### Runners, lease and attempts

| Member of `Handler` | What it is | 0 means | Bounds |
|---|---|---|---|
| `Runners` | how many deliveries of that handler run at once, on this instance | 1 | at most 1024 |
| `Lease` | the handler's time for one delivery and its context's deadline | 60 seconds | 1 second to 1 hour |
| `Attempts` | how many times a message is handed to that handler before it is dead | 10 | 1 to 100 |

Any other number is refused at start (exit 2).

- **A slow provider.** One that takes 90 seconds gets `Lease: 3 * time.Minute` and is not delivered twice.
- **A payment and a mail.** A handler that calls a payment provider sets `Attempts: 3`, so that a person looks at the dead row (`SELECT * FROM z0_outbox WHERE status = 'dead'`) after three tries.
  One that sends mail sets `Attempts: 20`, and the others keep ten: only that handler's runners use its number.
- **The waits before a dead row** are, with the default: 1 s, 16 s, 81 s, 256 s (about 4 min), 625 s, 1296 s, 2401 s, 4096 s and 6561 s (about 110 min). So the tenth failure comes about 4 hours after the first.
  A `RetryAt` wait is never an attempt, the back-off still grows with the attempt, and a dead row stays dead until a retry runs it again (below). `Event.Attempt` is which delivery of its row this is, 1 for the first.
- **A handler that waits on the network, a webhook or a mail server, can have hundreds of runners.** A delivery holds no database connection while `h` runs: the claim and the end are two short transactions.
  The connection pool bounds the database, not `Runners`; each delivery costs a goroutine and what `h` holds.
- **How they claim.** Each handler has one claim loop: it claims as many due rows as deliveries are free, in one statement, and runs each in a goroutine of its own, so a claimed row never waits. An idle loop claims once a poll, whatever `Runners` is.
  Two claims never take the same row, and the order between messages of one handler is not kept with more than one runner.

## Coming back later

A handler that wants to be called again at a time (the provider says "pending, ask at 10:00") returns `z0.RetryAt(t)`, bare or wrapped (`errors.As`). The row waits, due at `t`, and nothing is logged at error.

- **A message never goes nearer to dead by waiting**: the attempt is given back. Twenty waits on a message of ten attempts leave it pending, and `Event.Attempt` does not count them.
- A `t` that is not in the future, the zero time too, means after one poll, a second: a provider that gives no time never makes a loop.
- A handler whose lease ended before it returned `RetryAt` changes nothing (a warning is logged): the row is the new holder's.

**At a shutdown** `Close` stops the claim loops, then waits for the deliveries in flight and their ends, for 30 seconds at most, before the instance leaves the registry (below).
A `Lease` can be an hour, so a handler cut off at shutdown leaves its row claimed until its lease ends, and another instance takes it then.

## Writing back

A handler that sends mail, calls a provider or keeps a record of its own often answers with a write to z0: it patches the record it was told about, or creates another.
Do it through `api`, as an actor of your choosing, with the key of the step as the `Idempotency-Key` (next section). The example below patches the task with `If-Match` the version of the event, key and all.

**The write is then made exactly once into z0** however often the event is delivered: a repeat of the same request, `If-Match` included, with the same key replays the first answer.

- **A handler that reads the version fresh before each send** checks first that its write is not there already: another version under the key is 422 `key_reused`.
- **For how long.** The retries span about 4.3 hours (the delays 1, 16, 81 ... seconds up to the ninth sum to that), and the keys are kept 24 hours, so every redelivery of the retries is covered.
- **A message run again by hand after 24 hours has lost its key.** The write is made as a new request, and when the record has moved on it answers 412 (the version of the event is stale), which `h` treats as done.
- **A write-back that creates a record has no `If-Match` to refuse it**, so a re-run after the 24 hours would create a second record: a handler that creates keeps its own record of the key.

What else to know:

- **A loop.** The write-back is a write, so it leaves an event too, and a handler that writes back on every event answers its
  own writes for ever. Skip the events of the handler's own actor: `if e.Actor == "my-bot" { return nil }`.
- **No timeout.** A write-back through `api` has no request deadline; the 60-second lease of the message bounds the handler. The write-backs share the connection pool of the app.

### As whom a handler writes

**A Handler is code with a name, and the name is the authority a row names** (`$request.handler`), with a `Func` or without. A `Func` adds an outbox subscription (the writes it is called for); the Hook is the in-transaction listener.

**The plain write-back.** With no `WithAuthority` a write through `api` is the handler's own, as `z0.AsHandler` is: no actor, the kind `z0.KindUnknown` (never a service), no `created_kind`. No request is z0 itself.
A row tells it by the name of the handler. A row that tests only `$actor.present` false still sees it as a request with no user, and a row on the kind `service` does not admit it:

```json
{"key": "invoice-mailer", "when": {"all": [
  {"field": "$request.handler", "eq": "send_invoice"}, {"field": "$request.action", "eq": "patch"}]},
 "then": {"effect": "allow"}}
```

**Acting for someone.** `z0.WithAuthority(ctx, a)` sets the authority of a write through `api`:

| Authority | What it is |
|---|---|
| `z0.AsHandlerFor(h, p)` | the handler's name with `p`'s actor, kind, scopes and token: the request's own principal, `z0.PrincipalFrom`, never one the handler builds |
| `z0.As(p)` | `p` alone, with no name |

- Both drop `p`'s `token_kind`, `auth_time` and `amr` (only a verifier sets them), so a write made with either never passes [the direct row](policy-reference.md#the-direct-row) and has no `$request.amr` or `$request.auth_age`. A replayed principal confirms nothing.
- The effect of a step that acts for someone (a flow's `call`) is sent as the run (token `run`): it has no name, and the table judges it as that principal alone.

**The engine's own writes.** Every request through `api` has `Request.Handler`, the `Name` of the handler. No request from the network has one, nor `z0.Allowed`. A `/batch` or an MCP call made through `api` carries the name like the rest of that call.

- **It changes only that decision.** Validation, constraints, hooks, the outbox, scopes and `If-Match` apply as ever, and a resource whose table has no row that reads it stays closed to the handler too.
- **A resource that a module keeps for itself** is closed to clients and open to the module by a row that names it: `{"key":"flow-engine","when":{"field":"$request.handler","eq":"z0_flow"},"then":{"effect":"allow"}}`.
- **A Hook's `Writer` keeps the name** under a write of the handler: its inner write is judged with it, so a row that names the handler admits what the Hooks of the resources it writes write too.
  `check` warns `handler_alone` for such a row with no `$request.action` atom ([policy-reference.md](policy-reference.md#a-modules-rows)). A handler's own write (`z0.Do` with `z0.AsHandler`, below) carries the same name.
- **The name is held by one handler of an app.** The start refuses a second `WithPlugin` of the same name, with a Func or without, and a name beginning `z0_` is core's alone, so no other handler can stand in for the handler that owns it.
- An `Idempotency-Key` of such a write is kept apart from every client's, whatever text a client's actor is (one that starts with the separator `\x1f` is escaped, not refused). Its outbox row carries `InternalBy`.
- **Whatever holds the `api` can write such a resource, so a handler never passes its `api` to code a client influences.**

## One key for each step

One event may make a handler do several things: charge a card, send the receipt, write back to z0. Each is a **step**, one external effect of one handler.

**Key each by `Event.ID:<Name>:<step>`** (`Name` is that of the `Handler`), for example `7b1f...:charge:1`, whether the key goes to a provider, to z0 as `Idempotency-Key` or to your own table.

- **The key names the step, not only the event.** A second step sent with the key of the first looks to the provider like a replay of it, and gets the first answer back, so the receipt is never sent and nothing says so.
- **The handler's name** keeps two handlers of one event apart (they share the actor's keys).
- **The step is a number or a word fixed in your code**, never a counter of the run, so a redelivery builds the same key.

Keep, in a table of your own, the key and the provider's answer, `effects(key primary key, answer)`. A step reads its key first and
uses the answer if the row is there; else it calls the provider with the key, then stores the row. What happens:

- **The provider answers, then the handler crashes.** The row is not stored, the message is delivered again, the step calls the
  provider with the same key, and the provider replays its first answer: no second charge. A step whose row was stored does not call.
- **The handler returns an error.** Same: the message comes back after the back-off and each step is found by its key, the ones done
  skipped, the failed one tried again.
- **Two handlers.** When one fails, only that one gets its message again. Each finds its own keys, so a step that was done is
  skipped when the same handler is called again.
- **Two runs at the same time.** After a lease ends the first run may still be going (another instance, a `Close` that lets the handler run on, a fast clock), and both runs miss the row and both call. The key alone does not stop that:
  - a provider that takes the key makes the second call a replay, and your table needs a unique key (`INSERT ... ON CONFLICT DO NOTHING`, or the primary key error read as done);
  - a target that takes no key (plain SMTP, a webhook without one) can run the step twice.
- **The provider forgets.** "The provider replays its first answer" holds only inside its key window (often 24 hours). A dead
  message you run again by hand after it may charge again: keep your own record of the answer, and read it first.

## Choosing the writes: Match

A handler that waits for one kind of write ("an invoice over 500 EUR becomes sent") would get a row for every write of its resources. `Handler.Match` lets it say, when the write is made, which writes it wants:

```text
z0.Handler{Name: "big", Func: f, Resources: []string{"invoice"}, Match: func(_ context.Context, r z0.Request) []string {
	if r.New != nil && r.Old != nil && r.New["status"] == "sent" && r.Old["status"] != "sent" {
		return []string{"sent"}
	}
	return nil
}}
```

- **What it gets.** The `Request` of the write as the table is asked it (`Resource`, `Op`, `Action`, `Actor`, `At`, `ID`, `Writers`, `Outer`, `Handler`), with `Old` the record as stored before (nil on a create) and `New` the record as stored by this write (nil on a delete).
  - On a restore `Old` is the deleted record and `New` the restored record; this differs from the table, whose `$new` is none on a restore.
  - `Old`, `New` and the records of `Outer` are without their `Secret` fields.
- **What it returns.** Tags, plain text: they reach the handler as `Event.Tags`, in order and as returned, a repeated tag kept. Keep them short: every claim of the row reads them. **Never put a `Secret` in a tag.**
  No tag (nil or empty) means no row for this handler and this write; the other handlers of the write are not affected. A handler with no `Match` gets a row for every write of its resources, with no tags.
- **When it runs.** In the transaction of the write, once for each handler that has a `Match`, after the record is stored, and again when the database makes z0 run the write again.
  The tags are those of the run that committed, and the write leaves one row.
  The decision is taken on the write's own records, never later on what the database holds then: a second write that moves the invoice on does not change the tags the first one left.
- **What it may read.** Only the `Reader` of the write's own transaction, which its context carries: `z0.ReaderFrom(ctx)`, read-only and raw (no policy applies), as a `Hook` gets it. It reads the records the write and the writes before it in a `/batch` made, and is valid only until `Match` returns.
  - No other I/O, no cache, no clock. `Match` runs on every retry of the write, so it must give the same answer for the same transaction, and be cheap.
    A read of anything but the transaction brings back the failure that deciding at delivery has: a later state fires the event.
  - An error of the Reader is the database's, so return it as it is: the write is then run again.
  - A write through its context (`z0.WriterFrom`) answers `ErrNoWriter`.
- **A failure.** A `Match` that panics, or that returns a tag holding a NUL byte or invalid UTF-8, fails the write: the client gets a logged 500 and nothing is committed, no row of another handler either. A committed write always has the rows its handlers were promised.
- **What the claim does.** Tags are payload: the claim takes rows by handler and due time and never by tag, and there is no index on tags. Select with `Match`, filter in the handler's `Func`.

## A module's own writes: z0.Do

A module that writes the records of the app's resources does not leave the outbox by hand. `z0.Do(ctx, z0.As(p), func(tx z0.Tx) error { ... })` (PostgreSQL only) runs `fn` in one SERIALIZABLE transaction.

`tx.Create`, `Update`, `Patch`, `Delete`, `Restore` and `Action` are the operations a client's write runs. So each leaves the outbox rows its write leaves, with the request of `p` for `Match`, the same ones the API's write of that request leaves.
Declare related records and write them in that transaction, or use a Hook's Writer. Send work outside the application to a handler.
The trail's `handler` and the event's `InternalBy` name the plugin or `application` for a Do as a person. The rule still sees the person's request.
Reads in a Do or a Hook see records without applying the caller's read rules or masks. Never return a raw total to a caller on that basis.

- **A Do that fails** (a refused or invalid write, a record that is not there, a database error) leaves no row, whatever `fn` does with the error. A Do that runs again after a serialization failure leaves the rows of its last run only.
- Every write of it is stamped with the one instant `z0.At(tx.Context())`. A record is written once in a Do.
- A Hook's own writes inside a Do run as the Do's authority, one level down, with `Request.Outer`. `Do` is refused inside a Hook, a `Match`, a question and another Do.
- **A Do writes no rule and no flow**, whoever it acts as, and nor does the `api` of a handler or the Writer of a Hook: a write of `decision`, `decision_version`, `flow` or `flow_version`, a request of approval about one and a vote on that request match `ErrForbidden`, before any row.
  Only a request of a person, or of an agent they let in, writes them ([policy-reference.md](policy-reference.md#who-writes-a-rule)). A Do reads them, and computes a decision, as ever.
- **A module's own SQL on the table of a declared resource leaves no outbox row**: write the resource with `z0.Do` (the analyzer `wrote` of the repository reports such SQL).

### Create unless it is there

`tx.CreateIfAbsent(resource, rec)` returns `(id, made, err)`. It makes the record as `tx.Create` does unless a live record already holds the resource's unique key; then it makes nothing and answers the id of that record with `made` false.

**Which key.** The one the resource declares. A resource with none, with several, a Part edge or a File field is refused at the first call.
`tx.CreateIfAbsentOn(resource, key, rec)` is the same call for a resource with several keys: `key` names the one to go by with the names of its columns, comma separated, in any order.
The other keys are not looked at: a record whose other key is taken ends the Do with the database's unique violation, as a `tx.Create` does.

**A taken key costs the same statements as a free one.** It leaves the store as it was (no new version, no update trigger, no outbox row), yet issues the statements a free key issues:
the same judge, Hook and checks, one statement for the key and one for the outbox rows, the `Match` of each handler run on the record to make.
So a sign-up that answers the same for a taken and a free address, to the statement, does it with this call, and only the module learns `made`.

- **The rows are asked of the record to make, never of the one that holds the key**, so write no row of the module that reads a record of such a resource. The Hook may not ask for a write (the record may not be made).
- The insert and the look for the holder are one statement (`INSERT ... ON CONFLICT DO NOTHING` and a `SELECT`, never an update).
  When the key is a partial index (live rows, a tuple's own condition) both name its predicate, so a key held only by a deleted record is free.
- Under SERIALIZABLE a concurrent uncommitted insert of the same key ends the run in 40001, and the `Do` runs again.

### Acting as the module itself

Code that has no person to act for (a purge, a cron job, a command) acts as its handler itself:

```text
m, opt := z0.WithPlugin(z0.Plugin{Name: "ledger", Handler: z0.Handler{Needs: []z0.Need{{Resource: "invoice", Op: z0.OpCreate}}}})
app, err := z0.New(schema.All, opt) // or z0.Run(schema.All, opt)
err = z0.Do(app.Context(ctx), z0.AsHandler(m), fn)
```

`m` is a Handler with no Func: it has no outbox, no table and no runner, only this authority.

- **The rows admit it by `$request.handler`**, and a row on a kind never does ([policy-reference.md](policy-reference.md#a-modules-rows)). The request has no actor, the kind `unknown` and `Request.Handler` the name. No `created_by` or `updated_by` is stamped, as for a handler's write-back.
- **The handle is the capability**: it is the Handler `WithPlugin` returned, with its registration, so code that was not given it cannot act as the handler.
  A literal or zero Handler, one of another app or one whose option was not passed is refused. A request from the network never carries the mark.
- **The name is the handler's alone**: a second `WithPlugin` of the same name, with a Func or without, and the flow engine's name are refused at the start.
- **The start checks that the table in force has a row for each `Need`** and names each that has none. For your plugin that is a warning, as it is in `check` and at activation.
  For z0's own handlers a missing row stops all three. A write the rows refuse later fails the `Do`, and is logged with the handler, the resource and the operation:

  | The write | The error | The log |
  |---|---|---|
  | the rows refuse it | `ErrForbidden`, and `ErrUndetermined` when no row spoke | error level |
  | on a record the rows do not let the handler read | `ErrNotFound`, as a person's does | warning level |

- `app.Context(ctx)` is `ctx` with the app in it, with no actor and no principal, for code outside a request that calls `Do` or `Allowed`.
- `Plugin.Start` runs `f` with that context once after the store is open and the first tables are in force, before the app serves or delivers a message, after the checks of the rows. Its error stops the start.

**A write that only the handler may make**, such as marking an address verified, is listed in `Handler.Only` (the same `Need` shape). The engine refuses it with `ErrForbidden`, before any row is asked, to every request that does not carry the handler's mark, so no row and no activation can open it.
Such a request is a person's route or `Do`, `Allowed`, a control, another Hook's Writer, or a flow step.

- The operation and the action of the write are both checked, a derived action included. Since every action is a patch to the engine, an `Only` on `OpPatch` covers each action of the resource.
- One entry has one owner, and an action may not have another owner than the patch of its resource: both are refused at the start.
- A Hook's write inside the handler's own `Do` keeps the mark, so it is the app's code acting as the handler.

### Writes over a set

`tx.DeleteWhere(resource, filters...)` and `tx.PatchWhere(resource, patch, filters...)` delete or merge-patch every live record that satisfies every filter (`Eq`, `Gt`, `Gte`, `Any`, `All`), as ONE write of the Do, and answer how many (z0-laws `SetWrite`):

- **The members** are what the authority's list with those filters returns: what its rows let it list, a filter on a field its mask hides reading that field as empty. So which records are written never tells a value the caller cannot read.
  A handler's set (`AsHandler`, `AsHandlerFor`) is every matching record as stored, and one its rows do not let it write refuses the whole: a module's set is every record it names, or nothing.
- **The judgement** of each member is the one of `tx.Delete` or `tx.Patch` of its id: the rows with the mask of a patch, the Hook, the cascade with its depth bound.
  It is made for every member on the transaction's snapshot BEFORE any of them is written, so a Hook or a row that reads the other members sees them as they were. One refusal refuses the whole and nothing is written (the error is the per-record one).
- **The writes.** Every member is written first, each once, and only then each member's event, the rows its handlers select and its cascade.
  - So a member's `Match`, the writes its Hook queues and its cascade see every member already written. A queued write that names another member of a set delete is 422 `unknown_reference`.
  - A record two members reach (a child of two) is written once, with one event.
  - Check B is judged once for the set, after every write: members that name each other go together, and a live record outside the set that names one is 409 `referenced` for the whole.
- **No cap.** No count bounds a set, and neither the members nor their cascades count against the thousand writes of a Do. The answer counts the members only, never a child of their cascade.
- **What bounds a set is time.** Each member costs about five statements (its read, the rule in force, its write, its outbox row).
  A set written in a request, through REST or a module's route, is bounded by the request's deadline (30 seconds), and one that runs past it fails whole and writes nothing. A `Do` off a request (a job, a Prune) has only the deadline of its own context.

## The table

With a handler the database needs the table `z0_outbox`. `<app> ddl` and `<app> migrate diff NAME` print and write it when the program passes the option, as `main` does; z0 never runs DDL.
The start check refuses a database without it (`table "z0_outbox" is missing`) and does not ask for it when there is no handler. `<app> mcp` delivers too, since its writes leave messages.

| Column | What it is |
|---|---|
| `id`, `handler` | the key: one row for each handler of an event, and `id` is `Event.ID` |
| `resource`, `record_id`, `op`, `version`, `actor`, `created_at`, `action`, `request_id` | the event |
| `kind`, `via` | `text`, NULL when the write had no kind or no agent (`Event.Kind`, `Event.Via`) |
| `internal_by` | `text`, the handler or code behind a write (`Event.InternalBy`), NULL for a direct request |
| `tags` | `text[]`, NULL when the `Match` of the handler returned none or the handler has none (an empty list is stored as NULL, and `Event.Tags` is nil either way) |
| `status`, `attempts`, `due_at`, `claimed_by`, `claimed_until`, `last_error` | the delivery |
| `message_id` | names the one row, a message of one handler; default `gen_random_uuid()`, and an insert never names it |
| `revision` | default 1, raised by one by every UPDATE of the row, whatever the statement sets |

- **A revision never repeats on a row**: nothing resets it and a `message_id` is never reused. The function and trigger `z0_outbox_revision` (`BEFORE UPDATE`), written with the view, raise it.
- **The indexes** are a unique one on `message_id` and a partial one on `(handler, due_at, id)` of the messages still to deliver.
  The claim takes the rows of one handler in that order, and an index without `handler` first makes the database sort every due row for each claim.
- **The view `outbox_messages`** (made by `<app> ddl`, after the table) shows the rows as the records of the core resource `outbox_message`, below.

### Run a dead message again, or forget one

The core resource `outbox_message` (the view `outbox_messages`, read-only) shows each row. It exists only in an app with a handler.
Its members are `handler`, `resource`, `record_id`, `op`, `status`, `attempts`, `due_at`, `last_error`, `action`, `request_id` and `event_id`, and its `id` is the row's `message_id`.

It is judged by the permission table in force like any resource, and it is closed until a table opens it: the first tables of an app with owners give the owners `get`, `list`, `retry` and `discard`. A row the table hides is a 404.

| Route | What it does | Scope |
|---|---|---|
| `POST /outbox_messages/{id}/retry` | puts a `dead` row back to `pending` with no attempt, so a runner claims it again | `outbox_messages:retry` |
| `POST /outbox_messages/{id}/discard` | deletes a `dead` row, or an **orphan** | `outbox_messages:discard` |

Both answer 204. A message is called again only when it is dead; never a `claimed` one.

- **An orphan** is a row of a handler that no live instance of the deployment runs (see "Instances" below), that is not `claimed` or whose lease has run out: its holder is gone, and no runner of a removed handler takes it back.
  The judgement is the database's, the same whichever instance serves the request. This is how a removed or renamed handler's rows are forgotten.
- **Retrying a flow message** keeps every [decision already made](flow.md#a-run). Each matching version has its own transaction.
  A database fault, including a lost commit reply, makes a trigger wait without spending an attempt. A refused create is logged and the scan continues with the next record.
  If a later tag fails, retrying the message picks up the unfinished work. Even a manual retry after seven days cannot turn a skipped start into a run.
- **A retry** is one statement at READ COMMITTED on that one row, and it writes no outbox row, so no handler hears of it. Its `due_at` stays: a dead row was claimed, so it is due. A late success of a holder that outlived its lease still delivers.
- **From where.** REST serves them, MCP's `run` runs the same route in process (the document offers each control to a token that holds its scope, never to a visitor), and `/batch` runs them as items. An AI acts through any of the three with its own key and the scopes of the two actions.

**When it is refused:**

| Answer | When |
|---|---|
| 409 `action_refused` | the row is as it was judged but the action may not change it: not dead, or not dead and not an orphan |
| 409 `stale` | the row changed since, by any statement: read it again |
| 412 `precondition_failed` | the `If-Match` that was sent does not match; nothing changes |
| 404 | the row is not there |
| 409 `contention`, 503 `timeout` | contention, and a write past its time, as on every route |

- **`stale`.** The statement carries the values the policy judged (`status`, `attempts`, `last_error`, `due_at`) and the row's `revision` in its `WHERE`. So without the header these guard from the read of the request to the statement.
- **`If-Match`.** The two actions take it when it is sent, and never need it (a batch item's `if_match`, the same); no answer is 428. `version`, and so the ETag, is the row's `revision`, which every change raises and nothing repeats, so the ETag is strong.
  - It fails for a row whose `revision` is another one, a validator z0 did not issue, or an empty `If-Match` (a list with no member, which no row meets: RFC 9110 §13.1.1). `If-Match: *` is no condition.
  - It is judged after the policy's question, as on every route: a refused caller is 403, never 412.

#### Many rows at once

**Bulk requeue** is a `/batch` of retries (and discards): `{"operations":[{"resource":"outbox_messages","op":"retry","id":"…"}, …]}`, no `if_match` needed (one sent is checked).

1. Each item asks for its own scope: a token that lacks one is refused 403 naming it, before anything is read.
2. Every row is read and judged in ONE read-only snapshot: the get, then the action, as for one row.
3. The statements run in order in ONE READ COMMITTED transaction, each on its own row. The first that changes nothing rolls them all back, and the batch answers that item's 404 or 409 with its `index`. A row named twice is `stale` the second time.

- `dry_run` rolls the statements back, and the binding of any request cited, which stays open.
- **A batch that mixes an action on an outbox row with any other operation** is refused 400 `invalid_batch` before anything runs: the two need two isolations.

#### Four eyes on a row

The two actions take an `approval_request` like any write: the header `Approval-Request`, MCP's `approval_request`, a batch item's member.

**The request** is made on the row (`record_id` its id, `input` `{}`), through REST, MCP or `/batch`, never in a `z0.Do`.
Its `record_version` is the row's `revision`, read in a snapshot of its own before the create's transaction opens, as the requester's get shows it. A row they may not read is `unknown_reference`, as one that is not there.

**The run** binds it in ONE SERIALIZABLE transaction that reads no outbox row (the request, its votes and the policy only).
The request must be open and of this revision, the action's question counts its votes on the row as the snapshot read it, and the request is marked used. Then the statement runs.

- A batch binds all its requests in that one transaction: one refused leaves every request as it was.
- **A statement that then finds the row changed is 409 `stale` with the request used and nothing done.**

### Instances

Each running process of the app (an instance) has a row in the table `z0_outbox_instances`: a fresh id, the names of the handlers it runs, and its last heartbeat, on PostgreSQL's clock.

- The start writes the first heartbeat before anything that can write a row (the first tables, a module's start, a request) and before the first runner, then one every 10 seconds. `Close` stops the heartbeat after the runners and deletes the row.
- **A handler is live** while some row that names it beat within the last minute (B).

So, during a rolling deploy:

- **A row of a handler that any live instance runs is never an orphan**, whichever instance serves the discard. An old instance that still runs a handler the new version removed keeps its rows, and a new handler's rows are kept from the old instances.
- **After a graceful stop** (`Close`), the rows of a handler that no other instance runs are orphans at once.
- **After a crash** they are orphans once the last heartbeat of the dead process is a minute old and the lease of its claim has run out.
  That is at most B plus the handler's `Lease` after its last beat (and the clock skew of its runners, which write the end of a lease from their own clock).
- **A deploy or a rollback that leaves no instance of a handler for longer than a minute makes that handler's rows orphans.** Nothing discards them on its own: a discard is an operator's act, judged by the permission tables.
- **A runner claims only while its own instance is live and runs the handler.** An instance whose heartbeat has stopped (a process stalled for a minute, a lost database) claims nothing until it beats again, so no lease outlives its last beat by more than B and the lease.
  Its writes are not stopped: a row it writes then is an orphan if no live instance runs its handler.
- The hourly prune of the runners deletes the rows of instances whose last heartbeat is an hour old (a crash leaves its row).
- An embedding app calls `Close` after its own server has stopped: a write after `Close` leaves a row its instance no longer runs.

The table is written and read only by single statements at READ COMMITTED, as `z0_outbox` is: no SERIALIZABLE transaction reads it. `<app> ddl` and `migrate diff` add it beside `z0_outbox`, and the start check refuses a database without it.

The claim of a handler takes its rows in `(due_at, id)` order: with the index each claim
costs a fraction of a millisecond whatever the number of rows (measured: 100,000 rows due at one instant, 32 ms per claim with
an index on `due_at` alone, which sorts them on disk, 0.06 ms with `(due_at, id)` after the handler). A database made with another index
is reported as drift by the check of the schema: replace the index by hand
(`DROP INDEX z0_outbox_due_idx`, then create it on `(handler, due_at, id)` with the same `WHERE`, as `<app> ddl` prints).

A handler that is removed or renamed leaves its rows pending and unclaimed, and the purge never deletes them: discard them as above.

**The isolation.** The runner claims, ends and purges at READ COMMITTED. No SERIALIZABLE transaction reads `z0_outbox`, so a runner never makes a write of the app fail with 40001.

- Isolation is chosen per case. These, the two actions above, the statements of `z0_outbox_instances` and the identity throttle's `attempt` rows run below SERIALIZABLE, each because no SERIALIZABLE transaction reads its table and a test keeps it so.
- For the same reason `outbox_message` is read only in a read-only transaction: the REST get and list, the two actions, and the stamp of an approval request on a row.
  A read of it in a write is refused (`z0.Do`'s `Get` and `List`, a Hook's reader, a step of a flow), and a permission table whose aggregate or list names it is refused when it is saved.

## Upgrading from v0.3.0

v0.4.0 changes the table: `handler` is a new column of the key, so one row is one message of one handler.

1. **Stop every instance of the old version.** A v0.3.0 instance on the new table answers 500 to each write of a resource with a handler.
2. Run the SQL below once, in one transaction, **with its INSERT repeated once for each handler of the app**. Put the handler's name in place of `<handler>`, and add `AND resource IN ('...')` when the handler names resources.
   The other statements run once, never once for each handler, or the first run deletes the rows the others need.
3. Deploy the new version. It refuses to start until `<app> migrate check` finds the schema as `<app> ddl` prints it.

The messages in flight, and the dead ones, become rows of each handler and are delivered again: at least once, as always. The delivered rows are forgotten.

```sql
BEGIN;
DROP INDEX z0_outbox_due_idx;
ALTER TABLE z0_outbox DROP CONSTRAINT z0_outbox_pkey, ADD COLUMN handler text, ADD COLUMN tags text[], ADD COLUMN message_id uuid NOT NULL DEFAULT gen_random_uuid();
INSERT INTO z0_outbox (id, handler, resource, record_id, op, version, actor, created_at, status, attempts, due_at, last_error, action, request_id)
  SELECT id, '<handler>', resource, record_id, op, version, actor, created_at, CASE status WHEN 'dead' THEN 'dead' ELSE 'pending' END,
         CASE status WHEN 'dead' THEN attempts ELSE 0 END, now(), last_error, action, request_id
  FROM z0_outbox WHERE handler IS NULL AND status <> 'delivered';
-- repeat the INSERT for each other handler, then:
DELETE FROM z0_outbox WHERE handler IS NULL;
ALTER TABLE z0_outbox ALTER COLUMN handler SET NOT NULL, ADD PRIMARY KEY (id, handler);
CREATE UNIQUE INDEX z0_outbox_message_id_key ON z0_outbox (message_id);
CREATE INDEX z0_outbox_due_idx ON z0_outbox (handler, due_at, id) WHERE (status = ANY (ARRAY['pending'::text, 'claimed'::text]));
CREATE OR REPLACE VIEW outbox_messages AS SELECT
  message_id AS id, (attempts * 4 + CASE status WHEN 'pending' THEN 1 WHEN 'claimed' THEN 2 WHEN 'dead' THEN 3 ELSE 4 END)::bigint AS version, created_at, created_at AS updated_at, actor AS created_by, kind AS created_kind, via AS created_via,
  NULL::text AS updated_by, NULL::timestamptz AS deleted_at, NULL::text AS deleted_by,
  handler, resource, record_id::text AS record_id, op, status, attempts::bigint AS attempts, due_at, last_error, action, request_id, id::text AS event_id
FROM z0_outbox;
COMMIT;
```

### From v0.4.0 to v0.5.0

`message_id`, `revision`, the unique index, the view `outbox_messages` and the trigger `z0_outbox_revision` are new in v0.5.0.
`<app> migrate diff` writes `ADD COLUMN revision bigint NOT NULL DEFAULT 1`, the view (whose `version` is the revision) and the function and the trigger after the table.

A database at v0.4.0 has the `handler` key already: it needs only the `ADD COLUMN message_id uuid NOT NULL DEFAULT gen_random_uuid()`, the unique index and the view.

- PostgreSQL fills the rows that are there, so `<app> migrate diff` writes the same on a live table, and an older instance that is still running keeps writing: its inserts take the default.
- **The `ADD COLUMN` of a volatile default rewrites the table under an exclusive lock**, so every write of the app waits for its length.
- **The view is absent while the file runs**, and after a failed statement until the file is run again (it is idempotent): `GET /outbox_messages` answers 500 meanwhile.
  The file runs with no transaction (`-- atlas:txmode none`, because of the `CREATE INDEX CONCURRENTLY`) and begins with `DROP VIEW IF EXISTS outbox_messages`.

## What the rows guarantee

- An event id is never reused: `Event.ID` is new for each write, and the row of a handler is `(id, handler)`.
- The tags of a row are those of its own write: `Match` is called with that write's request, in its transaction, never at delivery.
- Only a write through z0 leaves rows. A cascade of the database or SQL of your own leaves none, and no handler hears of it.
- The forgetting of old rows is for each row: it deletes the delivered rows older than a week, one by one, so the delivered row of one handler goes while a pending or dead row of another stays. A dead row is never forgotten.
- An erase ([schema](schema.md), "Erase") removes the record, not its rows. The retention pass waits 8 days after the delete, a day past the week a delivered row is kept, but a pending or dead row can outlive it.
  A handler that then reads the record finds it gone (404). **Treat a missing record as done.**
- A claim takes at most as many rows as its handler has deliveries free, in one statement (`FOR UPDATE SKIP LOCKED` in a materialized CTE, the instance's fence in the same statement).
  It takes each row once, one attempt more each, and each under a claim id of its own (a fresh UUID), never one a later claim reuses.
- Only a handler that exists claims: a removed or renamed one leaves its rows, which `discard` deletes as orphans once no live instance runs it (see "Instances").
- Every statement of a runner names the row, `(id, handler)`, and each one that ends a claim (but a success) names the claim id that holds it too, so the end of one handler's delivery never changes the row of another, or of a claim that took the message after a lease.

## Example

```go
// Package outbox declares tasks whose writes are handed to a handler: it does its effect once per event, though delivery may repeat.
package outbox

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"

	"github.com/agentum-cloud/z0"
)

// Task is a resource; every write of it leaves an event. Who may read and change a task is data, which an owner puts in force: in the tests a
// signed-in actor reads and changes the tasks they created, and the handler's write-back acts as Bot, which has no tasks of its own, so a row lets Bot act on every task.
type Task struct{ z0.Schema }

// Fields lists the fields of a task.
func (Task) Fields() []z0.Field {
	return []z0.Field{z0.String("title").MaxLen(200), z0.String("status").Optional().MaxLen(20)}
}

// Bot is the actor of the handler's own writes. The handler has no standing of its own: a policy decides what this id may do.
const Bot = "tasks-bot"

// Effects is what the handler did. A real handler writes the key of each step to its own database, and sends it as the idempotency key
// of a provider; here it is a set in memory.
type Effects struct {
	mu   sync.Mutex
	seen map[string]string
}

// Handle is the handler to give z0.WithPlugin(z0.Plugin{Name: "task_handler", Handler: z0.Handler{Func: fx.Handle, Resources: []string{"task"}}}). Delivery is at least once, so a second delivery of the same
// Event.ID changes nothing: its effect here is a write back to the task through api, as Bot, with the key of the step
// (Event.ID:task_handler:step) as the Idempotency-Key, so the write-back is made once however often the event comes. The event holds
// ids only: a handler that needs the record reads it through api.
func (f *Effects) Handle(ctx context.Context, api http.Handler, e z0.Event) error {
	if e.Actor == Bot { // the write-back below leaves an event too: a handler that answered it would write for ever
		return nil
	}
	if e.Op == z0.OpCreate {
		req := httptest.NewRequestWithContext(z0.WithAuthority(ctx, z0.As(z0.Principal{Actor: Bot})), "PATCH", "/tasks/"+e.RecordID, strings.NewReader(`{"status":"seen"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("If-Match", fmt.Sprintf(`"%d"`, e.Version))
		req.Header.Set("Idempotency-Key", e.ID+":tasks:1") // step 1 of the handler "tasks"
		w := httptest.NewRecorder()
		api.ServeHTTP(w, req)
		// 412: the record moved on, as it does when this delivery is a late repeat after the 24 hours the key is kept: done
		if w.Code/100 != 2 && w.Code != http.StatusPreconditionFailed {
			return fmt.Errorf("write back: %d %s", w.Code, w.Body)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.seen == nil {
		f.seen = map[string]string{}
	}
	if key := e.ID + ":tasks:2"; f.seen[key] == "" { // step 2: the record of your own, keyed the same way
		f.seen[key] = string(e.Op) + " " + e.Resource
	}
	return nil
}

// Done lists what was done, one entry per event.
func (f *Effects) Done() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, v := range f.seen {
		out = append(out, v)
	}
	return out
}
```

A task is created, the handler writes back its status as `tasks-bot` and skips that write's own event; the task is then patched
and deleted. Three events are handled once each (the order of delivery is not promised, so the example sorts); this is
`examples/outbox` (a module of its own that runs on a PostgreSQL: who may read a task is data, which the owner of its test puts in force):

```text
status after the create: seen
create task
delete task
patch task
```

## What it does not do

- **No exactly once at the provider**, only at least once: the key of each step is yours to keep.
- **No consumer outside the app.** Each handler of the app has its own row of a write and its own retries, so one that keeps
  failing holds back no other (see "Several handlers"). A consumer that is not a handler of the app is a second program on the
  same table. A nil `h` is refused: `New` returns an error and `Run` exits 2.
- **No throughput beyond the database's.** Each delivery is two short transactions (its share of a claim, its end). A backlog of `pending` messages grows whenever the writes outrun that rate, until they stop.
  - A handler whose `h` waits on the network is bounded by `Runners` over its wait: 1,000 messages of an `h` that takes a second, with `Runners: 256`, are delivered in about 4 s on one instance, through a pool of 4 connections.
  - Measured with one delivery at a time and the claim at SERIALIZABLE (before v0.5.0), and not again since: 1,850 to 2,100 messages a second when nothing else writes, 416 to 449 a second under a write load on a direct connection, 138 a second under that load through PgBouncer.
- **No data in the message, no ordering, no per-message settings.** The poll (1 s)
  is fixed; the attempts, the lease and the runners are those of each handler.
