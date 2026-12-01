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
- `Scope` is the scope that may change it (empty: the `update` scope of the settings resource); `HighImpact` marks a change an interface should ask to confirm.
- `Redacted` is for a value that is no secret but is not for every reader (an address, a list of hosts): the list of settings leaves out its default and, for a string, its allowed values, for a number its `minimum` and `maximum`, and a logged line names neither the value nor the bound. What a listing of the stored values shows of it, and who may read it, is the job of the module that stores them. `Redacted` hides the default, the bounds and the allowed values from z0's own listings, errors and logs; it does not hide them from the Go program that declares them.

## Get

`Get(ctx)` never fails and never answers a value outside the bounds declared now. Where nothing is stored, it answers `Default`. A stored value that does not decode, or that a later release narrowed out of the bounds, is ignored and `Default` answers, with one log line for each key and value. A `Setting` not given to `WithSettings` answers its default and logs once. Values are decoded once, when the app starts, so `Get` is a lookup that allocates nothing. The context must be one the app made: a request of either surface with everything it runs (the token verifier, a `WithMiddleware` function, a `WithPublic` handler, a hook, MCP over HTTP or stdio) and a handler's delivery; any other context answers `Default`. With no module that stores values, every `Get` answers its default and core creates no table.

## The list of settings

When the app registers settings, `/openapi.json` has one top-level member `x-z0-settings`: for each key the JSON Schema of the value (`integer` with `minimum` and `maximum`, which a redacted one leaves out, a duration as an integer of milliseconds with `x-z0-unit: "ms"`, `string` with `enum`, `boolean`), its `default`, `live`, `high_impact`, `redacted`, `scope` and `description`. It holds declarations only: never a stored value, never a value of the environment of the process. Like the rest of the document it is not open to a visitor.

## What is not a setting

- An invariant (a rule the data must keep) and a bound of the wire (the size of a body): code, not a choice.
- A secret: a password, a token, a key or a database URL is never a setting, not even a redacted one. Give it to the process in its environment.
- The startup configuration of the process (`Z0_LISTEN`, `Z0_ALLOWED_HOSTS`, `DATABASE_URL`): it is read before any setting is, and is never listed.
- A preset or a template: a setting has one default.

## Storing values

Core only reads. A module that stores the values gives the app a source and checks every value it stores with `z0.CheckSetting(ctx, key, raw)` in its hook: an unknown key or a value outside the bounds is a field error at `/value`. A stored key may carry a qualifier, `module.area.name@q` (`q` of `[a-z0-9_-]`, at most 64 characters), which is checked against the declaration of the key without it; `Get` reads only the key without a qualifier.
