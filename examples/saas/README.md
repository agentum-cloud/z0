# examples/saas: a multi-org SaaS on z0

People sign up (contrib/identity), make an org and become its admin, invite others by address, and build a department tree. An org is an
`Immutable` edge on every record; core has no tenancy. Who may do what is data; the rules of the keys, the logins and the mail come with the modules.

**It starts closed.** People sign up and sign in, and nobody makes an org or reads a record until the owner of the deployment (`Z0_OWNER`) has put rules in force for the seven tables of the measure below. This example has no screens, so an owner sends
[requests](../../docs/policy.md); the owner of its tests does. By those rules people see the name and the address of whoever shares an org with them, and the owner of the deployment sees no account, which the module's own rule of `user` lets them.

Make the tables in an empty database of PostgreSQL 18, and the triggers that keep [who changed what](../../docs/audit.md):

```sh
go run . ddl | psql "$DATABASE_URL" -q -v ON_ERROR_STOP=1
go run ./z0/trail | psql "$DATABASE_URL" -q -v ON_ERROR_STOP=1
```

Run it: `Z0_OWNER=<your address> APP_KEK=<64 hex digits> DATABASE_URL=... go run . ` (the mail of a code and of an invite goes to `SMTP_URL`, from `MAIL_FROM`; with neither set, to
the Mailpit of the `compose.yaml` of z0, `docker compose -f ../../compose.yaml up -d mailpit`, whose inbox is http://127.0.0.1:8025; `APP_KEK` is
the key encryption key, `z0.WithKeyEncryptionKey`, under which the mail codes and the signing keys are sealed at rest: keep it out of git). `go test ./...` needs the
PostgreSQL of `Z0_TEST_PG`.

## The tests

| File | What |
|---|---|
| `scenario_test.go` | the scenario over HTTP: sign-up, first seat, invite, tree, head and manager reads, keep-one-admin, an agent key; a mutation per row group |
| `isolation_test.go` | the isolation matrix, rows r1 to r15 and r18 to r21, each named in the test's checks (two orgs, A and B, and a person P in both): each row is a control (B reads its own) and an assertion (B cannot tell A's record from a ghost id, and B's view is byte-identical after A churns); 30 mutations (rows removed, org conditions widened, rows opened) each want their rows to fail |
| `channels_test.go` | row 14 (MCP `open` and `run` with a key whose audience is `<resource>/mcp`), row 16 (an outbox handler on the invite; its mutation is a handler that writes into B), row 17 (a flow `doc.create` -> note; its mutations are a flow naming A's org, and the same flow with its rows no longer bound to the starter) |
| `measure_test.go` | B lists its docs beside 10,000 docs of A: the buffers of docs one list reads are the same, within an index descent (the work bound) |

## Measure (2026-12-11)

| | |
|---|---|
| Go outside tests | 273 lines (2026-12-29): `main.go` 114 (identity, audit, mail, the invite handler), `z0/schema/saas.go` 151 (7 resources), `schemas_gen.go` 8; `z0/trail` beside them (2026-12-28) |
| the rules of the tests | 252 lines of JSON (2026-12-26): 7 tables (org, member, department, position, doc, note, user) |
| tests | 1,812 lines: `scenario` 414, `isolation` 665, `channels` 401, `measure` 116, `saas_test` 216 |
| save warnings | none on the tables; at every start three role warnings: `statement_timeout`, `idle_in_transaction_session_timeout`, `lock_timeout` are 0 on the role (`ALTER ROLE ... SET ... = '30s'`) |
| B lists `/docs`, median of 31, three times | 7.3, 7.7, 8.1 ms before and 14.7, 14.9, 15.1 ms after 10,000 docs of A were added (an HTTP round trip in process) |
| Buffers of docs that one list of B reads (the table's statistics) | 9 alone, 13 beside 10,000 docs of A; with the lists as subqueries (the newest-first index walked with the scope as a `Filter`) it was 22 and 10,060 |

A List binds the members of the scope's lists, so PostgreSQL answers each branch of the OR by its own index (`org_id`, `department_id`, and
`created_by` for the manager row: `Doc.Indexes()`). z0 claims a work bound, not a closed timing channel: the time still depends on the
planner's statistics and the shared buffers.

## Verdict per row

| Rows | Verdict |
|---|---|
| 1 to 13, 15, 18, 19, 20, 21 | fits: rows and the `org_id` edge alone hold, each with a control and a mutation |
| 14 MCP | fits, but a key needs the scopes of every ref a write reads (`orgs:read`, `departments:read` beside `docs:create`): a create through a key with `docs:create` alone is 400 `unknown_reference` |
| 16 outbox handler | fits: the handler acts for the admin who made the invite (`AsHandlerFor`), reads it, mails it, writes nothing |
| 17 flow | workaround: the flow's account needs a row on `org` (get, bound to the starter) as well as on `doc` and `note`, because a create judges every ref it names as the actor; the starter is bound by the input `starter_in_org` over `actor_id` |
| invite and accept | fits: an admin's `POST /members` writes no user (row `admin-invites`); the person who proves the address takes the seat by the row `invitee-accepts`, which pins every other field (`TestEveryAcceptGuardMatters` drops each guard a request can tell apart and wants a probe to fail). A write judges only the references it names, and an accept names no org |
| per-org flow runs and audit | **cannot** with rows: `flow_runs`, `audits` and `decisions` are the owner's, B's admin is 403 (pinned in r17 and r19) |
| per-org rules, flows, settings | cannot: not tested |

