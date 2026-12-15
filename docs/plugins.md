# Plugins

A plugin is how a module gives an app its resources, routes, settings and handler. `z0.WithPlugin(z0.Plugin{...})` is the one option for it: the
options a module used to be given one by one (`WithHandler`, `WithStart`, `WithPages`, `WithStorage`, `WithSettings`, `WithSettingsResource`, `WithLoginMethods`, `WithOwnerLookup`) are fields of `Plugin`
and are no longer exported, so an app cannot wire half of a module. The options of the app itself (`WithAuth`, `WithPool`, `WithSeed`,
`WithMiddleware`, `WithBasePath` and the others) stay.

`z0.Plugin` has these fields; a field left empty brings nothing:

- `Name`: the plugin's, which is also the `Name` of its handler (the rules of `Handler.Name` hold; `z0` and `z0_...` are refused) and the first
  word of every key of `Settings` (`shop` for `shop.api.page`).
- `Schemas`: the plugin's resources. They join the app's list after the app's own and before core's, so the app lists only its own. A type of
  the app that embeds one of them replaces it.
- `Routes`: the routes the plugin serves itself, each a `z0.Route{Method, Path, ID, Summary, Public, Authorization, CrossOrigin, CrossSite, Form,
  Body,
  Answer, Status, Calls, Handler}`. It is the one way to mount an `http.Handler`: the route has its operationId, its way of authenticating and
  its OpenAPI entry, declared once. A path is exact and served by its method (another method is 405 with `Allow`, HEAD is served by GET); one
  public GET route may end in `{name...}` and serve every clean path below its prefix (a bundle of files). A route whose ID, method and path are
  those of an action of the plugin's `Handler.Only` is that action's *override*: core authenticates, refuses a token without the action's scope
  (403 `insufficient_scope`) and an `Idempotency-Key` (400), and calls the handler, which writes with `z0.Do`, so the rows
  judge it. The handler's `Do` is the row's own operation: core asked the action's scope once, so a `Do` as the request's own actor and `Via`
  (`z0.As` or `z0.AsHandlerFor` of `PrincipalFrom(ctx)`, also in a goroutine over the same context) asks no scope of the token for its writes,
  which the rows of their resources judge (a deny row still refuses; rows keep reading `$request.scopes`); a `Do` as another actor or `Via`, a
  question of `z0.Allowed`, and a route that overrides no action (an upload, a download and an open carry no mark either) stay held to the
  scope of each write. The mark keys on the actor and the `Via` alone, so a `Principal` the module builds with them is covered too, whatever its
  scopes. A `Do` whose writes the request body names (the resource, the id or the fields) widens the action's scope to whatever the rows allow
  that actor: keeping the writes to the row's own operation is the module's duty, core never checks it. A Hook's `z0.Allowed(ctx, ...,
  PrincipalFrom(ctx))` inside such a `Do` stays checked against the token's scopes and so fails closed (403 `insufficient_scope`); a Hook that
  asks a question of its own principal inside an override's `Do` must not rely on the cover. **Every path reaches the override alike.** The
  document of the record offers the action's control to a token that holds the action's scope (and to one z0 does not check), never to a
  visitor, and never by the question of the rows (the `Only` claim refuses a client's own question): MCP's `run` runs the route in process, so it
  gets what REST gets. A `/batch` item of the action runs as the route does, alone: its own scope asked, its own mark (it covers no other item),
  its body and `if_match` given to the handler as the route's body and `If-Match`, and the handler's `Do` runs on the batch's own transaction,
  `tx.SQL()` included, so a later item that fails rolls it back (what the handler writes outside `z0.Do`, through a pool of its own, is not in
  that transaction and stays; a batch that is run again after a 40001 calls the handler again); its answer is the
  item's result, a status of 400 or more refuses the batch. A batch that holds an override takes no `Idempotency-Key`, as the route takes none.
  **Four eyes on an override.** An `Approval-Request` (the header, MCP's `approval_request`, a batch item's member) is carried to the handler's
  first `Do`: that `Do` must be as the request's own actor and `Via`, and its first write must be the action itself on its record
  (`tx.Action(resource, id, action, body)`, with the body the request holds); that write binds the request (the rows count its votes) and the
  request is marked used in its transaction. Any other first write, or a first `Do` as another principal, is refused with nothing written, an
  error that matches `z0.ErrForbidden` (core's own routes answer 409 `approval_refused`); a later write and a later `Do` cite nothing, so a
  second write of the action is judged with no request. A route behind the token that overrides no action needs the scope `routes:<ID>` from every token, one z0
  does not check against the catalogue too (403 `insufficient_scope` before the handler; listed by `z0.Scopes(schemas, plugin)`); core answers the CORS preflight of a
  `CrossOrigin` route itself and no handler sees a preflight. A `CrossSite` route (a form another site posts as a top-level navigation, such as an OAuth
  authorization request) only skips the origin check: core answers no preflight for it and sets no CORS header; a route is never both. A `Form` route's `Body.Read` reads an `application/x-www-form-urlencoded` form
  (each member once, text only) and runs the same check as a JSON body. `Body` and `Answer` are `z0.Body` values: the fields, written with the schema builders, give
  the check, the size bound of the read and the OpenAPI schema. The start refuses a route with no or a bad ID, an ID or a (method, path) given
  twice, a core path, an unknown `Calls` entry, a bad body and an override of an action the plugin does not own.
- `Handler`, `Seed`, `Settings`, `SettingsResource`, `LoginMethods`, `Pages` with `PagesPrefix` and `Session`, `OwnerKey` with `OwnerResolve`, `Storage`, `Start` and `Prune` (the plugin's hourly job: the app's loop that purges the Idempotency-Keys calls it every hour on every instance, with the context of the app; an error is one line on stderr and the next hour tries again): the argument of the option of the same
  name that a module used to be given; the rules and the texts of the faults are the same.

`WithPlugin` returns the plugin's `Handler` and the `Option`. The `Handler` is the handle of `z0.AsHandler`: the capability to write as the
plugin, so only the code that holds it can.

## The pattern

A plugin has one method, `Plugin() z0.Option`. Inside, it calls `z0.WithPlugin`, keeps the returned `Handler` only if it writes as itself
(identity, audit, a mailer), and returns the `Option`. The app always writes `z0.Run(schema.All, x.Plugin(), ...)`.

A plugin that writes as itself keeps the handle and builds the option once:

```go
func New(...) (*Module, error) {
	m := &Module{}
	m.self, m.plug = z0.WithPlugin(z0.Plugin{Name: "identity", Handler: z0.Handler{Needs: needs}, Settings: settings, Routes: m.routes()})
	return m, nil
}

func (m *Module) Plugin() z0.Option { return m.plug }

func (m *Module) do(ctx context.Context, fn func(z0.Tx) error) error {
	return z0.Do(ctx, z0.AsHandler(m.self), fn)
}
```

A plugin that writes as nobody keeps no handle:

```go
func Plugin() z0.Option {
	_, o := z0.WithPlugin(z0.Plugin{Name: "settings", Schemas: []z0.Interface{Setting{}}, SettingsResource: "settings"})
	return o
}
```

Keep the handle in the value `New` returns, never in a package variable: two apps in one process (or two parallel tests) must not share it.

## What a plugin does not see

`z0.Operations`, `z0.Scopes`, `ui.New` and `audit.SQL` see the list they are given: the app appends a plugin's own list, for example
`append(schema.All, id.Resources()...)`. A plugin that carries `Schemas` has them in the app, not in those lists. A plugin's `Setting` keys are
under its name and the app's are under its own (`WithPlugin` of a plugin of the app's: `z0.Plugin{Name: "shop", Settings: ...}`).
