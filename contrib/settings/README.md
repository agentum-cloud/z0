# contrib/settings: the overrides of the settings an administrator edits

A module of its own (`github.com/agentum-cloud/z0/contrib/settings`): z0 core declares and reads settings (`z0.Setting[T]`, `Get`), this module
stores the overrides. Experimental until a tag. [docs/settings.md](../../docs/settings.md) is the guide; this file holds the details.

```go
z0.Run(append(schema.All, settings.Setting{}), append(settings.Options(), z0.WithSettings(mySettings...))...)
```

`settings.Setting` is an ordinary resource named `settings` (so REST, hypermedia, MCP, the Rule, versions and the outbox come with it), and
`settings.Options()` makes core read it (`z0.WithSettingsResource("settings")`). The module has a
Hook and no Rule and no SQL: it needs no migration of its own, only the table of the resource that `migrate diff` makes.

## Behaviour

- A set of a low-impact key is in force at once, held to the bounds of the release that serves it. Reset removes the override and never writes the default.
- A write of a `HighImpact` key is a proposal beside the value in force; a confirm (`PATCH {"proposal":"none","proposed_value":...}`) or a reject decides it. Who may is the rows of the policy in force (`contrib/policy`: the meta rows judge the moves `settings.confirm` and `settings.reject`, `z0/person-only` and `z0/four-eyes` are the shipped ones); a proposer may always withdraw their own proposal. An app with no policy has no rule, and the resource is closed; without a policy engine that judges the moves nobody confirms or rejects (the Hook refuses, whatever rules the app supplies).
- The keys a person must confirm are the `HighImpact` flag of the declarations plus the document's `high_impact`; the rows judge who reads and writes; the module keeps `redacted` on every row for the reveal row to read, and its `ReadGuard` hides a Redacted value from a reader without reveal whatever the rows or the app's own rules allow (by the declaration now, not the stamp). Upgrading an existing table: add the column by hand with its default, `ALTER TABLE settings ADD COLUMN redacted boolean NOT NULL DEFAULT true` (`migrate diff` writes it without one, which a table with rows refuses); rows read as hidden until written again. A complete app: `examples/settings-approval`.
- Scopes: `settings:read` reads, `settings:update` writes (or the `Scope` of the declaration), `settings:reveal` shows and writes a `Redacted` value: they are rows of `z0/settings-approval`, and the Hook refuses a write whose token lacks the write scope (and the reveal) with the 403 `insufficient_scope` for every key and value, whatever the policy.
- What the module does not do: docs/settings.md, "What the module does not do".

## Tests

The tests run in this module (`cd contrib/settings && go test ./...`); those that need PostgreSQL use `Z0_TEST_PG` and are skipped when none answers.
