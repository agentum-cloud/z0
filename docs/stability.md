# Stability of z0

**DRAFT until the first tag (v0.1.0).** Proposed 2026-11-29; the tiers come from Round table 15. The file is "ready to freeze" only when Calvin says so, and v0.1.0 is his call.

This file lists what z0 promises not to break, and how firmly. The rule: before v1.0.0 a Promised item changes only in a minor release, under Breaking in CHANGELOG.md, never in a patch; after v1.0.0 only in a major; an Experimental item may change in any minor with a line in the release notes and must be promoted or deleted within two minors; anything not listed is not promised. The Go API is not promised before v1.0.0, except the Go names this file lists as Promised. Each Breaking item goes into CHANGELOG.md.

A thing is Promised when all of these hold:
1. something outside the process depends on it (an operator, a client, a trigger, a user's Casbin file or migration);
2. it is documented (what the documents tell a user to type or read is in by force);
3. it is a mechanism, not an accident: no incidental order, text or number;
4. a named test pins it (the test name is in the third column; no test, no promise), and the test fails when the behaviour changes (a golden that `Z0_UPDATE` accepts is not enough);
5. it can grow without breaking a reader that ignores what it does not know;
6. its removal can be signalled (a string cannot be deprecated, so strings are fixed before the first tag).

Out by default: error `detail` texts, log wording, the order of members, tuning numbers, test-only variables, the content of the internal tables, the bytes of generated DDL and diffs, the lint rules, dependency versions. A number a row states (100 operations, 8192 bytes, 4 expands, 32 scopes, a limit of 200) may be raised in any release and lowered only as the row's tier allows.

A name in backticks in the first column is checked by `internal/repo/stability_test.go` against the code, both ways: a surface of the code with no row fails it, and so does a row whose name is gone. A name in plain words is not checked; "Rows the test cannot see" says which they are. Every name in Pinned by is a test of the module (the test checks it).

## 1 Operator contract

| Surface | Tier | Pinned by | Note |
|---|---|---|---|
| `serve` `mcp` `ddl` `migrate diff` `migrate lint` `migrate check` `migrate hash` | Promised | TestCommandListIsTheSameEverywhere, TestOnlyTheTableDispatches, TestTheExitCodes | the commands of an app's binary; `serve` is the default; a command or a flag is added in a minor, never removed; flags go before the name (`migrate diff -dir x NAME`) |
| Exit codes 0, 1, 2 | Promised | TestTheExitCodes, TestRunExitCodes, TestHelpIsExitZeroOnStdout | 0 done (`help`, `-h` and `--help` too: the usage on stdout), 1 failed on contact (the database, the files, a bind), a declaration error, or found something (a lint or check finding), 2 refused before any contact: the command line or the environment is wrong (a malformed `DATABASE_URL` or `Z0_DEV_DATABASE_URL` too) |
| Signals | Promised | TestASignalDrainsAndExitsZero | SIGINT and SIGTERM make `serve` finish the requests in flight and exit 0 |
| Output streams | Promised | TestRunServesAndStopsCleanly, TestMigrateDiffThenCheckThenLint, TestDDLPrintsTheDDLAndNothingElse, TestUsage | stdout: the output of `ddl`, the path `migrate diff` wrote, the lint findings, the line `serving on` (a script that needs the port sets `PORT` or reads that line); stderr: the usage of a mistake, errors, warnings, the differences of `migrate check`; the text of a line is not promised, except the prefix `file:line ` of a lint finding |
| `-dir` | Promised | TestMigrateDiffThenCheckThenLint, TestTheMigrateDirIsZ0MigrationsFromTheWorkingDirectory | the migrations directory of the four migrate commands, default `z0/migrations`, relative to the working directory |
| `z0 init` `z0 generate` | Promised | TestInitExitCodes, TestFindsEmbeddedSchemaSorted | the commands of the binary `cmd/z0` (`go tool z0` once the module has the `tool` directive), not of the app; the files `init` writes are not promised |
| `-check` | Promised | TestRun | of `z0 generate`: write nothing, exit 1 when `schemas_gen.go` is out of date |
| `schemas_gen.go` | Promised | TestFindsEmbeddedSchemaSorted, TestGeneratedFileCompiles | the file name, its `All`, and the discovery rule (a type that embeds `z0.Schema`); its content is not promised |
| `DATABASE_URL` | Promised | TestTheExitCodes, TestRunExitCodes | the PostgreSQL to serve on; whatever `pgxpool.ParseConfig` takes, so the `PG*` variables and the `pool_*` parameters are pgx's |
| `Z0_STORE` | Promised | TestTheStoreOptionsAreRefusedTogetherAndAgainstTheEnvironment | the one value `memory`; with `DATABASE_URL` it is refused (2) |
| `PORT` | Promised | TestTheBindAddress | binds localhost only; `Z0_LISTEN` wins when both are set (a PaaS presets `PORT`) |
| `Z0_LISTEN` | Promised | TestTheBindAddress | the address to bind; wins over `PORT`, and `serve` says so on stderr |
| `Z0_ALLOWED_HOSTS` | Promised | TestAllowedHosts, TestAnAllowedHostThatIsNoExactNameIsRefused | a comma list of exact host names; an entry with anything but letters, digits, `-`, `_` and `.` is refused at start (exit 2): no wildcard, no port; a wildcard may come later and then needs a new variable or a Breaking entry |
| `Z0_SCHEMA_CHECK` | Promised | TestAChangedTypeBlocksUnlessTheCheckIsWarn, TestAMissingUniqueIndexBlocksEvenWhenTheCheckIsWarn | the variable and its one value `warn` (the check's text is not promised); a missing unique index blocks even with `warn` |
| `Z0_DEV_DATABASE_URL` | Promised | TestMigrateNeedsTheDevelopmentDatabase, TestMigrateDiffThenCheckThenLint, TestTheScratchDatabaseIsZ0DevDatabaseURLAlone | the scratch database of the migrate commands; a malformed one is exit 2 |
| `Z0_TOKEN` | Experimental | TestAuthStdioVerifiesZ0TokenOnceAndActsAsItsActor | only with `WithAuth`, in the `mcp` command: verified once at start for the audience `<resource>/mcp`, no trimming, never refreshed; the identity module of 0.2.0 decides the refresh |
| `Z0_ACTOR` | Promised | TestTheMcpCommandActsAsZ0Actor | acts in the `mcp` command only; refused (2) with `WithAuth` |
| `Z0_TEST_PG` | Not promised | none | test-only |
| `Z0_TEST_PGBOUNCER` | Not promised | none | test-only |
| `Z0_REQUIRE_PG` | Not promised | none | test-only |
| `Z0_UPDATE` | Not promised | none | test-only: rewrites the goldens |
| Log lines | Not promised | none | the text and the keys of what z0 logs (two styles: `z0:` lines and timestamped slog) |

## 2 Database contract

What an operator, a trigger, a row-level policy or a migration of the user reads. A new column or table is an addition only under the rule in "How additions are treated".

| Surface | Tier | Pinned by | Note |
|---|---|---|---|
| Naming rule of the tables | Promised | TestNamesAndPluralsAreFixed, TestAnAmbiguousTypeNameIsRefused, TestTheColumnTypePerFieldType | the table is the plural snake case of the type (a run of three or more capitals followed by one lower-case letter, such as `PDFs`, is refused at declaration), a field is a column of its name, an edge is `<edge>_id`; a change makes every deployment refuse to start. The plural of a word the pinned list does not hold comes from go-openapi/inflect and may change with it: declare `Plural()` |
| The z0_ reservation | Promised | TestTheNamesATypeCannotHave, TestAFieldWithTheReservedPrefixIsRefusedAndTheErrorSaysSo | the prefix `z0_` is z0's: a plural, a field or an edge starting with it is refused at declaration; the PostgreSQL settings named `z0.` are z0's too (by convention, not refused) |
| System columns | Promised | TestRealmHasTheColumnsAndIndexesOfTheOldDDL, TestTheSystemColumnsOfAFreshRecordWithNoActor | `id version created_at updated_at created_by updated_by deleted_at deleted_by` in every table, closed for an existing table; `deleted_at IS NULL` is a live record, `version` starts at 1 and counts every write, a `*_by` is NULL (not an empty text) when there was no actor |
| Column type per field type | Promised | TestTheColumnTypePerFieldType | String, Email, Phone, URL, Domain and Text are `text`; Int `bigint`; Bool `boolean`; Time `timestamptz`; Date `date`; Decimal `numeric(p,s)`; IP `inet`; CIDR `cidr`; an edge `uuid`; a retype is a migration for everyone |
| Unique indexes | Promised | TestAUniqueIndexIsFoundByItsColumnsAndPredicateNotItsName, TestARenamedUniqueIndexStartsTheAppAndANotPartialOneBlocks | a unique field or tuple is a unique index over its columns, partial `WHERE deleted_at IS NULL`; the start check finds it by its columns and predicate, so its name is not promised |
| Foreign keys | Promised | TestTheInternalTablesAreWhatTheDocsListAndTheForeignKeyDeletesNothing, TestTheDDLHasTheForeignKey | an edge is a foreign key with `ON DELETE NO ACTION`, never `CASCADE` (a cascade will be opt-in per edge); the name of the key is not promised |
| Start check | Promised | TestDriftBlocks, TestAnExtraColumnWarnsAndServes, TestAMissingUniqueIndexBlocksEvenWhenTheCheckIsWarn, TestASearchPathThatHidesATableIsRefused | the rule, not the text: the app refuses to start when a table, a column, a type, a NOT NULL, a unique index or the encoding differs from the declarations (unless `Z0_SCHEMA_CHECK=warn`, which never lifts a missing unique index); an extra nullable column, an extra column with a default, an extra table or a missing plain index only warns; the store reads the schema by the `search_path`; a new refusal for a database that passed before is Breaking |
| `atlas.sum` | Promised | TestMigrateHashBlessesAHandWrittenFile, TestMigrateDiffThenCheckThenLint, TestDiffThenCheck | the migration directory is in Atlas's format, verified by `atlas.sum`: `migrate check` fails when the file does not match the migrations and `migrate hash` rewrites it; the bytes of what `migrate diff` writes and the lint rules are not promised; `migrate lint` has no ignore: a finding is exit 1 for as long as the file is there |
| `z0.actor` | Promised | TestTheActorIsLocalToItsTransaction | the PostgreSQL setting that holds the actor: its name, set per transaction, unset or empty when none: read it as `NULLIF(current_setting('z0.actor', true), '')`; other `z0.` settings may be added |
| `z0_outbox` | Promised | TestTheInternalTablesAreWhatTheDocsListAndTheForeignKeyDeletesNothing, TestRowsOfTheFirstReleaseBehaveAsDocumented, TestOutboxTableExistsOnlyWhenAskedFor, TestDriftOfTheOutbox | only in an app with a handler; the table, its 13 columns and their types, the primary key `id`, the statuses `pending claimed delivered dead`, and the documented `UPDATE` that runs a message again; `last_error` is Experimental; a column may be added with a default |
| `z0_outbox_due_idx` | Promised | TestTheInternalTablesAreWhatTheDocsListAndTheForeignKeyDeletesNothing, TestDriftOfTheOutbox | the index the documents tell an operator to rebuild, by name: on `(due_at, id)` where the status is pending or claimed (the predicate may widen with a status) |
| `z0_idempotency` | Promised | TestTheInternalTablesAreWhatTheDocsListAndTheForeignKeyDeletesNothing, TestAKeptAnswerOfTheFirstReleaseIsStillRead, TestAKeptAnswerOfALaterVersionRefusesTheRequestAndWritesNothing | in every app: the table, its 5 columns (`actor key fingerprint value created_at`), the primary key `(actor, key)`, the anonymous actor is `''`, a retention of at least 24 hours; the bytes of `value` and `fingerprint` are not promised, but `value` carries a version `v` (1): a version that meets a later one refuses the request with 503 `outcome_unknown` and writes nothing, and a bump of `v` is a Database entry whose new version keeps reading `v` 1 for the retention; the table does not grow |
| `z0_idempotency_created_at_idx` | Not promised | none | the index of the purge |
| The actor string | Promised | TestAnActorThatIsNotTextIsRefusedOnEveryStore, TestTheActorIsKeptWhateverItsText | persisted data: an opaque text (UTF-8, no NUL) that z0 never rewrites, kept as given in `created_by`, `updated_by`, `deleted_by`, `z0.actor`, `Event.Actor`, the outbox `actor` and the `sub` of a Casbin policy; with two issuers the first keeps the bare `sub` and the others are prefixed (`WithActorPrefix` of contrib/oidc, Experimental until a tag) |

## 3 Wire contract

| Surface | Tier | Pinned by | Note |
|---|---|---|---|
| `GET /healthz` | Promised | TestHealthzAnswersWithoutTouchingTheStore | 200 `{"status":"ok"}`, HEAD too, no call to the store, no cache, public under `WithAuth`; members may be added |
| `GET /openapi.json` | Promised | TestOpenAPIIsServed, TestTheOpenAPINamesOfOneResource | the path and OpenAPI 3.1; the content is not (see section 4) |
| `GET /{$}` | Promised | TestTheEntry | the entry document of z0 Hypermedia; a plain `Accept` is 406 `not_acceptable`, a browser (`text/html`) is sent to the explorer |
| `POST /batch` | Promised | TestBatchDoesEveryOperationInOrder, TestBatchNamesEveryInvalidOperation | all or none, at most 100 operations (may be raised), an operation's `resource` is the plural, the faults are `errors[].index`; a cascade will add statuses |
| `GET /{plural}` `POST /{plural}` `GET /{plural}/{id}` `PUT /{plural}/{id}` `PATCH /{plural}/{id}` `DELETE /{plural}/{id}` `POST /{plural}/{id}/restore` | Promised | TestTheHandlerServesTheTable, TestOperationsTableIsConsistent, TestADeletedRecordIsADocumentAtItsSelf, TestTheHeadersOfTheResourceRoutes | the routes of every resource, with the statuses of the OpenAPI document (201, 200, a bare 204 for a delete, 404, 405, 412, 428); a deleted record is 404 in plain JSON (also with `include_deleted=true`) and 200 with `restore` in z0 Hypermedia, on purpose (Calvin, 2026-11-29); a method the path does not take is 405 with `Allow`; `OPTIONS` is 405 too |
| `/mcp` | Promised | TestMCPOpensAndRunsOverHTTP, TestMCPKeepsNoSessionSoAGetIs405 | the path, POST only, because it keeps no session (docs/mcp.md): a GET answers 405, whose body is the SDK's and free; the tools are in section 4, the transport and the protocol revision are the SDK's |
| `Authorization` | Promised | TestAuthTheHeaderMatrix | with `WithAuth`: `Bearer` (any case) and a b64token of at most 8192 bytes, one header, never read from the URL or a cookie (the identity module of 0.2.0 stays token-only); not passed to a handler |
| `WWW-Authenticate` | Promised | TestAuthTheAnswersAreProblemsThatNoCacheKeeps | on a 401 and a 400: `Bearer resource_metadata="..."`, with `error="invalid_token"` or `error="invalid_request"` where it applies |
| `Retry-After` | Promised | TestAuthTheAnswersAreProblemsThatNoCacheKeeps | on the 503 of a verifier that failed; the value `1` is tuning |
| The metadata paths of RFC 9728 | Promised | TestAuthTheMetadataComesFromTheResourceNotTheHost, TestAuthPublicPathsAreExactAndAskNoOne | with `WithAuth`, GET and HEAD, at `/.well-known/oauth-protected-resource` and its `/mcp` twin: documents of the `resource` argument; with `/healthz` and `/_explorer` the only public paths, compared exactly, plus those a module adds by option |
| `GET /_explorer` | Experimental | TestTheRootLinksTheExplorerAndOpenAPIAndSendsABrowserToTheExplorer | the path; the page is not promised; the `service-doc` link is |
| `/` | Not promised | none | where `Run` mounts the API; `WithBasePath` moves it |
| `ETag` | Promised | TestETagAndIfMatch, TestIfMatchTakesEitherTag, TestAReplayIsMadeInTheRepresentationAsked | both forms: `"N"` in plain JSON and `"N.z0"` in z0 Hypermedia (a strong tag names one sequence of bytes), `N` the version of the record; sent on a record, not on a bare 204; there is no conditional GET: `If-None-Match` is ignored |
| `If-Match` | Promised | TestETagAndIfMatch, TestIfMatchTakesEitherTag | either form takes; `*` or none is 428 `precondition_required`, a weak or foreign tag is 412, an unquoted or repeated value is 400 |
| `Idempotency-Key` | Promised | TestAKeptAnswerOfTheFirstReleaseIsStillRead, TestAKeptAnswerOfAnUnknownVersionIsRefusedOverHTTP, TestIdempotentCreateReplays, TestIdempotencyKeyShape, TestIdempotencyKeysBelongToTheActor, TestTheKeyIsForPostAndPatch | on POST and PATCH (ignored on PUT and DELETE); a replay answers the first answer, a different request under the same key is 422 `key_reused`, the key belongs to the actor, an error is not kept |
| `Idempotent-Replayed` | Promised | TestIdempotentCreateReplays | `true` on a replayed answer |
| `Location` | Promised | TestLocationAndCacheControl, TestTheHeadersOfTheResourceRoutes | of a created record: its path |
| `Link` | Promised | TestTheLinkHeaderOfAPage | `rel="first"` and `rel="next"` of a list, relative, in no promised order |
| `Vary` | Experimental | TestEveryAnswerVariesOnAccept, TestVaryAcceptIsOnTheAnswersThatDependOnAccept | `Accept`, on the answers of the API and of `/mcp`; the refusals of the Host and Origin check and of the authentication, and the metadata documents, carry none |
| `Cache-Control` | Experimental | TestLocationAndCacheControl | what an answer may be cached as |
| `Allow` | Promised | TestTheHandlerServesTheTable, TestTheHeadersOfTheResourceRoutes | on a 405: the set of the methods of the path (its order is not promised) |
| `Accept` | Promised | TestAcceptDecidesTheRepresentation | plain JSON, or the media type of section 4; `q` is honoured |
| `Content-Type` | Promised | TestContentTypeAndBodyShape | JSON bodies only (a PATCH also `application/merge-patch+json`), else 415 `unsupported_media` |
| `X-Content-Type-Options` | Not promised | none | set on what the explorer serves |
| `Content-Security-Policy` | Not promised | none | set on what the explorer serves |
| `Referrer-Policy` | Not promised | none | set on what the explorer serves |
| `limit` `cursor` `sort` `include_deleted` `id_in` | Promised | TestTheReservedQueryNamesAndSuffixesAreLiteral, TestSpecParamsAreAccepted, TestParseQueryCasesAreTheListParams, TestACursorOfAnotherShapeIsInvalidQuery | the reserved query names (with `expand`, below): a filtered field may not take one; an unknown or repeated name is `invalid_query`; `cursor` and the sort tokens are opaque and not kept across releases; a new name comes only in a minor under Breaking (`fields`, `q` and `select` are likely) |
| `expand` | Experimental | TestExpandAsksTheTargetsGetScopeOncePerEdge, TestExpandIsAdvertised, TestExpandIsRefusedBeforeAnyRead | `?expand=` names to-one edges of a list or of one record, z0 Hypermedia only (plain JSON is `400 invalid_query`), at most 4, one hop; each target is embedded as `_embedded.<edge>` when the actor can get it by the get scope of the target's own resource, else left out; to-many expand will extend it |
| `_in` `_gt` `_gte` `_lt` `_lte` | Promised | TestTheReservedQueryNamesAndSuffixesAreLiteral, TestListParamsAreInTheSpecAndTheSearchControl, TestListFiltersAndSort | the suffixes of the filters, a closed set: `_gt _gte _lt _lte` for an Int, Time, Date or Decimal, `_in` for a Ref or an Enum (not for an Int); a range suffix clashes only when the parameter name is taken twice (a filtered `n` and a filtered `n_gt`), not for a field that is not filtered |
| The reserved field prefix | Promised | TestAFieldWithTheReservedPrefixIsRefusedAndTheErrorSaysSo | the prefix `z0_`: see section 2 |
| `_ne` `_null` `_prefix` `_contains` | Promised | TestTheReservedQueryNamesAndSuffixesAreLiteral, TestDuplicateReservedAndEnumDefaultTogether | reserved, not implemented: a field that has Filter cannot end in one (nor in `_in`); a field that is not filtered may; a new suffix is a Breaking entry |
| `no_such_path` `method_not_allowed` `invalid_query` `invalid_header` `unsupported_media` `body_too_large` `not_acceptable` `invalid_body` `invalid_record` `invalid_batch` `invalid_operation` `not_found` `forbidden` `precondition_failed` `precondition_required` `unique_conflict` `referenced` `contention` `outcome_unknown` `key_reused` `invalid_host` `invalid_origin` `hook_refused` `internal_error` `unknown_reference` | Promised | TestTheCodesAreOneList, TestEveryFailureHasItsCode, TestTheProblemCodesHaveTheirStatuses | the `code` of a problem: a new code only for a new situation, an existing situation keeps its code and status; a client treats an unknown code by its status; the `detail` is a sentence for a person and not promised; the OpenAPI `code` enum grows (a client must tolerate a code it does not know) and varies with the features of the app |
| `unauthorized` | Promised | TestTheCodesAreOneList, TestAuthTheAnswersAreProblemsThatNoCacheKeeps, TestTheProblemCodesHaveTheirStatuses | the `code` of a 401, only with `WithAuth`; the `error=` of `WWW-Authenticate` tells a missing token from an invalid one |
| `insufficient_scope` | Experimental | TestTheCodesAreOneList, TestInsufficientScopeIsAChallengeOnTheAPI | the `code` of a 403 of a rule that asked for scopes, with the `scope` member (space separated) and with `WithAuth` the header `WWW-Authenticate: Bearer error="insufficient_scope", scope="...", resource_metadata="..."`; `z0.Any` changes what `scope` means |
| `required` `wrong_type` `unknown_field` `too_short` `too_long` `not_in_enum` `too_small` `too_large` `forbidden_character` `invalid_id` `immutable` | Promised | TestTheCodesAreOneList | the `code` of an item of `errors[]`, which also carries `unique_conflict`, `unknown_reference` and the codes of a batch operation; a new field code may be added |
| Record members | Promised | TestTheTextListsTheCodesAndTheSystemFields, TestTheSystemColumnsOfAFreshRecordWithNoActor | `id version created_at updated_at deleted_at created_by updated_by` and the declared fields; a Decimal is a string, an Int a number; a plain list is `{items, next}` (`next` absent on the last page); a problem has `status title code detail` and may have `errors` and `scope`; any member but `id` and `version` may be absent for a caller (hiding, 0.2.0) |

## 4 Self-versioned specifications

| Surface | Tier | Pinned by | Note |
|---|---|---|---|
| `application/vnd.z0+json` | Promised | TestTheTextNamesTheControls, TestEveryMemberTheDocumentsHaveIsInTheText, TestTheDocumentGrammarOfZ0Hypermedia | the hypermedia media type, under the rule of section 9 of `docs/hypermedia.md`, which is stricter than this file: a break is a new media type, not a minor release |
| Document grammar | Promised | TestTheDocumentGrammarOfZ0Hypermedia, TestEveryMemberTheDocumentsHaveIsInTheText | the members `_links _controls _items _fields _embedded` (a new member starts with `_`), the control members `method href type headers fields`, the link relations `self collection first next item service-desc service-doc` and the edges (a link named by the user: `customer` for `customer_id`, the back link by the plural); `self` and `collection` are reserved, and `prev up describedby` are reserved for later |
| Control names | Promised | TestTheControlsAreTheTable, TestTheTextNamesTheControls | `create`, `update`, `patch`, `delete`, `restore` and `search` of a resource, `batch` of the entry; the names are promised, the presence of a control for a caller is not (a control the caller may not use may be left out) |
| `create` `update` `patch` `delete` `restore` `get` `list` | Promised | TestTheControlsAreTheTable, TestOperationsTableIsConsistent | the operation names: the controls, the `op` of a batch operation, and the `<op>_` prefix of the OpenAPI operationIds; `search` is the control of `list` |
| `z0_document` | Experimental | TestOpenAPIGolden | the name of the schema of a hypermedia document in the OpenAPI document (a placeholder) |
| OpenAPI names | Promised | TestTheOpenAPINamesOfOneResource, TestAResourceWhoseOpenAPISchemaIsTakenIsRefused | the operationIds `entry`, `batch`, `list_<plural>`, `create_<plural>`, `get_<singular>`, `update_<singular>`, `patch_<singular>`, `delete_<singular>`, `restore_<singular>` and the schema names `<n>`, `<n>_create`, `<n>_patch`, `problem`; a resource whose schema name is taken is refused at declaration; the inline schemas of a list page and a batch have no name and are not promised; `info.title` and `info.version` are the app's, not promised |
| `open` `run` | Promised | TestTheToolsAndWhatTheyTellAHost, TestTheToolInputsAndTheEnvelopeAreSpeltLiterally | the two MCP tools; their inputs `href`, `control`, `input`, `version` (`href` and `control` required on `run`, the inputs closed) and the answer `status`, `etag`, `location`, `url`, `document`, `cut`; the answer is JSON in `content[0].text` (no `structuredContent`), which may be added; the instructions, the descriptions and the limits are not promised |

## 5 Policy vocabulary

| Surface | Tier | Pinned by | Note |
|---|---|---|---|
| Action strings | Promised | TestTheActionStringsAreFixed, TestTheTableSaysWhatEachOperationNeeds | `get`, `list`, `create`, `update`, `patch`, `delete`, `restore`: `Request.Op`, `Event.Op`, the outbox `op` (pinned on both stores by `emissionOfTheOps` of storetest) and the `act` of a Casbin file (`TestTheActionsAreTheActsOfAPolicyFile` of contrib/casbin, a nested module); the set is closed, an unknown action is denied, and a new action is Breaking and security-relevant (a `*` policy grants it) |
| Request members | Promised | TestRuleSeesOldAndNew, TestPolicyDocIsTheExample | `Resource` (the singular name of the type: the object of a Casbin policy), `Actor`, `Op`, `IncludeDeleted`, `Old`, `New` in the Record form; additions are minor (`Via` is planned); build with keyed literals and never compare |
| Rule Reader Decision Allow Deny Eq In Filter | Promised | TestADecisionIsADenialUntilAllowed, TestAPolicyScopesByTheActorAndClosesTheRest, TestAPolicyIsNotBypassedByBatchOrMCP | the mechanism: a rule gets a `Request` and a `Reader` (`Get` and `List` only; a new read is an optional interface) and returns a `Decision` (the zero value denies); `Filter` is opaque; once any resource has a rule, a resource with none is closed |
| Range filters Lt, Lte, Gt, Gte | Promised | TestRangesAndTheOwnerInAScope, TestRangeAndOwnerScopes | the Go names that make a scope filter, as the range suffixes of the wire |
| WithMiddleware | Promised | TestWithMiddlewareRunsInsideTheGuardAndTheDeadline, TestTwoMiddlewaresTheFirstGivenIsOutermost | `func(http.Handler) http.Handler`; its place: after the deadline and the Host check, before every path, the first given outermost; nil is refused; the in-process hop of `/mcp` keeps the whole context |
| Event members | Experimental | TestOutboxDocIsTheExample, TestAHandlerGetsOneEventPerWriteAndNoActor, TestRunDeliversAndStops | `ID` is the same on every delivery; members may be added; not comparable; Experimental with the handler that delivers them |
| WithAuth Verifier Principal PrincipalFrom ErrInvalidToken | Experimental | TestAuthTheAudienceIsThePathsOwn, TestAuthTheVerifierCannotLetARequestThroughByFailing, TestAuthMCPCarriesTheCallersActorAndPrincipalToTheRules | the pipeline of docs/auth.md: its place (inside the Host check and the deadline, before every WithMiddleware), the audiences, the statuses; a `Verifier` gets the token only (DPoP or mTLS would need the request), and `WithAuth` is variadic-last; promote or delete by 0.3.0 |
| The authentication in OpenAPI and the explorer | Experimental | TestBearerOpenAPI, TestAuthTheAPIDescribesItsAuthentication, TestTheTokenFieldIsOnlyForAServiceThatNeedsOne | with `WithAuth` only: the scheme `components.securitySchemes.bearer` (http, bearer), the top-level `security`, the response `401` of every operation and the code `unauthorized` in the code enum; `/openapi.json` needs the token; the explorer shows a token field; the identity module may add `oauth2` or `openIdConnect` |
| InsufficientScope | Experimental | TestInsufficientScopeIsAChallengeOnTheAPI, TestInsufficientScopeReachesTheMCPToolAsAProblem | a rule's error: the token lacks the scopes named; a refusal like Deny, shown as 403 `insufficient_scope` only for a record the actor can get, a create, a get and a list (docs/auth.md); `z0.Any` changes where it shows |
| WithHandler | Experimental | TestAHandlerGetsOneEventPerWriteAndNoActor | delivery at least once, the handler may be called concurrently; the function type may change |
| Hook | Experimental | TestAHookRunsInBatchAndMCP | a pure function of its arguments; its type may change (hiding changes what `rec` holds) |
| The schema DSL | Experimental | TestDDLGolden, TestEntryDDLGolden | the field builders, `To`, `Indexes`, `Unique`, `Plural` and the optional methods `Edges Indexes Plural Policy Hook`, looked up by name: additions only; Experimental because no test outlives `Z0_UPDATE` (a frozen schema file that `z0.New` must accept is the missing pin) |

## 6 Go API

| Surface | Tier | Pinned by | Note |
|---|---|---|---|
| The exported names of package z0 | Not promised | none | the names listed Promised in section 5 are promised; the rest is not before v1.0.0 (after it, by `apidiff` against the last tag); `internal/repo/testdata/api.txt` (the exported declarations of package z0, a golden) makes a change of a name or a signature show in review: `TestTheGoAPIGolden` |

## 7 Unstable by declaration

Error `detail` texts, the wording of logs and of usage, the output of `z0 init`, the text and the codes of `migrate check` and `migrate lint` (a finding is exit 1 and starts with `file:line `), the order of JSON members and of `Allow`, the HTML and headers of the explorer, the bytes of `migrate diff` and of the DDL, the content of the internal tables, the instructions and descriptions of the MCP tools, `info.title` and `info.version`, test variables, the tuning numbers (deadlines, the limits, the lease, the purge period, the cache values).

## 8 Inherited

z0 promises nothing that its dependencies decide: the Atlas version and its lint rules, pgx, the MCP SDK (the protocol revisions are the SDK's, an unknown one is answered with its latest), the plural rule of go-openapi/inflect (its result for the words in `TestNamesAndPluralsAreFixed` is promised, the others may change with the library: declare `Plural()`). Two versions are promised as rules: z0 needs the Go version of the `go` line of its go.mod and raises it only in a minor; z0 is tested on PostgreSQL 18 and drops a version only in a minor. The `contrib/*` modules (`contrib/oidc`, `contrib/casbin`) have a go.mod and a version of their own, Experimental until each has a tag; `contrib/casbin` calls `Enforce(actor, resource, op)`, and a new argument (`Via`) is Breaking: it comes opt-in per model file.

## How additions are treated

Additions are minor releases; a client ignores what it does not know.
- A response member (a record, a problem, an `Event`, a document): may be added; a new top-level member of a document starts with `_`; no new member is needed to run an existing control.
- A problem code: only for a situation that had none; a situation keeps its code and status.
- A column: a minor may add a NULL or DEFAULT column to a `z0_` table, listed in CHANGELOG under `### Database`; the start check then refuses the new binary until the operator has run `migrate diff` and applied it, so the operator migrates BEFORE deploying; an old binary on the new database only warns. No new column on a user's table in a minor. Removing, renaming, retyping or a NOT NULL column with no default is Breaking.
- A table: required only by an app that turns its feature on (as `z0_outbox`).
- An environment variable: defaults to today's behaviour; an unknown `Z0_` variable is ignored; the accepted values may grow.
- A command or a flag: may be added, never removed in a minor.
- A Go name: additions are minor (a Promised struct is built with keyed literals and never compared).
- A response header: may be added.
- Closed sets, whose change is Breaking: the action strings (a new one is a security change), the arguments of the Casbin call, the reserved query names, the filter suffixes and the reserved rels.
- A number a row states: may be raised in any release, lowered only as the row's tier allows.

## Deprecation

None before the first tag: a thing is renamed. After it, a thing is marked deprecated (a Go name by `// Deprecated: use X`), works for two minor releases and six months, and is then removed under a Breaking section of the changelog.

## The ladder

- **v0.1.0**: this file, once Calvin freezes it.
- **v0.2.0**, the identity module (users, passwords, email OTP, social login): mounted by an option, under a path the app picks, token-only (an authorization server issuing bearer tokens); new tables and codes by the additions rule; `Via` opt-in; field hiding as "any member but `id` and `version` may be absent"; the auth block (`WithAuth`, `Z0_TOKEN`, `insufficient_scope`) is promoted or deleted.
- **v1.0.0** checklist: no Experimental row left (the two-minor clock respected: a row Experimental at 0.1.0 is settled by 0.3.0); one stored-bytes test per persisted format (`z0_idempotency.value`, the outbox rows, the cursor excepted); the schema DSL pinned by a frozen file; a named subset of the Go API promised with `apidiff` in `bin/check`; the deprecation process used once; no Breaking for two minors.

## Rows the test cannot see

Plain-word rows, not checked against the code: the exit codes, signals, output streams, the naming rule of the tables, the `z0_` reservation, the system columns, the column types, unique indexes, foreign keys, the start check, the actor string, record members, the document grammar, the control names, OpenAPI names, the action strings, the `Request` and `Event` members, the rule vocabulary, `WithMiddleware`, `WithAuth` and its four names, the metadata paths, `WithHandler`, Hook, the schema DSL, the Go API, the log lines. A name built at run time, passed through a variable or declared in another package is not seen by the test (a header, a route or a flag given that way); an environment variable read by such a name is an error. The explorer's headers are found through a local `h := w.Header()`. The test lists what the code lets it find: the commands, flags, variables, routes, headers, query names and suffixes, codes, the control and action words of the operations table, the MCP tools, `z0_` and `z0.` names in string literals, the media type, `atlas.sum`.

## Rows without a pinning test

The bytes of a cursor: not promised across releases (docs/hypermedia.md), so no test holds them; a cursor of another shape answering 400 `invalid_query` is pinned (TestACursorOfAnotherShapeIsInvalidQuery). The stored bytes a new release must read are held as v0.1.0 fixtures and never regenerated: the kept answer of an Idempotency-Key (`internal/rest/testdata/kept`) and the rows of `z0_outbox` (`internal/postgres/testdata/outbox-v0.1.0.sql`). The Go and PostgreSQL versions, the Casbin triple and the `contrib/*` versions are promised in section 8 as rules and have no test of this module.
