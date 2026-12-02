# Settings

A **setting** is a choice of the product that an administrator may change: the page size at most, how long a request waits, whether a feature is on. Whoever owns the choice declares it once, in Go, with its type, its bounds, its default, whether a change applies at once or at the next start, the scope that may change it and whether a change is of high impact. Code reads it with `Get`. Settings are Experimental ([stability](stability.md)).

```go
var MaxPage = &z0.Setting[int]{
	Key:     "shop.api.max_page", // module.area.name
	Default: 50, Min: 1, Max: 100,
	Live:    true,
	Doc:     "The most records a list answers.",
}

z0.Run(schema.All, z0.WithSettings(MaxPage))

n := MaxPage.Get(ctx) // 50 until an administrator stores another value
```

## What the declaration says

- `Key` is `module.area.name`: exactly three words of `[a-z][a-z0-9_]*` (a key of two or of four is refused), at most 100 characters. The first word `z0` is core's. A key declared twice, by one module or two, a bad key or a bound that does not hold refuses the start (`New` returns the error; `Run` exits 2).
- `T` is an integer, a `time.Duration`, a `bool` or a string. There is no float: money is never a float. A duration is whole milliseconds.
- A number needs `Min` and `Max`, with `Min < Max` and `Min <= Default <= Max`. A string needs `OneOf`, the values it may take, with `Default` among them: free text is not a setting. A bool needs neither.
- `Live` says a change applies at once. A setting that is not `Live` answers the value read at the start, for the life of the process.
- `Scope` is the scope that may change it (empty: `settings:update`, the scope contrib/settings asks for); `HighImpact` marks a change an interface should ask to confirm.
- `Redacted` is for a value that is no secret but is not for every reader (an address, a list of hosts): the list of settings leaves out its default and, for a string, its allowed values, for a number its `minimum` and `maximum`, and a logged line names neither the value nor the bound. What a listing of the stored values shows of it, and who may read it, is the job of the module that stores them. `Redacted` hides the default, the bounds and the allowed values from z0's own listings, errors and logs; it does not hide them from the Go program that declares them.

## Get

`Get(ctx)` never fails and never answers a value outside the bounds declared now. Where nothing is stored, it answers `Default`. A stored value that does not decode, or that a later release narrowed out of the bounds, is ignored and `Default` answers, with one log line for each key and value. A `Setting` not given to `WithSettings` answers its default and logs once. Values are decoded once, when the app starts, so `Get` is a lookup that allocates nothing. The context must be one the app made: a request of either surface with everything it runs (the token verifier, a `WithMiddleware` function, a `WithPublic` handler, a hook, MCP over HTTP or stdio) and a handler's delivery; any other context answers `Default`. With no module that stores values, every `Get` answers its default and core creates no table. A setting not given to `WithSettings` answers its default and logs once; its declaration is checked at its first `Get` like one at the start, and an invalid one panics with the text the start would refuse it with.

## The list of settings

When the app registers settings, `/openapi.json` has one top-level member `x-z0-settings`: for each key the JSON Schema of the value (`integer` with `minimum` and `maximum`, which a redacted one leaves out, a duration as an integer of milliseconds with `x-z0-unit: "ms"`, `string` with `enum`, `boolean`), its `default`, `live`, `high_impact`, `redacted`, `scope` and `description`. It holds declarations only: never a stored value, never a value of the environment of the process. Like the rest of the document it is not open to a visitor.

## What is not a setting

- An invariant (a rule the data must keep) and a bound of the wire (the size of a body): code, not a choice.
- A secret: a password, a token, a key or a database URL is never a setting, not even a redacted one. Give it to the process in its environment.
- The startup configuration of the process (`Z0_LISTEN`, `Z0_ALLOWED_HOSTS`, `DATABASE_URL`): it is read before any setting is, and is never listed.
- A preset or a template: a setting has one default.

## Storing values

Core only reads. A module that stores the values gives the app a source and checks every value it stores with `z0.CheckSetting(ctx, key, raw)` in its hook: an unknown key or a value outside the bounds is a field error at `/value`. A stored key may carry a qualifier, `module.area.name@q` (`q` of `[a-z0-9_-]`, at most 64 characters), which is checked against the declaration of the key without it; `Get` reads only the key without a qualifier.

## The module: contrib/settings

`contrib/settings` (a module of its own, as `contrib/identity`) stores the overrides an administrator edits, as an ordinary resource named `settings`, so REST, hypermedia, MCP, the Rule, versions and the outbox come with it. Add `settings.Setting{}` to the schema and `settings.Options()` to `z0.Run`; core then reads the resource as the source of `Get`: rows whose `status` is `active`, at the start and again every second, so a `Live` setting changes on every instance within a second (a PostgreSQL deployment needs nothing else) and any other at the next start. An app that already has a resource named `settings` is refused at start: the plural collides; rename the app's. At most 1,000 settings may be declared (the table is reloaded whole: every instance rereads every active row, a qualified row too, each second, with no cap on the rows, so a client with the update scope who creates qualified rows without limit makes every instance slower), and a key of the startup tier (`z0.http.*`, `z0.db.*`) is a 422 `read_only`.

One row holds one key: `value` is the override in force, `status` is `active` or `inactive` (kept by the module; a client cannot set it, by create or by patch). A set of a low-impact key is in force at once, held to the bounds of the release that serves it (422 at `/value`). **Reset removes the override** (a DELETE, or a PATCH of `proposal` to `reset`); it never writes the default, so the default of a later release applies. A restore brings an override back held to the bounds of now.

### A high-impact change is a proposal

A write of a `HighImpact` key leaves `value` alone and puts the new text in `proposed_value` with `proposal: set`. Nobody reads it as the setting until a person confirms: `PATCH {"proposal":"none","proposed_value":"<the value proposed>"}` (the `confirm` move). The confirm carries the value it confirms, so a proposal replaced meanwhile is refused (422 `proposal_replaced`), and the bounds are checked again at the confirm, by the release that confirms. `{"proposal":"rejected"}` drops it. A reset of a high-impact key is a proposal too (`proposal: reset`); a DELETE of one in force is 422 `proposal_required`: a Hook cannot turn a delete into an update, so the API answers with the way, a PATCH. There is one pending proposal per key; a new one replaces it. A DELETE of a row that holds only a first proposal (nothing in force) is allowed to any updater: it removes the proposal and changes nothing in force.

Only a person confirms: a principal whose `Kind` is `z0.KindPerson` and who has no `Via`. An agent (`Via` set), a service and an unknown kind (the zero value: a verifier that sets none) are refused, in the Hook and in the Rule alike; the refusal says "only a person confirms a high-impact change". Two switches decide more, and they are not the same:
- the approval mechanism of the app (a record in a Strict status) separates the duties by default;
- `settings.confirm.separate_person` (a setting of this module, default **off**, `Live`, `HighImpact`: changing it is itself confirmed) says that a person who proposed may not confirm. It counts everyone who proposed since the last confirm or reject, and the agents that proposed for them, however often the proposal was replaced: agent 7 for ann proposes 5, bob proposes 5 again, and ann may not confirm while it is on (carol may). The person and agent of the last proposal are always in that set (the columns `proposed_by` and `proposed_via` are authoritative, the list `proposers` only adds). If the list of a pending proposal cannot be read (missing, empty, damaged, written by older code), nobody may confirm it while the switch is on, not even another person: the confirm is refused (403, the reason in the log) and the fix is to propose again.

### Who sees what

A read needs `settings:read`; a write the `Scope` of the declaration (`settings:update` when it names none), and a `Redacted` key also `settings:reveal`. A reader without `settings:reveal` does not see the row of a Redacted key at all: it is a 404 on GET and absent from a list, a filter, an expansion, `/batch`, MCP and the history (all ask the same Rule), stricter than a row with the value hidden. Who sees a row follows the declaration of the release that serves the read, never a copy stored in the row: a key a release marks Redacted is hidden at once, and a key it no longer declares is hidden too (fail closed). Ceiling: a scope holds 64 conditions, so this holds while a release declares at most 60 open settings; with more, a reader without reveal is refused until core's scope takes `In` on a text field.

The Hook asks the scopes of a write too, whichever Rule runs. A caller who lacks one gets the 403 `insufficient_scope` of a Rule that asks for scopes, with the `scope` member and, under `WithAuth`, the step-up challenge, or the 404 of an absent id where the caller may not read the record (a Redacted row without `settings:reveal`, any row without a read scope). The 403 names the same two scopes for every write, the write scope (`settings:update`) and `settings:reveal`, and is the same for every key, value and qualifier, a Redacted key and an undeclared one: naming `settings:reveal` only for a Redacted key would tell the caller which keys are Redacted. It names no key, value or bound. For a key whose declaration names its own `Scope`, the challenge still names `settings:update`, not that scope. So an app that puts its own `Policy` on its settings type keeps every check of the Hook: the scopes of a write, the startup keys, the bounds, the proposal of a high-impact key and who confirms it (only a person does, never an agent, a service or an unknown kind, and with `settings.confirm.separate_person` on, neither does a proposer; the refusal is a 422 `hook_refused` whose detail starts `confirm_refused`). It loses the reads: who reads is that Policy's to decide, and with an allow-everyone Policy every reader sees the rows of Redacted keys, value included, because z0 has no Hook on a read. An app that adds to the rule should call the module's and narrow its answer.

### The change event

A write to `settings` is an ordinary write, so it enqueues an `Event` for every handler named on `setting` (docs/outbox.md): the record id, the operation, the version and the actor, and the move (`confirm`, `reject`) of a proposal. It holds no value, so none of a Redacted key; a handler that needs one reads the record through the API with its own scope. This is the change event: build nothing else.

### What the module does not do

- An override that today's bounds refuse is not marked in the API: it still lists as `status: active`, and `Get` serves the default (the log says the stored value is ignored).
- A rolling deploy does not carry the high impact of a key. A row holds no mark of it, so an old instance where the key is not yet high impact writes `status: active` directly, and the new instances serve it with no confirm. To mark a key `HighImpact` in a rolling deploy, stop the old instances first.
