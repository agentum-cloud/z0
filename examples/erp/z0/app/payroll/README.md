# payroll

The monthly pay of the ERP: a profile for each payee, a run for each month, and the payslips the flow payroll-run makes of the active
profiles. The flow is an `each`; the tax is an expression of the step and the net is the database's. A staff member approves the run in person.
When the total moves more than a tenth from the month before, the approval needs a second person's vote. The flow then releases the run to the
bank, through finance's handler. Who may do what, and the flow, are `seed/payroll.json`.

## Measures (18.23 G1, case 9, 2026-12-20)

| | lines |
|---|---|
| schema Go (`payroll.go`) | 70 |
| logic Go, integration Go, SQL | 0 (the bank is finance's handler) |
| seed JSON (`seed/payroll.json`) | 26 |
| tests (`payroll_test.go`) | 149 |

There are 3 tables, 11 rows (1 deny, variance-needs-second-approval) and 1 flow. No warning was logged at the start. The verdict for case 9
is **data**.

| Test | Wall time | Measure |
|---|---|---|
| `TestCase09PayrollEach` | 20.0 s | 1,000 payees made in 1.7 s (API); the run computed 8.4 s after it opened (1,000 payslips); the bank holds one transfer of 2,400,000.00 for 1,000 lines |
| `TestCase09EachCeiling` | 10.0 s | 1,001 payees: an incident `each_too_many` at the each, with no payslip made (never a prefix) |
| `TestCase09Variance` | 10.3 s | a third more is a 403 alone, and a 200 with a second person's vote on a cited request; an equal month needs none |

The variance row reads three aggregates as inputs: the sum of this run's nets, the sum of the previous run's nets, and the votes. A delta input
is computed from the first two. The row checks `previous_id ne null`, because with no run before, the sum over nothing cannot be computed.
