# Flows

A flow is what starts it and the steps that follow, one after another. A step calls an operation of your app, waits a fixed time (`delay`), or
waits until a record meets a condition (`wait`). A flow has no rights of its own: every call it makes is judged by your permission tables as the
**account of the flow** (its id), acting for the person or agent that started the run. A run that waits for days is the same run when it goes on:
same version, same outputs of the steps before.

Flows are part of core (Experimental, [stability.md](stability.md)). This page is what the release has; "15.9" marks what comes next.

**The flow engine needs PostgreSQL: the in-memory store does not run flows.** The engine relies on SERIALIZABLE writes, a row lock inside them and the outbox, which the in-memory store only imitates.

## The five resources

| Resource | What it is |
|---|---|
| `flows` | a name (unique), a title, `active_version_id` (written by an activation only) and `one_run_per_record` (default true) |
| `flow_versions` | the definition as JSON, `status` `draft` `active` `retired` `discarded`; a draft is edited; moves `activate` and `discard` |
| `flow_runs` | one run of a version: `input`, `started_by`, `trigger_key` (unique), `record_id`, `status`, `node` |
| `flow_steps` | one try of one step of a run, with its `outcome`; written by the engine, read by people |
| `flow_waits` | the wait of a run for a record, with its absolute `deadline` and its `status`; written by the engine, read by people |

Like every resource they are **closed** until a permission table opens them. The first tables of an app that has owners
([policy.md](policy.md), "The first policy") open them: an owner reads, authors and activates flows and versions, starts a run by hand and reads
runs, steps and waits; nobody writes a step or a wait, and no row opens a move of a run: who may `retry`, `terminate` or `compensate` a run is a row an app
adds to the table of `flow_runs` (`pause` and `resume` act only from 15.9: do not open them yet). The same tables let
the engine's own requests through (`$request.internal` with `$request.handler` `z0_flow`), which are its bookkeeping. An app that was started
before these tables existed has the five closed until it writes them.

**A flow holds nothing until a row names it.** What a flow may do is rows of the tables of the resources it touches, naming its id
(`$actor.id`). Make the flow, then write the rows; a flow made again under the same name has none. A run acts as the flow's account, whoever
published the version it runs, so **whoever may create and activate a version of a flow wields every grant that names that flow's id**. With the
first tables only owners can; a table that opens `flow_versions` to more people opens those grants to them.

## The definition

```json
{"trigger": {"type": "refund_request.create", "criteria": {"field": "$input.channel", "in": ["web", "phone"]}},
 "steps": [
  {"stepId": "hold", "operationId": "hold_refund_request", "parameters": {"id": "$input.id"}, "outputs": {"hold_id": "$response.body#/hold_id"}},
  {"stepId": "approval", "when": {"field": "$input.amount", "gt": 100},
   "wait": {"record": {"resource": "refund_request", "id": "$input.id"}, "until": {"field": "status", "eq": "approved"}, "timeout": "72h"}},
  {"stepId": "pay", "operationId": "create_payout", "requestBody": {"refund_request_id": "$input.id", "hold_id": "$steps.hold.hold_id"}}]}
```

A request of 50 is paid at once; one of 150 waits for its approval and is paid once; after 72 hours it is an incident.
`examples/refund` runs this on PostgreSQL, with its rows and the trial scenarios of its tests.

- **trigger**: `type` is `<resource>.<operation or move>`; `criteria` reads the record as `$input`; `fields` (for `update` and `patch`)
  starts only when one of them changed. With no trigger only a person starts it. `schedule` and `at` are 15.9.
- **a call**: `operationId`, `parameters`, `requestBody` (literals, `$input.<field>`, `$steps.<step>.<output>`), `outputs` (the only thing a step
  keeps and a later step reads: `$response.body#/<field>`), `expect`, and `compensate`, the call that undoes the step ("Compensate" below).
- **a table**: `evaluate_decision` with the name of a table (its id is fixed when the version is saved). A permission table is asked for
  `record_id` and `action`; a value table for `inputs`, an object whose references are read like parameters. Its outputs are kept as
  `$response.body#/outputs/<name>` and read as text; the step keeps the id of the row that answered and of the version, never the table.
- **`wait`** has no output: `$steps.<wait step>.<anything>` is refused at the save, since a wait that times out ends the run and one that
  matched has nothing to give but that it did.
- **`delay`**: a duration written as in Go (`72h`). **`when`**: false skips the step, not computable is an incident. **`end`**: true ends
  the run, done.
- **`expect`**: the refusals by state that a step treats as a result: `move_refused`, `unique_conflict`, `stale_record`,
  `precondition_failed`. The step is `failed` with that code, a later `when` reads it, and the run goes on. Any other refusal is an incident.
- A save is checked at once; a fault comes back with the JSON Pointer of the member (`/definition/steps/1/wait/until`). A definition never holds
  a secret.

## A run

A write that matches the trigger of a version in force makes one run of it (the key is the event and the version, so a second delivery makes
none). `POST /flow_runs` with `{"flow_id" or "flow_version_id", "record_id"}` starts one by hand: exactly one of the first two (neither or both is a
422 `one_of`), `flow_id` meaning the version in force of that flow, and the run made has both. The starter
must be able to read the record, and the run's input holds only the fields that both the starter's get and the get of the flow's own account show
(a field hidden from either is absent from the input, from the answer and from every later read, and a criterion on it is undetermined, so its
value tells nothing); a record the starter cannot read answers as one that is not there, and one the flow's own account may not read is 422
`flow_not_allowed` (an answer of its own: the starter may read it, the flow may not).
When a write triggers a run, the engine first reads the record as the flow's account with the chain the run will have. That run does not exist yet, so
the read has no token kind (`$request.token` is empty, and `$actor.direct` is false) and carries the claim `trigger_key`: a table that admits the flow's
reads only on `$request.token eq run` refuses it, and the trigger then makes no run (one line in the log). A run copies the flow's `one_run_per_record` in the transaction that makes it, whatever the engine's request says. While it is set, a flow has one live run (`running`, `paused`, `incident`, `compensating`) for a record, and a second
trigger makes none. A run keeps the version it started with, though another is activated or its own is retired.

Each call is one request with the key `Idempotency-Key` = run, step, try: an answer that is lost is sent again under the same key, so the
effect is made once. A refused call is an incident, with the steps already done kept on their rows; a call that no rule allows is never sent.

## Waiting

- The wait is made and its first look is taken in one SERIALIZABLE transaction: a record approved before the run reached the wait is seen at
  once, and a write at the same moment makes the database abort one side and the retry see the other.
- It waits on the **state** of the record, not on the event: an approval taken back before the run woke does not move it. A condition that
  cannot be computed (a field that is NULL) is "not yet"; the deadline ends it. The record is read as the flow's account reads it (its get, with
  the `fields` of its rows): a field hidden from the flow is as NULL to `until`, so the wait goes on to its deadline.
- **One exit.** The wait ends `matched` or `timeout` in a transaction that reads the record and the database's clock again, from `waiting`
  only: a timer that comes late, an event sent again and a timeout racing an approval change nothing. `timeout` is written only when `until` is
  not true then. After `matched` the row of the next call is made, so the window of its key starts at the first send, not at the wait.
- **Two ways to wake.** Every write of a record some run waits for leaves an outbox row for the engine, and each waiting run has a row of its
  own, due at the earlier of its deadline and now plus P (`z0.flow.wait_poll`, default 5 minutes, 10 seconds to 1 hour): a lost wake costs P
  at most. A write that leaves no event (a `Part` child's bump of its parent) is seen within P.
- **A timeout is an incident** (`wait_timeout`, kept on the step of the wait); nothing after the wait is sent. The deadline is absolute:
  `timeout` or `z0.flow.wait_timeout` (default 7 days) from the moment of entering, at most 90 days. A record deleted, or no longer readable by
  the flow's account, while the run waits ends the wait `gone` (`ended_code` says `wait_record_gone` for a record that is not there and
  `wait_read_refused` for one the account may not read), and the run in an incident with that code; one the account cannot read when the wait is
  made is `wait_read_refused` too.
- **The chain.** A run's `$actor.via` is the whole chain it acts through: the accounts its starter acted through (`started_via`: an agent acting
  for a person is `{actor: person, via: agent}`, so both are in it), then the starter (`started_by`, the actor of the write). A flow started by
  another flow's write holds that flow's chain and that flow; a manual start holds the starter's own. A row on `$actor.via` therefore stops an
  agent through any number of flows. A chain longer than 8 ids ends the run in an incident when it is driven (`chain`): flows that start one
  another with no end stop there; the save check sees only a flow that triggers itself.
- **Authority after waking.** The run is still the flow's account for its starter (`$actor.via`), judged by the tables of today. The person
  whose write woke it, the approver, is in no request of the run. "Approved before it is paid" is a row of the operation that pays, reading
  the record; a row on `$actor.via` that stops an agent also stops a flow that agent started (`examples/refund`, scenarios 18 and 19).
  An operation removed from the app while a run waits makes the run an incident when it would send.

## Retry and terminate

- **`retry`** (from `incident`) makes the step that failed again, as the run's next try: its row is a new one (try 2, the refused one stays) and
  its key is `run:step:2`, so the first try, which had no effect, is never confused with the second. A step that was refused (a stored answer) or
  that surely did not land may be retried; **a step of `outcome_unknown`** (its send had no answer past the window its key is remembered in)
  **is not**: a new try has a new key and no read finds the first effect, so `retry` is refused (a fault `outcome_unknown`) and the run stays an
  `incident` for a person to look at the target and `terminate`. The record the step acts on is read again
  before the new try, so the version it sends is today's. A wait that timed out waits again: a new wait row, a fresh deadline. The run's `try` is
  the count of retries plus one, and every row the engine makes for the run carries it.
- **`terminate`** (from `running`, `paused`, `incident`) ends the run, `terminated`, and undoes nothing. A wait of the run that is still waiting becomes
  `cancelled` in the same transaction, so an approval that comes later wakes nothing. Who may do either is a row of `flow_runs`; the cancel of
  the wait is a step of the move and is judged as it, not by a row of `flow_waits`.
- **The run's token.** Every call a run makes carries the id of its run and the kind of its key: `forward` for a step, with its key
  `run:step:try`, and `undo` for the undo of a step, with its key `run:step:undo:try`. The write of the operation it calls reads the row of the run
  `FOR SHARE` in its own transaction and takes effect only while the run is `running` (a forward key; also while it is `compensating` and has no
  plan yet, for the one step that was sent and not answered), or `compensating` with its plan and the step in it (an undo key): a send that is already
  on its way when `terminate` commits is refused (422, a fault `run_not_running`) and has no effect. The
  refusal is never kept under the `Idempotency-Key`, and a key that already has an answer is replayed before the check, so the step the refusal
  left unknown is sent again, under the same key, if the run is run again. A run that is not there refuses too. The row of a step, and a wait,
  are made only for a run that is running; the row of an undo, only for a run that compensates with its plan, for a step in it.
- **A run that the driver cannot go on with** (it panics, or the api refuses a row of the run for a reason no waiting mends) is an incident, written in
  a transaction of its own; the other runs go on.

## Pause and resume

- **`pause`** (from `running` only) stops a run where it is: the driver sends nothing and settles nothing for a paused run, and no row of a step
  is made. **`resume`** (from `paused` only) drives it on from the rows: one outbox row, and the step the run was at is done as if the run had
  never stopped. A move from a state the move does not take is a 422 `hook_refused` whose fault names the state ("a run that is running cannot
  be resumed"), after the table has been asked: a caller no row admits learns nothing of the run's state.
- Each move is named by rows of `flow_runs`, **and a move needs a `patch` row as well**: the Hook of the move writes `paused_at` (the database's
  time of the pause, cleared by `resume`), and a write that is no move of the run is judged by the `patch` row. A `patch` row does not let a
  person change `status`, `try`, `plan`, `planned`, `undoing` or `paused_at` directly: only the engine writes them, and a body sent with
  `pause` is ignored.
- **A pause keeps the stored end of a wait**, of either kind: a long pause can settle `timeout` at resume, and `retry` then waits again with
  a new deadline. Nothing freezes.
- **A step in flight.** A call whose row was made just before the pause commits stays `active` and is not sent while the run is paused. A
  pause longer than the window its key is remembered in (23 hours) makes it `outcome_unknown` at resume, and then only `terminate` applies
  (`compensate` and `retry` are refused for an unknown outcome). A step answer that was already on its way when the run was paused is still
  recorded; the next step is never started.

## Compensate

`compensate` (from `running`, `paused` and `incident`) undoes what the run did: the `compensate` call of each completed step, last first, then the run is
`compensated` and each undone step too.

```json
{"stepId": "reserve", "operationId": "create_reservation", "outputs": {"rid": "$response.body#/id"},
 "compensate": {"operationId": "delete_reservation", "parameters": {"id": "$steps.reserve.rid"}}}
```

- **The plan** is made once, by the engine, in one write that reads the rows of the steps: the completed call steps that have a `compensate`,
  last first (`flow_runs.plan`, with `planned`). A wait is never in it, a step with no `compensate` is not, and a step that was refused or skipped
  has nothing to undo. The call reads what the step kept (`$steps.<step>.<output>`) and acts as the flow's account for the starter, judged by
  the tables of the day, like any call.
- **A step that was sent and has no answer** is not undone blind. Before the plan is made it is sent again under its own key: its kept answer is
  replayed, or the send lands (a forward key is taken while the run compensates and has no plan), or the api refuses it (then it is never undone).
  The plan is refused (a fault `step_unknown`) while such a step is left. A step whose outcome stayed unknown past the window its key is remembered
  in (`outcome_unknown`) may have an effect that nothing can find: it is never left out of a plan, so the plan is refused (a fault `outcome_unknown`)
  and the run stays an `incident`; `terminate` ends it, and a person looks at the target.
- **Each undo** is a row of `flow_steps` of the node `undo:<step>` and is sent under `run:step:undo:try`, `try` being the run's (the move
  adds one). The step's own row becomes `compensated` when its undo is completed.
- **A refused undo** makes the run an `incident` again, and `retry` is refused from then on (the run never goes forward again): `compensate` again
  goes on with the same plan, with the next try, so the undos already done are not done again.
- **A run that began to compensate never goes forward again.** The move sets `flow_runs.undoing`, and it is never cleared. An incident met while
  compensating and before the plan is made (the driver failed, an operation was removed) is mended by `retry`, which sets `compensating` again, on
  the same try, and the compensation goes on from the rows; `retry` is refused once the plan is made (above).
- **From a run that waits** the wait becomes `cancelled` in the move's transaction, and the plan holds the steps before it.

## Not in this release

`pause` and `resume` as behaviour (the moves exist as status changes of the run; do not open them), the `schedule` and `at` triggers and the
`deadline` of a wait are 15.9. Waiting for a message that is no record,
several records in one step, parallel branches, loops and a step that goes on after a timeout are not planned. z0 follows the execution of a
subset of BPMN 2.0.2 and does not claim conformance.
