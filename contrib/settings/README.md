# contrib/settings: the overrides of the settings an administrator edits

A module of its own (`github.com/agentum-cloud/z0/contrib/settings`): z0 core declares and reads settings (`z0.Setting[T]`, `Get`), this module
stores the overrides. Experimental until a tag. [docs/settings.md](../../docs/settings.md) is the guide; this file holds the details.

```go
_, mine := z0.WithPlugin(z0.Plugin{Name: "shop", Settings: mySettings}) // every key begins "shop."
z0.Run(schema.All, settings.Plugin(), mine)
```

`settings.Setting` is an ordinary resource named `settings` (so REST, hypermedia, MCP, the permission table, versions and the outbox come with it), and
`settings.Plugin()` makes core read it (`Plugin.SettingsResource: "settings"`). The module has a
Hook and no table of its own and no SQL: it needs no migration of its own, only the table of the resource that `migrate diff` makes.

## Behaviour

- A direct write is in force at once, held to the bounds of the release that serves it, unless a row of the policy refuses it for a key that needs approval. Reset removes the override and never writes the default.
- A client may propose (`proposal: set` with `proposed_value`, or `reset`) beside the value in force; a confirm (`PATCH {"proposal":"none","proposed_value":...}`) writes the stored proposal, a reject drops it. Approvals are records of `settings.SettingApproval` (`setting_id`, `record_version`, `reason`); which keys need approval, how many approvals a confirm counts and who may approve, confirm or withdraw are rows of the policy in force (`examples/settings-approval`). An app with no table for the resource has it closed.
- The rows judge who reads and writes; `redacted` on every row, stamped by core at each start from the declarations now and by the module at each write, is what the reveal row reads (docs/settings.md): a policy without that row shows a Redacted value to every reader it allows. Upgrading an existing table: add the column by hand with its default, `ALTER TABLE settings ADD COLUMN redacted boolean NOT NULL DEFAULT true` (`migrate diff` writes it without one, which a table with rows refuses); the next start stamps the rows. A complete app: `examples/settings-approval`.
- Scopes: `settings:read` reads, `settings:update` writes (or the `Scope` of the declaration), `settings:reveal` shows and writes a `Redacted` value: they are rows of the policy (`examples/settings-approval/policy/seed.json`), and the Hook refuses a write whose token lacks the write scope (and the reveal) with the 403 `insufficient_scope` for every key and value, whatever the policy.
- What the module does not do: docs/settings.md, "What the module does not do".

## Tests

The tests run in this module (`cd contrib/settings && go test ./...`); those that need PostgreSQL use `Z0_TEST_PG` and are skipped when none answers.
