# Settings

A **setting** is a choice of the product that an administrator may change: the page size at most, how long a request waits, whether a feature is on. Whoever owns the choice declares it once, in Go, with its type, its bounds, its default, and whether a change applies at once or at the next start. Code reads it with `Get`. Settings are Experimental ([stability](stability.md)).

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
- `Redacted` is for a value that is no secret but is not for every reader (an address, a list of hosts): the list of settings leaves out its default and, for a string, its allowed values, for a number its `minimum` and `maximum`, and a logged line names neither the value nor the bound. A request to approve a change of a Redacted key (or of a key the release no longer declares) shows `value` in its `input` as `true` and holds only a digest of the value, so a caller who cannot read the setting learns nothing of it from the request (its `record_id` is an id, not a secret, and shows). What a listing of the stored values shows of it, and who may read it, is the job of the module that stores them. `Redacted` hides the default, the bounds and the allowed values from z0's own listings, errors and logs; it does not hide them from the Go program that declares them.

## Get

`Get(ctx)` never fails and never answers a value outside the bounds declared now. Where nothing is stored, it answers `Default`. A stored value that does not decode, or that a later release narrowed out of the bounds, is ignored and `Default` answers, with one log line for each key and value (`contrib/settings` marks its row `out_of_bounds` at the start). Values are decoded once, when the app starts, so `Get` is a lookup that allocates nothing. The context must be one the app made: a request of either surface with everything it runs (the token verifier, a `WithMiddleware` function, the handler of a public `Route`, a hook, MCP over HTTP or stdio) and a handler's delivery; any other context answers `Default`. With no module that stores values, every `Get` answers its default and core creates no table. A setting not given to `Plugin.Settings` answers its default and logs once; its declaration is checked at its first `Get` like one at the start, and an invalid one panics with the text the start would refuse it with.

## Committed

`Committed(ctx)` answers the value stored now, decoded and bounded as `Get` does, read from the rows and not from the snapshot (which lags them by the poll and differs from one instance to another). It is for a decision that must not run on a value an administrator already changed: a module that derives a stored fact from a setting. A setting that is not `Live`, one not registered and an app with no store answer as `Get`; a value that does not decode or is out of bounds answers `Default` and no error; a read that fails answers `Default` and the error.

- **In a Hook**, with the settings resource, it reads the one row of the key through the Hook's reader, in the SERIALIZABLE transaction of the write: the value of the transaction's snapshot. A transaction that changes the row after that snapshot may still commit alongside the write, which is then serialized before the change and commits with the value it read; PostgreSQL aborts one of them (40001, and z0 retries the request) only when the two form a cycle of read-write dependencies, as when the other one also reads what this write writes.
- **Elsewhere** it reads the one row in a read-only transaction of its own: the value committed at that instant, which another transaction may change right after. A source that is not the settings resource is read whole, once.

## The list of settings

`/openapi.json` has one top-level member `x-z0-settings` (core's eight keys at least, below): for each key a `schema` (the JSON Schema of the value: `integer` with `minimum` and `maximum`, a duration as an integer of milliseconds with `x-z0-unit: "ms"`, `string` with `enum`, `boolean`; a redacted key leaves out the bounds and the `enum`), its `default` (left out for a redacted key), `live`, `redacted`, `description` and, for a key the deploy pins (below), `pinned: true`. Whether a change of a key needs approval is not a member: the rows of the settings resource decide it. It holds declarations only: never a stored value, never a value of the environment of the process (the pin shows as a flag, never as its value). Like the rest of the document it is not open to a visitor.

## The settings of core

Core registers eight, whether or not the app registers its own:

- `z0.store.list_timeout`: how long one read may run in PostgreSQL before the database cancels it (`statement_timeout`; Live; default 5 s, 100 ms to 60 s). The read answers 503 `timeout` (`Retry-After: 30`, `retry: later`: the same read would time out again at once); a read the client cancelled is not one.
- `z0.policy.path_depth`: K, the most steps a `path` of a condition walks and a self edge may be deep (not Live, read at the start; default 64, 1 to 1024). A write that would push a chain past K is 422 `chain_too_deep`.
- `z0.flow.wait_timeout`: how long a `wait` step of a flow waits for its record when the step names no `timeout` (Live; default 7 days, 1 minute to 90 days). It is read once, when the wait is registered, and stored as an instant; at the end the run is an `incident` (`wait_timeout`), unless the step lists `expect: wait_timeout`, and then it completes. A wait never lasts more than 90 days.
- `z0.flow.wait_poll`: P, how often a run that waits looks at its record again when no write of the record woke it (Live; default 5 minutes, 10 seconds to 1 hour): the longest a missed wake delays a run.
- `z0.flow.each_max`: the most records an `each` step of a flow runs over (Live; default 1000, 1 to 10000). It is read when the step starts and its snapshot is made; a list with more records is an `incident` (`each_too_many`) and no item runs, never a prefix. A snapshot that is stored keeps its list when the setting changes.
- `z0.data.erase_after@<resource>` and `z0.data.keep_for@<resource>`: how long a deleted record is kept before the hourly pass erases it, and how long a record is kept before the pass deletes it (0, the default, is never); [schema](schema.md), "Erase".
- `z0.data.erase_set_max`: the most records one round of the erase pass deletes in one transaction, the due records and all that name them (Live; default 5000, 1 to 50000). A due record whose closure alone is larger is skipped with a line at Error that names it, until the setting is raised or its referrers are erased first; one that fits alone but not beside the others waits for the next round.

The defaults are tuning, not promised ([stability](stability.md)).

## What is not a setting

- An invariant (a rule the data must keep) and a bound of the wire (the size of a body): code, not a choice.
- A secret: a password, a token, a key or a database URL is never a setting, not even a redacted one. Give it to the process in its environment.
- The startup configuration of the process (`Z0_LISTEN`, `Z0_ALLOWED_HOSTS`, `DATABASE_URL`): it is read before any setting is, and is never listed.
- A preset or a template: a setting has one default.

## Pinning a value at the deploy

`Z0_SETTINGS` is a JSON object of key and value, read at the start: `Z0_SETTINGS='{"shop.api.max_page": 30}'` (a duration is whole milliseconds, as stored). Each key must be a setting the app declares, with no qualifier, and each value must pass its check (type, bounds, `OneOf`); otherwise the start is refused (`New` returns the error, `Run` exits 2). A pin is never stored. It is laid over the stored values at every read: Default < stored < pin, so `Get` and `Committed` answer the pin, and the list of settings marks the key `pinned`. A pinned key cannot be changed through the API: `CheckSetting` refuses it, and the module's Hook refuses every write of its row (a create, an update, a reset, a delete, a restore, a qualified row too) with 422 `read_only`. The next start without the pin releases it: the rows stored meanwhile are untouched and answer again. Pinning is how a deployment fixes a setting for everyone, with no person acting in the app (there is no command that writes a setting). A secret is still never a setting.

## Storing values

Core only reads. A module that stores the values gives the app a source and checks every value it stores with `z0.CheckSetting(ctx, key, raw)` in its hook: an unknown key or a value outside the bounds is a field error at `/value`. A stored key may carry a qualifier, `module.area.name@q` (`q` of `[a-z0-9_-]`, at most 64 characters), which is checked against the declaration of the key without it; `Get` reads only the key without a qualifier.

## The module: contrib/settings

`contrib/settings` (a module of its own, as `contrib/identity`) stores the overrides an administrator edits, as an ordinary resource named `settings`, so REST, hypermedia, MCP, the permission table, versions and the outbox come with it. Add `settings.Plugin()` to `z0.Run` (it brings the resource `settings`); core then reads the resource as the source of `Get`: rows whose `status` is `active` or `out_of_bounds` (each held to the bounds of the release that reads it), at the start and again every second, so a `Live` setting changes on every instance within a second (a PostgreSQL deployment needs nothing else) and any other at the next start. An app that already has a resource named `settings` is refused at start: the plural collides; rename the app's. At most 1,000 settings may be declared (the table is reloaded whole: every instance rereads every active row, a qualified row too, each second, with no cap on the rows, so a client with the update scope who creates qualified rows without limit makes every instance slower).

One row holds one key: `value` is the override in force, `status` is `active`, `inactive` or `out_of_bounds` (at each start core marks an `active` row whose value the declarations of this release refuse, or whose key they no longer declare, `out_of_bounds`, and turns an `out_of_bounds` row whose value they take again back to `active`, each in one update with its outbox event, so a list says which overrides are not in force; kept by the module: `status`, `base` and `redacted` are HookSet, so a create that names one, with any value (the default too), and a patch or a replace that names one with another value than the stored one, is a 400 `generated`, and the OpenAPI marks them `readOnly`). A direct write is in force at once, held to the bounds of the release that serves it (422 at `/value`), unless a row of the policy refuses it for a key that needs approval. **Reset removes the override** (a DELETE); it never writes the default, so the default of a later release applies. A restore brings an override back held to the bounds of the release that restores it, and to the rules between settings, an `out_of_bounds` one too (it keeps that status until the next start stamps it: a restore's hook only refuses).

### A change that needs approval

Which keys need a second person is not a flag of the declaration: a row of the table of `setting` refuses a write of those keys unless it cites an approved request (`examples/settings-approval/policy/seed.json`: `needs-approval`; the row covers a create, an update, a patch, a delete and a restore). The client makes an `approval_request` for the operation (`patch_setting` on the row, with the `input` it will send), another person votes `approve` (`POST /approvals`), and the client sends the PATCH with `Approval-Request: <id>`. Core checks the citation and marks the request used in the write's own transaction ([policy-reference.md](policy-reference.md), "Approvals"): the write must be the one the request names, on the version of the setting it read, so a write of the setting after the request voids it. Whether the requester may vote, whether an agent's vote counts (the seed's `approve-person-only` refuses it) and how many votes are enough are rows, never the module's code. A company of one has no such row and writes its own change. A DELETE of a key that needs it is the same: reset is a cited write. With no table in force the resource is closed: seed a table for the settings (`z0.WithSeed`, `examples/settings-approval`).

The module keeps what is a mechanism: the check of a value, and the question its Hook puts to the rows before it (below).

A refused create names the first row that the declared record meets, the same for every key: the row a stamped record would meet is not named, since that would show which keys are Redacted. The two retention keys of the table above have a rule between them: along an edge of the schema the windows are monotone, and on a cycle the first window is written alone, one by one or in a `/batch`, and the second must equal it ([schema](schema.md), "Erase").

### Who sees what

Who reads and who writes is the rows of the policy in force, and nothing else: the scopes of a request are the Catalogue's (`settings:read`, `settings:list`, `settings:create`, `settings:update`, `settings:patch` and the like, the one scope of each operation), a declaration names none, and no scope shows or writes a Redacted value. The first table, which `settings.Plugin()` brings, lets the owners read the settings and, in person, change them: not a Redacted one, and not `z0.data.keep_for` and `z0.data.erase_after`, which erase data for good. Rows of yours extend it, or a table of yours takes its place. In such a table the owner writes one deny row on `redacted eq true` for every action that spares the actors who may reveal (a deny row wins over every allow row, so the exemption is in its condition), as `examples/settings-approval` does: the deny row hides the record of a Redacted key from every other request (a 404 on GET and absent from a list, a filter, an expansion, `/batch`, MCP and the history, stricter than a row with the value hidden) and refuses their writes of it. The row reads `redacted`, whether the key is Redacted or not declared now: core stamps it on every row at each start from the declarations of the release that starts (as the system, with the change event of each row it rewrites), and the module's Hook at each write, so a row an older release wrote open is hidden from the first request of a release that marks its key Redacted or no longer declares it. During a rolling deploy an older release may still write a row stamped open after that start: core then shows no `value` of a row stamped open whose key the serving release declares Redacted, to every caller, until a write or a start stamps it again (the release's declaration can only hide more). The row (an example the app writes):

```json
{"key":"hide","when":{"all":[{"field":"redacted","eq":true},{"field":"$actor.id","ne":"carol"}]},"then":{"effect":"deny"}}
```

A table of your own without the deny row shows a Redacted value to every reader its rows allow. To let someone write Redacted keys, narrow the deny row's condition: an allow row cannot override a deny. A create the row refuses names `hide` whatever the key.

The Hook asks the rows first for a create, an update and a patch (`z0.Allowed`, with the record as the Hook leaves it) and refuses as they do (`z0.ErrAsRule`): the 403 is the same for every key, value and qualifier, a Redacted key and an undeclared one, and names no key, value or bound. Only then does it check the value against the declaration. The scope check of the token is core's, one scope for each operation, as for every resource.

### The change event

A write to `settings` is an ordinary write, so it enqueues an `Event` for every handler named on `setting` (docs/outbox.md): the record id, the operation, the version and the actor, and the action. It holds no value, so none of a Redacted key; a handler that needs one reads the record through the API with its own scope. This is the change event: build nothing else.

### What the module does not do

- An override that today's bounds refuse is not marked in the API: it still lists as `status: active`, and `Get` serves the default (the log says the stored value is ignored).
