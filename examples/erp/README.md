# examples/erp: the ERP acceptance build

An ERP on z0, built to measure z0 as shipped: the twenty cases of the hub's `docs/trial-flow/erp.md`, every rule of the business as data
(schemas, permission tables, flows, SQL). No hand-written route and no business logic in Go but where a case's README says so.

## Layout

- `z0/app/<module>/`: one package per business module, its schemas and its `seed/*.json` (tables and seed flows). `go generate` runs
  `z0 generate ./z0/app/...`, which writes `z0/app/schemas_gen.go`: `app.All` and `app.Seed`, one `WithSeed` per seed file. Never edit it by hand.
- `z0/app/app.go`: the assembly `main.go` and the tests share: the identity module as the authorization server (`app.Identity`), the
  resources (`app.Schemas`) and the plugins (identity, audit, mail: `app.Plugins`).
- `z0/app/seed/identity.json`: the tables of identity's resources (user, api_key, mail, oauth_client, oauth_grant, signing_key,
  client_metadata) and the three static clients: `erp-web` (the staff, mode `invitation`), `erp-shop` (the customers, mode `open`) and
  `erp-assistant` (ceiling `agent`, a person's consent by a code grant).
- `z0/app/master/`: customer, vendor, product and staff_member. Staff read and write the master data, in person or through an agent they
  consented to, and approve a vendor in person; a customer reads the products and nothing else of it; nobody deletes.

## Staff and customers

Staff and customers are separate people. Staff join by an owner's invitation through `erp-web` (mode `invitation`, as case 7 hires them), and
the owner (or the hire's flow) makes their `staff_member`, a record whose edge `user` names them. Customers sign up through `erp-shop` (mode
`open`) and have none. The mechanism is an aggregate input of the master tables (docs/policy-reference.md, "Inputs and aggregates", the
membership example): `staff` counts the staff members of the actor, `{"count": {"resource": "staff_member", "where": {"field": "user_id",
"eq": {"ref": "$actor.id"}}}}`, and every master write, every read of customers and vendors and a vendor's `approve` asks `$input.staff gte
1`. The accept of an invitation grants nothing by itself (identity's law `Invite.accept_no_role`): the `staff_member` does. A customer writes
no master record; the records a customer owns (orders, case 17) are the modules' that hold them, judged on `created_by`.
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
| `w.Person(name)` | staff: the owner invites, the person accepts through `erp-web`, the owner makes the `staff_member`, the person sets a password by a mailed reset code | person | none | access |
| `w.Customer(name)` | a customer: sign-up through `erp-shop` and the mailed code | person | none | access |
| `w.Consent(name, scopes)` | the browser walks `/authorize`, logs in, approves; the code is redeemed with PKCE (`name` is staff) | agent | `erp-assistant` | access |
| `w.Standing(name, scopes)` | `client_credentials` of a machine client whose actor is the user `name`: an agent, never a person, made by identity's `CreateUser` with no `staff_member` and no password until a reset to its address (that login holds a customer's reach); `Person` or `Customer` of its name is refused, and it of theirs | agent | none | access |
| `w.Owner()` | the owner `Z0_OWNER` made at the first start, who proves the address with a mailed code; not staff | person | none | access |

The owner makes the invitations, the staff members, the machine client of `Standing` (`actor_id`, no redirect address) and its secret through
the API, as an admin would. The rows that let the owner do so are added by the world at the first `Person` or `Standing`, because the app's
seed names no admin. Every token comes through the app, with no SQL. `TestBaseTokens` checks the table above, `TestMasterStaffOnly` the
separation: a stranger who signs up through `erp-shop` is 403 on a vendor create and a product reprice, and 404 on a vendor approve (a
customer does not see the vendors), while a staff member makes all three.

`w.Mail.Code(t, to, purpose, seen)` answers the first mail beyond `seen = w.Mail.Seen(to, purpose)`, read before the request that sends it,
so a second code of one purpose to one address (a second invitation, a resend) is never the first one's.

## Rules of the tests

- Every rule of the business is a row or a flow of the app's seed, `z0/app/<module>/seed`; a case runs on the app's seed.
- `erptest.Seeds` (which replaces the app's seed) is for P6 alone, which measures the seed itself.
- `AddRows` and `Put` in a case are for a test actor's admin rows only (the owner's, as `Person` and `Standing` add), never a business rule.
- A probe's flow that is started by hand names a trigger (a flow with no trigger has no `$input`, below). That trigger is a real event: any
  real write of it starts a run. P2 and P4 use `user.enable` and `vendor.approve` only because no case of theirs writes them in the probe's
  world; a case that copies the pattern picks a trigger its own world never writes, or it gets runs on its real writes.

## The probes (base, 2026-12-20)

| Probe | Cases | Result |
|---|---|---|
| P1 a flow on the proof of an address starts one run | 7, 14, 15 | pass, with the trigger `user.proof`. ann's first run ends before her reset, so only the `$old` atom refuses the second run; the control without it counts 2. A flow on `user.patch` hears no proof, though the event's Op is `patch` (`docs/identity.md`, "Events of the user") |
| P2 a flow step calls `disable` on a user, under a row that names the flow | 8 | pass; the person's token is 401 after it |
| P3 a step keeps `$response.body#/items/0/id` of a list call | 6, 15 | **gap**, narrower than "no list": a call step of a list is refused at the save (422 `not_supported`), but a lookup by a unique field is an `each` with the dependent calls in its body. What a flow cannot do: carry a value of an item past the `each` or across a `wait`, and take the first of a sorted list (`each` filters by equality, with no sort) |
| P4 `each` over a list filtered by an edge (`vendor_id`) | 2, 17 | pass |
| P5 an accepted invitation is joined to a record by address | 7 | the accept starts a run whose input holds the address: pass. The join is a **gap of contrib/identity**: it declares its addresses (`invitation.email`, `user.email`) as String, not core's `z0.Email`, so core's kind rule refuses the filter (422 `kind_mismatch`). Its story is identity's addresses as `z0.Email`, not a cast in flow values; until then a field joined to identity's address is a String |
| P6 a seed table of one module names a seed flow of another document | N3 | pass, the flow's document before or after the table's |

Found on the way: a flow with no trigger cannot read `$input` (the save answers `unknown_path`), so a flow started only by hand names a
trigger of the resource it runs on.

## Measures of the base

| | Lines |
|---|---|
| schema Go (`master.go`) | 72 |
| logic Go | 0 |
| assembly Go (`main.go`, `app.go`) | 101 |
| seed JSON | 55: 11 tables, 37 rows, 3 client records, no flow |
| SQL | 0 |
| test harness (`erptest.go`) | 711 |
| tests (`base_test.go`) | 358 |
| rows the tests add, test-only | 5 owner rows (`Person`: get a user, invite, make a staff member; `Standing`: make a machine client, its secret), beside each probe's own |

Wall time (one run of `go test ./erptest/`, every test in parallel, 2026-12-20): 9.5 s. Each test: TestBaseTokens 8.6 s,
TestMasterStaffOnly 6.3 s, P1 4.3 s (its control 5.5 s), P2 6.4 s, P4 6.5 s, P5 7.4 s, P6 2.3 s and 2.5 s; P3 and the P5 join are skipped.
