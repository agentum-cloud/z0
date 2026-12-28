# examples/erp: the ERP acceptance build

An ERP on z0, built to measure z0 as shipped: twenty cases of an ERP, every rule of the business as data
(schemas, permission tables, flows, SQL). No hand-written route and no business logic in Go but where a case's README says so.

**It starts closed.** The program holds no rule and no flow: it says what there is and what can be done with it, and nobody may do any of it until an owner of
the running application chooses. The rules and the flows that the cases below speak of are what the owner of its tests put in force, by requests. They are no
part of the program, and nothing to copy into one: who may do what in your company is for its owners to say ([the first run](#run)).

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

- `z0/app/<module>/`: one package per business module, its schemas. `go generate` runs
  `z0 generate ./z0/app/...`, which writes `z0/app/schemas_gen.go`: `app.All`. Never edit it by hand.
- `z0/app/app.go`: the assembly `main.go` and the tests share: the identity module as the authorization server (`app.Identity`), the
  resources (`app.Schemas`) and the plugins (identity, audit, settings, mail: `app.Plugins`), with
  `identity.WithOwnClient("erp-web")` for [the staff sign-in](#the-clients).
- `z0/trail/`: the command that prints the triggers of the [audit trail](../../docs/audit.md), one for each resource of the modules.
- `z0/app/screens.go`: z0 UI at `/app` (`app.Screens`): the sections of the menu and their icons, the columns of the lists, the colours of a status and the sections of the records.
- `z0/app/master/`: customer, vendor, product and staff_member. In the cases staff read and write the master data, in person or through an agent they
  consented to, and approve a vendor in person, which freezes it (no staff write of an approved vendor); a customer reads the products and
  nothing else of it; nobody deletes.

## Staff and customers

Staff and customers are separate people. Staff join by an owner's invitation through `erp-web` (mode `invitation_only`, as case 7 hires them), and
the owner (or the hire's flow) makes their `staff_member`, a record whose edge `user` names them. Customers sign up through the client of the shop (mode
`open`) and have none. The mechanism is an aggregate input of the master tables (docs/policy-reference.md, "Inputs and aggregates", the
membership example): `staff` counts the staff members of the actor, `{"count": {"resource": "staff_member", "where": {"field": "user_id",
"eq": {"ref": "$actor.id"}}}}`, and every master write, every read of customers and vendors and a vendor's `approve` asks `$input.staff gte
1`. The accept of an invitation grants nothing by itself (identity's law `Invite.accept_no_role`): the `staff_member` does. A customer writes
no master record; the records a customer owns (orders, case 17) are the modules' that hold them, judged on `created_by`.

A resource has one permission table, so the rows that a module needs on another module's resource stand in that one.

## The clients

People and programs sign in through a client of the application. This one has three in its cases, and only the first is there when it starts:

| Client | For | Made by |
|---|---|---|
| `erp-web` | the staff, by invitation (`invitation_only`) | identity at start, only if the id has never been used. It keeps a changed or deleted client as it is |
| ERP shop | the customers: everybody may sign up (`open`) | an owner, `POST /oauth_clients`. Its `kind_ceiling` is `person`, which identity's own table lets no owner make: a row of the owner's opens that for the time |
| ERP assistant | an AI agent that a person consents to (`kind_ceiling` `agent`) | an owner, with identity's own table |

A client that an owner makes gets a `client_id` of its own, and a row that names the assistant names that one.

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

The weekly run now reads the due date itself. Before removing the old `due` field, have the owners change the three versions that use it.
Do this while v0.10.0 runs. Review unpaid bills first and change the weekly run last.

1. **See what will be paid.** A member of the staff asks `GET /vendor_bills?status=approved&due_at_lte=<a week from the next run>`; an owner reads no bills, and is answered an empty
   list. **Is one in it that was paid another way meanwhile?** It would be paid again: note its id for step 3.
2. An owner puts in force a version of the flow `ap-due` ([how](../../docs/flow.md#the-seven-resources)) with the definition `{"steps": [{"stepId": "nothing", "delay": "1s"}]}`:
   it has no trigger, so nothing starts it.
3. An owner puts in force the table of `vendor_bill` ([how](../../docs/policy-reference.md#changing-a-table)) as it is, but without its row `due`. For the bills you
   noted, add this row to it, and then make the actions `schedule` and `pay` on each, as an owner:
   `{"key": "paid-another-way", "when": {"all": [{"field": "$actor.owner", "eq": true}, {"field": "$request.kind", "eq": "person"}, {"field": "$request.action", "in": ["get", "schedule", "pay"]}, {"field": "id", "in": ["<bill>"]}]}, "then": {"effect": "allow"}}`.
   The bill is `paid` then, with no order to the bank, and no later version of a rule pays it again. The list of step 1 no longer has it.
4. An owner puts in force this definition of `ap-weekly-run`. The next run pays what the list of step 1 shows, with no new release:

```json
{"trigger":{"schedule":{"cron":"0 9 * * 4","tz":"Europe/Paris"}},"steps":[
 {"stepId":"run","operationId":"create_payment_run","requestBody":{"status":"draft"},"outputs":{"id":"$response.body#/id"}},
 {"stepId":"bills","each":{"operationId":"list_vendor_bills","parameters":{"status":"approved","due_at_lte":{"now":"168h"}}},"steps":[
  {"stepId":"pay","operationId":"create_payment","requestBody":{"payment_run_id":"$steps.run.id","vendor_bill_id":"$item.id","amount":"$item.amount"},"expect":["unique_conflict"]},
  {"stepId":"take","when":{"field":"$steps.pay.code","eq":null},"operationId":"schedule_vendor_bill","parameters":{"id":"$item.id"}}]},
 {"stepId":"submit","when":{"field":"$steps.bills.count","gt":{"ref":"$steps.bills.failed"}},"operationId":"submit_payment_run","parameters":{"id":"$steps.run.id"}},
 {"stepId":"approved","when":{"field":"$steps.bills.count","gt":{"ref":"$steps.bills.failed"}},"wait":{"record":{"resource":"payment_run","id":"$steps.run.id"},"until":{"field":"status","eq":"approved"},"timeout":"72h"}},
 {"stepId":"send","when":{"field":"$steps.bills.count","gt":{"ref":"$steps.bills.failed"}},"each":{"operationId":"list_payments","parameters":{"payment_run_id":"$steps.run.id"}},"steps":[
  {"stepId":"release","operationId":"release_payment","parameters":{"id":"$item.id"}}]}]}
```

Then the new release, which has no field `due`:

1. Have the payment runs that wait approved, until their flow runs have ended: `check` names a flow that has one.
2. Write the migration. In v0.10.0: `go run . migrate diff -dir ../erp-migrations base`. Then in the new release, with the same directory: `go run . migrate diff -dir ../erp-migrations week`. Both need
   `Z0_DEV_DATABASE_URL`, an empty database.
3. Stop v0.10.0, apply the file `*_week.sql` alone, and see that `go run . check` says that the program fits. Then start it.

With the same owners, **every rule and every flow stays in force as it is**. The start offers no draft of identity's tables that would take away
rows the ERP added. All three clients of the old installation stay as they were.

### Look at it: z0 UI at /app

Open http://localhost:8080/app in Chrome or Firefox (Safari keeps no `Secure` cookie from `http://localhost`). The first start made the accounts of the two
owners, with no password: press "Forgot your password?", type the address, and take the code from the inbox. Every list is closed: open one, Customers for example,
and choose who may use it.

To see the twenty cases with their rules, people and records in place, let the tests serve the app they use. It makes a database of its own and takes it away when it is stopped:

```
Z0_WEB_E2E=1 Z0_WEB_SERVE=1 go test -count=1 -timeout 8h -run TestTheRulesInABrowser .    # prints: serving https://localhost:<port>/app
```

The certificate is one of the tests, so the browser warns. Everybody has the password `correct horse battery staple`. As owner@example.com, look at **Rules** in
the group "System" of the menu: each case is decided there, in sentences, "Quote" and "Vendor bill" to begin with. Then sign in as kim@example.com, open the
quote "Two tables for the hall" and ask for its approval; then as lee@example.com, on a phone or in a private window, open Approvals and give it. The owners owner@example.com
and bob@example.com do the same with a new version of a rule: there a rule is put in force by two of them (`web_test.go`).

The tests need a PostgreSQL 18 (127.0.0.1:5464, or `Z0_TEST_PG`): `go test ./...`.

## The three tokens (erptest)

| Helper | How it is made | `$request.kind` | `$actor.via` | `$request.token` |
|---|---|---|---|---|
| `w.Person(name)` | staff: the owner invites, the person accepts through `erp-web`, the owner makes the `staff_member`, the person sets a password by a mailed reset code | person | none | access |
| `w.Customer(name)` | a customer: sign-up through the client of the shop and the mailed code | person | none | access |
| `w.Consent(name, scopes)` | the browser walks `/authorize`, logs in, approves; the code is redeemed with PKCE (`name` is staff) | agent | the assistant's client | access |
| `w.Standing(name, scopes)` | `client_credentials` of a machine client whose actor is the user `name`: no person, made by identity's `CreateNonPerson` with no `staff_member`; it never holds a person's login (a reset to its address answers as one to an address no account has), and a client of a person's user is refused | agent | none | access |
| `w.Owner()` | the owner `Z0_OWNER` made at the first start, who proves the address with a mailed code; not staff | person | none | access |

The owner makes the invitations, the staff members, the machine client of `Standing` (`actor_id`, no redirect address) and its secret through
the API, as an admin would. The rows that let the owner do so are added by the world at the first `Person` or `Standing`: they are no rule of the ERP. Every token comes through the app, with no SQL. `TestBaseTokens` checks the table above, `TestMasterStaffOnly` the
separation: a stranger who signs up through the shop is 403 on a vendor create and a product reprice, and 404 on a vendor approve (a
customer does not see the vendors), while a staff member makes all three.

`w.Mail.Code(t, to, purpose, seen)` answers the first mail beyond `seen = w.Mail.Seen(to, purpose)`, read before the request that sends it,
so a second code of one purpose to one address (a second invitation, a resend) is never the first one's.

## Rules of the tests

- Every rule of the business is a row or a flow that the owner of the tests puts in force before a case begins, once for a test binary, over the API. `erptest.Closed`
  starts the app as a stranger finds it.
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
| P6 a table of one module names a flow of another by its name | every module | pass: the flow is made first, and its versions are put in force after the tables |

Found on the way: a flow with no trigger cannot read `$input` (the save answers `unknown_path`), so a flow started only by hand names a
trigger of the resource it runs on.

## Measures of the base

| | Lines |
|---|---|
| schema Go (`master.go`) | 72 |
| logic Go | 0 |
| assembly Go (`main.go`, `app.go`) | 94 |
| rules on the tables of identity, JSON | 15: 6 rows added to 3 tables, 2 clients, no flow |
| SQL | 0 |
| test harness (`erptest.go`, 2026-12-29) | 1124 |
| tests (`base_test.go`) | 490 |
| rows the tests add, test-only | 5 owner rows (`Person`: get a user, invite, make a staff member; `Standing`: make a machine client, its secret), beside each probe's own |

Wall time (one run of its package, every test in parallel, 2026-12-20): 9.5 s. Each test: TestBaseTokens 8.6 s,
TestMasterStaffOnly 6.3 s, P1 4.3 s (its control 5.5 s), P2 6.4 s, P4 6.5 s, P5 7.4 s; P3 and the join of P5 were not in that run.
