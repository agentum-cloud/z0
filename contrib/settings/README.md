# contrib/settings: the overrides of the settings an administrator edits

A module of its own (`github.com/agentum-cloud/z0/contrib/settings`): z0 core declares and reads settings (`z0.Setting[T]`, `Get`), this module
stores the overrides. Experimental until a tag. [docs/settings.md](../../docs/settings.md) is the guide; this file holds the details.

```go
z0.Run(append(schema.All, settings.Setting{}), append(settings.Options(), z0.WithSettings(mySettings...))...)
```

`settings.Setting` is an ordinary resource named `settings` (so REST, hypermedia, MCP, the Rule, versions and the outbox come with it), and
`settings.Options()` makes core read it (`z0.WithSettingsResource("settings")`) and registers `settings.ConfirmSeparatePerson`. The module has a
Hook and a Rule and no SQL: it needs no migration of its own, only the table of the resource that `migrate diff` makes.

## Behaviour

- A set of a low-impact key is in force at once, held to the bounds of the release that serves it. Reset removes the override and never writes the default.
- Under the policy engine (`contrib/policy`) the confirm and the reject are decision moves judged by its meta rows, and the person check below is not asked; `settings.confirm.separate_person` is superseded by the `apart` row there but a stored ON value is still honoured (only an app with no engine runs the Go rules, until a later release deletes them). Without an engine:
- A write of a `HighImpact` key is a proposal beside the value in force; a person confirms (`PATCH {"proposal":"none","proposed_value":...}`) or rejects it. Only a person confirms or rejects (never an agent, a service or an unknown kind); with `settings.confirm.separate_person` on, a proposer does not confirm, but may always withdraw (reject) their own proposal.
- Under the policy engine the keys a person must confirm come from the document (`high_impact`) besides the `HighImpact` flag of the declarations (the document can only add), and the rows judge who reads and writes; the module keeps `redacted` on every row for the reveal row to read and still narrows a get and a list itself. Upgrading an existing table, for every app that holds the settings resource (with the engine or without): add the column by hand with its default, `ALTER TABLE settings ADD COLUMN redacted boolean NOT NULL DEFAULT true` (`migrate diff` writes it without one, which a table with rows refuses). Rows then read as hidden under the engine until written again; an app with no engine only needs the column. A complete app: `examples/settings-approval`.
- Scopes: `settings:read` reads, `settings:update` writes (or the `Scope` of the declaration), `settings:reveal` shows and writes a `Redacted` value. A reader without reveal does not see the row at all, and a caller who lacks a scope of a write gets the 403 `insufficient_scope` naming `settings:update` and `settings:reveal` for every key and value (the 404 of an absent id for a record the caller may not read), under any Policy. An app with its own Policy decides who reads and who confirms.
- What the module does not do: docs/settings.md, "What the module does not do".

## Tests

The tests run in this module (`cd contrib/settings && go test ./...`); those that need PostgreSQL use `Z0_TEST_PG` and are skipped when none answers.
