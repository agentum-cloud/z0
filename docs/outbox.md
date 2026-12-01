# Outbox: change events, delivered

A write often has a consequence outside the database: send an email, call a provider, update a search index. If the
program does it after the commit and crashes between the two, the consequence is lost; if it does it before and the
transaction rolls back, it was done for nothing. The outbox settles it: with `z0.WithHandler(z0.Handler{Name: "mail", Func: h})`, **every successful write
leaves one message in the same transaction as the write**, and z0 delivers each message to `h` from the running app, until
`h` says it is done. `Resources: []string{"order", "invoice"}` in the `Handler` does it for the writes of those resources only.

```text
func WithHandler(h z0.Handler) z0.Option
type Handler struct { Name string; Func func(ctx context.Context, api http.Handler, e z0.Event) error; Resources []string }
type Event struct { ID, Resource, RecordID string; Op z0.Op; Version int64; Actor string; At time.Time; Move, RequestID string }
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
  the actor, the time, the name of the move the write was (`Move`, "" for none) and the id of the request (`RequestID`, the
  `X-Request-Id` of the answer). It never holds the record's data: `h` reads the record through the app if it needs it (the record
  may have changed, or been deleted, since).
- **A lease.** A runner claims one message for 60 seconds, and `h`'s context ends then. After that another runner, in this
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
  seconds after: 1 s, 16 s, 81 s, 4 min, ... After the tenth attempt it is `dead` and never claimed again. Each failure and each
  dead message is one `slog` line at error level with the message id and the attempt. The error text (500 characters at most)
  is kept in `last_error`: it is the text of your error, so keep record data out of it.
- **No order.** Messages are taken earliest due first, but delivery order across messages is not guaranteed (a failed
  message is retried after the ones behind it, and instances race).
- **No actor in the context, and the API to write back through.** `h` runs with a context that holds no actor. `api` is the
  handler of the app's own API, `/openapi.json` and (except under `<app> mcp` and with `WithoutMCP`) `/mcp` included, without the Host check, the 30-second deadline and the
  `WithMiddleware` functions of requests from outside (the handler is your program, not a client to authenticate). What such a middleware puts in the context of a request, a tenant
  or any value of your own, is therefore **not** there for a write-back: `h` sets what its rule needs, the actor with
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

## Several handlers

`WithHandler` may be given more than once, so that two modules each react to a write: `z0.Run(schema.All, z0.WithHandler(z0.Handler{Name: "billing", Func: billing}), z0.WithHandler(z0.Handler{Name: "search", Func: search, Resources: []string{"order"}}))`. An event goes, with the same `Event`, to each handler whose resources include its own (all
when it named none), one after another in the order the options were given. The message is delivered when **all** of them return nil. When
one returns an error or panics, the others of that delivery still run, and the whole message is delivered again later (the back-off above), to
every handler: **each handler must therefore do each step once per event**, also towards the steps that succeeded the first time. All the handlers of one message share its 60 second lease (one context, run one after another, so a slow handler uses the time of
the next) and its ten attempts (a handler that keeps failing ends the delivery for every handler of that message). A
failing handler does not stop the delivery of other messages. The outbox holds the events of every resource any handler names.

`Close` waits for the handler in flight, whichever it is. The keys of the steps are the next section.

## Writing back

A handler that sends mail, calls a provider or keeps a record of its own often answers with a write to z0: it patches the
record it was told about, or creates another. Do it through `api`, as an actor of your choosing, with the key of the step as the
`Idempotency-Key` (next section): the example below patches the task with `If-Match` the version of the event, key and all. The write is then
made **exactly once into z0** however often the event is delivered: a repeat with the same key replays the first answer. The
retries span about 4.3 hours (the delays 1, 16, 81 ... seconds up to the ninth sum to that), and the keys are kept 24 hours, so
every redelivery of the retries is covered. A message run again by hand after 24 hours has lost its key: the write is made as
a new request, and when the record has moved on it answers 412 (the version of the event is stale), which `h` treats as done. A
write-back that creates a record has no `If-Match` to refuse it, so a re-run after the 24 hours would create a second record: a
handler that creates keeps its own record of the key.

- **A loop.** The write-back is a write, so it leaves an event too, and a handler that writes back on every event answers its
  own writes for ever. Skip the events of the handler's own actor: `if e.Actor == "my-bot" { return nil }`.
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
- **Two handlers.** When one fails, both get the message again. Each finds its own keys, so the one that succeeded does not run its
  effect again.
- **Two runs at the same time.** After a lease ends the first run may still be going (another instance, a `Close` that lets the
  handler run on, a fast clock), and both runs miss the row and both call. The key alone does not stop that: a provider that takes
  the key makes the second call a replay, and your table needs a unique key (`INSERT ... ON CONFLICT DO NOTHING`, or the
  primary key error read as done); a target that takes no key (plain SMTP, a webhook without one) can run the step twice.
- **The provider forgets.** "The provider replays its first answer" holds only inside its key window (often 24 hours). A dead
  message you run again by hand after it may charge again: keep your own record of the answer, and read it first.

`examples/flow` runs these cases on the memory store and on PostgreSQL: the provider that fails twice, the handler that stops after
the provider answered, and two handlers of which one fails.

## The table

With a handler the database needs the table `z0_outbox` (id, resource, record_id, op, version, actor, created_at, status,
attempts, due_at, claimed_by, claimed_until, last_error, action, request_id, and a partial index on `(due_at, id)` of the messages still to deliver:
the claim takes them in that order, and an index on `due_at` alone makes the database sort every due message for each claim).
`<app> ddl` and `<app> migrate diff NAME` print and write it when the program passes the option, as `main` does; the start
check refuses a database without it (`table "z0_outbox" is missing`) and does not ask for it when there is no handler. z0
never runs DDL. `<app> mcp` delivers too, since its writes leave messages.

To run a dead message again, by hand, or all of them at once:

```text
UPDATE z0_outbox SET status = 'pending', attempts = 0, due_at = now(), claimed_by = NULL, claimed_until = NULL WHERE id = '...';
UPDATE z0_outbox SET status = 'pending', attempts = 0, due_at = now(), claimed_by = NULL, claimed_until = NULL WHERE status = 'dead';
```

The second sets one `due_at` on every row, and the claim takes them in `(due_at, id)` order: with that index each claim
costs a fraction of a millisecond whatever the number of rows (measured: 100,000 rows due at one instant, 32 ms per claim with
an index on `due_at` alone, which sorts them on disk, 0.06 ms with `(due_at, id)`). A database made with the index on `due_at`
alone is reported as drift by the check of the schema: replace the index by hand
(`DROP INDEX z0_outbox_due_idx`, then create it on `(due_at, id)` with the same `WHERE`, as `<app> ddl` prints).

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

// Task is a resource; every write of it leaves an event.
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
`examples/outbox`:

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
- **No data in the message, no ordering, no per-message settings.** The lease (60 s), the attempts (10) and the poll (1 s)
  are fixed.
