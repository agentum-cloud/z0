# examples/erp: the ERP acceptance build

An ERP on z0, built to measure z0 as shipped: twenty cases of an ERP, every rule of the business as data
(schemas, permission tables, flows, SQL). No hand-written route and no business logic in Go but where a case's README says so.

## The twenty cases

| | Case | Module |
|---|---|---|
| 1 | A quote's discount is approved: small by a flow, larger by another person, the largest by a vote | ops |
| 2 | A requisition becomes purchase orders, and receipts and bills are matched to them line by line | ops |
| 3 | Stock that crosses its reorder point starts one reorder | ops |
| 4 | Vendor bills are approved, and a weekly run pays them through the bank | finance |
| 5 | Unpaid invoices are dunned by due date | finance |
| 6 | A fiscal period is closed and locked | finance |
| 7 | A new hire is invited, linked to an account and onboarded | people |
| 8 | A leaver loses their access on the last day | people |
| 9 | The monthly payroll: a payslip for each payee, and an approval when the total moves | payroll |
| 10 | A support ticket has an SLA and escalates | support |
| 11 | A lead is scored, and nurtured by mail | support |
| 12 | A contract is signed by an outside service, and renewed | ops |
| 13 | Access a person asked for expires by itself | people |
| 14 | A customer is onboarded once their address is proved | people |
| 15 | A lead gets a segment, and a sales rep by round robin | support |
| 16 | The members of a group must log in with a second factor | people |
| 17 | A shop order: stock held, payment, shipment and invoice, all undone when unpaid | ops |
| 18 | An AI agent proposes a ticket's category, and a person accepts it | agents |
| 19 | An AI agent releases payments within an envelope and a budget, and is suspended with its sponsor | agents |
| 20 | An AI agent drafts and sends outreach within its mode and daily cap | agents |

## Layout

- `z0/app/<module>/`: one package per business module, its schemas and its `seed/*.json` (tables and seed flows). `go generate` runs
  `z0 generate ./z0/app/...`, which writes `z0/app/schemas_gen.go`: `app.All` and `app.Seed`, one `WithSeed` per seed file. Never edit it by hand.
- `z0/app/app.go`: the assembly `main.go` and the tests share: the identity module as the authorization server (`app.Identity`), the
  resources (`app.Schemas`) and the plugins (identity, audit, settings, mail: `app.Plugins`).
- `z0/trail/`: the command that prints the triggers of the [audit trail](../../docs/audit.md), one for each resource of the modules.
- `z0/app/screens.go`: z0 UI at `/app` (`app.Screens`): the sections of the menu and their icons, the columns of the lists, the colours of a status and the sections of the records.
- `z0/app/seed/identity.json`: the rows the ERP adds to the tables that come with identity and mail (what its flows and its staff do to an account, the names of the
  clients, an agent's consent) and the three static clients: `erp-web` (the staff, mode `invitation_only`), `erp-shop` (the customers, mode `open`) and
  `erp-assistant` (ceiling `agent`, a person's consent by a code grant).
- `z0/app/master/`: customer, vendor, product and staff_member. Staff read and write the master data, in person or through an agent they
  consented to, and approve a vendor in person, which freezes it (no staff write of an approved vendor); a customer reads the products and
  nothing else of it; nobody deletes.

## Staff and customers

Staff and customers are separate people. Staff join by an owner's invitation through `erp-web` (mode `invitation_only`, as case 7 hires them), and
the owner (or the hire's flow) makes their `staff_member`, a record whose edge `user` names them. Customers sign up through `erp-shop` (mode
`open`) and have none. The mechanism is an aggregate input of the master tables (docs/policy-reference.md, "Inputs and aggregates", the
membership example): `staff` counts the staff members of the actor, `{"count": {"resource": "staff_member", "where": {"field": "user_id",
"eq": {"ref": "$actor.id"}}}}`, and every master write, every read of customers and vendors and a vendor's `approve` asks `$input.staff gte
1`. The accept of an invitation grants nothing by itself (identity's law `Invite.accept_no_role`): the `staff_member` does. A customer writes
no master record; the records a customer owns (orders, case 17) are the modules' that hold them, judged on `created_by`.
- `erptest/`: one world per test on a database made from a template of the app's DDL, with real tokens (see below) and the helpers of a
  request, a table and a flow. A test package calls `erptest.Main` from its `TestMain`.

One permission table per resource across every seed: a module's rows on another module's resource go into the owner's entry, or extend it.

## Run

```
export DATABASE_URL=postgres://...                           # an empty database of PostgreSQL 18
go run . ddl | psql "$DATABASE_URL" -q -v ON_ERROR_STOP=1    # the DDL of the app, identity's tables and SQL file in it
go run ./z0/trail | psql "$DATABASE_URL" -q -v ON_ERROR_STOP=1 # the triggers that keep who changed what
docker compose -f ../../compose.yaml up -d mailpit            # the inbox of its mail, http://127.0.0.1:8025; SMTP_URL and MAIL_FROM name another server
export APP_KEK=$(openssl rand -hex 32)                       # keep it: the app does not start on this database with another one
Z0_OWNER=you@example.com,partner@example.com go run . serve
```

### From v0.10.0

There the weekly run paid the bills that a flow on their date, `ap-due`, had marked, and that flow marked none due within a week of the first start of the
application: such a bill is approved and stays unpaid. Do this while v0.10.0 runs. **Nothing is paid before step 4**, so do that last, on whichever release you are.

1. **See what will be paid.** A member of the staff asks `GET /vendor_bills?status=approved&due_at_lte=<a week from the next run>`; an owner reads no bills, and is answered an empty
   list. **Is one in it that was paid another way meanwhile?** It would be paid again: note its id for step 3.
2. An owner puts in force a version of the flow `ap-due` ([how](../../docs/flow.md#the-seven-resources)) with the definition `{"steps": [{"stepId": "nothing", "delay": "1s"}]}`:
   it has no trigger, so nothing starts it.
3. An owner puts in force the table of `vendor_bill` ([how](../../docs/policy-reference.md#changing-a-table)) that the new release has in `z0/app/finance/seed/finance.json`. For the bills you
   noted, add this row to it, and then make the actions `schedule` and `pay` on each, as an owner:
   `{"key": "paid-another-way", "when": {"all": [{"field": "$actor.owner", "eq": true}, {"field": "$request.kind", "eq": "person"}, {"field": "$request.action", "in": ["get", "schedule", "pay"]}, {"field": "id", "in": ["<bill>"]}]}, "then": {"effect": "allow"}}`.
   The bill is `paid` then, with no order to the bank, and no later version of a rule pays it again. The list of step 1 no longer has it.
4. An owner puts in force the definition of `ap-weekly-run` of the same file. The next run pays what the list of step 1 shows, with no new release.

Then the new release, which has no field `due`:

1. Have the payment runs that wait approved, until their flow runs have ended: `check` names a flow that has one.
2. Write the migration. In v0.10.0: `go run . migrate diff -dir ../erp-migrations base`. Then in the new release, with the same directory: `go run . migrate diff -dir ../erp-migrations week`. Both need
   `Z0_DEV_DATABASE_URL`, an empty database.
3. Stop v0.10.0, apply the file `*_week.sql` alone, and see that `go run . check` says that the program fits. Then start it.

If it says that the table of `vendor_bill` is saved and not in force, that is the one without the row of step 3: the row has done its work, and either may be in force.

### Look at it: z0 UI at /app

Open http://localhost:8080/app in Chrome or Firefox (Safari keeps no `Secure` cookie from `http://localhost`). The first start made the accounts of the two
owners, with no password: press "Forgot your password?", type the address, and take the code from the inbox. Then look
at **Rules** in the group "System" of the menu: each of the twenty cases is decided there, "Quote" and "Vendor bill" to begin with, in sentences made from
`z0/app/<module>/seed`. An owner starts with the rules, the flows and the accounts, and with none of the records: the tables give those to the staff.

To see approvals with people and records in place, let the tests serve the app they use. It makes a database of its own and takes it away when it is stopped:

```
Z0_WEB_E2E=1 Z0_WEB_SERVE=1 go test -count=1 -timeout 8h -run TestTheRulesInABrowser .    # prints: serving https://localhost:<port>/app
```

The certificate is one of the tests, so the browser warns. Everybody has the password `correct horse battery staple`. Sign in as kim@example.com, open the
quote "Two tables for the hall" and ask for its approval; then as lee@example.com, on a phone or in a private window, open Approvals and give it. The owners owner@example.com
and bob@example.com do the same with a new version of a rule: there a rule is put in force by two of them (`web_test.go`).

The tests need a PostgreSQL 18 (127.0.0.1:5464, or `Z0_TEST_PG`): `go test ./...`.

## The three tokens (erptest)

| Helper | How it is made | `$request.kind` | `$actor.via` | `$request.token` |
|---|---|---|---|---|
| `w.Person(name)` | staff: the owner invites, the person accepts through `erp-web`, the owner makes the `staff_member`, the person sets a password by a mailed reset code | person | none | access |
| `w.Customer(name)` | a customer: sign-up through `erp-shop` and the mailed code | person | none | access |
| `w.Consent(name, scopes)` | the browser walks `/authorize`, logs in, approves; the code is redeemed with PKCE (`name` is staff) | agent | `erp-assistant` | access |
| `w.Standing(name, scopes)` | `client_credentials` of a machine client whose actor is the user `name`: no person, made by identity's `CreateNonPerson` with no `staff_member`; it never holds a person's login (a reset to its address answers as one to an address no account has), and a client of a person's user is refused | agent | none | access |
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
| P1 a flow on the proof of an address starts one run | 7, 14, 15 | pass, with the trigger `user.verify_email`. ann's first run ends before her reset, so only the `$old` atom refuses the second run; the control without it counts 2. A flow on `user.patch` hears no proof, though the event's Op is `patch` (`docs/identity.md`, "Events of the user") |
| P2 a flow step calls `disable` on a user, under a row that names the flow | 8 | pass; the person's token is 401 after it |
| P3 a step lists, and a later step reads the first id | 6, 15 | pass: a call step of a list is a list step, which keeps `$steps.<step>.ids` and `.first`, ids only (`docs/flow.md`, "a list"); a later step gets a field by the id. Case 15's round robin takes the first of a list sorted by the instant each rep was last given a lead (support's README says why no counter) |
| P4 `each` over a list filtered by an edge (`vendor_id`) | 2, 17 | pass |
| P5 an accepted invitation is joined to a record by address | 7 | the accept starts a run whose input holds the address: pass. The join passes too: identity declares its addresses (`invitation.email`, `user.email`) as core's `z0.Email`, the kind of an app's address, so core's kind rule (`kind_mismatch`) accepts the filter |
| P6 a seed table of one module names a seed flow of another document | every module | pass, the flow's document before or after the table's |

Found on the way: a flow with no trigger cannot read `$input` (the save answers `unknown_path`), so a flow started only by hand names a
trigger of the resource it runs on.

## Measures of the base

| | Lines |
|---|---|
| schema Go (`master.go`) | 72 |
| logic Go | 0 |
| assembly Go (`main.go`, `app.go`) | 96 |
| seed JSON (`identity.json`, 2026-12-26) | 16: 6 rows added to 3 tables of the modules, 3 client records, no flow |
| SQL | 0 |
| test harness (`erptest.go`) | 711 |
| tests (`base_test.go`) | 358 |
| rows the tests add, test-only | 5 owner rows (`Person`: get a user, invite, make a staff member; `Standing`: make a machine client, its secret), beside each probe's own |

Wall time (one run of `go test ./erptest/`, every test in parallel, 2026-12-20): 9.5 s. Each test: TestBaseTokens 8.6 s,
TestMasterStaffOnly 6.3 s, P1 4.3 s (its control 5.5 s), P2 6.4 s, P4 6.5 s, P5 7.4 s, P6 2.3 s and 2.5 s; P3 and the join of P5 were not in that run.
