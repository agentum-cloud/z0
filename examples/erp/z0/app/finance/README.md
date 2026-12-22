# finance

The money of the ERP: receivables (`ar.go`), payables and the bank (`ap.go`), the general ledger (`gl.go`), and the module's plugin
(`finance.go`): its one SQL file `finance.sql`, which every writer obeys, and the handler `finance` that sends a released payment or payroll
run to the bank. Who may do what, and the five flows, are `seed/finance.json`. `banktest` is the fake bank of the tests.

## Measures (18.23 G1, 2026-12-20; FIX round 2)

Wall times are one run of `go test -v ./z0/app/finance/... ./z0/app/payroll/...`, every test in parallel. Lines are `wc -l`, comments included.

| | lines |
|---|---|
| schema Go (`ar.go`, `ap.go`, `gl.go` less their Hooks and helpers) | 337 |
| logic Go (the four Hooks, the journal helper of `ar.go` and `postedBy` of `gl.go`; function lines, 19.12) | 110 |
| integration Go (`finance.go`: the plugin, the bank handler) | 142 |
| SQL (`finance.sql`) | 132 |
| seed JSON (`seed/finance.json`) | 132 |
| tests (`*_test.go`) and the fake bank (`banktest`) | 1083 and 79 |

`seed/finance.json`: 15 tables, 78 rows (23 deny), 5 flows. Finance's own are 59 rows (12 deny). The rest are other modules' rows appended to
finance's entries (N3): 11 for ops's order-to-cash and match (5 deny: `ops-po-unmatched`, `ops-receiver-approves`, `ops-po-bill-unlinked`,
`run-invoice-kept`, `run-invoice-lines-kept`; ops README), and 8 of agents on `payment_run` (6 deny, `agents-*`; agents README). No
warning was logged at the start.

| Case | Verdict | Flows and rows | Tests, wall time |
|---|---|---|---|
| 4 bills, the weekly run, the bank | data plus integration Go (the bank handler) | ap-due, ap-weekly-run; four-eyes, approved-bill-kept, amount-is-lines, over-approval-level (no writer's vote), over-weekly-limit; `Min(0)` on the amounts | `TestCase04BillApprovalAndWeeklyRun` 13.1 s, `TestCase04BankSendOnce` 13.3 s, `TestCase04BillRules` 7.6 s, `TestBankConnectionOwnerOnly` 7.0 s |
| 5 dunning by due date | data | ar-dunning (`at` due_at + 168h); issued-invoice-frozen, staff-redates | `TestCase05DunningByDueDate` 28.3 s, `TestCase05RedatedInvoice` 28.3 s (19.12, P at its default since 19.5) |
| 6 close and lock | data plus SQL (the lock, the kept dates, the ledger) | gl-close (`at` close_from), gl-lock; tasks-open, period-locked | `TestCase06CloseAndLock` 12.8 s, `TestJournalEntryBalances` 8.7 s, `TestPeriodLockWaitsForTheLock` 9.6 s |
| G5 numbering | SQL | none | `TestNumberingGapFree` 7.9 s, `TestNumberingRollback` 8.5 s |
| decision 10 | data plus logic Go (Hook Writer) | issued-invoice-kept | `TestInvoicePostsJournalOrNothing` 7.2 s |
| D107 | data (owner rows on core's `flow`) | none | `TestFlowActivationFourEyes` 5.1 s |

## What G1 decides

- **G5, numbering with no gap.** A counter row of `number_series` for each series and year, taken by `UPDATE ... RETURNING` in a `BEFORE`
  trigger, in the transaction of the issue (an invoice) or of the create (a credit note). The row lock serializes the issues; a rollback gives
  the number back. Anomaly ruled out: two issues taking one number, and a gap from a refused issue. 32 concurrent issues get 1 to 32 in 473 ms,
  with no retry (no 40001 and no 503). An issue refused late (its entry falls in a locked period) leaves the invoice a draft with no number,
  and the next issue takes that number. A cancellation is a credit note in its own series; an issued invoice is never deleted (a deny row).
- **Decision 10, the derived write.** The Hook Writer posts the invoice's entry (receivables against revenue) and the credit note's reverse
  entry in the write's own transaction, as the same actor, judged by the rows of `journal_entry` and `journal_line`. An entry the database
  refuses rolls the issue back whole. It is logic Go (the measures above) and needs no declaration. Since 19.7 the entry's document is
  `HookSet` (`EdgeBuilder.HookSet`): no client body names `invoice_id` or `credit_note_id` (400 `generated` on every route, whatever the
  rows say), and the entry's own Hook sets it from the write it is made for (`Request.Outer`: an invoice's `issue`, a credit note's create).
- **D107.**
  - (a) Four-eyes on a flow's activation works as data. The owner's row on core's `flow` table denies `activate` without a cited request
    holding a vote that is not by its author. A request is used once, and one cited for another version is a 409.
  - (b) A run over the weekly limit: the person cites the approval and the run waits on the state. No flow citation (N2) is needed.
- **Count and sum.** Every G1 total is a permission-table aggregate: the sum of a run's payments, the sum of a payroll run's nets and of the
  run before, and the count of open close tasks. No list count or sum is needed. gl-lock asks "is a task open" by a list step (19.10): it
  locks when `$steps.open.first` is NULL (before, an `each` with a `get` body, whose `count` it read).
- **`each`.** Payroll is in `payroll/README.md`. A list filters by equality only, so "due by next week" is the flag `due`, set by the date
  flow ap-due a week before `due_at` (the §6 workaround). It costs one flow, one action and one field.
- **P3 and case 6.** The close starts on the period's `close_from` (an `at` trigger), not from a list in a step, and stays so after 19.10: a
  list step starts no run, so the close by a list would be a schedule plus an `each` over the periods due, with the dates it already ran
  kept apart; the `at` trigger is one run for each period at its date, kept by the engine. The list step replaces gl-lock's count (above).
- **The bank.** Its address is the record `bank_connection{url}`, which only the owner writes and staff neither write nor read (403). The
  seed names nobody; the owner puts in force the row that names them. The handler sends only while there is exactly one connection (two
  is no choice it makes). The transfer's idempotency key is the record's id. When the first answer is lost, the redelivery under the same
  key makes one transfer from two posts. The handler's client never follows a redirect (a 3xx is an error, the target never called),
  gives up after 30 s and reads at most 64 KiB of an answer (`TestPostRefusesRedirect`). **Payees are not modelled:** a transfer names no beneficiary account, so the vendor's bank
  details, where segregation of duties matters most in a real AP, are outside this build.
- **What the approver saw is what is paid (rows).** An approved bill is never updated or patched (`approved-bill-kept`, on `$old.status`),
  its lines are frozen with it, and the approve is refused unless `amount` is the sum of its lines (`amount-is-lines`, an input `sum` of
  the lines; a bill with no line cannot be summed, so the row refuses it too). The approval level of case 1 is a row on the amount: over
  50,000.00 the approve needs a second person's vote (`over-approval-level`), and the vote of a writer of the bill does not count (the
  `votes` input leaves out an approval whose `created_by` is in `$request.writers`), so the level asks a third person. No amount or unit price is negative (`Min(0)` on the Decimal: a 400, and a CHECK of the table), so
  `over-weekly-limit` sums only positive payments. An issued invoice is never updated or patched (`issued-invoice-frozen`); its due date
  moves by the action `redate`, which has its own staff row.
- **An approved run is never written again (a dependency of agents, case 19).** The agents' budget on `payment_run` (`agents-*` rows, the
  agents README) sums the runs an agent approved by their `updated_by` and `updated_at`. It holds because a `payment_run` has only `submit`
  and `approve`, no row grants an update, a patch or a delete, and ap-weekly-run writes payments, not the run. An action or a row that writes
  an approved run (a `close`, a `reconcile`, an owner's row) resets that budget: agents' TestCase19EnvelopeAndApproval fails when staff are
  offered a write on an approved run.
- **The ledger (SQL, `finance.sql`).** A line is one positive debit or credit (Z0F04); each entry balances at the commit (Z0F05, a
  deferred constraint trigger, so a manual entry's lines come in one `/batch`); and a document has one entry (a `Unique` edge, 409). An
  entry that names an invoice names an issued one at the commit (Z0F07, a deferred constraint trigger: the issue's own entry sees the
  invoice issued), so a raw write cannot hold a draft's one slot either. Only the write that posted an entry writes its lines (the
  `journal_line` Hook, Go, below; a restore too, `TestJournalDocumentIsTheModules`). A period whose close started keeps
  its dates, is never deleted, soft or hard, and stays locked once locked (Z0F03). No entry is moved into or out of a locked period or
  deleted from one, and no line of such an entry is added, changed or deleted (Z0F02 on both tables, before an insert, an update or a
  delete, reading the old row too; a row soft-deleted before the lock is not judged by its old date, so a retention purge passes). So the
  lock cannot be moved off the entries it covers, by a raw write either. The trigger reads the periods of the dates `FOR SHARE`, whatever
  their status: a write at READ COMMITTED that meets a lock written and not committed waits for it and is then refused, instead of reading
  the period open and committing after the lock (`TestPeriodLockWaitsForTheLock`; an API write that waits there at SERIALIZABLE gets a 40001, is run again and is refused).

## Findings (no core change made)

1. **A flow or a handler had to read every record its edges name (gap S4, closed by story 19.6).** A write judged each `Ref` it kept from
   the old record by the target's rows for the writer, so a flow acting on an invoice had to `get` its customer, and one acting on a bill its
   vendor: four rows in master's entries (`finance-dunning`; `finance-due`, `finance-weekly-run`, `finance-bank`) and payment_run's `bank`.
   A write now judges only the references it names, and the rows are gone.
2. **`expect: ["action_refused"]` is unreachable under a row that grants the action alone (closed by story 19.8).** A route whose record is
   past its `From` is judged as a patch, so the table refuses (403 and an incident) before the `From` check, by `default`. gl-lock read the
   period and locked only while it was `closing`, and two last tasks completed at one instant still raced into an incident. The deny row
   `not-closing` now refuses gl-lock's lock of a period that is not `closing`, and the step lists `expect: [{"row": "not-closing"}]`: the
   late run's lock is refused by that row and ends `completed`. The test completes the last two tasks at one instant.
3. **No app clock.** A date flow was seen up to `z0.flow.wait_poll` (5 minutes by default) late, and the tests pinned it to 10 s. Since
   19.5 a scan's pass comes at the next due date (never later than P), so a case 5 test waits seconds with no pin.
4. **N5, rows naming the owners are not seedable.** Since 19.4 a seed entry marked `extend` adds rows to core's tables of `flow`,
   `approval_request` and `approval`, so a staff row (one that counts `staff_member`) could be seeded there; the staff's votes are still the
   tests' rows today (a follow-up moves them). A row that names the owners' ids stays a row through the API: no seed may name the owners.
5. **A row cannot tell a Hook's write from the actor's own (closed by story 19.7).** The issue's Hook posts the entry and its lines as the
   person who issues, so no row of `journal_line` can refuse staff's lines on a posted entry and still admit the Hook's (`Request.Outer` is
   no atom). The SQL rule that stood in (Z0F06, keyed on the one instant of the request) let an item of the same `/batch` through. The
   `journal_line` Hook now refuses a create, replace, patch, delete or restore of a line of a posted entry unless the request's Outer is
   the write that posted it (that invoice's `issue`, that credit note's create; 19.12), whatever the rows say.
6. **A start by hand needs the starter to read the record.** The owner's `get` rows on `fiscal_period` and `vendor_bill` are test-only
   (`AddRows`).
