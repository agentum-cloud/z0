# contrib/settings: the overrides of the settings an administrator edits

A module of its own (`github.com/agentum-cloud/z0/contrib/settings`): z0 core declares and reads settings (`z0.Setting[T]`, `Get`), this module
stores the overrides. Tagged with each minor release of z0, and by itself for a fix. A name may change in any minor release, with a line in the CHANGELOG, and no clock runs for it until v1.0.0 ([stability](../../docs/stability.md)). [docs/settings.md](../../docs/settings.md) is the guide; this file holds the details.

```go
_, mine := z0.WithPlugin(z0.Plugin{Name: "shop", Settings: mySettings}) // every key begins "shop."
z0.Run(schema.All, settings.Plugin(), mine)
```

`settings.Setting` is an ordinary resource named `settings` (so REST, hypermedia, MCP, the permission table, versions and the outbox come with it), and
`settings.Plugin()` makes core read it (`Plugin.SettingsResource: "settings"`). The module has a
Hook and no table of its own and no SQL: it needs no migration of its own, only the table of the resource that `migrate diff` makes.

## Behaviour

- A direct write is in force at once, held to the bounds of the release that serves it, unless a row of the policy refuses it for a key that needs approval. Reset removes the override and never writes the default.
- **A change that needs approval** is an ordinary PATCH that cites an `approval_request` (header `Approval-Request`), which core's approval resources judge (docs/policy-reference.md, "Approvals").
  Which keys need it, how many votes it counts and who may vote are rows of the policy in force (`examples/settings-approval`).
- **The first table** comes with the module. The owners read the settings, but a Redacted one, and change one in person, but the two that erase data (`z0.data.keep_for`, `z0.data.erase_after`). Nobody else does either.
  An entry of your seed marked `extend` adds rows, and a table of your own takes its place.
- **A table of your own needs the row that hides.** A policy without it shows a Redacted value to every reader it allows. It reads `redacted`, which is on every row, stamped by core at each start from the declarations now and by the module at each write (docs/settings.md).
  To let someone write Redacted keys, narrow the deny row's condition: an allow row cannot override a deny. A complete app: `examples/settings-approval`.
- **Upgrading an existing table**: add the column by hand with its default, `ALTER TABLE settings ADD COLUMN redacted boolean NOT NULL DEFAULT true` (`migrate diff` writes it without one, which a table with rows refuses). The next start stamps the rows.
- **Scopes**: the Catalogue's (`settings:read`, `:list`, `:create`, `:update`, `:patch`, `:delete`, `:restore`, `:erase`), one for each operation, none for a key or a Redacted value.
- **Who reads, who writes which key and who reveals a `Redacted` value** are rows of the policy (`examples/settings-approval/policy/seed.json`).
  The Hook asks the rows about a write first and refuses as they do, with the same 403 for every key and value.
- What the module does not do: docs/settings.md, "What the module does not do".

## Tests

The tests run in this module (`cd contrib/settings && go test ./...`); those that need PostgreSQL use `Z0_TEST_PG` and are skipped when none answers.
