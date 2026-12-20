# payroll

The monthly pay of the ERP: a profile for each payee, a run for each month, and the payslips the flow payroll-run makes of the active
profiles. The flow is an `each`; the tax is an expression of the step and the net is the database's. A staff member approves the run in person.
When the total moves more than a tenth from the month before, the approval needs the vote of a second person who did not open the run. The
flow then releases the run to the bank, through finance's handler. Who may do what, and the flow, are `seed/payroll.json`.

## Measures (18.23 G1, case 9, 2026-12-20)

| | lines |
|---|---|
| schema Go (`payroll.go`) | 75 |
| logic Go, integration Go, SQL | 0 (the bank is finance's handler) |
| seed JSON (`seed/payroll.json`) | 33 |
| tests (`payroll_test.go`) | 229 |

There are 3 tables, 16 rows (6 deny) and 1 flow. No warning was logged at the start. The verdict for case 9 is **data**.

| Test | Wall time | Measure |
|---|---|---|
| `TestCase09PayrollEach` | 20.0 s | 1,000 payees made in 1.7 s (API); the run computed 8.4 s after it opened (1,000 payslips); the bank holds one transfer of 2,400,000.00 for 1,000 lines |
| `TestCase09EachCeiling` | 10.0 s | 1,001 payees: an incident `each_too_many` at the each, with no payslip made (never a prefix) |
| `TestCase09Variance` | 10.3 s | a third more is a 403 alone or with the opener's vote, and a 200 with a second person's vote on a cited request; an equal month needs none |
| `TestCase09RunChain` | 10.6 s | no previous after an approved run (with a vote too), a previous named twice, a previous not approved, the opener's approve, a negative gross or a rate past 1: each refused by its row (or 409); then the chain goes on from the last approved run |

The variance row reads three aggregates as inputs: the sum of this run's nets, the sum of the previous run's nets, and the votes. A delta input
is computed from the first two. The row checks `previous_id ne null`, because with no run before, the sum over nothing cannot be computed.

The month before is the server's, not the client's choice (`TestCase09RunChain`): the approved runs form one chain, whatever the votes, so
the previous run is always the last approved one.
- A run is the previous of one run at most (a `Unique` edge, 409).
- A run whose previous is not approved is not approved (`previous-not-approved`).
- After an approved run, a run that names no previous is not approved, alone or with a vote (`no-previous-after-approved`). With a vote it
  once was, and that left a second tail: a later run could name the run before it and compare with an older month (the review's probe C2).
- So the one approved run with no previous is the first, each other names an approved one, and no two name the same: a run names the last
  approved run, whose slot is the only free one.
- The person who opened a run does not approve it (`Writers()` and `four-eyes`), and their vote does not count for the variance (the
  `votes` input leaves out the votes of the run's writers).
- No gross is negative and the tax rate is from 0 to 1 (`gross-not-negative`, `tax-rate-0-to-1`).

Residuals:
- A run that names the last approved run and is never approved (an each past its ceiling leaves it a draft) holds the chain's one free slot:
  no run is deleted, so the next month waits for the owner to remove it.
- Payee master data has no segregation of duties: the staff member who approves a run may also have written the payees it pays (a payee
  within the tenth passes unseen). Four-eyes covers who opened the run, not who wrote its payees, as for AP's vendors in `finance/README.md`.
