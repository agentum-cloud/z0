# payroll

The monthly pay of the ERP: a profile for each payee, a run for each month, and the payslips the flow payroll-run makes of the active
profiles. The flow is an `each`; the tax is an expression of the step and the net is the database's. A staff member approves the run in person.
When the total moves more than a tenth from the month before, the approval needs the vote of a second person who did not open the run. The
flow then releases the run to the bank, through finance's handler. Who may do what, and the flow, are `seed/payroll.json`.

## Measures (case 9, 2026-12-20)

| | lines |
|---|---|
| schema Go (`payroll.go`) | 76 |
| logic Go, integration Go, SQL | 0 (the bank is finance's handler) |
| seed JSON (`seed/payroll.json`) | 36 |
| tests (`payroll_test.go`) | 309 |

There are 3 tables, 18 rows (6 deny) and 1 flow. No warning was logged at the start. The verdict for case 9 is **data**.

| Test | Wall time | Measure |
|---|---|---|
| `TestCase09PayrollEach` | 27.6 s under `-race` | 201 payees, one more than a page of the list an `each` reads: a payslip for each, and the bank holds one transfer of 482,400.00 for 201 lines |
| `TestCase09PayrollEachLarge` | 20.0 s | only with `Z0_TEST_LARGE=1`. 1,000 payees made in 1.7 s (API); the run computed 8.4 s after it opened (1,000 payslips); one transfer of 2,400,000.00 for 1,000 lines |
| `TestCase09EachCeiling` | 17.2 s under `-race` | 4 payees with a ceiling of 3: an incident `each_too_many` at the each, with no payslip made (never a prefix) |
| `TestCase09Variance` | 10.3 s | a third more is a 403 alone or with the opener's vote, and a 200 with a second person's vote on a cited request; an equal month needs none |
| `TestCase09RunChain` | 10.6 s | no previous after an approved run (with a vote too), a previous named twice, a previous not approved, the opener's approve, a negative gross or a rate past 1: each refused by its row (or 409); then the chain goes on from the last approved run |

The variance row reads three aggregates as inputs: the sum of this run's nets, the sum of the previous run's nets, and the votes. A delta input
is computed from the first two. The row checks `previous_id ne null`, because with no run before there is no month to compare with, and `prev` cannot be computed (its where compares with NULL).

The month before is the server's, not the client's choice (`TestCase09RunChain`): the approved runs form one chain, whatever the votes, so
the previous run is always the last approved one.
- A run is the previous of one run at most (a `Unique` edge, 409).
- A run whose previous is not approved is not approved (`previous-not-approved`).
- After an approved run, a run that names no previous is not approved, alone or with a vote (`no-previous-after-approved`). If a vote
  could approve it, the chain would have a second tail: a later run could name the run before it and compare with an older month.
- So the one approved run with no previous is the first, each other names an approved one, and no two name the same: a run names the last
  approved run, whose slot is the only free one.
- The person who opened a run does not approve it (`Writers()` and `four-eyes`), and their vote does not count for the variance (the
  `votes` input leaves out the votes of the run's writers).
- No gross is negative and the tax rate is from 0 to 1 (`Min` and `Max` on the Decimals: a 400, and a CHECK of the table).

A run that names the last approved run and is never approved (an each past its ceiling leaves it a draft, or any staff member opens one)
holds the chain's one free slot. A staff member cancels it (`TestCase09CancelUnapproved`):
- `staff-cancels` deletes a run in person while it is `draft` or `computed`, so an approved, released or sent run is never deleted and the
  chain's approved runs stay fixed; a delete and an approve write the same row, so they serialize.
- Its payslips go with it: the edge `payroll_run` of a payslip is `Cascade()`, and each payslip's delete is judged by its own rows,
  `ends-with-run` allowing it only once its run is gone (an input counts the live run), so nobody deletes a payslip of a live run.
- A run a later run names is a 409 `referenced` (the restrict edge `previous`): the next run is cancelled first.
- The delete frees the `period` and the `previous` slots, both Unique among live runs, so the next run naming the last approved one is
  accepted. The flow's run on the cancelled one waits for its approve until its 168 h timeout, then is an incident.

Residual:
- Payee master data has no segregation of duties: the staff member who approves a run may also have written the payees it pays (a payee
  within the tenth passes unseen). Four-eyes covers who opened the run, not who wrote its payees, as for AP's vendors in `finance/README.md`.
