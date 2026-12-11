# Settings

A **setting** is a choice of the product that an administrator may change: the page size at most, how long a request waits, whether a feature is on. Whoever owns the choice declares it once, in Go, with its type, its bounds, its default, whether a change applies at once or at the next start, and the scope that may change it. Code reads it with `Get`. Settings are Experimental ([stability](stability.md)).

```go
var MaxPage = &z0.Setting[int]{
	Key:     "shop.api.max_page", // module.area.name
	Default: 50, Min: 1, Max: 100,
	Live:    true,
	Doc:     "The most records a list answers.",
}

_, shop := z0.WithPlugin(z0.Plugin{Name: "shop", Settings: []z0.AnySetting{MaxPage}}) // every key begins "shop."
z0.Run(schema.All, shop)

n := MaxPage.Get(ctx) // 50 until an administrator stores another value
```

## What the declaration says

- `Key` is `module.area.name`: exactly three words of `[a-z][a-z0-9_]*` (a key of two or of four is refused), at most 100 characters. The first word `z0` is core's. A key declared twice, by one module or two, a bad key or a bound that does not hold refuses the start (`New` returns the error; `Run` exits 2).
- `T` is an integer, a `time.Duration`, a `bool` or a string. There is no float: money is never a float. A duration is whole milliseconds.
- A number needs `Min` and `Max`, with `Min < Max` and `Min <= Default <= Max`. A string needs `OneOf`, the values it may take, with `Default` among them: free text is not a setting. A bool needs neither.
- `Live` says a change applies at once. A setting that is not `Live` answers the value read at the start, for the life of the process.
- `Scope` is the scope that may change it (empty: `settings:update`, the scope contrib/settings asks for).
- `Redacted` is for a value that is no secret but is not for every reader (an address, a list of hosts): the list of settings leaves out its default and, for a string, its allowed values, for a number its `minimum` and `maximum`, and a logged line names neither the value nor the bound. What a listing of the stored values shows of it, and who may read it, is the job of the module that stores them. `Redacted` hides the default, the bounds and the allowed values from z0's own listings, errors and logs; it does not hide them from the Go program that declares them.

## Get

`Get(ctx)` never fails and never answers a value outside the bounds declared now. Where nothing is stored, it answers `Default`. A stored value that does not decode, or that a later release narrowed out of the bounds, is ignored and `Default` answers, with one log line for each key and value. A `Setting` not given to `Plugin.Settings` answers its default and logs once. Values are decoded once, when the app starts, so `Get` is a lookup that allocates nothing. The context must be one the app made: a request of either surface with everything it runs (the token verifier, a `WithMiddleware` function, a `Plugin.Public` handler, a hook, MCP over HTTP or stdio) and a handler's delivery; any other context answers `Default`. With no module that stores values, every `Get` answers its default and core creates no table. A setting not given to `Plugin.Settings` answers its default and logs once; its declaration is checked at its first `Get` like one at the start, and an invalid one panics with the text the start would refuse it with.

## Committed

`Committed(ctx)` answers the value stored now, decoded and bounded as `Get` does, read from the rows and not from the snapshot (which lags them by the poll and differs from one instance to another). It is for a decision that must not run on a value an administrator already changed: a module that derives a stored fact from a setting. A setting that is not `Live`, one not registered and an app with no store answer as `Get`; a value that does not decode or is out of bounds answers `Default` and no error; a read that fails answers `Default` and the error.

- **In a Hook**, with the settings resource, it reads the one row of the key through the Hook's reader, in the SERIALIZABLE transaction of the write: the value of the transaction's snapshot. A transaction that changes the row after that snapshot may still commit alongside the write, which is then serialized before the change and commits with the value it read; PostgreSQL aborts one of them (40001, and z0 retries the request) only when the two form a cycle of read-write dependencies, as when the other one also reads what this write writes.
- **Elsewhere** it reads the one row in a read-only transaction of its own: the value committed at that instant, which another transaction may change right after. A source that is not the settings resource is read whole, once.

## The list of settings

`/openapi.json` has one top-level member `x-z0-settings` (core's five keys at least, below): for each key the JSON Schema of the value (`integer` with `minimum` and `maximum`, which a redacted one leaves out, a duration as an integer of milliseconds with `x-z0-unit: "ms"`, `string` with `enum`, `boolean`), its `default`, `live`, `high_impact`, `redacted`, `scope`, `description` and, for a key the deploy pins (below), `pinned: true`. It holds declarations only: never a stored value, never a value of the environment of the process (the pin shows as a flag, never as its value). Like the rest of the document it is not open to a visitor.

## The settings of core

Core registers five, whether or not the app registers its own:

- `z0.store.list_timeout`: how long one read may run in PostgreSQL before the database cancels it (`statement_timeout`; Live; default 5 s, 100 ms to 60 s). The read answers 503 `timeout` (`Retry-After: 30`, `retry: later`: the same read would time out again at once); a read the client cancelled is not one.
- `z0.policy.path_depth`: K, the most steps a `path` of a condition walks and a self edge may be deep (not Live, read at the start; default 64, 1 to 1024). A write that would push a chain past K is 422 `chain_too_deep`.
- `z0.flow.wait_timeout`: how long a `wait` step of a flow waits for its record when the step names no `timeout` (Live; default 7 days, 1 minute to 90 days). It is read once, when the wait is registered, and stored as an instant; at the end the run is an `incident` (`wait_timeout`). A wait never lasts more than 90 days.
- `z0.flow.wait_poll`: P, how often a run that waits looks at its record again when no write of the record woke it (Live; default 5 minutes, 10 seconds to 1 hour): the longest a missed wake delays a run.
- `z0.flow.each_max`: the most records an `each` step of a flow runs over (Live; default 1000, 1 to 10000). It is read when the step starts and its snapshot is made; a list with more records is an `incident` (`each_too_many`) and no item runs, never a prefix. A snapshot that is stored keeps its list when the setting changes.

The defaults are tuning, not promised ([stability](stability.md)).

## What is not a setting

- An invariant (a rule the data must keep) and a bound of the wire (the size of a body): code, not a choice.
- A secret: a password, a token, a key or a database URL is never a setting, not even a redacted one. Give it to the process in its environment.
- The startup configuration of the process (`Z0_LISTEN`, `Z0_ALLOWED_HOSTS`, `DATABASE_URL`): it is read before any setting is, and is never listed.
- A preset or a template: a setting has one default.

## Pinning a value at the deploy

`Z0_SETTINGS` is a JSON object of key and value, read at the start: `Z0_SETTINGS='{"shop.api.max_page": 30}'` (a duration is whole milliseconds, as stored). Each key must be a setting the app declares, with no qualifier, and each value must pass its check (type, bounds, `OneOf`); otherwise the start is refused (`New` returns the error, `Run` exits 2). A pin is never stored. It is laid over the stored values at every read: Default < stored < pin, so `Get` and `Committed` answer the pin, and the list of settings marks the key `pinned`. A pinned key cannot be changed through the API: `CheckSetting` refuses it, and the module's Hook refuses every write of its row (a create, an update, a proposal, a reset, a delete, a restore, a qualified row too) with 422 `read_only`. The next start without the pin releases it: the rows stored meanwhile are untouched and answer again. Pinning is how a deployment fixes a setting for everyone, with no person acting in the app (there is no command that writes a setting). A secret is still never a setting.

## Storing values

Core only reads. A module that stores the values gives the app a source and checks every value it stores with `z0.CheckSetting(ctx, key, raw)` in its hook: an unknown key or a value outside the bounds is a field error at `/value`. A stored key may carry a qualifier, `module.area.name@q` (`q` of `[a-z0-9_-]`, at most 64 characters), which is checked against the declaration of the key without it; `Get` reads only the key without a qualifier.

## The module: contrib/settings

`contrib/settings` (a module of its own, as `contrib/identity`) stores the overrides an administrator edits, as an ordinary resource named `settings`, so REST, hypermedia, MCP, the permission table, versions and the outbox come with it. Add `settings.Plugin()` to `z0.Run` (it brings the resource `settings`); core then reads the resource as the source of `Get`: rows whose `status` is `active`, at the start and again every second, so a `Live` setting changes on every instance within a second (a PostgreSQL deployment needs nothing else) and any other at the next start. An app that already has a resource named `settings` is refused at start: the plural collides; rename the app's. At most 1,000 settings may be declared (the table is reloaded whole: every instance rereads every active row, a qualified row too, each second, with no cap on the rows, so a client with the update scope who creates qualified rows without limit makes every instance slower), and a key of the startup tier (`z0.http.*`, `z0.db.*`, `z0.IsStartupSetting`) is a 422 `read_only`.

One row holds one key: `value` is the override in force, `status` is `active` or `inactive` (kept by the module: `status`, `proposed_by`, `proposed_via`, `base` and `redacted` are HookSet, so a create that names one, with any value (the default too), and a patch or a replace that names one with another value than the stored one, is a 400 `generated`, and the OpenAPI marks them `readOnly`). A direct write is in force at once, held to the bounds of the release that serves it (422 at `/value`), unless a row of the policy refuses it for a key that needs approval. **Reset removes the override** (a DELETE, or a PATCH of `proposal` to `reset`); it never writes the default, so the default of a later release applies. A restore brings an override back held to the bounds of now.

### A change by proposal and approval

A client may propose instead of writing: `proposal: set` with `proposed_value` (or `proposal: reset`) leaves `value` alone. Nobody reads it as the setting until a confirm: `PATCH {"proposal":"none","proposed_value":"<the value proposed>"}` (the `confirm` action) writes the stored proposal, never a value of the body; the value the body names only says which proposal is confirmed, so a proposal replaced meanwhile is refused (422 `proposal_replaced`), and the bounds are checked again at the confirm, by the release that confirms. `{"proposal":"rejected"}` drops it. There is one pending proposal per key; a new one replaces it. Which keys must go by proposal is not a flag of the declaration: a row of the table of `setting` refuses a direct write of the keys that need approval (`examples/settings-approval`: `needs-approval`), so the client proposes. A DELETE of a row that holds only a first proposal (nothing in force) removes the proposal and changes nothing in force. A DELETE of an override that approvals name is 409 `referenced` (an approval is history and is never cascaded away): reset it by a proposal (`proposal: reset`, approved and confirmed), which leaves the setting inactive and its approvals readable.

An approval is a record: `settings.SettingApproval` (`setting_id`, `record_version`, `reason`), made with the `version` of the setting the approver read, never changed (deleting it withdraws it), at most one for a setting, version and approver. Everything else is rows (`examples/settings-approval/policy/seed.json`): an approval is created only for the current version of the setting, the confirm is allowed when the approvals of the version it applies are enough, no caller who is not a person acting for themselves ([the direct row](policy.md#the-direct-row)) confirms or rejects, and the proposer of the version approved does not approve it (a row on `proposed_by`, and `proposed_via`, the chain the proposal came through. The confirm row `own-proposal-via` reads that chain as a set: `{"field": "$old.proposed_via", "intersects": {"set": [{"ref": "$actor.id"}, {"ref": "$actor.via"}]}}`, so the agent that proposed for a person is counted as them. The approval's own `own-proposal` row (the input `proposed`, `examples/settings-approval/policy/seed.json`) reads it as one text, `proposed_via eq $actor.id`, which a chain of two or more ids never equals: a person in the middle of a longer chain can still approve that proposal, a gap left open; an earlier proposer may approve a newer proposal of someone else, which is a real second look because the approval binds to that version). A company of one has no separation row and confirms its own change. A write of the setting after an approval raises its `version`, so the approval counts nothing for the new content. Whether the proposer may withdraw their own proposal is a row too (`proposer-withdraws`). With no table in force the resource is closed: seed a table for the settings (`z0.WithSeed`, `examples/settings-approval`).

The module keeps what is a mechanism: the proposal itself (`proposal`, `proposed_value`, `proposed_by`, `proposed_via`), the stale-proposal refusal and the scope check of a write (below).

### Who sees what

Who reads and who writes is the rows of the policy in force: a read needs `settings:read`, a write the `Scope` of the declaration (`settings:update` when it names none), and a `Redacted` key also `settings:reveal` (its reveal row hides the record of a Redacted key from a request whose token lacks the scope: a 404 on GET and absent from a list, a filter, an expansion, `/batch`, MCP and the history, stricter than a row with the value hidden). The row reads `redacted`, whether the key is Redacted or not declared now: core stamps it on every row at each start from the declarations of the release that starts (as the system, with the change event of each row it rewrites), and the module's Hook at each write, so a row an older release wrote open is hidden from the first request of a release that marks its key Redacted or no longer declares it. During a rolling deploy an older release may still write a row stamped open after that start: core then shows no `value` and no `proposed_value` of a row stamped open whose key the serving release declares Redacted, to every caller, until a write or a start stamps it again (the release's declaration can only hide more). The reveal row (decided):

```json
{"key":"redacted-needs-reveal","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"redacted","eq":true},{"field":"$request.scopes","lacks":"settings:reveal"}]},"then":{"effect":"deny"}}
```

A policy without it shows a Redacted value to every reader its rows allow.

The Hook asks the scopes of a write too, under any policy: it is a mechanism (docs/policy.md, "What stays code and why"). A caller who lacks one gets the 403 `insufficient_scope` with the `scope` member and, under `WithAuth`, the step-up challenge, or the 404 of an absent id where the caller may not read the record. The 403 names the same two scopes for every write, the write scope (`settings:update`) and `settings:reveal`, and is the same for every key, value and qualifier, a Redacted key and an undeclared one: naming `settings:reveal` only for a Redacted key would tell the caller which keys are Redacted. It names no key, value or bound. For a key whose declaration names its own `Scope`, the challenge still names `settings:update`, not that scope.

### The change event

A write to `settings` is an ordinary write, so it enqueues an `Event` for every handler named on `setting` (docs/outbox.md): the record id, the operation, the version and the actor, and the action (`confirm`, `reject`) of a proposal. It holds no value, so none of a Redacted key; a handler that needs one reads the record through the API with its own scope. This is the change event: build nothing else.

### What the module does not do

- An override that today's bounds refuse is not marked in the API: it still lists as `status: active`, and `Get` serves the default (the log says the stored value is ignored).
