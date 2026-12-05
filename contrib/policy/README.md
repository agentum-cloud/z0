# contrib/policy: a policy as data

A module of its own (`github.com/agentum-cloud/z0/contrib/policy`). A policy is a versioned JSON document of decision tables and meta
rows; each version is an ordinary record. Experimental. This release holds the four resources, the strict reader of the document and its check
against the running app, and the life of a version: check, approve, activate, rollback, discard, withdraw, judged by the meta rows in force, and the
compiled rules that decide every request once a version is in force. It ships no policy templates: plain example documents are in
`testdata/examples` and in the `policy/seed.json` files of `examples/`.

```go
schemas, err := policy.Schemas(schema.All) // the app's resources and PolicyVersion, PolicyHead, PolicyApproval, PolicyActivation
z0.Run(schemas)
```

Copy `policy.Migrations()` (one SQL file) into the migration directory after the migration that creates the four tables.

## The resources

| Resource | Holds |
|---|---|
| `policy_versions` | `number` and `digest` (made by the database), `title`, `description`, `tags`, `reason`, `parent`, `document` (JSON, at most 256 KB), `catalogue_hash`, `report`, `status` (`draft checked active retired discarded`) |
| `policy_head` | one row: `active` and `previous`, and `trail_hash`, the hash of the last trail row as of the last write of the head (the database keeps it; a check puts it into its report, so every activation makes every earlier report and its approvals stale) |
| `policy_approvals` | one person's approval of a version: `reason`, `request_id`, and `created_by` (who, from the token) and `report_digest` (the version's digest), which the database or z0 set; one for each (version, person) |
| `policy_activations` | the trail, append-only: `kind`, `reason`, `request_id`, the versions it names, and `created_by` (who; empty: the operator), `seq`, `report_digest`, `prev_hash` and `hash`, which the database makes in the row's transaction |

The triggers of the SQL file make `number`, `digest`, `seq`, the digests an approval and a trail row are bound to, and the hash chain, so no request body
names them (a body that carries one is a 400). A version is written as a draft and goes forward by the edges of its life only, never back; once it is
past draft its document, title, reason, parent and author never change. Its report and catalogue hash change by a re-check only (while it is checked or retired, which
is also how a retired version becomes a rollback candidate: retired to checked), and `report_digest`, the digest of the report an approval binds to, is made by the database at every check from the report, the catalogue hash, the document and the head's active version: a re-check after the version in force changed has a new digest even when the report text is the same. An approval and a trail row are written once; the head is one
row, never removed, and points (with the version before it) at a version that was checked, which is then never discarded; the writers of a version past draft only grow; an
approval names who approved and a checked or retired version with a report, bound to its report digest as it stands (one approval for each person and report; a
re-check makes the earlier approvals match nothing), and a trail row names a version that is or was active and the report digest it was made on; nothing truncates a table of the module. The app's role needs
USAGE on the sequences `policy_version_number` and `policy_activation_seq` (the triggers run as the caller).

The `Policy` of every resource is one judgement, `lifecycle.Judge`, over the meta rows of the version in force (the head, read by key in the
request's own transaction); this module's Go names no kind and no person-only rule. The floor is a mechanism, not a rule: `unknown` and `system`
never decide a move; with no head, a head that names no active version or one of a schema this build does not know, every request on the four
resources is refused, reads included; the seed is the one way in. Each of the checks has its reason in the code (`engine.go`).

- Who: `meta.who` (left out, everyone with the scope) may read, draft and decide; only the writer of a draft or of a checked version withdraws it (`discard`), whatever the rows say (it still needs the scope `policy_versions:discard`); no other principal's discard clears a change.
- A change is judged by the rows in force, never by the rows it brings, in a class the server computes: `meta` when a meta row differs, `ordinary` when no table row and no high-impact key differs,
  `narrows` when the tables are the same and `high_impact` only grew, `widens` for anything else (the tables are only compared for equality). `need` counts distinct actors (the same person through an agent is one); `apart` keeps the writer
  and the acting chain out of the count; `moves` and `person_only` say who may take which move.
- `check` (also a re-check of a checked or retired version: the rollback candidate) makes the report and its digest; an approval is bound to the
  digest as it stands and counts for no other. `activate` re-runs the check, refuses a stale one (a 422 of the Hook), refuses a document nobody
  present could change (`policy.WithPopulation`, an option of each app, gives who is present: it is called at every activation, never cached, and reads in the request's transaction through `z0.ReaderFrom(ctx)`; none given, an error, an empty list or a list nobody in it can change from, nothing is activated; two apps of one process never count each other's people), then writes in one transaction, in this
  order, the version's status, the trail row (kind `activate`, or `rollback` for a version that was active before) and the head with the retire of
  the version before it. The kind and the actor of an approval and of a trail row are the token's.
- `policy.Seed(ctx, tx, document, reason)` puts the first version in force, as the system, only on an empty head and only when the lock-out test passes.
- **Wiring**: `z0.Run(schemas, policy.Options(policy.WithPopulation(f))...)`. `z0 init` writes this wiring (the population is the one person in `Z0_OWNER`, an input of the lock-out check, validated and announced at start; `-owner` or `Z0_OWNER` is required) and `policy/seed.json`, whose meta rows name that owner as the only admin (`who`; `-anyone` leaves `who` out; the lock-out check counts the admins, and the start logs who may change the policy), and needs the app's `go.mod` to require this module (it runs and downloads nothing); `go run github.com/agentum-cloud/z0/contrib/policy/cmd/z0policy migrations` prints the SQL. Importing a document is a plain `POST /policy_versions` draft. Once a version is in force it rules EVERY resource of the app: one its tables name is judged by them (its Go `Policy()` is not asked, so an app moves a resource to data with no change of the resource), and one no table names is closed, whatever its Go `Policy()` says, so that removing a table can only take authority away. The Go `Policy()` of a resource rules only an app that does not wire the engine. The head is read once per request, in the request's own transaction; the compiled version is cached by the id of the version, so a new head is in force at the next request. With no version in force EVERY resource is closed, even one whose Go `Policy()` allows everything (the way in is the seed or `policy force-activate`; the start logs one line with the absolute path of the seed file it looked for); an app with no `policy.Options` is untouched; a head that names what cannot be read (a version not in force, a document of a schema this code does not read) closes every resource. A refusal logs one line with the keys of the rows that decided, never a value. At start, while the head and the trail are empty, `policy/seed.json` (or `policy.WithDocumentSeed`) is put in force as the system; anything already in force means the file is not read. Over the memory store the seed is not run (it needs PostgreSQL). The settings resource of `contrib/settings` is ruled by the engine like any other (its Redacted-value guard is the module's own `ReadGuard`, whatever the rows say). The keys of `contrib/identity` (`api_key`) are data now (rows of `api_key`); a user's own record is not yet (a table cannot compare a record's id with the actor), so under the engine the `user` resource is closed unless a table of the app names it.
- **Break glass**: `<app> policy force-activate -reason TEXT VERSION` (id or number) moves the head to a checked or retired version outside the API, in one SERIALIZABLE transaction: the document must parse and pass the check against the running catalogue (a version that would close everything is refused), but no approval and no lock-out test (its use is the day nobody can decide), a trail row of kind `break_glass`, the version in force retired, and one row of `z0_operator_log`. No API principal can do it; whoever holds `DATABASE_URL` is the operator. It reads and prints ids and digests of documents only.

A document is saved only after it is checked against the catalogue of the app, which the module holds once for the process: `policy.Schemas` refuses
a second, different catalogue, and a save with none is refused. `policy.DecisionMoves` lists the moves a meta row may name: `policy.approve`, `policy.activate`, and the confirm and the reject of a pending
change of a setting, `settings.confirm` and `settings.reject`. The last two are judged by the meta rows of the version in force as an
activation is (a table never allows the move, but an enforced deny row of it that fires on the move, whatever the route, refuses it: such a deny row is live, and the lock-out count of the check reads them; the table also decides whether the caller can read the record: a record it does not show is the 404 of an absent id, and a resource no table names is closed): a pending change of a setting exists only for a high-impact key, so it is judged as a change that widens: the confirmer is apart from the proposers where the `widens` class says `apart` (or where the stored setting `settings.confirm.separate_person` is on: the row supersedes it, a stored ON value is still honoured), and the
proposer (the principal who made the current proposal, with the agent it acted through: not an earlier proposer that was replaced, not an agent that was only the via of one) may always withdraw their own proposal (reject) whatever the rows say. A confirm is refused where the class asks more than one confirmer (a pending change stores one confirmation), so meta rows that ask two for a widening (`z0 init -meta four-eyes`) leave a settings change unconfirmable for now. The moves of the flow module are judged the same way (`flow.publish`, `flow.activate`, `flow.retire`, `flow.discard`, `flow.adopt`, `flow.renew` for a `flow_version`, `flow.resolve` for a `flow_task`): the class of a move is what it does (publish, activate and adopt widen; retire, discard and renew narrow: a renewal never widens, the module keeps the stored scopes within the fresh token's), `apart` is asked of an activation against the writers of the version, a class that asks more than one confirmer refuses every flow move it governs (none gathers confirmations), and the rows of `testdata/examples/flow-approval.json` keep a high-impact activation, adoption and renewal to a person who acts for themselves. A document that lists neither move leaves nobody to confirm a settings
change, so its `widens` class names both (and `person_only` too, to keep them to persons). The Redacted reveal of a setting is not a meta row: a table that
lets a caller read settings must ask the scopes of the request, or it shows every value; for that reason an app that holds the settings resource and wires the engine starts only when the version in force has the reveal row (a deny row on `redacted` true and `scopes` lacking `settings:reveal`, as in `testdata/examples/settings-approval.json`), and the module's own reads still narrow a get and a list besides. The resources `user` and `api_key` of `contrib/identity` are still refused until their own wiring. A complete app: `examples/settings-approval`.

## Decisions

`schemas, opts, err := policy.Decisions(app, policy.WithOwners(os.Getenv("Z0_OWNER")))`, then `z0.Run(schemas, opts...)` (Experimental).
It is the second engine: an app takes this or `Schemas` and `Options`, never both, and it needs no `z0policy migrations`. The first start
needs PostgreSQL and the tables of `<app> ddl`.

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

## The document

`"schema": 1`, `tables`, `meta`, `cases`, `high_impact`. A member the format does not know is refused at any depth, a repeated member name too.

- A table is the decision table of the draft beside `key` and `resource`: `hit` (`PRIORITY`), `inputs` (ordered `[{"name", "value"}]`: an expression, one aggregate of another resource, or a list (`values`, `path`) that a row reads with `in` and `not_in`, each read as `$input.name`; docs/policy.md, "Inputs and aggregates" and "Lists"; an aggregate or a list of a table of the policy itself is refused), `outputs` (`effect` with the values `deny`, `allow`, and optionally `fields`, a list), `default` (`{"effect": "deny"}`) and `rows`.
- A row is `{"key", "when", "then"}`: `when` is a condition (one atom, or `all` and `any` of them; left out: every request) and `then` is `{"effect": "allow" | "deny"}`, an allow row optionally with `fields`, the fields a patch may change (the union over the matching allow rows; a matching row without `fields` limits nothing).
- An atom names its source in the field: `$request` with `action`, `anonymous`, `kind`, `at`, `writers`, `token`, `scopes`, `internal` or `handler`; `$actor` with `id`, `via`, `present` or `direct`; `$input.name`; `$old.f` and `$new.f` (the record before and after a write); or a field of the resource. Operators `eq ne in not_in lt lte gt gte has lacks`; a value is a literal, `{"ref": ...}`, `{"now": "-72h"}` or arithmetic `{"+": [a, b]}`.
- A row is judged as a condition of core is (docs/policy.md, "Conditions as data"), TRUE, FALSE or NULL: an allow row needs its condition TRUE, a deny row fires unless it is FALSE. `ne` and `not_in` are SQL's `<>` and `NOT IN`: a stored value the schema no longer lists is not equal to the one named. `Document.Eval` reads a record in the Record form and answers an error for a value of another shape.
- `high_impact`: the setting keys a person must confirm (see docs/policy.md): only an addition to the `HighImpact` flag of the Go declaration, never a lowering; the keys the document may list are the catalogue's (`policy.WithSettingKeys`).
- `meta`: `who` (actors; left out, everyone), `classes` (each of `ordinary narrows widens meta`: `need`, `apart`, `moves`) and `person_only` (moves as `module.move`).

`policy.ParseDocument` reads it; `Document.Validate(catalogue)` checks it against the running app (`policy.NewCatalogue(schemas)`): names, closed
domains, the comparison each kind takes, the bounds (64 rows, 8 tables of a resource, 64 conditions and 8 aggregates and lists of a resource, 256 KB).
Every fault is in the error, each with its JSON pointer and a code.

## The check

The `check` move runs the check and stores its report on the version (`report`, `catalogue_hash`); nothing else writes them. The report is JSON with
no wall time: `digest`, `active` and `trail` (they bind the approvals to the version in force), `catalogue`, `population`, `checker`, `findings`,
`cases` and `lock_out`. It is deterministic (sorted findings): the activation runs the check again and compares, unless the digests of every
input are the same.

A finding is data: `code`, `severity` (`refuses`, `blocks`), `resource`, `table`, `rows` (`table/row`), a JSON `pointer` and a `detail`. The codes:
`invalid` and `limit` (a fault of the document), `lock_out` and `case_failed`, which refuse (the check fails with a 422 whose text holds the report;
nothing is stored), and `may_lock_out`, which blocks. The check does not analyse the rows: a dead or masked row checks and activates, and nothing
compares the new version's answers with those of the version in force.

**The lock-out at the check.** The check counts who could still decide a change of this document, under its own meta rows, from the principals the
population names. The report reads only the document, the version in force, the catalogue and the population, never the writers of the version (they belong to this
change, which the rows in force judge): it asks what happens to a later change written by each present principal in turn, counted through the `Via`
chain (an agent that acts for Ana is Ana, so a four-eyes class stays apart from both). If whoever wrote it, the change could not be completed, the
finding is `lock_out`. If only some writer would leave a class without enough approvers, the finding is
`may_lock_out`. The meta rows say who may
do what; no rule of that kind is in the check. With no population given the report says `lock_out.tested: false`, and an activation still needs one.

**The cases.** A document may carry `cases`: a request and the answer its author expects. The check judges each one by the compiled rule of the
document, the one that decides once it is in force, and a case that disagrees is a `case_failed` finding. `cases` defaults to an empty list.

**Acknowledge.** A `may_lock_out` finding stops the activation until the activation names it: `POST /policy_versions/{id}/activate` with
`{"acknowledge": ["may_lock_out"]}`. A finding that refuses is never acknowledged. The trail row (`acknowledged`) keeps the code when the fresh
report has the finding; a name the report has no finding for is ignored and not judged. The list is cleared by every check and no other move sets
it, so an acknowledgement is never carried to another version. The meta rows in force judge it through the move `policy.acknowledge` (who, how
many, who apart, `person_only`) like an approval; with no class that lists the move, an acknowledgement is refused.

## Tests

`cd contrib/policy && go test ./...`; the trigger tests use `Z0_TEST_PG` and are skipped when no PostgreSQL answers.
