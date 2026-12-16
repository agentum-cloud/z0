# examples/saas: a multi-org SaaS on z0 (scenario 21)

People sign up (contrib/identity), make an org and become its admin, invite others by address, and build a department tree. An org is an
`Immutable` edge on every record; core has no tenancy. Who may do what is `seed.json` (permission tables, put in force at the first start).
Run it: `APP_KEK=<64 hex digits> DATABASE_URL=... go run . ` (the mail of a code and of an invite is printed to the terminal: a trial; `APP_KEK` is
the key encryption key, `z0.WithKeyEncryptionKey`, under which the mail codes and the signing keys are sealed at rest: keep it out of git). `go test ./...` needs the
PostgreSQL of `Z0_TEST_PG`.

## The tests

| File | What |
|---|---|
| `scenario_test.go` | the scenario over HTTP: sign-up, first seat, invite, tree, head and manager reads, keep-one-admin, an agent key; a mutation per row group |
| `isolation_test.go` | rows 1 to 15 and 18 to 21 of the matrix (two orgs, A and B, and a person P in both): each row is a control (B reads its own) and an assertion (B cannot tell A's record from a ghost id, and B's view is byte-identical after A churns); 30 mutations (rows removed, org conditions widened, rows opened) each want their rows to fail |
| `channels_test.go` | row 14 (MCP `open` and `run` with a key whose audience is `<resource>/mcp`), row 16 (an outbox handler on the invite; its mutation is a handler that writes into B), row 17 (a flow `doc.create` -> note; its mutations are a flow naming A's org, and the same flow with its rows no longer bound to the starter), F6 by flow |
| `measure_test.go` | B lists its docs beside 10,000 docs of A: the buffers of docs one list reads are the same, within an index descent (the work bound of RT89 Q1) |

## Measure (2026-12-11, z0 `feat/scenario-saas`)

| | |
|---|---|
| Go outside tests | 259 lines: `main.go` 103 (identity, audit, the invite handler), `z0/schema/saas.go` 148 (7 resources), `schemas_gen.go` 8 |
| `seed.json` | 263 lines: 8 tables (org, member, department, position, doc, note, user, api_key) |
| tests | 1,812 lines: `scenario` 414, `isolation` 665, `channels` 401, `measure` 116, `saas_test` 216 |
| save warnings | none on the tables; at every start three role warnings: `statement_timeout`, `idle_in_transaction_session_timeout`, `lock_timeout` are 0 on the role (`ALTER ROLE ... SET ... = '30s'`) |
| B lists `/docs`, median of 31, three times | 7.3, 7.7, 8.1 ms before and 14.7, 14.9, 15.1 ms after 10,000 docs of A were added (an HTTP round trip in process) |
| Buffers of docs that one list of B reads (the table's statistics) | 9 alone, 13 beside 10,000 docs of A; before RT89 Q1 (the lists were subqueries, so the newest-first index was walked with the scope as a `Filter`) 22 and 10,060 |

A List binds the members of the scope's lists, so PostgreSQL answers each branch of the OR by its own index (`org_id`, `department_id`, and
`created_by` for the manager row: `Doc.Indexes()`). z0 claims a work bound, not a closed timing channel: the time still depends on the
planner's statistics and the shared buffers.

## Verdict per row

| Rows | Verdict |
|---|---|
| 1 to 13, 15, 18, 19, 20, 21 | fits: rows and the `org_id` edge alone hold, each with a control and a mutation |
| 14 MCP | fits, but a key needs the scopes of every ref a write reads (`orgs:read`, `departments:read` beside `docs:create`): a create through a key with `docs:create` alone is 400 `unknown_reference` |
| 16 outbox handler | fits: the handler acts for the admin who made the invite (`AsHandlerFor`), reads it, mails it, writes nothing |
| 17 flow | workaround: the flow's account needs a row on `org` (get, bound to the starter) as well as on `doc` and `note`, because a write reads every ref it carries as the actor; the starter is bound by the input `starter_in_org` over `person` (F1) |
| invite | workaround: an admin's `POST /members` writes no user; the person claims the seat |
| claim (F6) | **cannot**: see below |
| per-org flow runs and audit | **cannot** with rows: `flow_runs`, `audits` and `decisions` are the owner's, B's admin is 403 (pinned in r17 and r19) |
| per-org rules, flows, settings | cannot (gap 15): not tested |

## F6, by flow

No row lets the invitee claim without reading the org (a patch reads every ref it carries, `internal/engine/refs.go`); a row that lets
them read it weakens isolation. Tried as a flow, live (`TestF6ByFlow`):
1. A flow with no trigger cannot name the record: `$input.id` is `unknown_path`. A trigger of `member.create` declares the resource.
2. The invitee starts the run (`POST /flow_runs`): 400 `unknown_reference`. A run names its flow, a ref the actor reads, and no row lets an invitee read a flow.
3. Past that, the Hook of `claim` sets `user_id` to the actor of the write, which is the flow's id, and a step reads no starter, so the flow cannot seat its starter.

The test pins step 2; when core lets a ref be read as the actor's narrower right, or `in` of a string against `values`, it fails and the fixture
seats by claim again.
