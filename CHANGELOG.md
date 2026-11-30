# Changelog

All notable changes of z0 are here, in the layout of [Keep a Changelog](https://keepachangelog.com/). Versions follow semantic versioning from v1.0.0; before it, a Promised item of [docs/stability.md](docs/stability.md) changes only in a minor release, listed under Breaking, and never in a patch. Every release lists Breaking, Added, Changed, Fixed and Database, and a section with nothing in it is left out.

## v0.3.0 - unreleased

### Breaking

- The query names `q` and `fields` are reserved (not implemented): a field that has `Filter()` and is named `q` or `fields` is refused at start, as a field named `limit` is ("filter parameter ... is used twice or is reserved"). Rename the field. docs/stability.md (Query names).
- `Z0_STORE=memory` is Experimental, for development only (it was Promised): it runs no trigger and no rule of the database. The behaviour is the same; only the promise is smaller.
- A Hook is now called on a delete and a restore too (to refuse only). A v0.2.0 hook that does not look at `req.Op` runs on them: one that refuses a record it finds invalid (a blank title) now refuses the delete of that record, and one that changes `rec` without checking the op now answers 422 `hook_refused` on a delete. Test `req.Op` first. docs/schema.md "Hooks".
- A Rule is now also asked, read-only, when a hypermedia document is built: once for each write control the document would offer, in the snapshot of the read (a get, a list, an `_embedded` target and the answer of a write). `update` and `patch` are asked with `New` equal to `Old` (the write that changes nothing), `create` with `New` nil, `delete` and `restore` as always. A control the rule denies, or a scope that leaves the record out, is left out of the document, and the MCP tool `run` answers "not offered now" for it instead of sending the request; REST and `/batch` still answer 403. An error, a panic and `InsufficientScope` keep the control, so the client that sends the request gets the 403 that carries the step-up. A v0.2.0 rule that refuses an unchanged update or patch, or a create with `New` nil, now hides a control it would allow; a rule with a side effect now runs on reads; a rule that reads a record for each record listed costs one read per record (about 15 ms for a list of 200 on PostgreSQL 18, against 0.4 ms), and one that reads nothing about 0.14 ms. A plain JSON read asks nothing. A document with controls never answers 304 on its version tag. The tests of the repository that expected a control and then its 403 now expect the control absent: `TestAPolicyIsNotBypassedByBatchOrMCP`, `TestAuthMCPCarriesTheCallersActorAndPrincipalToTheRules` and `TestAuthStdioVerifiesZ0TokenOnceAndActsAsItsActor`; `TestRuleSeesTheRequest` only sets `At` aside before it compares the whole `Request`, because z0 now sets it. docs/policy.md, docs/stability.md (Control presence).

### Added

- `Field.Info()` and `FieldInfo{Name, Kind, Secret}` (Experimental): a module can ask a field its name, its kind and whether it is Secret (an audit trigger copied Secret columns because `z0.Field` was opaque). `Field` is sealed, so adding the method breaks no one.
- `Generated()` on a field (Experimental): the database provides the value (a `BEFORE INSERT` trigger that numbers a record, a total, a column default). A client cannot write it (400 `invalid_record`, field code `generated`, unless it repeats the stored value); z0 leaves it out of its INSERT and UPDATE; a replace or a patch keeps it; it is `Optional()`, and cannot be `Secret()` or have a `Default`. OpenAPI and `_fields` mark it `readOnly`. A default, a trigger or a PostgreSQL generated column that a hand-written file gives its column survives `migrate check`, `diff` and the start check (a default or an expression on the column of a `Generated` field is not a difference). docs/schema.md "Generated".
- A write answers the row the database stored. The PostgreSQL store reads the row back (`RETURNING`), so a value that a trigger or a generated column set is in the `201` or `200`, in its `ETag` and in the outbox message, as a get shows it (before, a trigger's number was `null` in the answer of the create and set in the get of the same version). The memory store answers the record it stored.
- The Hook runs on a delete and a restore, to refuse only (Experimental): `Request.Op` is the delete or the restore, `rec` and `Request.Old` the stored record; an error is the 422 `hook_refused`, and a change to `rec` is a 422 with a fixed text and one error log line. A restore of a live record and an idempotent replay run none. docs/schema.md "Hooks".
- `ReaderFrom(ctx)` (Experimental): a Hook reads through the `Reader` a Rule gets, in the transaction of the write, with no memo (a `/batch` item sees the item before it); valid only inside the hook call. The Hook is no longer a pure function of its arguments but still has no side effect. docs/schema.md "Hooks".
- `Request.At` (Experimental): the time of the request, set once by z0 and the same for the probe and the write of one call; a rule may use it, and a control a document offers may then be refused by the write (a grant that ends in between).
- `Any`, `All` and `Exists` (Experimental): the filters of a scope are a tree. `Any(f...)` is an OR (none is false), `All(f...)` an AND (none is true), and `Exists(resource, refField, f...)` says a live record of `resource`, whose Ref `refField` holds this record's id, satisfies `f`: "mine, or public, or one a grant row names" is one scope, with no id list (the `Reader` and `In` stop at 200, and the ids in a scope broke the cursor of every reader when one grant changed). No `Not`. A list and a get compile the tree to SQL (`(a OR b) AND EXISTS (SELECT 1 FROM ...)`, live rows only); a write and a probe evaluate it in Go on Old and New, one read of the transaction for each `Exists`, with no memo. The same random trees give the same lists in the memory store and PostgreSQL. A tree has at most 4 nested levels, 64 conditions and 8 `Exists` (tuning, not promised); a rule that returns more, or an `Exists` the app cannot answer, is refused (403, logged once). The `resource` is read raw, as the `Reader` reads it. Inside an `Any`, `All` or `Exists` an `In` with no value is false (at the top of a scope it is still an error), and the bound counts only the conditions of a tree: the filters of the top-level AND are not counted, as before. A `Reader.List` takes the same tree. See docs/policy.md, "Own, shared or covered by a grant".

- `Part()` on an edge (Experimental): `z0.To("order", Order{}).Part()` says a line is a part of its order; every write of the line (create, update, patch, delete, restore) bumps the order's `version`, `updated_at` and `updated_by` in the same transaction, once for each write (a `/batch` of three lines raises the order by three), so an approval that carries the order's If-Match is 412 once a line changed. The chain is followed: a write of an option of a line bumps the line and the order, each once. The bump runs no hook or rule of the order and enqueues no outbox message; there is no cascade on delete. A tree (an edge to its own resource) is a chain too. docs/relations.md.
- `Writers() bool` on a schema (Experimental): true makes the table keep the distinct writers of a record and of its Part children at any depth, in a nullable `jsonb` column `z0_writers` (an array of `{"actor", "via"}`), written in the same UPDATE as the write and never reset; `Request.Writers` (Experimental, a `[]z0.Writer`) gives it to a Rule and a Hook. An agent acting for a person is a writer apart from the person: the actor is the person and `via` the agent, which z0 reads from `Principal.Claims["via"]` (Experimental); the principal's kind is not recorded. No answer holds it and a client cannot set it. A resource that does not ask has no column. docs/policy.md has the rule that refuses an approval by a writer.

### Database

- An app that makes a resource keep its writers (`Writers() bool`) needs one new nullable column on its table, `z0_writers jsonb`: run `migrate diff`, apply it, then deploy (the start check refuses the new binary until then). Rows written before keep NULL, the empty set: the set holds writers from the opt-in on, and docs/policy.md gives the `UPDATE` that seeds it from `created_by` and `updated_by`. No other table changes; an app that does not opt in has the same DDL.

### Changed

- `WithHandler` may be given several times (it was refused the second time): each handler whose resources include the event's is called, one after another in the order given, with the same `Event`; the message is delivered when all return nil, and when one fails the others still run and the message is delivered again to every one, so each handler must be idempotent by `Event.ID`. A module that writes back keys the write by `Event.ID` and its own name. docs/outbox.md (Several handlers), docs/stability.md.
- The retry of a write is a time budget, not ten runs: a transaction that PostgreSQL cannot serialize (40001, 40P01) is run again, with a short random pause, while 2 s from its first run last and never past the request's deadline; then the answer is the same 409 `contention`. On a small table SERIALIZABLE's index read locks cover a page, so writers of different records abort each other: 20 such writers ended 7 to 15% of their writes in 409 after ten runs and none under the budget. The same budget is in `contrib/identity` (its lost COMMIT is still 503 `outcome_unknown`). docs/stability.md (The retry budget of a write).

## v0.2.0 - 2026-11-30

### Added

- `contrib/identity` (a module of its own, Experimental): users, login and API keys for an application with no identity provider. `POST /signup`, `/login`, `/otp`, `/otp/verify`, `/token`, `/revoke`, `/keys`, `/password` and `/email`; the resources `users` and `api_keys`; opaque tokens (`z0at_` access, `z0rt_` refresh with rotation and reuse detection, `z0k_` key) that `WithAuth` verifies for the API and for `/mcp`; email codes through a `Sender` you give it (it renders and sends no mail); a forgotten password that ends every token and key; a login throttle that fails closed. `docs/identity.md`, `contrib/identity/README.md`, `examples/identity` (a module of its own, with an end-to-end test against a real PostgreSQL and `/mcp`).
- `WithPublic(h, paths...)`: serves `h` at exact paths with no token, for the routes of a module that are called before there is one (a login, a token endpoint). It runs inside the Host and Origin check, the deadline and every `WithMiddleware` function, outside `WithAuth`; the middleware and `h` see no `Authorization` header, and `h` no actor. A path of z0's or of a resource, `/`, a path given twice and a nil handler are refused (exit 2). Experimental.
- `WithDocs(fragment)`: merges an OpenAPI 3.1 fragment (`paths`, `components.schemas`, `tags`) into `/openapi.json`, so the routes of `WithPublic` are described. Only public paths; each operation gets `security: []`; a path or schema of z0's or given twice, a dangling `$ref`, a bad fragment are refused (exit 2). The document without a fragment is unchanged. Experimental.
- docs/schema.md: a module ships its tables in a schema of its own (a hand-written file beside the migrations; `migrate check`, `diff` and `lint` leave the schema alone, a foreign key to a resource included), with a test.
- `Secret()` on a field: written by the client, kept by the store, seen by a Hook and a Rule, and in no answer (a write, a replay, a get, a list, an expanded target, a batch result, MCP); OpenAPI and `_fields` mark it `writeOnly`. A PUT that leaves it out keeps the stored value; a patch checks only the Secret members it sends; the page of a list does not depend on its size. A Secret with Filter, Sort, Unique, Immutable, Default or Values is refused when the schema is read, and a rule scope that names one is a 403. `docs/schema.md`.
- `database_refused` (422, Experimental): a write that a trigger (`RAISE EXCEPTION`, `detail` is its message) or a CHECK constraint (`detail` is its name) refused, in REST, `/batch` and MCP; never PostgreSQL's `DETAIL`, `WHERE` or `HINT`, which hold the row (a Secret too). A rule that refuses at COMMIT (a deferred constraint trigger) is the same 422. Other database errors stay 500; the retry on 40001, 40P01, 23505 and 23P01 is unchanged. docs/schema.md, "Rules in the database".

### Changed

- `WithMiddleware` wraps the routes of `WithPublic` too (a rate limiter or an access log covers a login). A middleware that requires a `Principal` must let the public paths through. `WithPublic` is not in a release yet, so this is not a break.

### Database

- The tables of `contrib/identity` (`identity.password`, `attempt`, `token`, `key_digest`, `otp`) are in the schema `identity`, which `migrate diff`, `check` and `lint` do not compare; the application copies the module's three files into its migration directory and runs `migrate hash`. `users` and `api_keys` come from the declarations. No table of z0 changes and the outbox is untouched.

## v0.1.0 - 2026-11-29

The first tag: this is what the repository holds since it started. The Promised set is frozen in docs/stability.md.

### Breaking

- The Go side says update, not replace: `OpReplace` is `OpUpdate` and `ActionReplace` is `ActionUpdate`, so the action string a rule, an `Event` and the outbox `op` carry is `update`. The wire (`PUT`) is unchanged.
- Operator and Go API: `Z0_ALLOWED_HOSTS` refuses an entry with `*`, `:`, `/` or a space; `Z0_LISTEN` wins over `PORT` (both set was exit 2); `help`, `-h` and `--help` exit 0 on stdout; a malformed `Z0_DEV_DATABASE_URL` is exit 2; `Decision.Allowed` and `Decision.Conds` are gone; a field named `z0_...` is refused; `Event` is not comparable; `/mcp` answers carry `Vary: Accept`.

### Added

- `examples/oidc-keycloak`, a module of its own: a z0 app protected by a real Keycloak (docker compose, a realm with scopes, audiences and an `org_id` claim, and `e2e.sh`, which checks the 401, 403 step-up, tenant, audience, `/mcp` and key rotation paths against it).
- `docs/relations.md` and `examples/relations`: how an app declares and uses relations (one-to-many, reading across, `expand`, a join resource, a parent with its children, the frozen record, tenancy through an edge); no new feature.
- `contrib/oidc`, a module of its own: `oidc.New(ctx, issuer)` is a `z0.Verifier` for the JWT access tokens of an OpenID Connect provider (discovery or `WithJWKS`; signature with an allow-list of asymmetric algorithms, `iss`, `exp`, `nbf` with a clock skew, `sub`; the key set asked for at most once per interval; an unreachable or empty key set is a 503, not a 401; a token of another kind (`logout+jwt`, an ID token by its `nonce`) and a `sub` that is blank or has control characters are refused; `WithRequireTokenType`, `WithIDTokens`). `docs/auth.md`.
- Policy: `z0.In("created_by", ...)` and `z0.In("updated_by", ...)` in a scope ("what they and their reports created"); the query string has no `created_by_in`.
- `Indexes()` on a resource and `z0.Unique(names...)`: a unique constraint over several fields or edges (a partial unique index over live rows; a null member never clashes). A resource may have edges and no field, so a join resource of two edges and a unique pair is many-to-many. `Immutable()` on an edge.
- `?expand=customer,...` on a list and on one record embeds the target of each named to-one edge under `_embedded.<edge>` (z0 Hypermedia only), at most 4 edges, one hop; each target is tested with the get scope of its own resource, and one the actor cannot get is left out.
- Policy: a rule sees the record before and after a write (`Request.Old`, `Request.New`), a scope takes the ranges `Lt`, `Lte`, `Gt`, `Gte` and the fields `created_by` and `updated_by`, and a refusal of a record the actor cannot get is 404.
- An idempotent replay answers only what a GET of the kept record would answer.
- `Hook()` on a resource: it fills or refuses the record of a create, an update and a patch (422, `hook_refused`).
- `WithHandler`: every successful write goes to a function of yours as an `Event`, in the transaction of the write and delivered at least once; the handler gets the API to write back through.
- `WithMiddleware` wraps every path inside the Host check and the deadline; `Z0_ACTOR` names the actor of the `mcp` command.
- The actor reaches PostgreSQL as the setting `z0.actor` in the transaction of the request.
- `WithAuth(resource, verify, issuers...)`: z0 as an OAuth resource server. Every path but `/healthz`, `/_explorer` and the two RFC 9728 metadata documents needs a bearer token that your `Verifier` accepts for the audience of the path (`resource`, or `resource/mcp` for `/mcp`); the actor and the `Principal` (`PrincipalFrom`) reach the rules, over REST and `/mcp`; the `mcp` command verifies `Z0_TOKEN` at start. A new problem code `unauthorized` (401). `docs/auth.md`.
- With `WithAuth` the API describes its authentication: the OpenAPI document gets the bearer scheme, a top-level `security`, the response `401` on every operation and the code `unauthorized`; the explorer gets a token field (kept in memory only, sent as `Authorization: Bearer`). A service without `WithAuth` is unchanged. `docs/auth.md`.
- `z0.InsufficientScope(scopes...)`: a rule returns it as its error when the token lacks the scopes named. It refuses like a denial; for a record the actor can get, a create, a get and a list the 403 has the code `insufficient_scope`, a `scope` member and, with `WithAuth`, the header `WWW-Authenticate: Bearer error="insufficient_scope", scope="...", resource_metadata="..."` (the OpenAPI document says so). A record the actor cannot get answers 404 as an absent id does. `docs/auth.md`.
- `/healthz`; `migrate hash` for a migration written by hand.
- `Immutable` and `Comment` on a field.
- `contrib/casbin`: a Casbin enforcer as a z0 rule, a module of its own.
- `docs/stability.md`, the list of what z0 promises, with a test that keeps it complete.

### Changed

- `docs/stability.md` lists the first Promised set: the tier of each surface, the test that pins it, the additions rule per kind and the promise ladder. It was frozen with the first tag, v0.1.0.
- One table of commands prints the usage, and a test holds the README and the doc of `Run` to it.
- One version string for the OpenAPI `info.version` and the MCP server.
- An Int is written as its number, so every store answers the same text.
- A cursor's filter digest hashes the names of the type and of its keys, not Go constants.
- The outbox claim is one indexed statement on `(due_at, id)`.
- A type name with a run of three capitals or more and a single lower-case letter (`PDFs`, `SKUs`) is refused at declaration, with the spelling to write (`Pdfs`); a resource whose OpenAPI schema name (`n`, `n_create`, `n_patch`, `problem`, `z0_document`) is taken is refused too.
- The start check finds a unique index by its columns and predicate, not by its name, and an invalid one (a failed `CREATE UNIQUE INDEX CONCURRENTLY`) is a missing one.
- The start check refuses a table that the `search_path` hides, also with `Z0_SCHEMA_CHECK=warn` (`TableHidden`).
- A key kept by a later version of the encoding (`v` above 1) answers 503 `outcome_unknown` and writes nothing, instead of a 500.

### Fixed

- A rule never decides on a list cut short: a `Reader.List` that reads over 8 MiB without filling its limit fails the request (5xx) on both stores.
- A refused get says the same for a deleted, a live and an absent id; a get that asks for deleted records agrees with the list of them.
- A rule that panics refuses, so the answer does not tell a record from an absent id.
- A success of a handler is never lost, even when its lease ended.
- A command of the table with no dispatch is refused with exit 2.
