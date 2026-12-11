# Plugins

A plugin is how a module gives an app its resources, routes, settings and handler. `z0.WithPlugin(z0.Plugin{...})` is the one option for it: the
options a module used to be given one by one (`WithHandler`, `WithPublic`, `WithPublicAuthorization`, `WithCrossOrigin`, `WithDocs`,
`WithStart`, `WithPages`, `WithStorage`, `WithSettings`, `WithSettingsResource`, `WithLoginMethods`, `WithOwnerLookup`) are fields of `Plugin`
and are no longer exported, so an app cannot wire half of a module. The options of the app itself (`WithAuth`, `WithPool`, `WithSeed`,
`WithMiddleware`, `WithBasePath` and the others) stay.

`z0.Plugin` has these fields; a field left empty brings nothing:

- `Name`: the plugin's, which is also the `Name` of its handler (the rules of `Handler.Name` hold; `z0` and `z0_...` are refused) and the first
  word of every key of `Settings` (`shop` for `shop.api.page`).
- `Schemas`: the plugin's resources. They join the app's list after the app's own and before core's, so the app lists only its own. A type of
  the app that embeds one of them replaces it.
- `Handler`, `Seed`, `Settings`, `SettingsResource`, `LoginMethods`, `Public` with `PublicPaths`, `PublicAuthorization`, `CrossOrigin`, `Bearer`,
  `Docs`, `Pages` with `PagesPrefix` and `Session`, `OwnerKey` with `OwnerResolve`, `Storage` and `Start`: the argument of the option of the same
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
	m.self, m.plug = z0.WithPlugin(z0.Plugin{Name: "identity", Handler: z0.Handler{Needs: needs}, Settings: settings, Public: m.routes(), PublicPaths: paths})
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
