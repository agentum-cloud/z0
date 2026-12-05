# contrib/policy: a policy as data

A module of its own (`github.com/agentum-cloud/z0/contrib/policy`). A policy is a set of decision tables kept as records: each table is
versioned, and the version in force judges every request on its resource. Experimental. One engine: `policy.Decisions`. Which keys of a
setting need approval, how many approvals a change counts and who may approve are rows of these tables, never Go: see
`examples/settings-approval` for the counted approvals of a setting change, and docs/policy.md.

## Decisions

`schemas, opts, err := policy.Decisions(app, policy.WithOwners(os.Getenv("Z0_OWNER")))`, then `z0.Run(schemas, opts...)` (Experimental).
It is the one engine of the module. The first start needs PostgreSQL and the tables of `<app> ddl`.

| Resource | What it is |
|---|---|
| `decision` | one decision table; with `resource` (unique, fixed) it is the permission table of that resource |
| `decision_version` | the table, `draft`, `active`, `retired` or `discarded`; moves `activate` and `discard`. Only a draft is edited |
| `decision_approval` | one actor's approval of a version with the `record_version` they read; never changed, deleting it withdraws it; 409 `stale_record` for other content |

Every request on a resource is judged by the version in force of its permission table; a resource with none is closed, and so is one whose
table names a field or resource the app no longer has. `activate` is judged by the table in force before it, never by the candidate.

**The first tables** (`seeds/decisions.json`) are put in force at a start while the app has no decision, for the actor ids of
`WithOwners`, with one line of the log; with no owner every resource stays closed. They let an owner manage the three resources above and
nothing else: each resource of the app needs a table of its own. One owner is enough: **no approval is asked**. Their deny rows: a
permission table is never deleted (`keep-the-permission-tables`); only the creator of a version edits it (`only-its-creator-edits`); only
a person or an agent approves (`people-and-agents-approve`), and only the creator of an approval withdraws it
(`only-its-creator-withdraws`).

**Another actor.** To make an activation need another actor: a person, or an agent with its own id, add the input and the deny row of
[testdata/examples/decisions-four-eyes.json](testdata/examples/decisions-four-eyes.json) to the table of `decision_version` and activate
it. An approval then counts only for the content read, and only from another actor than the creator (the creator's agent is the same
actor, while an agent that signs in as itself is another one). Add it only when there is a second owner. Write such a condition as a **deny** row: a condition on an allow row is passed by any
other row that allows. The same file is what `TestSeedNoSelfApproval` runs.

**The way back in.** `<app> policy force-activate -reason TEXT seed` puts the three first tables back in force as new versions, for the
owners of `WithOwners`, with a row of `z0_operator_log`; other tables stay. It needs `DATABASE_URL`.
`policy.WithSeedFile(path)` adds the app's own first tables, a JSON list of `{"name","resource","table"}` (one per resource; `["@owners"]`
stands for the owners), read only while the app has no decision and after the three above; a file that is missing or faulty stops the start.

## Evaluate

`POST /decisions/{id}/evaluate` (with the decision tables of `policy.Decisions`; Experimental) computes a table and writes nothing. It
needs a token: an anonymous request gets 401 whatever the rows say (not supported). Who may ask is a row of the permission table of `decision` with `$request.action` `evaluate` (a token whose scopes are
checked needs `decisions:evaluate`, with `decision_versions:read` for a `version_id` and the read of the resource for a `record_id`;
without `decisions:evaluate` the answer is the API's 403 `insufficient_scope` with its challenge). It is in `/openapi.json`, not on `/mcp` or `/batch`.

| | Body | Answer 200 |
|---|---|---|
| permission table in force | `{"record_id", "action"}`: an operation or a move of the resource; not `list`, `create`, `restore`. The caller must be able to get the record, else 404 | `{"effect", "version_id", "row"}`; a deny is a 200 |
| value table in force | `{"inputs"}`: the inputs that have a `type`, all of them; computed inputs read data | `{"outputs", "version_id", "row"}` |
| any `version_id` of the decision | `{"version_id", "action", "record", "old", "new", "inputs"}` (a value table: `version_id`, `inputs`): every input, the computed ones too. No data is read. The caller must be able to get that decision version, else 404 | as above |

`row` is the key of the row that decided, or `default`. A table that cannot be computed (an input the body lacks, a row that cannot
be judged and could change the result, a table the app no longer reads, no version in force) is 422 `undetermined` with `decision`,
`version_id` and `row`, and one log line. On the version in force a permission table answers what the request itself would for a write
that changes nothing but what its move sets. One limit: `$request.writers` is not read, so a row on it cannot be judged here. A caller
who may not evaluate gets the 403 of any refusal of a table, with `decision` and `row` of the table of `decision` (404 when the decision
is not theirs to get).

Grant `evaluate` only to who may learn the outputs. On the version in force the computed inputs of the table read data as the real request
does, with values the caller supplies for a value table: those reads are not filtered by what the caller may see, so an answer can tell
something of records the caller cannot get.


## The table

A table is the decision table of the draft beside `key` and `resource`. A member the format does not know is refused at any depth, a repeated member name too.

- `hit` (`PRIORITY`), `inputs` (ordered `[{"name", "value"}]`: an expression, one aggregate of another resource, or a list (`values`, `path`) that a row reads with `in` and `not_in`, each read as `$input.name`; docs/policy.md, "Inputs and aggregates" and "Lists"; an aggregate or a list of a table of the policy itself is refused), `outputs` (`effect` with the values `deny`, `allow`, and optionally `fields`, a list), `default` (`{"effect": "deny"}`) and `rows`.
- A row is `{"key", "when", "then"}`: `when` is a condition (one atom, or `all` and `any` of them; left out: every request) and `then` is `{"effect": "allow" | "deny"}`, an allow row optionally with `fields`, the fields a patch may change (the union over the matching allow rows; a matching row without `fields` limits nothing).
- An atom names its source in the field: `$request` with `action`, `anonymous`, `kind`, `at`, `writers`, `token`, `scopes`, `internal` or `handler`; `$actor` with `id`, `via`, `present` or `direct`; `$input.name`; `$old.f` and `$new.f` (the record before and after a write); or a field of the resource. Operators `eq ne in not_in lt lte gt gte has lacks`; a value is a literal, `{"ref": ...}`, `{"now": "-72h"}` or arithmetic `{"+": [a, b]}`.
- A row is judged as a condition of core is (docs/policy.md, "Conditions as data"), TRUE, FALSE or NULL: an allow row needs its condition TRUE, a deny row fires unless it is FALSE. `ne` and `not_in` are SQL's `<>` and `NOT IN`: a stored value the schema no longer lists is not equal to the one named.

A table is checked against the running app when it is saved (`policy.NewCatalogue(schemas)`): names, closed domains, the comparison each kind
takes, the bounds (64 rows, 8 tables of a resource, 64 conditions and 8 aggregates and lists of a resource, 256 KB). Every fault is in the error,
each with its JSON pointer and a code. A table is never analysed for dead or masked rows.

## A setting that needs approval

The settings module keeps the proposal on the row and the approvals as records of `settings.SettingApproval`. A confirm applies exactly the
stored proposal of the version the counted approvals cite; a write of the setting after an approval leaves it counting nothing. Which keys
need approval, how many approvals count and who may approve (not the proposer of the version approved, for one) are rows of the tables of
`setting`, `setting_approval` and the move `confirm`: `examples/settings-approval/policy/seed.json`.

## Tests

`cd contrib/policy && go test ./...`; the trigger tests use `Z0_TEST_PG` and are skipped when no PostgreSQL answers.
