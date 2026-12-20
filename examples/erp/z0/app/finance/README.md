# finance

The money of the ERP: receivables (`ar.go`), payables and the bank (`ap.go`), the general ledger (`gl.go`), and the module's plugin
(`finance.go`): the SQL every writer obeys (numbering, period lock) and the handler `finance` that sends a released payment or payroll run to
the bank. Who may do what, and the five flows, are `seed/finance.json`. `banktest` is the fake bank of the tests.

## Measures (18.23 G1, 2026-12-20)

Wall times are one run of `go test -v ./z0/app/finance/... ./z0/app/payroll/...`, every test in parallel. Lines are `wc -l`, comments included.

| | lines |
|---|---|
| schema Go (`ar.go` less its Hooks, `ap.go`, `gl.go`) | 310 |
| logic Go (two Hooks and the journal helper, `ar.go`) | 74 |
| integration Go (`finance.go` less its SQL: the plugin, the bank handler) | 132 |
| SQL (`finance.go`, `sqlText`) | 36 |
| seed JSON (`seed/finance.json`) | 91, and 4 rows in `master/seed/master.json` (below) |
| tests (`*_test.go`) and the fake bank (`banktest`) | 609 and 79 |

`seed/finance.json`: 15 tables, 50 rows (4 deny), 5 flows. No warning was logged at the start.

| Case | Verdict | Flows and rows | Tests, wall time |
|---|---|---|---|
| 4 bills, the weekly run, the bank | data plus integration Go (the bank handler) | ap-due, ap-weekly-run; four-eyes, over-weekly-limit | `TestCase04BillApprovalAndWeeklyRun` 13.1 s, `TestCase04BankSendOnce` 13.3 s, `TestBankConnectionOwnerOnly` 7.0 s |
| 5 dunning by due date | data | ar-dunning (`at` due_at + 168h) | `TestCase05DunningByDueDate` 302.7 s, `TestCase05RedatedInvoice` 302.7 s |
| 6 close and lock | data plus SQL (the lock) | gl-close (`at` close_from), gl-lock; tasks-open | `TestCase06CloseAndLock` 12.8 s |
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
  refuses rolls the issue back whole. There are 74 lines of logic Go and no need for a declaration.
- **D107.**
  - (a) Four-eyes on a flow's activation works as data. The owner's row on core's `flow` table denies `activate` without a cited request
    holding a vote that is not by its author. A request is used once, and one cited for another version is a 409.
  - (b) A run over the weekly limit: the person cites the approval and the run waits on the state. No flow citation (N2) is needed.
- **Count and sum.** Every G1 total is a permission-table aggregate: the sum of a run's payments, the sum of a payroll run's nets and of the
  run before, and the count of open close tasks. No list count or sum is needed. A flow that needs a count reads `$steps.<each>.count` of an
  `each` with a `get` body (gl-lock).
- **`each`.** Payroll is in `payroll/README.md`. A list filters by equality only, so "due by next week" is the flag `due`, set by the date
  flow ap-due a week before `due_at` (the §6 workaround). It costs one flow, one action and one field.
- **P3 is not hit by case 6.** The close starts on the period's `close_from` (an `at` trigger), not from a list in a step.
- **The bank.** Its address is the record `bank_connection{url}`, which only the owner writes and staff neither write nor read (403). The
  seed names nobody; the owner puts in force the row that names them. The transfer's idempotency key is the record's id. When the first
  answer is lost, the redelivery under the same key makes one transfer from two posts.

## Findings (no core change made)

1. **A flow or a handler must read every record its edges name.** A write judges each `Ref` it keeps from the old record by the target's
   rows for the writer. So a flow whose step acts on an invoice must `get` its customer, and one acting on a bill must `get` its vendor.
   Without it the step is a bare incident `forbidden`, and no refusal line names the target. This cost four rows in master's entries (N3):
   - customer: `finance-dunning`;
   - vendor: `finance-due`, `finance-weekly-run` and `finance-bank`.
2. **`expect: ["action_refused"]` is unreachable under a row that grants the action alone.** A route whose record is past its `From` is
   judged as a patch, so the table refuses (403 and an incident) before the `From` check. A step can expect it only if the flow may also
   patch. gl-lock therefore reads the period and locks only while it is `closing`. If the last two tasks are completed at the same instant,
   one run can still end in an incident (a residual race). The test completes the tasks one after another.
3. **No app clock.** A date flow is seen up to `z0.flow.wait_poll` (5 minutes) late, and with no settings module the setting cannot be
   lowered. So each case 5 test waits about 5 minutes (4 min 56 s measured).
4. **N5, core's tables are not seedable.** A seed cannot extend the tables of `flow`, `approval_request` and `approval`: it cannot name
   the owners, and a seed table replaces core's. Four-eyes on activation and the staff's votes are therefore the owner's rows through the API,
   naming actor ids.
5. **A start by hand needs the starter to read the record.** The owner's `get` rows on `fiscal_period` and `vendor_bill` are test-only
   (`AddRows`).
