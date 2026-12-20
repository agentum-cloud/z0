# examples/erp: the ERP acceptance build

An ERP on z0, built to measure z0 as shipped: the twenty cases of the hub's `docs/trial-flow/erp.md`, every rule of the business as data
(schemas, permission tables, flows, SQL). No hand-written route and no business logic in Go but where a case's README says so.

## Layout

- `z0/app/<module>/`: one package per business module, its schemas and its `seed/*.json` (tables and seed flows). `go generate` runs
  `z0 generate ./z0/app/...`, which writes `z0/app/schemas_gen.go`: `app.All` and `app.Seed`, one `WithSeed` per seed file. Never edit it by hand.
- `z0/app/app.go`: the assembly `main.go` and the tests share: the identity module as the authorization server (`app.Identity`), the
  resources (`app.Schemas`) and the plugins (identity, audit, mail: `app.Plugins`).
- `z0/app/seed/identity.json`: the tables of identity's resources (user, api_key, mail, oauth_client, oauth_grant, signing_key,
  client_metadata) and the two static clients: `erp-web` (persons sign up and log in, mode `open`) and `erp-assistant` (ceiling `agent`, a
  person's consent by a code grant).
- `z0/app/master/`: customer, vendor and product. A signed-in person reads and writes them, an agent reads them, a person in person approves a
  vendor, nobody deletes.
- `erptest/`: one world per test on a database made from a template of the app's DDL, with real tokens (see below) and the helpers of a
  request, a table and a flow. A test package calls `erptest.Main` from its `TestMain`.

One permission table per resource across every seed: a module's rows on another module's resource go into the owner's entry.

## Run

```
DATABASE_URL=postgres://... APP_KEK=<64 hex digits> Z0_OWNER=you@example.com go run . serve
go run . ddl    # the DDL of the app, identity's tables and SQL file in it
```

The tests need the hub's PostgreSQL (127.0.0.1:5464, or `Z0_TEST_PG`): `go test ./...`.

## The three tokens (erptest)

| Helper | How it is made | `$request.kind` | `$actor.via` | `$request.token` |
|---|---|---|---|---|
| `w.Person(name)` | sign-up through `erp-web` and the mailed code | person | none | access |
| `w.Consent(name, scopes)` | the browser walks `/authorize`, logs in, approves; the code is redeemed with PKCE | agent | `erp-assistant` | access |
| `w.Standing(name, scopes)` | `client_credentials` of a machine client whose actor is the user `name` | agent | none | access |
| `w.Owner()` | the owner `Z0_OWNER` made at the first start, who proves the address with a mailed code | person | none | access |

The owner makes the machine client of `Standing` (`actor_id`, no redirect address) and its secret through the API, as an admin would. The rows
that let the owner do so are added by the world when `Standing` is first called, because the app's seed names no admin. Every token comes
through the app, with no SQL. `TestBaseTokens` checks the table above.

## The probes (base, 2026-12-20)

| Probe | Cases | Result |
|---|---|---|
| P1 a flow on the proof of an address starts one run | 7, 14, 15 | pass, with the trigger `user.proof`. A flow on `user.patch` hears no proof, though the event's Op is `patch` (`docs/identity.md`, "Events of the user") |
| P2 a flow step calls `disable` on a user, under a row that names the flow | 8 | pass; the person's token is 401 after it |
| P3 a step keeps `$response.body#/items/0/id` of a list call | 6, 15 | **gap**: the save refuses a call step of a list (422 `not_supported`); `each` is the only way over a list and has no first item |
| P4 `each` over a list filtered by an edge (`vendor_id`) | 2, 17 | pass |
| P5 an accepted invitation is joined to a record by address | 7 | the accept starts a run whose input holds the address: pass. The join is a **gap**: identity's addresses are String and a `z0.Email` field is another kind, with no cast in a flow value (422 `kind_mismatch`); a field joined to identity's address is a String |
| P6 a seed table of one module names a seed flow of another document | N3 | pass, the flow's document before or after the table's |

Found on the way: a flow with no trigger cannot read `$input` (the save answers `unknown_path`), so a flow started only by hand names a
trigger of the resource it runs on.

## Measures of the base

| | Lines |
|---|---|
| schema Go (`master.go`) | 56 |
| logic Go | 0 |
| assembly Go (`main.go`, `app.go`) | 101 |
| seed JSON | 52: 10 tables, 36 rows, 2 client records, no flow |
| SQL | 0 |
| test harness (`erptest.go`) | 657 |
| tests (`base_test.go`) | 298 |
