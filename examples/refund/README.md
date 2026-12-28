# refund

The refund flow of [docs/flow.md](../../docs/flow.md): a request for a refund is held, waits for a manager when it is over 100, and is paid
once. The resources are `RefundRequest` and `Payout` (`refund.go`), the flow is data (`refund.Definition`), who files and approves is data
too. So it starts closed, and the flow is not there: an owner puts both in force. In the tests the owner is `admin`, and by the rules put in force there every person files and edits a request, a manager approves
one that they neither filed nor edited, by a step that stands alone, and what is approved stays. The rows that let the flow itself act name its id, so they are put in force
once the flow is made (`refundFlow` in `refund_test.go`).

`TestRefund50`, `TestRefund150Approved` and `TestRefund150Expires` run it on PostgreSQL. `TestRefundCompensateAfterWait` is the undo across the wait: a request of 150
is held and approved, the payment is refused because no row names the flow for `payout`, so the run is an incident; a person with a row for the
action `compensate` (and for `patch`, which the action's own write needs) on `flow_runs` undoes the step before the wait, and the hold is released
once because the flow's account has a row for `release`.

This example is a module of its own and runs on PostgreSQL. Its tests use the PostgreSQL of `Z0_TEST_PG`
(default `127.0.0.1:5464`) and are skipped when none answers.
