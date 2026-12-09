# refund

The refund flow of [docs/flow.md](../../docs/flow.md): a request for a refund is held, waits for a manager when it is over 100, and is paid
once. The resources are `RefundRequest` and `Payout` (`refund.go`), the flow is data (`refund.Definition`), who files and approves is data
(`policy/seed.json`, put in force at the first start, the owner is `admin`), and the rows that let the flow itself act name its id, so a test makes
them when it makes the flow (`refundFlow` in `refund_test.go`).

`TestRefund50`, `TestRefund150Approved` and `TestRefund150Expires` run it on PostgreSQL. `TestRefundCompensateAfterWait` is the undo across the wait: a request of 150
is held and approved, the payment is refused because no row names the flow for `payout`, so the run is an incident; a person with a row for the
action `compensate` (and for `patch`, which the action's own write needs) on `flow_runs` undoes the step before the wait, and the hold is released
once because the flow's account has a row for `release`. The other tests (`scenarios_*_test.go`) are the trial
scenarios 1, 2, 3, 10, 11, 13, 16, 18, 19 and 20 of a small ERP, each with the resources, rows and flow it needs, and what it shows.

This example is a module of its own and runs on PostgreSQL: the memory store does not run the seed. Its tests use the PostgreSQL of `Z0_TEST_PG`
(default `127.0.0.1:5464`) and are skipped when none answers.
