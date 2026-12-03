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
  present could change (`policy.WithPopulation`, an option of each app, gives who is present: it is called at every activation, never cached, and reads in the request's transaction through `z0.ReaderFrom(ctx)`; none given, an error, an empty list or a list nobody in it can change from, nothing is activated; two apps of one process never count each other's people), then writes in one transaction, in this
  order, the version's status, the trail row (kind `activate`, or `rollback` for a version that was active before) and the head with the retire of
  the version before it. The kind and the actor of an approval and of a trail row are the token's.
- `policy.Seed(ctx, tx, document, reason)` puts the first version in force, as the system, only on an empty head and only when the lock-out test passes.
- **Wiring**: `z0.Run(schemas, policy.Options(policy.WithPopulation(f))...)`. `z0 init` writes this wiring (the population is the one person in `Z0_OWNER`, an input of the lock-out check, validated and announced at start; `-owner` or `Z0_OWNER` is required) and `policy/seed.json`, whose meta rows name that owner as the only admin (`who`; the templates of meta rows take `admins`, or `anyone: true` as an explicit widening; the lock-out check counts the admins, and the start logs who may change the policy), and runs that command (`z0policy expand`, and `z0policy migrations` for the SQL) only as the app's `go.mod` resolves the module, with the workspace and the environment's flags off; `go run github.com/agentum-cloud/z0/contrib/policy/cmd/z0policy expand FILE` (what `z0 policy expand` runs) prints a template spec's document offline, and importing it is a plain `POST /policy_versions` draft. Once a version is in force it rules EVERY resource of the app: one its tables name is judged by them (its Go `Policy()` is not asked, so an app moves a resource to data with no change of the resource), and one no table names is closed, whatever its Go `Policy()` says, so that removing a table can only take authority away (the classifier reads it as a narrowing). The Go `Policy()` of a resource rules only an app that does not wire the engine. The head is read once per request, in the request's own transaction; the compiled version is cached by the id of the version, so a new head is in force at the next request. With no version in force EVERY resource is closed, even one whose Go `Policy()` allows everything (the way in is the seed or `policy force-activate`; the start logs one line with the absolute path of the seed file it looked for); an app with no `policy.Options` is untouched; a head that names what cannot be read (a version not in force, a document of a schema this code does not read) closes every resource. A refusal logs one line with the keys of the rows that decided, never a value. At start, while the head and the trail are empty, `policy/seed.json` (or `policy.WithSeedFile`) is put in force as the system; anything already in force means the file is not read. Over the memory store the seed is not run (it needs PostgreSQL). The settings resource of `contrib/settings` is ruled by the engine like any other (its Redacted-value guard is the module's own `ReadGuard`, whatever the rows say). The keys of `contrib/identity` (`api_key`) are data now (`z0/keys`); a user's own record is not yet (a table cannot compare a record's id with the actor), so under the engine the `user` resource is closed unless a table of the app names it.
- **Templates**: `z0/owner-only` takes `dev_no_login` (the trial row: a request with no sign-in, never a visitor or the system, loopback only); `z0/settings-approval` wants a person who acts for themselves for confirm and reject, by deny rows that no allow row of another table beats where a table judges the move (an own resource whose moves are named confirm and reject, the check, a flow run step); for the settings resource of `contrib/settings` the meta rows decide those two moves (the shipped meta templates list them in `person_only`; the proposer, an agent included, may always withdraw its own proposal), so that table's person rows are not what keeps them to persons there, and it carries the reveal row (a redacted record needs the scope `settings:reveal`; the real settings resource of `contrib/settings` has the field `redacted`); `z0/keys` carries the mint rows (`agents` is for a source whose agents are not keys: with `contrib/identity` an agent is a key and a key never mints, so the `agent-mints` row takes no effect there) and the rows that let the owner of a key rename or delete it (the scope `identity:keys`, which `policy.WithScopes` must declare). Every shipped row on `$request.kind` names `person` (or `person, agent`), so an unknown kind never matches. See docs/policy.md, "Templates".
- **Break glass**: `<app> policy force-activate -reason TEXT VERSION` (id or number) moves the head to a checked or retired version outside the API, in one SERIALIZABLE transaction: the document must parse and pass the check against the running catalogue (a version that would close everything is refused), but no approval and no lock-out test (its use is the day nobody can decide), a trail row of kind `break_glass`, the version in force retired, and one row of `z0_operator_log`. No API principal can do it; whoever holds `DATABASE_URL` is the operator. It reads and prints ids and digests of documents only.

A document is saved only after it is checked against the catalogue of the app, which the module holds once for the process: `policy.Schemas` refuses
a second, different catalogue, and a save with none is refused. `policy.DecisionMoves` lists the moves a meta row may name: `policy.approve`, `policy.activate`, and the confirm and the reject of a pending
change of a setting, `settings.confirm` and `settings.reject`. The last two are judged by the meta rows of the version in force as an
activation is (a table never allows the move, but an enforced deny row of it that fires on the move, whatever the route, refuses it: the deny rows of `z0/settings-approval` are live, and the lock-out count of the check reads them; the table also decides whether the caller can read the record: a record it does not show is the 404 of an absent id, and a resource no table names is closed): a pending change of a setting exists only for a high-impact key, so it is judged as a change that widens: the confirmer is apart from the proposers where the `widens` class says `apart` (or where the stored setting `settings.confirm.separate_person` is on: the row supersedes it, a stored ON value is still honoured), and the
proposer (the principal who made the current proposal, with the agent it acted through: not an earlier proposer that was replaced, not an agent that was only the via of one) may always withdraw their own proposal (reject) whatever the rows say. A confirm is refused where the class asks more than one confirmer (a pending change stores one confirmation), so `z0/four-eyes` leaves a settings change unconfirmable for now. The moves of the flow module are judged the same way (`flow.publish`, `flow.activate`, `flow.retire`, `flow.discard`, `flow.adopt`, `flow.renew` for a `flow_version`, `flow.resolve` for a `flow_task`): the class of a move is what it does (publish, activate and adopt widen; retire, discard and renew narrow: a renewal never widens, the module keeps the stored scopes within the fresh token's), `apart` is asked of an activation against the writers of the version, a class that asks more than one confirmer refuses every flow move it governs (none gathers confirmations), and `z0/flow-approval` keeps a high-impact activation, adoption and renewal to a person who acts for themselves. A document that lists neither move leaves nobody to confirm a settings
change, so its `widens` class names both (and `person_only` too, to keep them to persons). The Redacted reveal of a setting is not a meta row: a table that
lets a caller read settings must ask the scopes of the request, or it shows every value; for that reason an app that holds the settings resource and wires the engine starts only when the version in force has the reveal row (the template `z0/settings-approval` has it: a deny row on `redacted` true and `scopes` lacking `settings:reveal`), and the module's own reads still narrow a get and a list besides. The resources `user` and `api_key` of `contrib/identity` are still refused until their own wiring. A complete app: `examples/settings-approval`.

## The document

`"schema": 1`, `tables`, `meta`, `cases`, `high_impact`. A member the format does not know is refused at any depth, a repeated member name too.

- A table has a `resource`, `columns` (`key`, `title`, `source`, `field`; source `$request` with field `action`, `anonymous`, `kind`, `at`, `writers`, `token` or `scopes`; `$actor` with `id`, `via`, `present` or `direct`; `record` with a field of the resource; `exists` with `resource.ref`, or `resource` alone: no join, the conditions name the record asked with `{"ref": "$record.field"}`) and `rows`.
- A row has `when` (a cell for each column it tests; a column left out is any), `effect` (`allow` or `deny`), and optionally `fields` (allow only), `disabled`, `mode` (`audit`, deny only).
- A cell is an atom of a condition without its field: `eq ne in not_in lt lte gt gte between`, `includes_actor` (the writers column), `has` and `lacks` (one constant, on `scopes` and `via` only), `exists` (a list of conditions on the related record). A value is a literal, `{"ref": "$actor.id"}` or `{"now": "-72h"}`.
- `high_impact`: the setting keys a person must confirm (see docs/policy.md): only an addition to the `HighImpact` flag of the Go declaration, never a lowering; the keys the document may list are the catalogue's (`policy.WithSettingKeys`).
- `meta`: `who` (actors; left out, everyone), `classes` (each of `ordinary narrows widens meta`: `need`, `apart`, `moves`) and `person_only` (moves as `module.move`).

`policy.ParseDocument` reads it; `Document.Validate(catalogue)` checks it against the running app (`policy.NewCatalogue(schemas)`): names, closed
domains, the comparison each kind takes, the bounds (12 columns, 64 rows, 8 tables of a resource, 64 conditions and 8 exists of a resource, 256 KB).
Every fault is in the error, each with its JSON pointer and a code.

## The check

The `check` move runs the check and stores its report on the version (`report`, `catalogue_hash`); nothing else writes them. The report is JSON with
no wall time: `digest`, `active` and `trail` (they bind the approvals to the version in force), `catalogue`, `findings`, `widening`, `grid`, `cases`,
`lock_out` and `budget`. It is deterministic (sorted findings, a fixed search order): the activation runs the check again and compares.

A finding is data: `code`, `severity` (`refuses`, `blocks`, `informs`), `resource`, `table`, `rows` (`table/row`), a JSON `pointer`, a `witness` built
from the values the cells name (never from a record) and, for a narrowing, the `old` row. A `refuses` finding (`invalid`, `limit`, `dead_row`, `masked`, `lock_out`, `case_failed`)
fails the check with a 422 whose text holds the report; nothing is stored. The informing findings: `duplicate`, `cut`, `deny_unused`, `nobody`,
`null_denies` (a deny row that fires on a value it cannot judge, a NULL, where an allow row matches), `self_grant` (a principal who may create the
related records an `exists` cell reads makes the row match for themself) and `narrows` (a request the version in force admits and this one refuses).
The searches share a budget of 100,000 candidate requests for each resource (a starting value, not measured); one that runs out is an `incomplete`
finding, which blocks, and never a pass.

**The lock-out at the check.** The check counts who could still decide a change of this document, under its own meta rows, from the principals the
population names. The report reads only the document, the version in force, the catalogue and the population, never the writers of the version (they belong to this
change, which the rows in force judge): it asks what happens to a later change written by each present principal in turn, counted through the `Via`
chain (an agent that acts for Ana is Ana, so a four-eyes class stays apart from both). If whoever wrote it, the change could not be completed, the
finding is `lock_out` and refuses (422, nothing stored). If only some writer would leave a class without enough approvers, the finding is
`may_lock_out` and blocks the activation. The meta rows say who may
do what; no rule of that kind is in the check. With no population given the report says `lock_out.tested: false`, and an activation still needs one.

**The cases.** A document may carry `cases`: a request and the answer its author expects. The check judges each one by the compiled rule of the
document, the one that decides once it is in force, and a case that disagrees is a `case_failed` finding, which refuses. `cases` defaults to an empty list.

**The grid.** The report's `grid` is the answer of the document (`allow`, `deny` or `depends`, when a record decides) for each resource, action and
kind of caller, next to the answer of the version in force. It holds at most 2,000 cells; a larger one ends with a cell `{"truncated": true}`.

**Acknowledge.** A `blocks` finding stops the activation until the activation names its code: `POST /policy_versions/{id}/activate` with
`{"acknowledge": ["may_lock_out"]}`. A finding that refuses (`lock_out`, `case_failed`) is never acknowledged. The trail row (`acknowledged`) keeps the
codes named that the fresh report has as blocking findings; a name the report has no finding for is ignored and not judged. The list is cleared by
every check and no other move sets it, so an acknowledgement is never carried to another version. The meta rows in force judge it through the move
`policy.acknowledge` (who, how many, who apart, `person_only`) like an approval; with no class that lists the move, an acknowledgement is refused. The
activation reads the `widening` of the report as well as its findings, and fails closed: `pass` and `narrows` need nothing, `widens`, `may_widen` and
`incomplete` need that same code named, and a report with no `widening` or an unknown one counts as `incomplete`. The shipped meta templates
(`z0/person-only`, `z0/four-eyes`, `z0/policy-admin`) list `policy.acknowledge` in the moves of every class, so a widening can be activated under them, and in
`person_only`, so an agent, or a person through an agent, cannot acknowledge.

### The widening search

With a version in force, the check also asks the question an approver cannot answer by reading rows: does this version admit a request the version in force
refuses? An allow row of this version that no allow row of the version in force covers, and a deny row of the version in force that no deny row of this one
keeps, is searched (a deny row only against the allow rows of this version that can fire together with it, and not at all when none can). The candidates of
the grid are judged by both versions, and the first that this version admits and the version in force refuses is a `widens` finding with that witness. The
grid holds, for each column, NULL, every value a cell of either version names (and the values just outside an interval), a value no cell names and, for a
column with a closed domain of at most 12 values, every value of it: the kinds of principal and token are always tried, a request with a signed-in actor, the
visitor, the request with no sign-in, the system (kind `system`, no actor, no token: a handler's write-back through its api, the stdio mcp command with no actor) and an actor
that holds no token (a handler under `z0.WithActor`, `Z0_ACTOR`: its scopes are NULL), and a token held by no actor (a handler's api given a `z0.Principal` with an empty `Actor`: kind service or unknown). The grid leaves out only a request z0 never sends, because a search that walks it all
counts as a proof (`possible` in lint.go says which, and a test sends each class through a real app). For a set column (`$request.scopes`, `$actor.via`) it holds NULL, the empty set and each scope or agent a cell names
alone; for the scopes also every set of several of the scopes the cells name (all the subsets while at most four are named, else all of them together) and the
set of all the scopes the catalogue knows. `$actor.direct` is tried true, false and NULL (an actor that acts through an agent, one that does not, and no
actor). An `exists` cell, with a condition that names the record asked by `{"ref": "$record.field"}` or not, is opaque to the search (one answer for the whole
column): a row whose exists cell differs from every cell of the version in force is never proved no wider, it reads `may_widen` or `widens`.

A search that walked its whole grid and found nothing has proved the row covered, and says nothing, when every row of both versions holds plain cells only
(finite sets and intervals: no reference, instant offset, `exists`, `writers`, set of scopes or list of fields) and no column was cut short: merging
`get person` and `get agent` into `get kind in [person, agent]` is no widening. Otherwise a row with no such candidate may still widen (the cover that
spares it is sound, not complete): `may_widen`, a `blocks` finding (the activation names its code to go on: see Acknowledge). The `widening` of the report is the worst of the findings, in this
order: `widens`, `incomplete`, `may_widen`, `narrows` (the version in force admits a request this one refuses, and nothing wider was found), else `pass`
(nothing found either way, or no version in force). A reordered table, an added row, a deny row removed or narrowed, a deny row turned to audit or off, a `NULL`
amount, an `exists` cell and a closed resource opened are all judged by the same search, never by reading the text.

The widening search has a budget of its own, 200,000 steps for each resource (the columns, each candidate and each row judged on it; measured: of the realistic
documents of 8 to 12 rows, none ran out, and the largest needed about 105,000, with the system request and the token held by no actor in the grid). A search that runs out says `incomplete`, which is a `blocks` finding like `may_widen` and
is never a pass: unlike the lint's searches, whose missing finding only informs (`not_searched`), a change is not shown narrower by a search that stopped.

`classify` reads this report and nothing else of the check: a change is `meta` when a meta row differs, `ordinary` when no table row does, and
`narrows` only when the report stored for this version was made against the version now in force (its `active` is the head's), its `widening` is
`pass` or `narrows` and its `findings` list is present and holds no `widens`, `may_widen` or `incomplete`. Anything else is `widens`: no report, the
report of an earlier version in force, a report with no list of findings, or a forged `pass` beside a finding that widens. It fails closed.

## Tests

`cd contrib/policy && go test ./...`; the trigger tests use `Z0_TEST_PG` and are skipped when no PostgreSQL answers.
