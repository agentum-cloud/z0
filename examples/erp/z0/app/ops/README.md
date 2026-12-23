# ops

The operations of the ERP: sales (`sales.go`: quotes, the shop's orders, their payment and shipment), purchasing (`purchase.go`), stock
(`stock.go`) and contracts (`contract.go`), and the module's plugin (`ops.go`). The plugin has one SQL file, `ops.sql`, which gives the values no
writer chooses: a line's price, an order's total, a payment's amount and the stock on hand. It also runs the handler `ops`, which sends payments,
shipments and envelopes to the outside parties. Who may do what, and the six flows, are in `seed/ops.json`. `opstest` holds the fake parties
of the tests.

## Measures (18.23 G2, 2026-12-20; FIX round 1)

Wall times come from one run of `go test -v ./z0/app/ops/`, with every test in parallel and P (`z0.flow.wait_poll`) pinned to 10 s (a pin
19.5 removed: a wait and a date now come on time with P at its default). Lines are
`wc -l`, comments included.

| | lines |
|---|---|
| schema Go (`sales.go`, `purchase.go`, `contract.go`, `stock.go` without its Hook, `PartyConnection` in `ops.go`) | 410 |
| logic Go (the Hook of a stock move, `stock.go`) | 21 |
| integration Go (`ops.go`: the plugin and the handler of the parties) | 148 |
| SQL (`ops.sql`) | 44 |
| seed JSON (`seed/ops.json`) | 180, plus 4 rows and 1 input in `master/seed/master.json` and 11 rows and 6 inputs in `finance/seed/finance.json` (below) |
| tests (`*_test.go`) and the fake parties (`opstest`) | 1204 and 72 (19.12) |

`seed/ops.json` has 19 tables, 92 rows (29 of them deny) and 6 flows. The start logged no save warning.

| Case | Verdict | Flows and rows | Tests, wall time |
|---|---|---|---|
| 1 quote discount approval | data | ops-quote (approves up to 10% on submit); four-eyes, discount-over-10, discount-over-20 (votes exclude the writers), quote-frozen, sent-quote-lines-kept, product-inactive; a line's price comes from the SQL | `TestCase01QuoteFourEyes` 16.2 s, `TestCase01AutoApproveBound` 12.9 s |
| 2 match by line | data | ops-po (an `each` over the requisition lines); four-eyes, requisition-frozen, sent-requisition-lines-kept, received-over-ordered, billed-over-received, price-differs, billed-once, lines-unbilled, receiver-bills, bill-names-vendor-bill, vendor-bill-differs; on finance's vendor_bill ops-po-unmatched, ops-receiver-approves and ops-po-bill-unlinked; CHECK `unit_price >= 0` | `TestCase02MatchByLine` 12.0 s |
| 3 reorder point, crossed once | data plus logic Go (the Hook touches the level) plus SQL (on hand) | ops-reorder (`stock_level.patch`, `$old.on_hand > reorder_point >= $new.on_hand`); below-zero, reserved-stock | `TestCase03CrossesLevelOnce` 14.2 s, `TestRollupConcurrentMoves` 12.6 s |
| 12 sign and renew | data plus integration Go (the e-sign handler) | ops-contract (wait for the signature), ops-renew (`at` ends_at − 1440h); four-eyes, legal-review, contract-frozen, esign-signs; CHECK `value >= 0` | `TestCase12SignAndRenew` 116.6 s (the date is 90 s ahead) |
| 17 shop order | data plus integration Go (gateway, carrier) plus SQL (total, amount) | ops-order (reserve with `expect: [{"row": "out-of-stock"}]`, release and cancel when short, pay, wait with `expect: ["wait_timeout"]`, ship, issue the stock, invoice and issue it, complete; when unpaid: expire, release, cancel; `compensate` on the order, each hold and the intent); shopper-opens, shopper-places, staff-not-shopper, no-lines, placed-order-kept, product-inactive, out-of-stock, reserved-stock, link-expired, gateway-captures, carrier-delivers; finance's ops-order rows (invoice, invoice_line, account, journal_entry, journal_line), run-invoice-kept and run-invoice-lines-kept | `TestCase17Paid` 21.7 s, `TestCase17ShortOrderReleased`, `TestCase17ReservedStockKept` 19.5 s, `TestCase17UnpaidReleases` 27.7 s, `TestCase17OwnerCompensates`, `TestCase17Guest` 3.3 s (N1), `TestCase17RunInvoiceKept`, `TestPartyPersonLoginCapturesNothing` |
| SSRF | data (the owner's row) plus the handler's client | party_connection: the handler's read only; no redirect followed | `TestPartyConnectionOwnerOnly` 15.2 s, `TestPostRefusesRedirect` 0.0 s |

Rows on other modules' tables, appended to the owner's entry (N3):
- `master/seed/master.json`, customer: the input `shop` and the rows `ops-shopper` (a shopper reads the customer of their shop account, which a
  create of their order checks) and `ops-order` (its create of an invoice names the customer). A write that keeps the customer reads
  nothing of it (story 19.6), so `ops-quote`, `ops-contract` and `ops-renew` are gone;
- vendor: `ops-po`; product: `ops-flows` (the `get` of ops-po and ops-order, one row with `in`);
- `finance/seed/finance.json`, invoice: `ops-order` (create, get, issue); invoice_line: `ops-order` (create on a draft invoice) and
  `ops-order-reads`; account: `ops-order` (get, list); journal_entry: `ops-order` (create, get); journal_line: `ops-order` (create). They hand
  off order-to-cash: the paid order becomes an invoice of its total for its customer, which the run issues (the issue's Hook reads the lines
  and the accounts and posts the entry as the run), so no staff member edits or deletes it. The books need the accounts 1100 and 4000 and the
  year's INV series, or the run is an incident at `bill` until staff open them (then `retry`). Meanwhile the run's draft is kept too:
  `run-invoice-kept` (invoice: no update, patch or delete of a record that ops-order made, `created_by eq {"flow": "ops-order"}`, but by a
  run) and `run-invoice-lines-kept` (invoice_line, the input `run_made`: no create, update, patch or delete on such an invoice, but by a
  run), so the retry issues what the order was paid (`TestCase17RunInvoiceKept`). The rows name the flow on the record's stamp (19.1), so a
  record another service client made is not taken for the run's.
- vendor_bill: the inputs `po_lines`, `po_billed`, `po_amount`, `po_received`, `vendor_pos` and the deny rows `ops-po-unmatched` (a bill
  that order lines name is approved only at the sum of their `billed_amount`), `ops-receiver-approves` (nobody who received one of those
  lines approves it) and `ops-po-bill-unlinked` (a bill of a vendor that has purchase orders is approved only when an order line names it;
  `vendor_pos` counts the vendor's orders, as a count of their lines would read the lines by no index). The row binds the bill's vendor
  label, not a payee: payees are not modelled (finance README), so an unlinked bill written or relabelled for a vendor with no purchase
  order gets finance's four-eyes alone, as case 4's bills do. The cost: a vendor with purchase orders gets no bill approved that no order line
  names (a service bill of that vendor), a product choice the lead took for the match.

Rows a test adds, the owner's ones because no seed may name the owners:
- the owner's `world-owner-connects` on party_connection;
- `staffVote` on core's approval_request and approval (N5): no owner in it, so since 19.4 a seed `extend` entry could give it (a follow-up);
- the owner's `world-owner-retries` on core's flow_run (S1), for a run that is an `incident` (`$old.status`), and `world-owner-compensates`
  and `world-owner-pauses` there;
- the owner's `world-owner-widens` on identity's oauth_client (case 1: erp-assistant's scopes).

## What G2 decides

- **The roll-up.** Both forms were built, and they agree.
  - The stored form: stock_level's `on_hand` is `Generated`, and a BEFORE trigger in `ops.sql` sums the live moves. A move's Hook patches the
    level's `last_move` (21 lines of Go). The database then computes on hand again in the move's transaction, and the patch is the event
    that carries `$old` and `$new` to the threshold trigger.
  - The read-time form: the `sum` input of stock_move's table, read by `below-zero`.

  After 20 parallel moves the two give the same quantity, and none is lost. 8 parallel moves of 2 out of 10 keep exactly 5. A move the
  server answers 409 (contention) or 503 (its retry budget spent, under load) is sent again, as a client does, and the sums are checked
  on the moves that landed. The order total
  (case 17) is the stored form with no Hook, because nothing triggers on it. A Generated value written by SQL emits no event, so a threshold
  on it needs the touch. **Recommendation:** no declared roll-up in core; the touch costs one Hook.
- **M9.** No row needs `updated_kind` or `updated_via`:
  - core's approval is bound to the record's version. When a staff person's assistant revised and resubmitted the quote after the request, the citation
    was a 409 `approval_refused`;
  - `$request.writers` keeps the writers out of the votes;
  - core refuses an agent's vote (`approve-person-only`).

  M9 can be dropped.
- **`each`.** Case 2 uses one `each` (requisition lines to order lines) and case 17 uses three (reserve, release, issue), each filtered by an edge.
  Equality filters were enough, so no workaround and no flag was needed. A body reads `$steps.<step>.id` of a step before its `each`.
- **The outside parties (SSRF).** Each party's address and caller live in party_connection. The seed lets only the handler read it; the owner
  puts in force the row that names them, and staff get a 403. Only a party's own machine client moves its records (capture, deliver, sign), by
  an input that matches `caller` with `$actor.id`. A party's user is no person (identity's `CreateNonPerson`): it never holds a person's
  login, and a reset to its address answers as one to an address no account has (`identity.can_login`), so the rows need no atom on the
  kind or the Via. The flow picks every record by an id the server stored (`$steps.intent.id`,
  `$steps.envelope.id`). The handler's client never follows a redirect (a 3xx is an error), gives up after 30 s and reads at most 64 KiB of
  an answer; it has no private-address dialer, since the owner may host a party on a private network.
- **A short order gives its stock back by itself; an incident by compensation.** The hold expects the row that refuses it
  (`expect: [{"row": "out-of-stock"}]`, story 19.8), so an order with a line short of stock is no incident: the run deletes the order's
  reservations (`short`), cancels the order (`void`) and ends `completed`, with no person. A run that stops after its reservations for another
  reason (a gateway that never answers, a link past the wait's cap) is an incident holding stock. `ops-order` declares the undos: each hold
  deletes its reservation, the intent expires (pending or sent), and the first step's undo cancels the order. No seed row lets a person
  compensate an `ops-order` run: the owner adds a row on `flow_run` for that, for an unpaid order (an intent not captured), as
  `TestCase17OwnerCompensates` does. Compensating a paid order strands it: the undo
  stops at the captured intent (403), the run stays an incident with `compensation_started` and never goes forward, the delivered order is never
  invoiced or completed, and its reservation stays held (only the flow deletes one; `terminate` ends the run and releases nothing). A
  refund is not built.
- **Available stock.** A staff move takes no reserved stock: `reserved-stock` refuses a move that is not a run's when it takes on hand below
  the sum of the product's reservations. The flow's own issue keeps `below-zero` alone. The sum of no record is 0 (19.9b), so
  `below-zero`, `out-of-stock` and `received-over-ordered` each read their sum with no count guard (the first move, hold or receipt too). A capture after the link's `expires_at` is refused
  (`link-expired`), so no capture lands between the wait's deadline and the run's expire.
- **Server-made values.** The client sends none of these, and the database computes them: a line's price, an order's total, a payment's amount
  and on hand. A purchase order and its lines are made only by the flow, from the approved requisition. No quantity is below 1 (`Min`), and no
  price or value is negative (CHECK constraints).

## Findings (no core change made)

1. **A named action is judged on the stored record too.** A deny row that reads a bare field the action sets (`billed_qty`, NULL before the
   bill) is undetermined, so it refuses. Such rows read `$new.<field>`.
2. **A run has no via.** A four-eyes row that compares `$request.writers` with `{$actor.id, $actor.via}` is undetermined for a run, so it
   refused the flow's approve. The row skips runs (`$request.token ne run`).
3. **A flow step kept the code, not the row (closed by story 19.8).** An order past the stock was an incident `not_allowed` at
   `reserve:0:hold`, its row (`out-of-stock`) only in the log. The step now keeps the row (`no.row`), and expects it.
4. **A wait's deadline was seen late, a core defect (C1), fixed by 19.5.** The `paid` wait's timeout committed at the look the earlier `sent`
   wait had scheduled (deadline 08:08:33, timeout 08:13:30). Each waiting wait now has its own row, so the unpaid order ends within seconds of
   its link with P at its default, and the tests no longer pin P. The row `link-expired` stays: the timeout comes through an outbox
   delivery, which can lag, and the row refuses a late capture in the capture's own transaction.
5. **S4 again, closed by story 19.6.** A party's machine client that captured a payment had to `get` its order, and the e-sign service its
   contract (rows `gateway`, `carrier`, `esign` and `parties` of `sales_order` and `contract`). Their writes keep those references and read
   nothing of them now, and the rows are gone.
6. **The consent client's scopes cover only the master data** (`erp-assistant`). So case 1's test widens them by the quote scopes, as the
   owner's patch of the client (agents' `assist`), and its agent is a staff person's assistant (bob's, outside the vote set): kind agent, Via
   the client, admitted by `staff-drafts` as bob. It is not a standing agent: a standing agent is never a person and never staff, and no ops
   row is written for one. The outside parties' clients are erptest's `Standing` (a user of their own, no staff_member), which the rows
   `gateway-captures`, `carrier-delivers` and `esign-signs` match by `caller`.
7. **A shop account names its shopper by a text id**, not an edge to identity's user, because the user's table gives staff no `get`. An edge
   would need the user row `people-staff-edge-check`. The text may be any id, a staff user's too, and a row cannot count staff_member by it
   (`user_id` is a reference, `shopper` a String: kind_mismatch). So the order refuses instead: a staff user opens or places no order
   (`staff-not-shopper`).
8. Under parallel moves the engine logs `ERROR flow: the triggers of a write could not be read ... (SQLSTATE 40001)`. The writes were retried
   and every one landed, so this is a log level, not a fault (core gap C3 = S5).
9. **A row names a flow as a writer** (closed by 19.1). `{"flow": name}` stands on the stamps `created_by` and `updated_by`, so "staff do not
   edit the invoice the flow wrote" is `created_by eq {"flow": "ops-order"}` (`run-invoice-kept`, `run_made`), no longer `created_kind eq
   service`, which any service client matched.
10. **Not built:**
   - a receipt makes no stock move;
   - there are no `signature_event` records: the service signs the request itself;
   - a paid order's refund (its run's compensation stops at the captured intent).
