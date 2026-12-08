# Outbox: change events, delivered

A write often has a consequence outside the database: send an email, call a provider, update a search index. If the
program does it after the commit and crashes between the two, the consequence is lost; if it does it before and the
transaction rolls back, it was done for nothing. The outbox settles it: with `z0.WithHandler(z0.Handler{Name: "mail", Func: h})`, **every successful write
leaves one message in the same transaction as the write**, and z0 delivers each message to `h` from the running app, until
`h` says it is done. `Resources: []string{"order", "invoice"}` in the `Handler` does it for the writes of those resources only.

```text
func WithHandler(h z0.Handler) z0.Option
type Handler struct { Name string; Func func(ctx context.Context, api http.Handler, e z0.Event) error; Resources []string }
type Event struct { ID, Resource, RecordID string; Op z0.Op; Version int64; Actor string; At time.Time; Move, RequestID, InternalBy string }
```

Build an Event with keyed literals only (no positional ones), and do not compare Events with `==`: the struct is not comparable (a member that is a
slice later is no breaking change); compare `Event.ID`.

`Run` and `New` take the option. Nothing changes without it: no table, no message, no runner, and the output of `ddl` is the
same as before. A name that is no resource of the app (use the name, `order`, not the plural) is refused: `New` returns an
error and `Run` exits 2 (`serve` and `mcp` check it; `ddl` and `migrate` do not). The table `z0_outbox` is the same whatever the names: with a handler it exists, and a write of a
resource that is not named leaves no row in it. A restore of a record that is not deleted writes nothing, named or not.

## What is promised

- **Written with the write.** A create, update, patch, delete or restore that commits leaves exactly one message; one that
  is refused (a 4xx, a policy refusal, a conflict) or rolled back leaves none. A transaction that PostgreSQL asks to run again
  (40001) leaves one. `POST /batch` of n changes leaves n messages in its one transaction. A request repeated with the same
  `Idempotency-Key` writes nothing, so it leaves nothing. A write a Hook makes through its `Writer` leaves its own message in the same commit, with the `RequestID` of the write that asked for it. A delete is the op `delete` and its undoing is `restore`.
- **At least once.** A message is delivered until `h` returns nil. `h` may be called twice for one message (it finished but
  the app died before the message was marked, or it ran longer than its lease), so **`h` must do each effect once per
  event**: key every step by `Event.ID:<Name>:<step>` (see "One key for each step"). z0 cannot give exactly once at the
  provider.
- **Ids and metadata only.** An `Event` names the resource, the record id, the op, the version of the record after the write,
  the actor, the time, the name of the move the write was (`Move`, "" for none), the id of the request (`RequestID`, the
  `X-Request-Id` of the answer) and, for a write made through the `api` of a handler (below), that handler's name (`InternalBy`, "" for any other write: the trail by which an audit tells the engine's own writes from a service's, for as long as the outbox row lives: it exists only for a resource some handler covers, and is deleted 7 days after delivery). It never holds the record's data: `h` reads the record through the app if it needs it (the record
  may have changed, or been deleted, since).
- **A lease.** A runner claims one message of its handler for the handler's `Lease` (60 seconds unless `Handler.Lease` says otherwise), and `h`'s context ends then. After that another runner, in this
  app or another instance on the same database, may claim it again: that is how a message whose app was killed is recovered.
  Any number of instances on one database may run; each message is held by one runner at a time within its lease. The lease
  is timed by the clocks of the instances (a claim writes the end of the lease from its own clock, and another instance
  compares it with its own), so a clock that runs ahead shortens the lease and makes a second delivery more frequent; each
  step of `h` must be safe to run again (see "One key for each step").
- **A success is never lost.** When `h` returns nil the message is delivered, even if its lease ended meanwhile and another
  runner holds it, has put it back to `pending` or has buried it: a `dead` message can still become `delivered` by a late
  success. Whatever counts, alerts on or runs again `dead` messages must expect that. A failure of a runner that lost its
  lease changes nothing: the message is the new holder's to end.
- **Back-off, then dead.** When `h` returns an error (or panics), the message goes back to `pending`, due again `attempts^4`
  seconds after: 1 s, 16 s, 81 s, 4 min, ... After the last attempt (the tenth unless `Handler.Attempts` says otherwise) it is `dead` and never claimed again. Each failure and each
  dead message is one `slog` line at error level with the message id and the attempt. The error text (500 characters at most)
  is kept in `last_error`: it is the text of your error, so keep record data out of it.
- **No order.** Messages are taken earliest due first, but delivery order across messages is not guaranteed (a failed
  message is retried after the ones behind it, and instances race).
- **No actor in the context, and the API to write back through.** `h` runs with a context that holds no actor. `api` is the
  handler of the app's own API, `/openapi.json` and (except under `<app> mcp` and with `WithoutMCP`) `/mcp` included, without the Host check, the 30-second deadline and the
  `WithMiddleware` functions of requests from outside (the handler is your program, not a client to authenticate). What such a middleware puts in the context of a request, a tenant
  or any value of your own, is therefore **not** there for a write-back: `h` sets what the rows need, the actor with
  `z0.WithActor` and the rest with its own context values. A write
  through `api` is a request like any other: the guard of the policy, the version check, the Idempotency-Key and the outbox
  all apply, and it has **no standing of its own**: it is the anonymous actor unless `h` sets one with
  `z0.WithActor(ctx, id)` on the request it makes, and then the policy decides what that id may do. A policy that refuses the
  id answers the write-back 403, and `h` gets that status: decide whether it is a failure to retry or not. There is no `Reader`
  for the handler: a read is a `GET` through `api`, under the same policy. When the app stops (`Close`, or the signal of `Run`),
  the handler in flight has 30 seconds to end; after that the message stays claimed until its lease ends and another runner
  takes it. The handler's context is not cancelled at `Close`: a handler that is still running goes on, with the lease as its
  only deadline.
- **Housekeeping.** The runner deletes `delivered` messages older than 7 days, hourly. `dead` messages are never deleted
  (they are what you look at and run again), so a handler that fails for good makes the table grow; delete them yourself when
  you have read them. The Idempotency-Keys are purged by the app as before.

## CloudEvents

To pass an event on (a queue, a webhook), marshal it: `json.Marshal(e)` is the JSON format of [CloudEvents 1.0](https://github.com/cloudevents/spec/blob/v1.0.2/cloudevents/formats/json-format.md) (Experimental).

```json
{"specversion":"1.0","id":"0b0f...","source":"/refund_request","type":"refund_request.approve","subject":"7c2a...",
 "time":"2026-12-04T09:30:00.000005Z","data":{"version":2,"actor":"ann","move":"approve","request_id":"5d1e..."}}
```

- `id` is `Event.ID`, the same on every delivery, so `source` with `id` is one event. Two handlers of one write get the same `id`; their `tags` may differ.
- `source` is `/<resource>`, the resource name: a relative reference, not the path of the API. `subject` is the record id; `time` is `At` in UTC.
- `type`, also `Event.Type()`, is `<resource>.<move>` for a declared move and `<resource>.<op>` for every other write (`refund_request.create`). A move may not be named like an op, so the two never meet. It has no reverse-DNS prefix.
- `data` holds `version`, `actor`, `move`, `request_id`, `internal_by` and `tags`, each left out when empty; never the record's data. The op of a move write is not in it. `Attempt` is the state of a delivery and is not in the JSON.
- There is no `datacontenttype` (JSON is implied). z0 writes the format and does not read it back: `json.Unmarshal` into a `z0.Event` is an error.

## Several handlers

`WithHandler` may be given more than once, so that two modules each react to a write: `z0.Run(schema.All, z0.WithHandler(z0.Handler{Name: "billing", Func: billing}), z0.WithHandler(z0.Handler{Name: "search", Func: search, Resources: []string{"order"}}))`. A write leaves **one row for each handler** whose resources include its own (all when it named none), all of the same `Event`, in the transaction of the write. Each handler has its own runners and its own back-off, lease and attempts (ten unless `Handler.Attempts` says otherwise): one that fails (error or panic) is called again alone, later (the back-off above), and no other handler of that event is called again. A slow handler does not delay another; a handler that keeps failing buries only its own row. Each handler still does each step once per event, since its own delivery may be repeated.

`Handler.Runners` (0 means 1, at most 16) is how many deliveries of that handler run at once, on this instance: two runners never take the same row, and the order between messages of one handler is not kept with more than one. `Handler.Lease` (0 means 60 seconds, from 1 second to 1 hour) is the handler's time for one delivery and its context's deadline: a payment provider that takes 90 seconds gets `Lease: 3 * time.Minute` and is not delivered twice. `Handler.Attempts` (0 means 10, from 1 to 100) is how many times a message is handed to that handler before it is dead, and only that handler's runners use it: a handler that calls a payment provider sets `Attempts: 3`, so that a person looks at the dead row (`SELECT * FROM z0_outbox WHERE status = 'dead'`) after three tries, while a handler that sends mail sets `Attempts: 20` and the others keep ten. Any other number is refused at start (exit 2). A `RetryAt` wait is never an attempt, the back-off still grows with the attempt, and a dead row stays dead until the `UPDATE` below runs it again. The waits before a dead row are, with the default: 1 s, 16 s, 81 s, 256 s (about 4 min), 625 s, 1296 s, 2401 s, 4096 s and 6561 s (about 110 min), so the tenth failure comes about 4 hours after the first. `Event.Attempt` is which delivery of its row this is, 1 for the first.

## Coming back later

A handler that wants to be called again at a time (the provider says "pending, ask at 10:00") returns `z0.RetryAt(t)`, bare or wrapped (`errors.As`). The row waits, due at `t` (a `t` that is not in the future, the zero time too, means after one poll, a second: a provider that gives no time never makes a loop); the attempt is given back, nothing is logged at error, and a message never goes nearer to dead by waiting: twenty waits on a message of ten attempts leave it pending, and `Event.Attempt` does not count them. A handler whose lease ended before it returned `RetryAt` changes nothing (a warning is logged): the row is the new holder's.

`Close` waits for the handlers in flight, of every runner, for 30 seconds at most; a `Lease` can be an hour, so a handler cut off at shutdown leaves its row claimed until its lease ends, and another instance takes it then. The keys of the steps are the next section.

## Writing back

A handler that sends mail, calls a provider or keeps a record of its own often answers with a write to z0: it patches the
record it was told about, or creates another. Do it through `api`, as an actor of your choosing, with the key of the step as the
`Idempotency-Key` (next section): the example below patches the task with `If-Match` the version of the event, key and all. The write is then
made **exactly once into z0** however often the event is delivered: a repeat of the same request, `If-Match` included, with the same key replays the first answer. A handler that reads the
version fresh before each send checks first that its write is not there already: another version under the key is 422
`key_reused`. The
retries span about 4.3 hours (the delays 1, 16, 81 ... seconds up to the ninth sum to that), and the keys are kept 24 hours, so
every redelivery of the retries is covered. A message run again by hand after 24 hours has lost its key: the write is made as
a new request, and when the record has moved on it answers 412 (the version of the event is stale), which `h` treats as done. A
write-back that creates a record has no `If-Match` to refuse it, so a re-run after the 24 hours would create a second record: a
handler that creates keeps its own record of the key.

- **A loop.** The write-back is a write, so it leaves an event too, and a handler that writes back on every event answers its
  own writes for ever. Skip the events of the handler's own actor: `if e.Actor == "my-bot" { return nil }`.
- **The engine's own writes.** Every request through `api` has `Request.Internal` set and `Request.Handler` the `Name` of the handler, and
  no request from the network has either (nor a Hook's `Writer`, which shows it on `req.Outer`, nor `z0.Allowed`; a `/batch` or an MCP call
  made through `api` is marked like the rest of that call). A resource that a module keeps for itself is closed to clients and open to the
  module by a row that names both: `{"key":"flow-engine","when":{"all":[{"field":"$request.internal","eq":true},{"field":"$request.handler","eq":"flow"}]},"then":{"effect":"allow"}}`. A row that tests `$request.internal` alone opens the resource to every handler of
  every module. The name is the authority a row names, and a name is held by one handler or module of an app: the start refuses a second `WithHandler` of the same name, or a `WithModule` of it, so no other handler can stand in for the module that owns it. A module's own write (`z0.Do` with `z0.AsModule`, below) carries the same two members, with the module's name. It changes only that decision: validation, constraints, hooks, the outbox, scopes and `If-Match` apply as ever, the principal
  of the call is the one it had (`WithPrincipal`, `WithActor` or the system; a person or an agent is lowered to a service), and a resource whose
  table has no row that reads it stays closed to the handler too. An `Idempotency-Key` of such a write is kept apart from every client's (whatever text a client's actor is: one that starts with the separator `\x1f` is escaped, not refused), and its outbox
  row carries `InternalBy`. Whatever holds the `api` can write such a resource, so a handler never passes its `api` to code a client influences.
  The effect of a step that acts for someone (a flow's `call`) is sent through `api` with `z0.WithoutInternal(ctx)` as well as `WithPrincipal`:
  it has neither mark and the table judges it as that principal alone. The documented use always has a principal: a `WithoutInternal` write with none runs as a service with no actor, and its Idempotency-Key is kept under the owner `''` that the clients with no actor share.
- **The plain write-back.** No request is z0 itself. A write-back through `api` without `WithPrincipal` and without `WithActor` has no actor and the kind `z0.KindService`: a row tells it by `$request.handler`, the name of the handler, for example `{"key":"invoice-mailer","when":{"all":[{"field":"$request.handler","eq":"send_invoice"},{"field":"$request.action","eq":"patch"}]},"then":{"effect":"allow"}}`, and a row that tests only `$actor.present` false still sees it as a request with no user. With `WithPrincipal` it carries that principal's kind, at most a service.
- **No timeout.** A write-back through `api` has no request deadline; the 60-second lease of the message bounds the handler. The
  write-backs share the connection pool of the app.

## One key for each step

One event may make a handler do several things: charge a card, send the receipt, write back to z0. Each is a **step**, one
external effect of one handler. Key each by `Event.ID:<Name>:<step>` (`Name` is that of the `Handler`), for example `7b1f...:charge:1`, whether the key goes to a
provider, to z0 as `Idempotency-Key` or to your own table. The key must name the step, not only the event: a second step sent
with the key of the first looks to the provider like a replay of it, and gets the first answer back, so the receipt is never sent
and nothing says so. The handler's name keeps two handlers of one event apart (they share the actor's keys), and the step is a
number or a word fixed in your code, never a counter of the run, so a redelivery builds the same key.

Keep, in a table of your own, the key and the provider's answer, `effects(key primary key, answer)`. A step reads its key first and
uses the answer if the row is there; else it calls the provider with the key, then stores the row. What happens:

- **The provider answers, then the handler crashes.** The row is not stored, the message is delivered again, the step calls the
  provider with the same key, and the provider replays its first answer: no second charge. A step whose row was stored does not call.
- **The handler returns an error.** Same: the message comes back after the back-off and each step is found by its key, the ones done
  skipped, the failed one tried again.
- **Two handlers.** When one fails, only that one gets its message again. Each finds its own keys, so a step that was done is
  skipped when the same handler is called again.
- **Two runs at the same time.** After a lease ends the first run may still be going (another instance, a `Close` that lets the
  handler run on, a fast clock), and both runs miss the row and both call. The key alone does not stop that: a provider that takes
  the key makes the second call a replay, and your table needs a unique key (`INSERT ... ON CONFLICT DO NOTHING`, or the
  primary key error read as done); a target that takes no key (plain SMTP, a webhook without one) can run the step twice.
- **The provider forgets.** "The provider replays its first answer" holds only inside its key window (often 24 hours). A dead
  message you run again by hand after it may charge again: keep your own record of the answer, and read it first.

## Choosing the writes: Match

A handler that waits for one kind of write ("an invoice over 500 EUR becomes sent") would get a row for every write of its resources. `Handler.Match` (Experimental) lets it say, when the write is made, which writes it wants: `z0.Handler{Name: "big", Func: f, Resources: []string{"invoice"}, Match: func(_ context.Context, r z0.Request) []string { if r.New != nil && r.Old != nil && r.New["status"] == "sent" && r.Old["status"] != "sent" { return []string{"sent"} }; return nil }}`.

- **What it gets.** The `Request` of the write as the table is asked it (`Resource`, `Op`, `Move`, `Actor`, `At`, `ID`, `Writers`, `Outer`, `Internal`), with `Old` the record as stored before (nil on a create) and `New` the record as stored by this write (nil on a delete). On a restore `Old` is the deleted record and `New` the restored record; this differs from the table, whose `$new` is none on a restore. `Old`, `New` and the records of `Outer` are without their `Secret` fields.
- **What it returns.** Tags, plain text: they reach the handler as `Event.Tags`, in order and as returned, a repeated tag kept. Keep them short: every claim of the row reads them. No tag (nil or empty) means no row for this handler and this write; the other handlers of the write are not affected. A handler with no `Match` gets a row for every write of its resources, with no tags.
- **When it runs.** In the transaction of the write, once for each handler that has a `Match`, after the record is stored, and again when the database makes z0 run the write again (the tags are those of the run that committed, and the write leaves one row). The decision is taken on the write's own records, never later on what the database holds then: a second write that moves the invoice on does not change the tags the first one left.
- **What it may read.** Its context carries the `Reader` of the write's own transaction: `z0.ReaderFrom(ctx)` is read-only and raw (no policy applies), as a `Hook` gets it, and reads the records the write and the writes before it in a `/batch` made. It is valid only until `Match` returns; an error of the Reader is the database's, so return it as it is (the write is then run again). It may read through that Reader only: no other I/O, no cache, no clock. `Match` runs on every retry of the write, so it must give the same answer for the same transaction, and be cheap: a read of anything but the transaction brings back the failure that deciding at delivery has (a later state fires the event). A write through its context (`z0.WriterFrom`) answers `ErrNoWriter`. Never put a `Secret` in a tag: the column is plain text.
- **A failure.** A `Match` that panics, or that returns a tag holding a NUL byte or invalid UTF-8, fails the write: the client gets a logged 500 and nothing is committed, no row of another handler either. A committed write always has the rows its handlers were promised.
- **What the claim does.** Tags are payload: the claim takes rows by handler and due time as before and never by tag, and there is no index on tags. Select with `Match`, filter in the handler's `Func`.

## A module's own writes: z0.Do

A module that writes the records of the app's resources does not leave the outbox by hand: `z0.Do(ctx, z0.As(p), func(tx z0.Tx) error { ... })` (Experimental, PostgreSQL only) runs `fn` in one SERIALIZABLE transaction, and `tx.Create`, `Update`, `Patch`, `Delete`, `Restore` and `Move` are the operations a client's write runs, so each leaves the outbox rows its write leaves, with the request of `p` for `Match`, the same ones the API's write of that request leaves. The module's own tables are written through `tx.SQL()` in the same transaction. A Do that fails (a refused or invalid write, a record that is not there, a database error) leaves no row and no private write, whatever `fn` does with the error; a Do that runs again after a serialization failure leaves the rows of its last run only; every write of it is stamped with the one instant `z0.At(tx.Context())`. A Hook's own writes inside a Do run as the Do's authority, one level down, with `Request.Outer`. `Do` is refused inside a Hook, a `Match`, a question and another Do; a record is written once in a Do. `Wrote` below stays for a write the engine does not run.

`tx.CreateIfAbsent(resource, rec)` returns `(id, made, err)` (Experimental): it makes the record as `tx.Create` does unless a live record already holds the resource's unique key (the one the resource declares; a resource with none, with several, a Part edge or a File field is refused at the first call; `tx.CreateIfAbsentOn(resource, key, rec)` is the same call for a resource with several keys, `key` naming the one to go by with the names of its columns, comma separated, in any order, and the other keys are not looked at: a record whose other key is taken ends the Do with the database's unique violation, as a `tx.Create` does), and then it makes nothing and answers the id of that record with `made` false. The insert and the look for the holder are one statement (`INSERT ... ON CONFLICT DO NOTHING` and a `SELECT`, never an update), and when the key is a partial index (live rows, a tuple's own condition) both name its predicate, so a key held only by a deleted record is free. A taken key leaves the store as it was (no new version, no update trigger, no outbox row) yet issues the statements a free key issues: the same judge, Hook, checks, one statement for the key and one for the outbox rows, the `Match` of each handler run on the record to make, so a sign-up that answers the same for a taken and a free address, to the statement, does it with this call, and only the module learns `made`. The rows are asked of the record to make, never of the one that holds the key, so write no row of the module that reads a record of such a resource. The Hook may not ask for a write (the record may not be made). Under SERIALIZABLE a concurrent uncommitted insert of the same key ends the run in 40001 and the `Do` runs again.

Code that has no person to act for (a purge, a cron job, a command) acts as the module itself: `m, opt := z0.WithModule("ledger", z0.Need{Resource: "invoice", Op: z0.OpCreate})` registers it with the app (`z0.Run(schema.All, opt)`) and hands back the handle `m`, and `z0.Do(app.Context(ctx), z0.AsModule(m), fn)` runs as it (Experimental). The request has no actor, the kind `unknown`, `Request.Internal` true and `Request.Handler` the name, so the rows of the resource admit it by `$request.handler` and a row on a kind never does ([policy.md](policy.md#a-modules-rows)); no `created_by` or `updated_by` is stamped, as for a handler's write-back. The handle is the capability: it has no exported member and is not made from a name, so code that was not given it cannot act as the module, and a zero handle, one of another app or one whose option was not passed is refused. A request from the network never carries the mark. The name is the module's alone: `WithHandler` of the same name, a second `WithModule` of it and the flow engine's name are refused at the start. The start checks that the table in force has a row for each `Need` and names each that has none; a write the rows refuse later fails the `Do` with `ErrForbidden` (and `ErrUndetermined` when no row spoke) and is logged at error level with the module, the resource and the operation; a write on a record the rows do not let the module read fails with `ErrNotFound`, as a person's does, and is logged at warning level the same way. `app.Context(ctx)` is `ctx` with the app in it, with no actor and no principal, for code outside a request that calls `Do`, `Allowed` or `Wrote`. `z0.WithStart(f)` runs `f` with that context once after the store is open and the seeds are in force, before the app serves or delivers a message, after the checks of the rows; its error stops the start.

## A module's own SQL writes: z0.Wrote

A module that writes a resource's table by its own SQL goes round the engine, so no handler would hear it (`contrib/identity` does not: it writes `users` and its other resources with `z0.Do`, [its events](identity.md), "Events of the user", and a check of the repository keeps its own SQL off those tables). `z0.Wrote(ctx, tx, req)` (Experimental, PostgreSQL only) is the one step a write of core does after its row, given to the module: in `tx`, the transaction of its own write, it runs the `Match` of each handler of `req.Resource` and inserts the rows of the ones that select the write, the same rows a write of core leaves. The rows are seen after `tx` commits and are gone when it rolls back; a module that runs `tx` again after a serialization failure calls `Wrote` inside the function it runs again.

- **What the module says.** `Resource`, `Op` (`OpCreate`, `OpUpdate`, `OpPatch`, `OpDelete` or `OpRestore`), the record (the `id` of `Old`, or of `New` for a create), `Old` (the record before the write, as the store returns a record: `version` as an integer or a `json.Number`), and `Actor` when `ctx` has none (a sign-up: the actor is then a person). `Wrote` takes these as given: the module is trusted code of the process, and one that lies in `Old` (other than `id` and `version`) or in `Actor` shows a handler a false `Old` or actor.
- **What core takes itself.** `New` is read from `tx` by the id, whatever `req.New` holds; `Old` keeps only the declared and the system fields (a hash a JOIN added never reaches `Match`) and its `version` must be that of the record less one (a create has no `Old`): else an error and nothing is written. The request id, the actor of `ctx` (with its `Via` and kind), `Internal`, `Handler`, the `Move` (derived as for core) and `At` (the row's `updated_at`; `deleted_at` for a delete) are core's; `Outer`, `Writers` and `IncludeDeleted` are empty. `Match` is given the request as for a write of core and its `Old` and `New` are without their `Secret` fields.
- **Refused.** A `ctx` that is not one of a request of the app (or derived from one: a handler's, a public path's: the module's code a CLI runs, such as `init --owner`, has none and does not call `Wrote`; the first owner is made before a handler can match), a resource the app does not have, an `Op` that is no write, a record `tx` does not hold. An app with no handler for the resource: nil, nothing written, nothing read.
- **Time.** One INSERT writes all the rows of the write, and it is issued for none as well, so what `Wrote` costs does not tell how many handlers selected the write: a sign-up of a new address and of a taken one are not told apart by it (the test counts statements and rows, never time).
- **A write that is not made: `z0.PadWrote(ctx, tx, req)`** (Experimental). A `Match` may read from the transaction (the flow engine's does), so the work of a write depends on what the Matches read, and a module that answers the same whether it wrote or not (a sign-up of a taken address) cannot count that work by hand. `PadWrote` takes the request the module would give `Wrote` for a create, reads the record of a made-up id, runs the same Matches of the same handlers on a record of the shape of a stored one (a new id, version 1, the instant of the request, every declared field of the resource that a create does not leave NULL, with its `Default` or a made-up value of its type; an Optional field with no `Default` has no key, as a NULL column has none in a stored record, but a Generated field has a made-up value of its type, as the database gives it one; `created_by`, `created_kind` and `created_via` of the actor `Wrote` takes (the principal of the context, else `req.Actor` as a person; none for an empty one), as the store stamps a create; and the members of `req.New` as the module gave them, a nil one meaning NULL, which win over all of these: pass the values your real write sets, so a `Match` that reads or branches on a field does the same work in both cases; a module whose own `INSERT` leaves a Generated column NULL passes nil for it, and one that sets another system column, such as `updated_by`, passes its value), and issues the statement of the rows with none: nothing is left in the outbox. The two cases ask the database the same by construction, whatever a `Match` reads. Only an `OpCreate` is padded; the other checks and errors are those of `Wrote`. A `Match` that panics is logged once, as for `Wrote`, in both cases.
- **A handler with no `Resources`** gets every resource, so from the day a module calls `Wrote` for `user` it hears the sign-ups and the verified addresses; a `Match` that panics on a `user` (or answers a tag that cannot be kept) does not fail the sign-up and is logged once as for core: its handler gets one row, born dead (`status` `dead`, `last_error` `match_failed`, no tags, written by the same one statement as the other rows), so it is in the operator's dead list and the handler never runs on it; the other handlers keep their rows. A write of core is unchanged: its `Match` that panics fails it. The sign-up answers the same for a new and a taken address, which a 500 for the new one only would not.
- **Read.** `Wrote` only inserts into `z0_outbox`: claiming, ending and purging stay READ COMMITTED and no SERIALIZABLE transaction reads the table. The module's pool is the database of the app; on another database the rows are never delivered.
- **What it does not catch.** A statement that writes the table and does not call `Wrote` leaves no row: write the resource with `z0.Do` where you can (the analyzer `wrote` of the repository reports a module's own SQL on the table of a declared resource).

## The table

With a handler the database needs the table `z0_outbox` (id, handler, resource, record_id, op, version, actor, created_at, status,
attempts, due_at, claimed_by, claimed_until, last_error, action, request_id, tags, internal_by, and a partial index on `(handler, due_at, id)` of the messages still to deliver:
the claim takes the rows of one handler in that order, and an index without `handler` first makes the database sort every due row for each claim). The key is `(id, handler)`: one row for each handler of an event, and `id` is `Event.ID`.
`internal_by` is `text`, NULL for a write that was not made through a handler's `api` (`Event.InternalBy`). `tags` is `text[]`, NULL when the `Match` of the handler returned none or the handler has none (an empty list is stored as NULL, and `Event.Tags` is nil either way). `<app> ddl` and `<app> migrate diff NAME` print and write it when the program passes the option, as `main` does; the start
check refuses a database without it (`table "z0_outbox" is missing`) and does not ask for it when there is no handler. z0
never runs DDL. `<app> mcp` delivers too, since its writes leave messages.

To run a dead message again, by hand, or all of them at once. A row is one handler's: name the handler, or the rows of the event's other handlers, which were delivered, are called again too.

```text
UPDATE z0_outbox SET status = 'pending', attempts = 0, due_at = now(), claimed_by = NULL, claimed_until = NULL WHERE id = '...' AND handler = '...';
UPDATE z0_outbox SET status = 'pending', attempts = 0, due_at = now(), claimed_by = NULL, claimed_until = NULL WHERE status = 'dead' AND last_error IS DISTINCT FROM 'match_failed';
```

A row with `last_error` `match_failed` is an alarm for the operator, not a message: `Wrote` leaves it, born dead, for a handler whose `Match` failed, and the `Match` is that handler's filter, so delivering the row would deliver an event the filter never approved. Read it, fix the `Match`. The second statement above leaves it dead, and no claim ever takes a row with that `last_error`, whatever its status. Only `Wrote` writes it: a handler that returns an error whose text is exactly `match_failed` has it kept as `handler: match_failed`, so its row is still retried and requeued.

The second sets one `due_at` on every dead row, and the claim of a handler takes its rows in `(due_at, id)` order: with the index each claim
costs a fraction of a millisecond whatever the number of rows (measured: 100,000 rows due at one instant, 32 ms per claim with
an index on `due_at` alone, which sorts them on disk, 0.06 ms with `(due_at, id)` after the handler). A database made with another index
is reported as drift by the check of the schema: replace the index by hand
(`DROP INDEX z0_outbox_due_idx`, then create it on `(handler, due_at, id)` with the same `WHERE`, as `<app> ddl` prints).

A handler that is removed or renamed leaves its rows pending and unclaimed for ever, and the purge never deletes them: `DELETE FROM z0_outbox WHERE handler = '<old name>'`.

## Upgrading from v0.3.0

v0.4.0 changes the table: `handler` is a new column of the key, so one row is one message of one handler. Stop every instance of the
old version first (a v0.3.0 instance on the new table answers 500 to each write of a resource with a handler). Run the SQL
below once, in one transaction, with its INSERT repeated once for each handler of the app (put the handler's name in place of `<handler>`, and add `AND resource IN ('...')` when
the handler names resources): the other statements run once, never once for each handler, or the first run deletes the rows the others need. Then deploy the new version. The messages in flight, and the dead ones, become rows of each handler and are delivered again: at least once, as always.
The delivered rows are forgotten. The new version refuses to start until `<app> migrate check` finds the schema as `<app> ddl` prints it.

```sql
BEGIN;
DROP INDEX z0_outbox_due_idx;
ALTER TABLE z0_outbox DROP CONSTRAINT z0_outbox_pkey, ADD COLUMN handler text, ADD COLUMN tags text[];
INSERT INTO z0_outbox (id, handler, resource, record_id, op, version, actor, created_at, status, attempts, due_at, last_error, action, request_id)
  SELECT id, '<handler>', resource, record_id, op, version, actor, created_at, CASE status WHEN 'dead' THEN 'dead' ELSE 'pending' END,
         CASE status WHEN 'dead' THEN attempts ELSE 0 END, now(), last_error, action, request_id
  FROM z0_outbox WHERE handler IS NULL AND status <> 'delivered';
-- repeat the INSERT for each other handler, then:
DELETE FROM z0_outbox WHERE handler IS NULL;
ALTER TABLE z0_outbox ALTER COLUMN handler SET NOT NULL, ADD PRIMARY KEY (id, handler);
CREATE INDEX z0_outbox_due_idx ON z0_outbox (handler, due_at, id) WHERE (status = ANY (ARRAY['pending'::text, 'claimed'::text]));
COMMIT;
```

## What the rows guarantee

- An event id is never reused: `Event.ID` is new for each write, and the row of a handler is `(id, handler)`.
- The tags of a row are those of its own write: `Match` is called with that write's request, in its transaction, never at delivery.
- Only a write through z0 leaves rows. A cascade of the database or SQL of your own leaves none, and no handler hears of it.
- The forgetting of old rows is for each row: it deletes the delivered rows older than a week, one by one, so the delivered row of one handler goes while a pending or dead row of another stays. A dead row is never forgotten.
- A runner claims one row at a time: there is no claim of a batch.
- Only a handler that exists claims: a removed or renamed one leaves its rows (see above).
- Every statement of a runner names the row, `(id, handler)`, and each one that ends a claim (but a success) names the runner that holds it too, so the end of one handler's delivery never changes the row of another or of a runner that took the message after a lease.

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

// Task is a resource; every write of it leaves an event. Who may read and change a task is data: policy/seed.json (a signed-in actor reads and
// changes the tasks they created; the handler's write-back acts as Bot, which has no tasks of its own, so a row lets Bot act on every task).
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

// Handle is the handler to give z0.WithHandler(z0.Handler{Name: "task_handler", Func: fx.Handle, Resources: []string{"task"}}). Delivery is at least once, so a second delivery of the same
// Event.ID changes nothing: its effect here is a write back to the task through api, as Bot, with the key of the step
// (Event.ID:task_handler:step) as the Idempotency-Key, so the write-back is made once however often the event comes. The event holds
// ids only: a handler that needs the record reads it through api.
func (f *Effects) Handle(ctx context.Context, api http.Handler, e z0.Event) error {
	if e.Actor == Bot { // the write-back below leaves an event too: a handler that answered it would write for ever
		return nil
	}
	if e.Op == z0.OpCreate {
		req := httptest.NewRequestWithContext(z0.WithActor(ctx, Bot), "PATCH", "/tasks/"+e.RecordID, strings.NewReader(`{"status":"seen"}`))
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
`examples/outbox` (a module of its own that runs on a PostgreSQL: who may read a task is the data of `policy/seed.json`, put in force at the first start):

```text
status after the create: seen
create task
delete task
patch task
```

## What it does not do

- **No exactly once at the provider**, only at least once: the key of each step is yours to keep.
- **No delivery per consumer.** Several handlers share one message: it is delivered when all of them return nil, so a handler
  that keeps failing keeps the others receiving that message again (see "Several handlers"). A consumer that must not be held
  back by another is a second program on the same table. A nil `h` is refused: `New` returns an error and `Run` exits 2.
- **No throughput beyond one runner's, and more instances do not add to it.** A runner delivers one message at a time, in two
  transactions (claim, end). Measured on one database: 1,850 to 2,100 messages a second when nothing else writes; 416 to 449
  a second under a write load on a direct connection; 138 a second under that load through PgBouncer (258 a second idle).
  A backlog of `pending` messages grows whenever the writes outrun that rate, until they stop. A second and a fourth
  instance made it worse (1 runner 2,122 a second, 2 runners 1,895, 4 runners 1,515): under SERIALIZABLE `FOR UPDATE SKIP
  LOCKED` does not keep two claims apart, and each runner met 30 to 65 serialization failures a second at the claim and at
  the commit. More instances give safety (a crashed one is recovered by another), not throughput.
- **No data in the message, no ordering, no per-message settings.** The poll (1 s)
  is fixed; the attempts, the lease and the runners are those of each handler.
