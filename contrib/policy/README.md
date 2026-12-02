# contrib/policy: a policy as data

A module of its own (`github.com/agentum-cloud/z0/contrib/policy`). A policy is a versioned JSON document of decision tables and meta
rows; each version is an ordinary record. Experimental. This release holds the four resources, the strict reader of the document and its check
against the running app, and the life of a version: check, approve, activate, rollback, discard, withdraw, judged by the meta rows in force. The
compiled rules come in the part that follows.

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
- A change is judged by the rows in force, never by the rows it brings, in a class the server computes (`ordinary`, `narrows`, `widens`, `meta`;
  anything not shown a narrowing is a widening). `need` counts distinct actors (the same person through an agent is one); `apart` keeps the writer
  and the acting chain out of the count; `moves` and `person_only` say who may take which move.
- `check` (also a re-check of a checked or retired version: the rollback candidate) makes the report and its digest; an approval is bound to the
  digest as it stands and counts for no other. `activate` re-runs the check, refuses a stale one (a 422 of the Hook), refuses a document nobody
  present could change (`policy.WithPopulation` gives who is present: it is called at every activation, never cached, and reads in the request's transaction through `z0.ReaderFrom(ctx)`; none given, an error, an empty list or a list nobody in it can change from, nothing is activated. z0 builds a resource's Hook from its type, so the module holds one population per process: a second, different one is refused, as a second catalogue is), then writes in one transaction, in this
  order, the version's status, the trail row (kind `activate`, or `rollback` for a version that was active before) and the head with the retire of
  the version before it. The kind and the actor of an approval and of a trail row are the token's.
- `policy.Seed(ctx, tx, document, reason)` puts the first version in force, as the system, only on an empty head and only when the lock-out test passes.

A document is saved only after it is checked against the catalogue of the app, which the module holds once for the process: `policy.Schemas` refuses
a second, different catalogue, and a save with none is refused. `policy.DecisionMoves` lists the moves a meta row may name.

## The document

`"schema": 1`, `tables`, `meta`, `cases`. A member the format does not know is refused at any depth, a repeated member name too.

- A table has a `resource`, `columns` (`key`, `title`, `source`, `field`; source `$request` with field `action`, `anonymous`, `kind`, `at` or `writers`; `$actor` with `id`; `record` with a field of the resource; `exists` with `resource.ref`) and `rows`.
- A row has `when` (a cell for each column it tests; a column left out is any), `effect` (`allow` or `deny`), and optionally `fields` (allow only), `disabled`, `mode` (`audit`, deny only).
- A cell is an atom of a condition without its field: `eq ne in not_in lt lte gt gte between`, `includes_actor` (the writers column), `exists` (a list of conditions on the related record). A value is a literal, `{"ref": "$actor.id"}` or `{"now": "-72h"}`.
- `meta`: `who` (actors; left out, everyone), `classes` (each of `ordinary narrows widens meta`: `need`, `apart`, `moves`) and `person_only` (moves as `module.move`).

`policy.ParseDocument` reads it; `Document.Validate(catalogue)` checks it against the running app (`policy.NewCatalogue(schemas)`): names, closed
domains, the comparison each kind takes, the bounds (12 columns, 64 rows, 8 tables of a resource, 64 conditions and 8 exists of a resource, 256 KB).
Every fault is in the error, each with its JSON pointer and a code.

## Tests

`cd contrib/policy && go test ./...`; the trigger tests use `Z0_TEST_PG` and are skipped when no PostgreSQL answers.
