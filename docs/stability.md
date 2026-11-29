# Stability of z0

This file lists what z0 promises not to break, and how firmly. It is a DRAFT until the first tag (v0.1.0, which comes when the edge and auth features are done); the list freezes then.
The rule: before v1.0.0 a Promised item changes only in a minor release, under Breaking in CHANGELOG.md, never in a patch; after v1.0.0 only in a major; an Experimental item may change in any minor with a line in the release notes and must be promoted or deleted within two minors; anything not listed is not promised. The Go API is not promised before v1.0.0, except the Go names this file lists as Promised. Each Breaking item goes into CHANGELOG.md.

A thing is Promised when all of these hold:
1. something outside the process depends on it (an operator, a client, a trigger, a user's Casbin file or migration);
2. it is documented (what the documents tell a user to type or read is in by force);
3. it is a mechanism, not an accident: no incidental order, text or number;
4. a named test pins it (the test name is in the third column; no test, no promise);
5. it can grow without breaking a reader that ignores what it does not know;
6. its removal can be signalled (a string cannot be deprecated, so strings are fixed before the first tag).

Out by default: error `detail` texts, log wording, the order of members, tuning numbers, test-only variables, the content of the internal tables, the bytes of generated DDL and diffs, the lint rules, dependency versions.

A name in backticks in the first column is checked by `internal/repo/stability_test.go` against the code, both ways: a surface of the code with no row fails it, and so does a row whose name is gone. A name in plain words is not checked; the section "Rows the test cannot see" says which they are. Every Pinned by name is a test of the module (the test checks it).

## 1 Operator contract

| Surface | Tier | Pinned by | Note |
|---|---|---|---|
| `serve` `mcp` `ddl` `migrate diff` `migrate lint` `migrate check` `migrate hash` | Promised | TestCommandListIsTheSameEverywhere | the commands of an app's binary; `serve` is the default; a command is added in a minor, never removed |
| Exit codes 0, 1, 2 | Promised | TestTheExitCodes, TestRunExitCodes | 0 done (`help`, `-h` and `--help` too: the usage on stdout), 1 failed on contact (the database, the files), a declaration error, or found something (a lint or check finding), 2 refused before any contact: the command line or the environment is wrong (a malformed `DATABASE_URL` or `Z0_DEV_DATABASE_URL` too) |
| `-dir` | Promised | TestMigrateDiffThenCheckThenLint, TestTheMigrateDirIsZ0MigrationsFromTheWorkingDirectory | the migrations directory of the four migrate commands, default `z0/migrations`, relative to the working directory |
| `z0 init` `z0 generate` | Promised | TestInitExitCodes, TestFindsEmbeddedSchemaSorted | the commands of the binary `cmd/z0`, not of the app |
| `-check` | Promised | TestGeneratedFileCompiles | of `z0 generate`: write nothing, exit 1 when `schemas_gen.go` is out of date |
| `schemas_gen.go` | Promised | TestGeneratedFileCompiles | the file name and its `All`; its content is not promised |
| `DATABASE_URL` | Promised | TestRunExitCodes | the PostgreSQL to serve on; what pgx takes |
| `Z0_STORE` | Promised | TestTheStoreOptionsAreRefusedTogetherAndAgainstTheEnvironment | the one value `memory` |
| `PORT` | Promised | TestTheBindAddress | binds localhost only; `Z0_LISTEN` wins when both are set (a PaaS presets `PORT`) |
| `Z0_LISTEN` | Promised | TestTheBindAddress | the address to bind; wins over `PORT`, and `serve` says so on stderr |
| `Z0_ALLOWED_HOSTS` | Promised | TestAllowedHosts | a comma list of exact host names; an entry with anything but letters, digits, `-`, `_` and `.` is refused at start (exit 2): no wildcard, no port |
| `Z0_SCHEMA_CHECK` | Promised | TestAChangedTypeBlocksUnlessTheCheckIsWarn | the one value `warn` |
| `Z0_DEV_DATABASE_URL` | Promised | TestMigrateNeedsTheDevelopmentDatabase, TestMigrateDiffThenCheckThenLint, TestTheScratchDatabaseIsZ0DevDatabaseURLAlone | the scratch database of the migrate commands; a malformed one is exit 2 |
| `Z0_TOKEN` | Experimental | TestAuthStdioVerifiesZ0TokenOnceAndActsAsItsActor | only with `WithAuth`, in the `mcp` command: verified once at start for the audience `<resource>/mcp`, no trimming; not decided yet: Promised is Calvin's call before the first tag |
| `Z0_ACTOR` | Promised | TestTheMcpCommandActsAsZ0Actor | acts in the `mcp` command only |
| `Z0_TEST_PG` | Not promised | none | test-only |
| `Z0_TEST_PGBOUNCER` | Not promised | none | test-only |
| `Z0_REQUIRE_PG` | Not promised | none | test-only |
| `Z0_UPDATE` | Not promised | none | test-only: rewrites the goldens |
| Log lines | Not promised | none | the text and the keys of what z0 logs |

## 2 Database contract

| Surface | Tier | Pinned by | Note |
|---|---|---|---|
| Naming rule of the tables | Experimental | TestNamesAndPluralsAreFixed, TestAnAmbiguousTypeNameIsRefused, TestDDLGolden, TestEntryDDLGolden | the table is the plural snake case of the type (a type name with three capitals or more and then one lower-case letter, such as `PDFs`, is refused at declaration: `TestAnAmbiguousTypeNameIsRefused`), a field is a column of its name, an edge is `<edge>_id`, the system columns and the types of the fields table; a change makes every deployment refuse to start. The names of indexes and constraints and the order of the DDL are not promised (the start check finds a unique index by its columns and its `WHERE deleted_at IS NULL`, `TestAUniqueIndexIsFoundByItsColumnsAndPredicateNotItsName`, so renaming one is harmless); not decided yet: Promised is Calvin's call before the first tag |
| Start check | Experimental | TestDriftBlocks | the schema `public` only (the store writes no schema, so a table of the same name earlier in the `search_path`, or no `public` in it, stops the start even with `warn`: `TestASearchPathThatHidesATableIsRefused`); the app refuses to start on a database that differs from the declarations, unless `Z0_SCHEMA_CHECK=warn`; not decided yet: Promised is Calvin's call before the first tag |
| `atlas.sum` | Experimental | TestMigrateHashBlessesAHandWrittenFile, TestMigrateDiffThenCheckThenLint, TestDiffThenCheck | the migration directory is in Atlas's format, verified by `atlas.sum`: `migrate check` fails when the file does not match the migrations and `migrate hash` rewrites it; the bytes of what `migrate diff` writes and the lint rules are not promised; not decided yet: Promised is Calvin's call before the first tag |
| `z0.actor` | Experimental | TestTheActorIsLocalToItsTransaction | the PostgreSQL setting that holds the actor: its name, set per transaction, empty when there is none; read it as `NULLIF(current_setting('z0.actor', true), '')`; not decided yet: Promised is Calvin's call before the first tag |
| `z0_outbox` | Experimental | TestDriftOfTheOutbox, TestOutboxTableExistsOnlyWhenAskedFor, TestRowsOfTheFirstReleaseBehaveAsDocumented | the table and the columns the documents tell an operator to update: `status`, `attempts`, `due_at`, `claimed_by`, `claimed_until`; `last_error` is a text and is Experimental; not decided yet: Promised is Calvin's call before the first tag |
| `z0_outbox_due_idx` | Experimental | TestDriftOfTheOutbox | the index the documents tell an operator to rebuild: on `(due_at, id)` where the status is pending or claimed; not decided yet: Promised is Calvin's call before the first tag |
| `z0_idempotency` | Experimental | TestRealmHasTheColumnsAndIndexesOfTheOldDDL, TestAKeptAnswerOfALaterVersionRefusesTheRequestAndWritesNothing | the table; what it stores and the retention (at least 24 hours) may change; the stored answer carries a version `v` (1): a version that reads `v:1` and meets a later one refuses the request with 503 `outcome_unknown` and writes nothing, since the first request may have been done |
| `z0_idempotency_created_at_idx` | Experimental | TestRealmHasTheColumnsAndIndexesOfTheOldDDL | the index of the purge |

## 3 Wire contract

| Surface | Tier | Pinned by | Note |
|---|---|---|---|
| `GET /healthz` | Experimental | TestHealthzAnswersWithoutTouchingTheStore | 200 `{"status":"ok"}`, HEAD too, no call to the store, no cache; members may be added; not decided yet: Promised is Calvin's call before the first tag |
| `GET /openapi.json` | Experimental | TestOpenAPIGolden | the path; the document is OpenAPI 3.1; not decided yet: Promised is Calvin's call before the first tag |
| `GET /{$}` | Experimental | TestTheEntry | the entry document of the hypermedia API; not decided yet: Promised is Calvin's call before the first tag |
| `POST /batch` | Experimental | TestBatchDoesEveryOperationInOrder | up to 100 operations, all or none; an operation's `resource` is the plural; not decided yet: Promised is Calvin's call before the first tag |
| `GET /{plural}` `POST /{plural}` `GET /{plural}/{id}` `PUT /{plural}/{id}` `PATCH /{plural}/{id}` `DELETE /{plural}/{id}` `POST /{plural}/{id}/restore` | Experimental | TestTheHandlerServesTheTable, TestOperationsTableIsConsistent, TestADeletedRecordIsADocumentAtItsSelf | the routes of every resource, with the statuses of the OpenAPI document; a deleted record is 404 in plain JSON (also with `include_deleted=true`) and 200 with `restore` in z0 Hypermedia, on purpose; a method the path does not take is 405 with `Allow`; not decided yet: Promised is Calvin's call before the first tag |
| `/mcp` | Experimental | TestTheToolsAndWhatTheyTellAHost, TestMCPKeepsNoSessionSoAGetIs405 | the MCP endpoint: POST only, because it keeps no session (docs/mcp.md), so there is no stream for a GET to open and no message from the server; a GET answers 405, which the MCP Streamable HTTP transport allows; not decided yet: Promised is Calvin's call before the first tag |
| `Authorization` | Experimental | TestAuthTheHeaderMatrix | with `WithAuth`: `Bearer` (any case) and a b64token of at most 8192 bytes, one header, never read from the URL or a cookie; not passed to a handler; not decided yet: Promised is Calvin's call before the first tag |
| `WWW-Authenticate` | Experimental | TestAuthTheAnswersAreProblemsThatNoCacheKeeps | on a 401 and a 400: `Bearer resource_metadata="..."`, with `error="invalid_token"` or `error="invalid_request"` where it applies; not decided yet: Promised is Calvin's call before the first tag |
| `Retry-After` | Experimental | TestAuthTheAnswersAreProblemsThatNoCacheKeeps | `1` on the 503 of a verifier that failed; not decided yet: Promised is Calvin's call before the first tag |
| The metadata paths of RFC 9728 | Experimental | TestAuthTheMetadataComesFromTheResourceNotTheHost | with `WithAuth`, GET and HEAD, at `/.well-known/oauth-protected-resource` and its `/mcp` twin: RFC 9728 documents of the `resource` argument; with `/healthz` and `/_explorer` the only public paths, compared exactly (TestAuthPublicPathsAreExactAndAskNoOne); not decided yet: Promised is Calvin's call before the first tag |
| `GET /_explorer` | Experimental | TestTheRootLinksTheExplorerAndOpenAPIAndSendsABrowserToTheExplorer | the path; the page is not promised |
| `/` | Not promised | none | where `Run` mounts the API; `WithBasePath` moves it |
| `ETag` | Experimental | TestETagAndIfMatch | the version of a record, opaque to a client; not decided yet: Promised is Calvin's call before the first tag |
| `If-Match` | Experimental | TestETagAndIfMatch | either tag form takes; not decided yet: Promised is Calvin's call before the first tag |
| `Idempotency-Key` | Experimental | TestAKeptAnswerOfTheFirstReleaseIsStillRead, TestAKeptAnswerOfAnUnknownVersionIsRefusedOverHTTP, TestIdempotentCreateReplays, TestIdempotencyKeyShape, TestIdempotencyKeysBelongToTheActor, TestTheKeyIsForPostAndPatch | on POST and PATCH; a replay answers the first answer, a different request under the same key is `key_reused`, the key belongs to the actor; not decided yet: Promised is Calvin's call before the first tag |
| `Idempotent-Replayed` | Experimental | TestIdempotentCreateReplays | set on a replayed answer; not decided yet: Promised is Calvin's call before the first tag |
| `Location` | Experimental | TestLocationAndCacheControl | of a created record; not decided yet: Promised is Calvin's call before the first tag |
| `Link` | Experimental | TestTheLinkHeaderOfAPage | the next page of a list; not decided yet: Promised is Calvin's call before the first tag |
| `Vary` | Experimental | TestEveryAnswerVariesOnAccept, TestVaryAcceptIsOnTheAnswersThatDependOnAccept | `Accept`, on the answers of the API and of `/mcp` (which refuses an `Accept` without both types); the refusals of the Host and Origin check and of the authentication, and the metadata documents, do not depend on `Accept` and carry none; not decided yet: Promised is Calvin's call before the first tag |
| `Cache-Control` | Experimental | TestLocationAndCacheControl | what an answer may be cached as; not decided yet: Promised is Calvin's call before the first tag |
| `Allow` | Experimental | TestTheHandlerServesTheTable | on a 405; not decided yet: Promised is Calvin's call before the first tag |
| `Accept` | Experimental | TestAcceptDecidesTheRepresentation | plain JSON, or the media type below; not decided yet: Promised is Calvin's call before the first tag |
| `Content-Type` | Experimental | TestContentTypeAndBodyShape | JSON bodies only, else `unsupported_media`; not decided yet: Promised is Calvin's call before the first tag |
| `X-Content-Type-Options` | Not promised | none | set on what the explorer serves |
| `Content-Security-Policy` | Not promised | none | set on what the explorer serves |
| `Referrer-Policy` | Not promised | none | set on what the explorer serves |
| `limit` `cursor` `sort` `include_deleted` `id_in` | Experimental | TestSpecParamsAreAccepted, TestParseQueryCasesAreTheListParams, TestACursorOfAnotherShapeIsInvalidQuery | the reserved query names; the set is closed; the filters are the field name, `_in` and the range suffixes; an unknown or repeated name is `invalid_query`; `cursor` and the sort tokens are opaque; not decided yet: Promised is Calvin's call before the first tag |
| `expand` | Experimental | TestExpandAsksTheTargetsGetScopeOncePerEdge, TestExpandIsAdvertised, TestExpandIsRefusedBeforeAnyRead | `?expand=` names to-one edges of a list or of one record, z0 Hypermedia only (plain JSON is `400 invalid_query`), at most 4, one hop; each target is embedded as `_embedded.<edge>` when the actor can get it by the get scope of the target's own resource, else left out; a field named `expand` cannot be a filter; not decided yet: Promised is Calvin's call before the first tag |
| `_in` `_gt` `_gte` `_lt` `_lte` | Experimental | TestListParamsAreInTheSpecAndTheSearchControl, TestListFiltersAndSort | the suffixes of the filters: a field cannot end in one; not decided yet: Promised is Calvin's call before the first tag |
| The reserved field prefix | Promised | TestAFieldWithTheReservedPrefixIsRefusedAndTheErrorSaysSo | the prefix `z0_` is reserved for the tables, settings and columns of z0: a field starting with it is refused at declaration |
| `_ne` `_null` `_prefix` `_contains` | Experimental | TestDuplicateReservedAndEnumDefaultTogether | reserved, not implemented: a field cannot end in one; not decided yet: Promised is Calvin's call before the first tag |
| `no_such_path` `method_not_allowed` `invalid_query` `invalid_header` `unsupported_media` `body_too_large` `not_acceptable` `invalid_body` `invalid_record` `invalid_batch` `invalid_operation` `not_found` `forbidden` `precondition_failed` `precondition_required` `unique_conflict` `referenced` `contention` `outcome_unknown` `key_reused` `invalid_host` `invalid_origin` `hook_refused` `internal_error` `unknown_reference` | Promised | TestTheCodesAreOneList, TestEveryFailureHasItsCode | the `code` of a problem: a new code only for a new situation, an existing situation keeps its code and status; a client treats an unknown code by its status; the `detail` is a sentence for a person and not promised |
| `unauthorized` | Experimental | TestTheCodesAreOneList, TestAuthTheAnswersAreProblemsThatNoCacheKeeps | the `code` of a 401, only with `WithAuth`; listed in the OpenAPI code enum only then; not decided yet: Promised is Calvin's call before the first tag |
| `insufficient_scope` | Experimental | TestTheCodesAreOneList, TestInsufficientScopeIsAChallengeOnTheAPI | the `code` of a 403 of a rule that asked for scopes, with the `scope` member (space separated) and with `WithAuth` the header `WWW-Authenticate: Bearer error="insufficient_scope", scope="...", resource_metadata="..."`; listed in the OpenAPI code enum, with the `scope` member, with a policy (the header of the 403 only with `WithAuth`); not decided yet: Promised is Calvin's call before the first tag |
| `required` `wrong_type` `unknown_field` `too_short` `too_long` `not_in_enum` `too_small` `too_large` `forbidden_character` `invalid_id` `immutable` | Promised | TestTheCodesAreOneList | the `code` of an item of `errors[]`; a new field code may be added |

## 4 Self-versioned specifications

| Surface | Tier | Pinned by | Note |
|---|---|---|---|
| `application/vnd.z0+json` | Promised | TestTheTextNamesTheControls | the hypermedia media type, as `docs/hypermedia.md` states it, with its own rule of change |
| Control names | Promised | TestTheControlNamesOfTheRunTagExist | `create`, `update`, `patch`, `delete`, `restore` and `search` of a resource, `batch` of the entry; the controls of an edge are named by the user |
| `create` `update` `patch` `delete` `restore` `get` `list` | Promised | TestTheControlsAreTheTable, TestOperationsTableIsConsistent | the operation names: the controls, the `op` of a batch operation, and the keys of the OpenAPI operations |
| `z0_document` | Experimental | TestOpenAPIGolden | the name of the schema of a hypermedia document in the OpenAPI document; not decided yet: Promised is Calvin's call before the first tag |
| OpenAPI names | Experimental | TestOpenAPIGolden, TestAResourceWhoseOpenAPISchemaIsTakenIsRefused | the operationIds and the schema names (`{n}`, `{n}_create`, `{n}_patch`, `problem`, `z0_document`; a resource whose schema name is taken is refused at declaration); `info.version` follows the build, not a release |
| `open` `run` | Promised | TestTheToolsAndWhatTheyTellAHost | the two MCP tools; their inputs `href`, `control`, `input`, `version` and the answer `status`, `etag`, `location`, `url`, `document`, `cut` |

## 5 Policy vocabulary

| Surface | Tier | Pinned by | Note |
|---|---|---|---|
| Action strings | Experimental | TestTheActionStringsAreFixed, TestTheTableSaysWhatEachOperationNeeds | `get`, `list`, `create`, `update`, `patch`, `delete`, `restore`: `Request.Op`, `Event.Op`, the outbox `op` (the op of a real written row, pinned on both stores by `emissionOfTheOps` of storetest) and the `act` of a Casbin file (`TestTheActionsAreTheActsOfAPolicyFile` of contrib/casbin, a nested module); the set is closed and an unknown action is denied. Experimental because auth and edges may add actions; not decided yet: Promised is Calvin's call before the first tag |
| Request members | Experimental | TestRuleSeesOldAndNew, TestPolicyDocIsTheExample | `Resource` (the singular name of the type), `Actor`, `Op`, `IncludeDeleted`, `Old`, `New` in the Record form. Experimental because auth and edges are still to come and may add members or change what a rule sees |
| Event members | Experimental | TestOutboxDocIsTheExample, TestAHandlerGetsOneEventPerWriteAndNoActor, TestRunDeliversAndStops | `ID` is the same on every delivery; members may be added. Experimental with the handler that delivers them, which is Experimental |
| Range filters Lt, Lte, Gt, Gte | Experimental | TestRangesAndTheOwnerInAScope, TestRangeAndOwnerScopes | the Go names that make a scope filter, as the `_gt`, `_gte`, `_lt` and `_lte` suffixes of the wire; a name of the Go API, so it would be promised before v1.0.0; not decided yet: Promised is Calvin's call before the first tag |
| WithMiddleware | Experimental | TestWithMiddlewareRunsInsideTheGuardAndTheDeadline, TestTwoMiddlewaresTheFirstGivenIsOutermost | its place: after the deadline and the Host check, before every path, the first given outermost; nil is refused; not decided yet: Promised is Calvin's call before the first tag |
| WithAuth Verifier Principal PrincipalFrom ErrInvalidToken | Experimental | TestAuthTheAudienceIsThePathsOwn, TestAuthTheVerifierCannotLetARequestThroughByFailing, TestAuthMCPCarriesTheCallersActorAndPrincipalToTheRules | the pipeline of docs/auth.md: its place (inside the Host check and the deadline, before every WithMiddleware), the audiences, the statuses; not decided yet: Promised is Calvin's call before the first tag |
| The authentication in OpenAPI and the explorer | Experimental | TestBearerOpenAPI, TestAuthTheAPIDescribesItsAuthentication, TestTheTokenFieldIsOnlyForAServiceThatNeedsOne | with `WithAuth` only: the scheme `components.securitySchemes.bearer` (http, bearer), the top-level `security`, the response `401` of every operation (`components.responses.Unauthorized`, with `WWW-Authenticate`) and the code `unauthorized` in the code enum; `/openapi.json` needs the token; the explorer shows a token field; not decided yet: Promised is Calvin's call before the first tag |
| InsufficientScope | Experimental | TestInsufficientScopeIsAChallengeOnTheAPI, TestInsufficientScopeReachesTheMCPToolAsAProblem | a rule's error: the token lacks the scopes named; a refusal like Deny, shown as 403 `insufficient_scope` only for a record the actor can get, a create, a get and a list (docs/auth.md); no scope or an invalid one is a plain denial; not decided yet: Promised is Calvin's call before the first tag |
| WithHandler | Experimental | TestAHandlerGetsOneEventPerWriteAndNoActor | delivery at least once; the function type may change |
| Hook | Experimental | TestAHookRunsInBatchAndMCP | a pure function of its arguments; its type may change |

## 6 Go API

| Surface | Tier | Pinned by | Note |
|---|---|---|---|
| The exported names of package z0 | Not promised | none | not promised before v1.0.0 (after it, by `apidiff` against the last tag); `internal/repo/testdata/api.txt` (the exported declarations of package z0 and the members of the types it aliases from `internal/model`, without comments) makes a change of a name or a signature show in review: `TestTheGoAPIGolden` |

## 7 Unstable by declaration

Error `detail` texts, the wording of logs, the order of JSON members, the HTML of the explorer, the bytes of `migrate diff` and of the DDL, the codes of `migrate lint`, the content of the internal tables, the tuning numbers (deadlines, the limits, the lease, the purge period) may change in any release.

## 8 Inherited

z0 promises nothing that its dependencies decide: the Atlas version and its lint rules, pgx, the plural rule of go-openapi/inflect (its result for the words in `TestNamesAndPluralsAreFixed` is promised), the MCP SDK, the Go and PostgreSQL versions.

## How additions are treated

A response member, a problem member or an `Event` member may be added in a minor release, and a client ignores the members it does not know. A new problem code comes only for a new situation. Three sets are closed, and a change to them is a Breaking one: the action strings, the reserved query names and the filter suffixes.

## Deprecation

None before the first tag: a thing is renamed. After it, a thing is marked deprecated, works for two minor releases and six months, and is then removed under a Breaking section of the changelog.

## Rows the test cannot see

Plain-word rows, not checked against the code: the exit codes, the naming rule of the tables, the reserved field prefix, the start check, the action strings, the `Request` and `Event` members, `WithMiddleware`, `WithAuth` and its four names, the metadata paths, `WithHandler`, Hook, the control names (`search` and `batch` too), the OpenAPI names, the Go API, the log lines. A name built at run time, passed through a variable or declared in another package is not seen by the test (a header, a route or a flag given that way); an environment variable read by such a name is an error. The explorer's headers are found through a local `h := w.Header()`. The test lists what the code lets it find: the commands, flags, variables, routes, headers, query names and suffixes, codes, the control and action words of the operations table, the MCP tools, `z0_` and `z0.` names in string literals, the media type, `atlas.sum`.

## Rows without a pinning test

The bytes of a cursor: not promised across releases (docs/hypermedia.md), so no test holds them; a cursor of another shape answering 400 `invalid_query` is pinned (TestACursorOfAnotherShapeIsInvalidQuery). The stored bytes a new release must read are held as v0.1.0 fixtures and never regenerated: the kept answer of an Idempotency-Key (`internal/rest/testdata/kept`) and the rows of `z0_outbox` (`internal/postgres/testdata/outbox-v0.1.0.sql`).
