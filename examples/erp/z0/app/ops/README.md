# ops

The operations of the ERP: sales (`sales.go`: quotes, the shop's orders, their payment and shipment), purchasing (`purchase.go`), stock
(`stock.go`) and contracts (`contract.go`), and the module's plugin (`ops.go`). The plugin has one SQL file, `ops.sql`, which gives the values no
writer chooses: a line's price, an order's total, a payment's amount and the stock on hand. It also runs the handler `ops`, which sends payments,
shipments and envelopes to the outside parties. Who may do what, and the six flows, are in `seed/ops.json`. `opstest` holds the fake parties
of the tests.

## Measures (18.23 G2, 2026-12-20)

Wall times come from one run of `go test -v ./z0/app/ops/`, with every test in parallel. Lines are `wc -l`, comments included.

| | lines |
|---|---|
| schema Go (`sales.go`, `purchase.go`, `contract.go`, `stock.go` without its Hook, `PartyConnection` in `ops.go`) | 397 |
| logic Go (the Hook of a stock move, `stock.go`) | 21 |
| integration Go (`ops.go`: the plugin and the handler of the parties) | 139 |
| SQL (`ops.sql`) | 44 |
| seed JSON (`seed/ops.json`) | 171, plus 8 rows and 1 input in `master/seed/master.json` and 2 rows in `finance/seed/finance.json` (below) |
| tests (`*_test.go`) and the fake parties (`opstest`) | 772 and 72 |

`seed/ops.json` has 19 tables, 89 rows (21 of them deny) and 6 flows. The start logged no save warning.

| Case | Verdict | Flows and rows | Tests, wall time |
|---|---|---|---|
| 1 quote discount approval | data | ops-quote (approves up to 10% on submit); four-eyes, discount-over-10, discount-over-20 (votes exclude the writers), quote-frozen, sent-quote-lines-kept; a line's price comes from the SQL | `TestCase01QuoteFourEyes` 17.3 s |
| 2 match by line | data | ops-po (an `each` over the requisition lines); four-eyes, requisition-frozen, sent-requisition-lines-kept, received-over-ordered, billed-over-received, price-differs, billed-once, lines-unbilled; CHECK `unit_price >= 0` | `TestCase02MatchByLine` 12.6 s |
| 3 reorder point, crossed once | data plus logic Go (the Hook touches the level) plus SQL (on hand) | ops-reorder (`stock_level.patch`, `$old.on_hand > reorder_at >= $new.on_hand`); below-zero | `TestCase03CrossesLevelOnce` 13.7 s, `TestRollupConcurrentMoves` 11.6 s |
| 12 sign and renew | data plus integration Go (the e-sign handler) | ops-contract (wait for the signature), ops-renew (`at` ends_at − 1440h); four-eyes, legal-review, contract-frozen, esign-signs; CHECK `value >= 0` | `TestCase12SignAndRenew` 303.0 s (the date scan) |
| 17 shop order | data plus integration Go (gateway, carrier) plus SQL (total, amount) | ops-order (reserve, pay, wait with `expect: ["wait_timeout"]`, ship, issue the stock, invoice, complete; when unpaid: expire, release, cancel); shopper-opens, shopper-places, no-lines, placed-order-kept, out-of-stock, gateway-captures, carrier-delivers; finance's invoice row ops-order | `TestCase17Paid` 20.0 s, `TestCase17UnpaidReleases` 317.3 s (the wait poll), `TestCase17Guest` 2.3 s (N1) |
| SSRF | data (the owner's row) | party_connection: the handler's read only | `TestPartyConnectionOwnerOnly` 14.3 s |

Rows on other modules' tables, appended to the owner's entry (N3):
- `master/seed/master.json`, customer: the input `shop` and the rows `ops-shopper` (a shopper reads the customer of their shop account, which a
  create of their order checks), `ops-quote`, `ops-order`, `ops-contract` and `ops-renew`. Each flow's write checks the customer its record
  names;
- vendor: `ops-po`; product: `ops-po` and `ops-order`;
- `finance/seed/finance.json`, invoice: `ops-order` (create, get); invoice_line: `ops-order` (create on a draft invoice). These two rows hand
  off order-to-cash: the paid order becomes a draft invoice of its total for its customer, and staff issue it as any invoice.

Rows a test adds, which no seed can give:
- the owner's `world-owner-connects` on party_connection;
- `staffVote` on core's approval_request and approval (N5).

## What G2 decides

- **The roll-up.** Both forms were built, and they agree.
  - The stored form: stock_level's `on_hand` is `Generated`, and a BEFORE trigger in `ops.sql` sums the live moves. A move's Hook patches the
    level's `last_move` (21 lines of Go). The database then computes on hand again in the move's transaction, and the patch is the event
    that carries `$old` and `$new` to the threshold trigger.
  - The read-time form: the `sum` input of stock_move's table, read by `below-zero`.

  After 20 parallel moves the two give the same quantity, and none is lost. 8 parallel moves of 2 out of 10 keep exactly 5. The order total
  (case 17) is the stored form with no Hook, because nothing triggers on it. A Generated value written by SQL emits no event, so a threshold
  on it needs the touch. **Recommendation:** no declared roll-up in core; the touch costs one Hook.
- **M9.** No row needs `updated_kind` or `updated_via`:
  - core's approval is bound to the record's version. When a staff agent revised and resubmitted the quote after the request, the citation
    was a 409 `approval_refused`;
  - `$request.writers` keeps the writers out of the votes;
  - core refuses an agent's vote (`approve-person-only`).

  M9 can be dropped.
- **`each`.** Case 2 uses one `each` (requisition lines to order lines) and case 17 uses three (reserve, release, issue), each filtered by an edge.
  Equality filters were enough, so no workaround and no flag was needed. A body reads `$steps.<step>.id` of a step before its `each`.
- **The outside parties (SSRF).** Each party's address and caller live in party_connection. The seed lets only the handler read it; the owner
  puts in force the row that names them, and staff get a 403. Only a party's own machine client moves its records (capture, deliver, sign), by
  an input that matches `caller` with `$actor.id`. The flow picks every record by an id the server stored (`$steps.intent.id`,
  `$steps.envelope.id`).
- **Server-made values.** The client sends none of these, and the database computes them: a line's price, an order's total, a payment's amount
  and on hand. A purchase order and its lines are made only by the flow, from the approved requisition. No quantity is below 1 (`Min`), and no
  price or value is negative (CHECK constraints).

## Findings (no core change made)

1. **A named action is judged on the stored record too.** A deny row that reads a bare field the action sets (`billed_qty`, NULL before the
   bill) is undetermined, so it refuses. Such rows read `$new.<field>`.
2. **A run has no via.** A four-eyes row that compares `$request.writers` with `{$actor.id, $actor.via}` is undetermined for a run, so it
   refused the flow's approve. The row skips runs (`$request.token ne run`).
3. **A flow step keeps the code, not the row.** An order past the stock is an incident `not_allowed` at `reserve:0:hold`, and its row
   (`out-of-stock`) is only in the log.
4. **A wait's deadline is seen at the next poll** (`z0.flow.wait_poll`, 5 minutes), so the unpaid order takes up to 5 minutes. An app's test
   cannot shorten it.
5. **S4 again.** A party's machine client that captures a payment must `get` its order, and the e-sign service must `get` its contract. The
   rows `gateway`, `carrier` and `esign` allow that only while the party's record is `sent`.
6. **The consent client's scopes cover only the master data** (`erp-assistant`). So the agent of case 1 is a standing agent: a staff user's
   machine client of kind agent.
7. **A shop account names its shopper by a text id**, not an edge to identity's user, because the user's table gives staff no `get`. An edge
   would need the user row `people-staff-edge-check`.
8. Under parallel moves the engine logs `ERROR flow: the triggers of a write could not be read ... (SQLSTATE 40001)`. The writes were retried
   and every one landed, so this is a log level, not a fault.
9. **Not built:**
   - the vendor bill of finance is not linked to the order: the bill is recorded per order line by `bill`, the three-way match;
   - a receipt makes no stock move;
   - there are no `signature_event` records: the service signs the request itself;
   - there are no `compensate` declarations: the unpaid branch releases and cancels in the flow.
