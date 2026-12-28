# Plugins

A plugin is how a module gives an app its resources, routes, settings and handler. `z0.WithPlugin(z0.Plugin{...})` is the one option for it:
each thing a module brings is a field of `Plugin`, so an app cannot wire half of a module. The other options (`WithAuth`, `WithPool`, `WithSeed`,
`WithMiddleware`, `WithBasePath` and the rest) are the app's own.

`z0.Plugin` has these fields; a field left empty brings nothing:

- `Name`: the plugin's, which is also the `Name` of its handler (the rules of `Handler.Name` hold; `z0` and `z0_...` are refused) and the first
  word of every key of `Settings` (`shop` for `shop.api.page`).
- `Schemas`: the plugin's resources. They join the app's list after the app's own and before core's, so the app lists only its own. A type of
  the app that embeds one of them replaces it, under the same name (the plugin's code finds its resource by that name and stays its owner);
  one of another name is refused at the start, exit 2, naming both types.
- `Routes`: the routes the plugin serves itself, the one way to mount an `http.Handler`. See ["Routes"](#routes), below.
- `Bind`: called once with the app's own `z0.Host`, when the app has opened its database and before the owners, the first tables and any `Start`. `Host.Pool` is the
  app's pool, `Host.Scopes` the names of all its scopes, those of a plugin that is listed later among them, and `Host.Schemas` the resources of the app and of its plugins. A plugin that needs one takes it here, so
  whoever lists it hands it none. `ddl` and `migrate` read the declarations alone, `check` and `rewrap` run nothing of a plugin, and none of them calls `Bind`: what a declaration needs is known before. An error
  refuses the start and names the plugin.
- `Handler`, `Seed`, `Settings`, `SettingsResource`, `LoginMethods`, `Pages` with `PagesPrefix` and `Session`, `OwnerKey` with `OwnerResolve`, `Storage`, `Start` and `Prune`: what each brings is said at the field, in the Go documentation of `z0.Plugin`.
  `Prune` is the plugin's hourly job: the app's loop that purges the Idempotency-Keys calls it every hour on every instance, with the context of the app. An error is one line on stderr, and the next hour tries again.

`WithPlugin` returns the plugin's `Handler` and the `Option`. The `Handler` is the handle of `z0.AsHandler`: the capability to write as the
plugin, so only the code that holds it can.

## Routes

A `z0.Route` declares, once, the route's operationId, its way of authenticating and its OpenAPI entry:
`z0.Route{Method, Path, ID, Summary, Public, Authorization, CrossOrigin, CrossSite, Form, Body, Answer, Status, NoControl, AsksRows, Calls, Handler}`.

- **The path** is exact and served by its method: another method is 405 with `Allow`, and HEAD is served by GET. One public GET route may end in `{name...}` and serve every clean path below its prefix (a bundle of files).
- **`Body` and `Answer`** are `z0.Body` values: the fields, written with the schema builders, give the check, the size bound of the read and the OpenAPI schema.
  A `Form` route's `Body.Read` reads an `application/x-www-form-urlencoded` form (each member once, text only) and runs the same check as a JSON body.
- **The scope.** A route behind the token that overrides no action needs the scope `routes:<ID>` from every token, one z0 does not check against the catalogue too: 403 `insufficient_scope` before the handler. `z0.Scopes(schemas, plugin)` lists it.
  A route that overrides no action is for keys and connected applications; a person who signs in is refused.
  For people, declare an action on a resource and serve it by your route: the permission table then says who may.
- **`CrossOrigin`**: core answers the CORS preflight itself, and no handler sees one.
- **`CrossSite`** is for a form another site posts as a top-level navigation, such as an OAuth authorization request. It only skips the origin check: core answers no preflight for it and sets no CORS header. A route is never both.

**The start refuses** a route with no or a bad ID, an ID or a (method, path) given twice, a core path, an unknown `Calls` entry, a bad body, and an override of an action the plugin does not own.

### A route that takes the place of an action

A route whose ID, method and path are those of an action of the plugin's `Handler.Only` is that action's *override*. Core authenticates and calls the handler, and refuses first:

- a token whose scopes are checked and that has not the action's (403 `insufficient_scope`). One that holds no name of the application is [judged by the rows alone](policy-reference.md#when-a-tokens-scopes-are-checked);
- an `Idempotency-Key` (400).

The handler writes with `z0.Do`, so the rows judge it.

**REST and MCP reach it alike.** The document of the record offers the action's control to a token that holds the action's scope (and to one z0 does not check), never to a visitor.
The question of the rows decides it only when the route says `AsksRows` (below); the `Only` claim refuses a client's own question.

- MCP's `run` runs the route in process, with the caller's `RemoteAddr` and `X-Forwarded-For` (stdio: `127.0.0.1`). So it gets what REST gets, the module's limits by address included.
- **It does not run in `/batch`**: a batch item of the action is refused 400 `invalid_batch`, since its handler may commit a refusal of its own (a count of failed codes) that a batch would roll back.
  Core's actions on the outbox are the exception ([outbox.md](outbox.md)).

**What a client is told of it is what its `Route` says.**

- The control and the row of the catalogue have the fields of its `Body`, so declare every member the handler reads.
- They say `"idempotent": false`: the route takes no key, so a client that lost the answer cannot send it again as a safe try, and no flow calls it (the save of a definition that does is refused, `not_supported`).
- It reads JSON (no `Form`) and answers a control with 204, or with a z0 Hypermedia document: another JSON answer is one z0 UI cannot read.

**Check `If-Match` in the handler.** The control carries the `If-Match` of the record, and the OpenAPI operation asks for it.
Compare it with the `version` of the record inside the handler's `Do`, after the rows have answered, and answer 428 for none or `*` and 412 for another version. Core cannot do it for the handler, whose transaction reads the record.

### The scope of the writes it makes

The handler's `Do` is the row's own operation. Core asked the action's scope once, so a `Do` as the request's own actor and `Via` asks no scope of the token for its writes. The rows of their resources judge them: a deny row still refuses, and rows keep reading `$request.scopes`.
Such a `Do` is `z0.As` or `z0.AsHandlerFor` of `PrincipalFrom(ctx)`, also in a goroutine over the same context.

**Keeping the writes to the row's own operation is the module's duty; core never checks it.** A `Do` whose writes the request body names (the resource, the id or the fields) widens the action's scope to whatever the rows allow that actor.

- **Held to the scope of each write** stay a `Do` as another actor or `Via`, a question of `z0.Allowed`, and a route that overrides no action. An upload, a download and an open carry no mark either.
- **The mark keys on the actor and the `Via` alone**, so a `Principal` the module builds with them is covered too, whatever its scopes.
- **A Hook's `z0.Allowed(ctx, ..., PrincipalFrom(ctx))` inside such a `Do`** stays checked against the token's scopes and so fails closed (403 `insufficient_scope`).
  A Hook that asks a question of its own principal inside an override's `Do` must not rely on the cover.

### An owner asks the rows about its caller

**An owner judges its caller by asking `z0.Allowed` inside its own `Do`.** A handler's row for `$request.handler` admits its write for whoever it acts for.
So an override that acts for its caller (an administrator's act on another's record) first asks the action itself: `z0.Allowed(dtx.Context(), req, PrincipalFrom(r.Context()))` inside the `Do` of `z0.AsHandlerFor(h, that principal)`.

- **That one question passes the claim of `Only`**, and the rows judge it unmarked, as the caller's own request, with the login's claims (`$request.auth_age`, `$request.amr`, the token).
- **The login is the one the request's verifier gave**, which the `Do` records as it starts. The question must name that principal: the same actor, kind and via, and any login claim it carries the same.
  The claims a module puts in a `Principal` are never judged. A `Do` off a request records none, so a row that reads the login refuses.
- **Its refusal** is answered by `z0.WriteInsufficientScope` (the 403 `insufficient_scope`, or the 401 step-up of a login too old) or by the module.
- Anywhere else (another context, a Hook, another principal) an action of `Only` stays refused to every question (z0-laws `ModuleWrite.only_owner_asks`; identity's `reset_factors` is the example).

### `AsksRows`: a button only for whom it works

It is for a handler that asks the rows this very action, on the record of the path, as the caller (`z0.Allowed` with `z0.PrincipalFrom`, inside its `Do`, before it writes), as `reset_factors` of `contrib/identity` does. Core then asks them the same question:

- **The document** offers the control where they say yes, or a no that a stronger login would lift, so nobody sees a button that always answers 403.
- **The route** is refused before the handler is called: 404 for a record that is not there or that the caller may not read, then the 403, or the 401 that asks for the stronger login.

The handler still asks in its `Do`, for what changed in between. Both questions read a cited `Approval-Request` as a get reads one, and the first write alone uses it.

- The start refuses the mark on a route with a `Body` or with `NoControl`.
- Without the mark the control stands on the scope alone: a handler whose rows name it (`$request.handler`) may work where the caller's own question would be refused.

### `NoControl`: a step of a page or a program

It is for a mailed code or the answer of an authenticator. No document offers it, for a person or an agent, so MCP does not run it.
Its route, its scope and its rows stay as they are, and the catalogue lists it, with `if_match` false: no document gives its caller a version.

### Four eyes on an override

An `Approval-Request` (the header, MCP's `approval_request`) is carried to the handler's first `Do`.

- **That `Do` must be as the request's own actor and `Via`, and its first write must be the action itself on its record**: `tx.Action(resource, id, action, body)`, with the body the request holds.
  That write binds the request (the rows count its votes), and the request is marked used in its transaction.
- **Any other first write, or a first `Do` as another principal**, is refused with nothing written, an error that matches `z0.ErrForbidden` (core's own routes answer 409 `approval_refused`).
- A later write and a later `Do` cite nothing, so a second write of the action is judged with no request.

## The pattern

A plugin has one method, `Plugin() z0.Option`. Inside, it calls `z0.WithPlugin`, keeps the returned `Handler` only if it writes as itself
(identity, audit, a mailer), and returns the `Option`. The app always writes `z0.Run(schema.All, x.Plugin(), ...)`.

A plugin that writes as itself keeps the handle and builds the option once:

```go
func New(...) (*Identity, error) {
	m := &Identity{}
	m.self, m.plug = z0.WithPlugin(z0.Plugin{Name: "identity", Handler: z0.Handler{Needs: needs}, Settings: settings, Routes: m.routes(), Seed: tables, Bind: m.bind})
	return m, nil
}

func (m *Identity) bind(h z0.Host) error {
	m.pool, m.scopes = h.Pool, h.Scopes
	return nil
}

func (m *Identity) Plugin() z0.Option { return m.plug }

func (m *Identity) do(ctx context.Context, fn func(z0.Tx) error) error {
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

## The first tables of a plugin

A plugin brings the rules of its resources, so that listing it is all there is to do: `contrib/identity`, `contrib/mail`, `contrib/settings` and `contrib/audit` do, and `examples/identity` copies none of their tables.
`Seed` holds the first permission tables of the plugin's resources ([policy-reference.md](policy-reference.md#the-first-policy)). They are in force from the first start that serves the resource: at the
install of an application, when an application that runs adds the plugin, and when a later version of the plugin brings a resource. The start writes
one line for each table it puts in force. Everything after that is the owners':

- **A table that you change in a later version is a draft.** The version in force stays, whoever wrote it. So does a resource that is closed.
- **Your plugin opens its own resources alone,** those in `Schemas`. What a table you give for any other does, at the install as later:

  | The resource is | Your table | A `Need` that counts on it |
  |---|---|---|
  | the application's, or of another plugin that gives none | a draft: the resource stays closed until an owner puts a table in force | refuses the start: the application gives a whole table in `z0.WithSeed` |
  | z0's own | a draft: z0's own table holds | refuses the start: mark the entry `extend`, or the application gives a whole table |
  | of another plugin that gives a table | a second one: the application does not start | the same: mark the entry `extend`, or the application gives a whole table, which takes the place of both |

  The start names your plugin and the entry, as long as the draft is newer than the version in force.
- **Rows are another matter: an entry marked `extend` is in force with the table it extends,** whoever's that is. To list a plugin is the word of whoever deploys it, and its code runs in the program anyway.
  The start names each entry that added rows to a table that is not its plugin's.
- **The application's own table wins.** One it gives with `z0.WithSeed` for a resource of your plugin takes the place of yours, which is not saved, deny rows
  and all; the start names each table it leaves out. An entry marked `extend` adds rows to the table there is, yours or the application's, and they go
  in force with it: a table with no rows is open to whoever a plugin's added row allows, so one that is to refuse everybody has a deny row
  ([operating.md](operating.md#a-module-that-was-tried-under-an-older-release) writes one out).
- **Write the narrow table.** What your table lets through is let through in every application that lists the plugin. Name the owners by `$actor.owner`, a person in person by
  [the direct row](policy-reference.md#the-direct-row), and your own writes by `$request.handler` with their actions; leave the rest to a row of the application. A resource that nobody is to touch yet has a table with no rows, which an
  entry can extend. Give `fields` among the outputs, or no added row can show a part of a record.
- **A row key is a name others build on.** An entry that extends your table and has the key of one of your rows is refused, so a new row of a later version has a key that no application is likely to have.
- **The start checks `Needs` before it writes.** When a handler needs a row on a resource that is new here and no table of this start has it, the start is
  refused and nothing is written. Repair the table and start again: it is the first start still. So a row for each of your `Needs` belongs in `Seed`.
- **Only the tables go in force.** In an application that runs already the seed flows of a plugin that is added are drafts, for an owner to activate, and its
  seed records are never made: the start says both, and a record is made through the API. Do not let `Needs` or `Start` count on either.
- **A resource you once shipped with no table stays closed** when a later version brings one: the application served it, and may rely on that.
  An application with no table at all yet, not even z0's own, as one that never had an owner may be, is at its first install still.

**A resource that is renamed in the code alone is a new one**, open at once over the records it had, also where an owner had closed it. A release that
renames one says so in its migration, with two rows for each name:

```sql
UPDATE z0_known SET resource = 'new' WHERE resource = 'old';
UPDATE decisions SET resource = 'new' WHERE resource = 'old';
```

Then what was open stays open, and what was closed stays closed. The first line alone locks the plugin out: the name is known, nothing is in force for
it, and a Need on it is unmet at every start. A table that names the old one, in a count for example, needs a new version, that of the renamed
resource itself too: until then it refuses every request that reads the count.

## What a plugin does not see

`z0.Operations`, `ui.New` and `audit.SQL` see the list they are given: the app appends a plugin's own list, for example
`append(schema.All, id.Resources()...)`. `z0.Scopes` sees a plugin's resources and routes when it is given the plugin's option. A plugin that carries `Schemas` has them in the app, not in those lists. A plugin's `Setting` keys are
under its name and the app's are under its own (`WithPlugin` of a plugin of the app's: `z0.Plugin{Name: "shop", Settings: ...}`).
