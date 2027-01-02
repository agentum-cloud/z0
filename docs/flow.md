# Flows

[A first one, step by step](by-hand.md#4-let-a-workflow-do-the-waiting), or [have an AI draft it](mcp.md#an-ai-that-operates-an-application).

A flow is what starts it and the steps that follow, one after another. A step computes values (`compute`), calls an operation of your app, waits a fixed time (`delay`), or
waits until a record meets a condition (`wait`). A flow has no rights of its own: every call it makes is judged by your permission tables as the
**account of the flow** (its id), acting for the person or agent that started the run. A run that waits for days is the same run when it goes on:
same version, same outputs of the steps before.

Flows are part of core (Promised but for `settle`: [stability.md](stability.md)). A flow starts from a write, from a schedule, from a date a record holds, or by a
person; a run can be paused, resumed, retried, terminated and compensated, and a step whose outcome is unknown settled.

**The flow engine needs PostgreSQL**, as every app of z0 does: it relies on SERIALIZABLE for the writes that decide by reading across rows (every write of a run and of a step, which go through the API), a row lock inside them, READ COMMITTED for the outbox rows, and the outbox.

## Set up a wait on the page

In **Flows**, make a flow and press **New version**. What starts the flow is the first card, and the steps stand under it. Press one to change it, and a plus to add a step there.
The whole page is in [z0 UI](ui.md#building-a-flow). For the [invoice with a cancel action](by-hand.md#4-let-a-workflow-do-the-waiting):

1. **Started by**: Invoice. What happens to it is "It is made".
2. **Wait for a state**: until Approved, at most 3 days. **When the time is over** the flow goes on.
3. The plus under it, **Call an action**: Cancel invoice. Under **Only when**, press that the time of the wait ran out.

Somebody may cancel an invoice by hand, and nothing can be cancelled twice: the page says so, and **End the wait at Cancelled too** has the wait end there as well.
The state is looked at when the flow checks, so one that came and went in between does not count.

When you type JSON, press **Change** to take it or **Leave it** to discard it. Until then **Check** and **Save as a new version** wait.
To calculate a fee once, press the plus and choose **Work out a value**. Name the cell and press **Edit formula**.
Pick the amount, type `+ 35000`, give the amount a sample and press **Apply to draft**. Choose that result in each step that sends the fee.
If a calculation fails, the run stops. Look at the step on the run page for the name of the cell when the outcome is visible.

**Check** asks the service whether it would save this, and saves nothing. **Save as a new version** puts nothing in force.
The permission report of the saved version says what the rules in force let the flow do, and leads to each step and to **Edit the rule**. There:

- **Add a line**, press **A flow** and choose it, then **Cancel** and **See**, for it has to see the invoice.
- To keep invoices above 1,000 open, add a second line for the flow: **Refused**, **Cancel**, and an **Amount** above 1,000. The amount is checked at the write, even if it changed during the wait.
  A new version can name that line under **A refusal that is expected**, which ends a run normally.

The ready-made rules have a line **A person decides**, which refuses the steps of a record to every flow. To except one flow from it, press the line, then **Except a flow**, and choose it.
The flow may then take each step that another line gives to everybody, so its own lines should say what it may not.

**Put in force** is a separate choice.

## The seven resources

| Resource | What it is |
|---|---|
| `flows` | a name (unique), a title, `active_version_id` (the version in force; written by the action `activate` alone), `activated_at` (the instant of the last activation), `schedule_started_at` (the start of the flow's schedule, "Schedules") and `trigger_type` (the trigger type of the version in force, `<resource>.<op>` or `at:<resource>` for a date trigger, copied at the activation; all three are written by the engine), and `one_run_per_record` (default true) |
| `flow_versions` | the definition as JSON and its `flow_id`; immutable, with no status: a version is created, read and deleted, never changed |
| `flow_runs` | one run of a version: `input`, `started_by`, `trigger_key` (unique), `record_id`, `one_run_per_record` (the flow's, copied), `status` (`running`, `paused`, `incident`, `compensating`, `completed`, `compensated`, `terminated`), `node`, `incident_code`; `paused_at` while paused; `node` and `incident_code` are the step an incident stopped at and its code, written by the engine; `compensation_started`, set when the run begins to compensate; `settlement`, the claim of the last `settle` |
| `flow_steps` | one try of one step of a run, with its `outcome`; `sends`, `sent_at` and `last_sent_at` (the sends of its call, by the database's clock), and who settled an unknown outcome and when (`settled_by`, `settled_kind`, `settled_via`, `settled_at`); written by the engine, read by people |
| `flow_waits` | the wait of a run for a record (`resource`, `record_id`), with its absolute `deadline`, its `status` (`waiting`, `matched`, `timed_out`, `cancelled`, `gone`) and `wake_event_id`, the event that woke it; written by the engine, read by people |
| `flow_scans` | the scan state of an `at` version, one row for each version (`flow_version_id`, unique): `scanned_until`, the cursor, and `scan_reach`, the end of the latest scan that began; written by the engine, read by people; deleted with its version |
| `flow_tasks` | what the end of a flow's schedule leaves for a person: `flow_id`, `schedule_started_at` (the start of the schedule that ended) and `due_at` (the first due instant of it that no run fired), unique on the flow and the start; made by the activation that ends the schedule, never written; a person closes one by deleting it ("Schedules") |

Like every resource they are **closed** until a permission table opens them. The first tables of an app that has owners ([policy.md](policy.md), "The first policy") open them:

- **An owner** reads and authors flows and versions, activates flows, starts a run by hand and reads runs, steps, waits and scans. Nobody writes a step, a wait or a scan.
- **On a run that has stopped an owner may act from the first day**, in person and not through an agent, a key or a flow: the row `owners-mend-a-stopped-run` opens `retry`, `settle`, `compensate` and `terminate` of an `incident`, and no other action.
- **The engine's own requests** (`$request.handler` `z0_flow`), which are its bookkeeping, are let through.

Every other act on a run (`pause`, `resume`, any of them by somebody else or while it runs) needs a row an owner adds to the table of `flow_runs` ("Who may act on a run" below).
Core opens no row of `flow_tasks`. An owner chooses who reads and deletes the tasks.

**An app that was started before these tables existed** has the seven closed until an owner puts their tables in force. One whose first table of `flow_runs` is from a release before the owners' row, or is its own, keeps that table until an owner changes it.

**What a table you write yourself needs:**

- **Of `flow_runs`**: core's row `engine` names `retry`, the action the engine makes after a settle that landed ("Settle"). A table without it leaves a person's `retry` to go on in its place.
- **Of `flow_scans`, the row `engine`** (`$request.handler` `z0_flow`), which lets the engine `get`, `list`, `create` and `patch` it. Without it the engine cannot write the scan state of a date trigger, and no date makes a run.
- **Of `flow_scans`, the row `ends-with-version`** (`delete` once the version of the row is gone, the cascade of the delete of the version). Without it the delete of a version that was ever scanned is refused (409 `referenced`).
  A handler cannot delete a version, even when it acts for a person.

A schedule needs no such row: it keeps no cursor.

**A flow holds nothing until a row names it.** What a flow may do is rows of the tables of the resources it touches, naming its id
(`$actor.id`). Make the flow, then write the rows; a flow made again under the same name has none. A run acts as the flow's account, whoever
published the version it runs, so **whoever may create and activate a version of a flow wields every grant that names that flow's id**. With the
first tables only owners can; a table that opens `flow_versions` to more people opens those grants to them.

**Versions and activation.** A version is in force when `flows.active_version_id` names it. `POST /flows/{id}/activate` with `If-Match` (the revision of the flow) and `{"active_version_id": "<version>"}` puts a version in force.

- **It is the only way the pointer moves**: a PATCH or PUT of it is 400 `immutable`. No `If-Match` is 428, a stale one 412, so of two activations of one revision exactly one succeeds.
- The version must be a version of that flow and not the one in force (422). The check of its definition is made again at the activation (`past_deadline` is a 422 at `/active_version_id`).
- The activation stamps `activated_at` on the flow and copies the version's `trigger_type` to it.
- **No version is edited**: a change of a definition is a new version. A rollback is the activation of an older one.
- **A version in force is not deleted** (409 `referenced`), and neither is a version that a run names (its `flow_runs.flow_version_id`). A version that was scanned (an `at` trigger) is deleted with its scan row.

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
`examples/refund` runs this on PostgreSQL, with its rows; `examples/erp` runs the twenty cases of an ERP as flows and rows.

- **trigger**: exactly one of `type`, `schedule` and `at`: the last two are "Schedules" and "Dates" below. `type` is `<resource>.<operation or action>`.
  - **`criteria`** reads the record as `$input`, which is also `$new` (the row the write left; not on a `delete`), and the row the write replaced as `$old` (not on a `create`). A flow that starts when an amount crosses a level reads both rows ("A threshold" below).
  - **`fields`** (for `update` and `patch`) starts only when one of them changed.
  - **A `delete` trigger's run** starts from the deleted record, which the flow's account reads as a client's get of a deleted record does (the table asked as for a live record, then with `IncludeDeleted`).
    A table that refuses it makes no run, as for an update whose record the flow cannot read.
  - **A start by hand and a date follow no write**, so `$old` is undetermined there (and a date trigger refuses `$old` at save, `unknown_path`): a flow whose criteria need it is refused 422 `criteria_not_met`.
  - **With no trigger only a person starts it**, and its run has no `$input`.
    The save types `$input` by the trigger's resource, so a flow with no trigger names no `$input` (its steps read what they need by their own calls).
- **a call**: `operationId`, `parameters`, `requestBody` (values, below), `outputs` (the fields a call
  keeps and a later step reads: `$response.body#/<field>`), `expect`, and `compensate`, the call that undoes the step ("Compensate" below).
  A step calls no upload, download or batch (the save refuses it, `not_supported`); a list is a list step's or an `each`'s (below).
  It writes no rule and no flow (`module_resource`), and a vote on a request about one is a 403 in the run: only a request of a person, or of an agent they let in, does ([policy-reference.md](policy-reference.md#who-writes-a-rule)).

  A projected record field that is absent leaves its output absent. A JSON object keeps its explicit null members, including after a
  restart or a settlement that reads the record again. Earlier writers could omit those members. For an old step with an absent key,
  check evidence from the time of the call before relying on the difference. Replaying the action could repeat its effect.

- **a list**: a call of a list operation keeps the ids of the records it lists, and nothing else of them:

  ```json
  {"steps": [{"stepId": "pick", "operationId": "list_sales_reps", "parameters": {"sort": "last_assigned_at"}},
             {"stepId": "assign", "when": {"field": "$steps.pick.first", "ne": null}, "operationId": "assign_lead",
              "parameters": {"id": "$input.id"}, "requestBody": {"sales_rep_id": "$steps.pick.first"}}]}
  ```

  Its `parameters` are the filters an `each` takes (below) and `sort`, a literal: a field declared `Sort()`, `created_at` or `updated_at`, with a `-` in front to sort downwards (the list's own `?sort=`).
  The record id breaks ties; it is `created_at` when there is none.

  **What later steps read:**

  - `$steps.<step>.ids`, the ids in the order of the list (a set: `has` and `lacks` read it);
  - `$steps.<step>.first`, the first id, NULL when the list is empty: the step after decides with `when`. A step that wants a field of a record gets it by its id, judged as any call.

  **How it is read.** As an each's list is: once, as the flow's account, through the public list. So the read filter of the table in force applies, and a record the flow may not list is not in it.
  The step's row keeps the ids, and a redelivery, a restart and a `retry` past it read the row and never list again.

  - A list of more than `z0.flow.each_max` records is the incident `each_too_many` at the step, never a prefix.
  - A refused list (a 403 `not_allowed`, any other 4xx `read_refused`) is an incident, and an empty one is no refusal.

  **What the save refuses:**

  - a field to sort by that is not `Sort()` (`unindexed_read`) and one the list has not (`unknown_path`);
  - `requestBody`, `outputs`, `expect` or `compensate` of a list step (`unknown_key`);
  - a list step in an `each`'s body (`not_supported`): each item would list up to `z0.flow.each_max` records;
  - an id given to the wrong target (`wrong_target`). The ids name records of the listed resource, so they are refused as the path `id` of another resource's operation, or for an edge whose target is another.
    So is any reference to an edge of another target there and as a wait's record, and a record's own id (`$input.id`, `$item.id`, an output of `id`) there too.
- **`compute`** gives names to values without making a call. For example, this step adds a fee to the amount of the record that started the run.

  ```json
  {"stepId":"fee","compute":{"total":{"+":[{"ref":"$input.amount"},35000]},"at":{"now":"0s"},"memo":{"literal":"$input.note"}}}
  ```

  Give it 1 to 32 cells. A name starts with a lower-case letter and has up to 40 characters from `a-z`, `0-9` and `_`.
  Each cell holds a scalar, including `null`, a reference or a value expression. The usual expression limits apply. No cell builds an object or a list.
  All cells read the state **before** the step, at the same instant. A cell cannot read itself or a neighbour. The step can have a `when` and,
  outside an `each`, an `end`. Its `end` and later steps can read `$steps.fee.total`. Only declared names can be read, even for names like `created_kind`.

  An id keeps its target, a decimal its precision and a time its kind. A computed number can go to an integer or decimal field.
  The field checks the actual value at run time, so a fraction fails in an integer field.
  Text written in a cell stays text, so write an id, date, instant or enum literal directly in its destination field.
  You can send a written `null` or test it with `eq null`.

  A save refuses a bad definition with 422 `hook_refused`. Look at `errors[].field` for the JSON Pointer. A call member gives `one_action`,
  a bad name `bad_name`, a repeated step id `duplicate_name`, a bad shape `wrong_type` and a limit `too_large`. A reference can give
  `unknown_path`, `secret_field`, `kind_mismatch`, `wrong_target` or `step_never_ran`.

  One write keeps the entire outcome, for example `{"ok":{"total":100000,"at":"2027-01-02T12:00:00Z","memo":"$input.note"}}`.
  The JSON including `ok` must fit in 64 KiB. A save checks the literal part. A run computes every cell first.
  If any fail, for example by dividing by zero or reading a skipped step, it keeps only the first failing name in byte order,
  as in `{"no":{"code":"value","cell":"total"}}`. If all succeed but the result is too large, it keeps only
  `{"no":{"code":"too_large"}}`. Either failure stops the run at that step. A missing table column stops it earlier, at the table. The failure names the output
  `alias` and the first dependent `cell` when a computation reads it.

  A computation sends nothing and has nothing to settle or undo. A restart reads the stored cells, including `null`, `0`, `false` and `""`.
  Inside an `each`, an undo reads the cells kept for its own item. An [erase](schema.md#erase) masks the step results of
  runs whose input it masks. Another run's list keeps its copy if that run only listed the record.
- **Values** (of `compute`, `parameters`, `requestBody`, a table's `inputs`, an each's `parameters`, `compensate`) are written by one rule, so a term and a
  literal object are never mistaken for each other:
  - a string, a number or a boolean is itself, but a string that starts with `$` is a reference (`$input.<field>`, `$steps.<step>.<output>`,
    `$item.<field>`), read as it is stored;
  - an object is always a term of the [value grammar](policy-reference.md#conditions-as-data): `{"ref": ...}`, `{"now": "24h"}`, `+ - * /` and the
    built-in functions, as in `{"*": [{"ref": "$input.qty"}, {"ref": "$steps.p.price"}]}`; no term reads a record (an aggregate, `values`,
    `path` and `$record` are refused at the save), so it has no effect;
  - `{"literal": x}` is x as written, whatever it is: how an object or a list is given to a `json` field (the only field that takes one), or a
    string that starts with `$` is sent as text. A table's `inputs` member itself is the operation's object of values, not a term.
  - A `json` field takes `{"literal": x}` alone, x any JSON value. No term, no reference and no bare scalar goes into it: each is refused at
    the save (`{"ref": "$input.amount"}`, `{"*": [...]}`, `"$input.amount"` and `5` alike), and `{"ref": "x"}` is a term too. To send an
    object, a list or a scalar there, write it under `literal`: `{"literal": {"ref": "x"}}` sends that object.

  A value that cannot be computed (it reads a step that did not complete, a division by zero, a value of another kind) is an incident `value` at
  the step: nothing is sent and no default takes its place. A term over an empty field of a step that completed is NULL and is sent as `null`;
  the operation's own validation answers it (a required field: its 422, an incident `call`). A computed number is sent as a JSON number, or as
  the text of a decimal to a decimal field.
- **One instant for each step.** A step is decided once, at one instant its row keeps (`decided_at`, required and written once; a wait's row in
  `flow_waits` keeps it while it waits). Its `when`, the `now` of its values, the rules' check of its call, every send of it and its `end` read that instant, never
  the clock of a later drive: a resend after a crash carries the same body, an `end` read back gives the answer it gave, and a wait whose
  `when` reads `now` is not judged again while it waits. A retried try is a new row, decided anew; an undo and each item of an each are rows
  of their own, each with its instant, and an each's join keeps the instant of its list.
- **a table**: `evaluate_decision` with the name of a table (its id is fixed when the version is saved). A permission table is asked for
  `record_id` and `action`, values checked at the save as a parameter is (`record_id` of the kind of an id, `action` a text). A literal action must belong to the resource of the permission table.

  - An `update`, a `patch` and an action with an input ask for `new` too, an object whose members are values: what the request would send.
    A reference goes as it is stored, and a term as a number, which a decimal field does not take.
  - The answer is of the flow's own request, by the version in force.
  - The rows read only what a get by the flow shows: a field that is hidden from it, is a 422 `not_shown`, and a list that it may not make a 422 `list_not_shown`.
    A rule that reads who wrote the record is a 400.

  A value table asks for `inputs`, an object whose members are values, read like parameters. Its outputs are kept as
  `$response.body#/outputs/<name>`. Use a text column for a text expression. A direct reference forwards the value as received.

  When `ask` keeps `$response.body#/outputs/per` as `price`, both `"$steps.ask.price"` and `{"ref":"$steps.ask.price"}` carry the number
  10.5 to a second value table. Give its input `{"+":[{"ref":"$steps.ask.price"},1]}` to send 11.5. A quoted number is a string.

  A new call of a value table carries a server-checked `signature` in the saved definition. It gives the parameter types, the types of the
  columns the step keeps, and a revision of the declaration. Each result is required. The outcome keeps the id of the version that actually
  answered. Changing a formula may keep the signature. Renaming a column or changing a declared type changes it.

  Before changing a signature, move active callers to another table or definition and finish outstanding runs, including waits. An incompatible
  change is refused while a caller still needs the table. Save a new version of older flows that call value tables. Existing history has no type evidence.
  Finish or reconcile older runs before switching workers. A run with an unverified result must stop before sending a dependent request.
  Upgrade all workers before enabling new definitions. An older worker cannot check a signature. Drain these runs before reverting workers.

  Reserve `row` and `version_id` for the trace. Choose other names for the outputs of this step, including inside an `each`.
  If a required input or output is absent or null the run stops with `value` before the dependent call.

  Arithmetic allows up to 1,003 characters in an intermediate result. A number kept in the JSON outcome must also fit 1,000 digits after
  expanding the exponent. A result that cannot be stored stops the run with `value`.
  Keep the answering table versions available until the runs that use them finish. On resuming a run, the worker checks each saved result
  against the version that answered. Missing evidence stops the run with `value`. The worker does not repeat the completed call.
- **`each`** runs its `steps` once for each record of a list, one item at a time in the order of the list, the steps of an item before the next item:

  ```json
  {"steps": [{"stepId": "slips", "each": {"operationId": "list_refund_request", "parameters": {"status": "approved"}},
              "steps": [{"stepId": "pay", "operationId": "create_payout", "requestBody": {"refund_request_id": "$item.id", "amount": "$item.amount"}}]}]}
  ```

  `operationId` is a list operation of the app. Its `parameters` are filters on fields declared `Filter()` (literals, references to the steps before, or terms, as a moment counted from the run: `{"now": "168h"}`):

  - an equality by the field's name;
  - a range by the list's own range parameters, `<field>_gt`, `_gte`, `_lt` and `_lte`, on an Int, a Time, a Date or a Decimal: `{"due_at_lt": "$input.until", "amount_gte": 100}`.

  **The `steps`** are 1 to 16 computations, calls or tables. Only calls and tables take `expect`, `outputs` and `compensate`.
  No body step takes `wait`, `delay`, `end`, a nested `each` or a list step.
  The body reads the record as `$item.<field>` (a Secret field never) and its own outputs as `$steps.<step>.<output>`, in the body alone. A step id is unique in the whole definition.

  **The list is read once**, as the flow's account, and kept as the row `<each>:items` with the `id` and the fields the body names. A redelivery, a pause, a restart and a `retry` never read it again, and a record made after is not in the run.
  Every page is read in one read-only transaction, so the list is one instant's: a record a write changes or adds meanwhile is as that instant had it, never in it twice and never missed for a sort field that moved.

  **A list that is too long is an incident at the each**: never a prefix, and no item runs.

  - `each_too_many`: more than `z0.flow.each_max` records (default 1,000, at most 10,000, live).
  - `each_too_large`: more than 1 MiB. The same code answers a list that would make the plan of the compensation of the whole run more than 1 MiB (one list: every each and every step with a `compensate`).

  **Every step of an item is judged and sent as a call of its own**, under the key `run:each:i:step:try` (`i` is the position in the list). So `retry` goes on at the item that failed, and the items done are never sent again.

  After the last item the steps after the each read `$steps.<each>.count` and `$steps.<each>.failed` (the items in which a step ended in a refusal it expects).
- **`wait`** has no output, unless it lists `expect: ["wait_timeout"]`: then `$steps.<wait step>.code` is read, and it is the only thing
  readable. A wait that timed out has the code `wait_timeout`; one that matched has no code (NULL). The step after is a branch written with
  `when`: `{"field": "$steps.approval.code", "ne": null}` runs after a timeout, `"eq": null` after a match. `eq "wait_timeout"` on a matched
  wait is undetermined, so it would be an incident. The other codes of a wait (`wait_record_gone`, `wait_read_refused`, `wait_deadline_invalid`)
  stay incidents, and `expect` takes no other code on a wait.
- **`delay`**: a duration written as in Go (`72h`). **`when`**: false skips the step, not computable is an incident. **`end`**: true ends
  the run, `completed`. A condition may use the built-in functions of [policy](policy-reference.md#conditions-as-data), `date` too (computed when the
  condition is judged, so over literals, `ref`s and `now`). `fold` in a flow is the fold of the app (`WithSearchFold`, else z0's default), as in a table.
- **`expect`**: the refusals by state that a step treats as a result: `action_refused`, `unique_conflict`, `precondition_failed`. The step is `failed` with that code, a later `when` reads it, and the run goes on. Any other refusal is an incident.
  A `wait` lists `wait_timeout` the same way (see **`wait`** above).

  **A call also lists rows.** `{"row": "<key>"}` takes a refusal by that deny row as its result: a row of the table of the call's target, in force when the step runs.
  It holds whether the rules refused before the send or in the send's own transaction (the record changed in between: a race).

  - The step is `failed`, keeps `{status: 403, code: "not_allowed", row: "<key>", expected: true}`, with `row_title` where the row has a title, and made nothing.
  - The later steps read `$steps.<step>.code` (`not_allowed`) and `$steps.<step>.row` (the key; NULL for a code entry), so two rows are told apart.
  - A step that expects and completes reads both as NULL, whatever it called. An `evaluate_decision` keeps the row that answered in its step row, but `$steps.<step>.row` is never that row.

  When a step did not run, both `eq null` and `ne null` on its outputs are undetermined. The same holds for `$old` or `$new` missing at the start of the flow.
  In a permission table, `$old.f` on a create is still NULL.

  So `{"field": "$steps.<step>.row", "ne": null}` runs after a refusal only:
  ```json
  {"stepId": "lock", "operationId": "lock_fiscal_period", "parameters": {"id": "$input.id"}, "expect": [{"row": "not-closing"}]}
  ```

  **Only the step's own judgement counts.** These are incidents:

  - a refusal by another row, the `default` (a grant that was lost), `undetermined`, a missing scope, a step-up, and another table's refusal naming the same key;
  - a refusal of a write below the step's (a Hook's write, of the same table too);
  - the listed row once renamed or removed.

  A deny row that also matches `get` hides the record from the flow, so the step is `read_refused` before it is judged, never expected. The driver keeps its verdict in the row (`expected`) and never judges the stored row again.

  **The save refuses** `not_allowed`, `undetermined`, `insufficient_scope`, `read_refused`, `operation_gone`, `not_landed` and `{"row": "default"}` (`bad_code`), and a step with `expect` names no output `code` or `row` of its own (`bad_name`).
- A save is checked at once; a fault comes back with the JSON Pointer of the member (`/definition/steps/1/wait/until`). The faults of the grammar have
  the codes a condition's have: `invalid_json`, `duplicate_key`, `unknown_key`, `wrong_type` (a member that is missing, empty or of the wrong JSON
  type), `too_large`, `bad_name`, `bad_duration`; `schema` is a member allowed only with another one (`tz` with `cron`). A definition never holds a
  secret.
- What the save says of a definition it keeps is in `flow_version.warnings`, `{field, code, detail}` (`field` a JSON Pointer, as a fault's) as a decision version's ([policy](policy-reference.md)). The save writes it, never a client; a warning never refuses.

  **`source_may_be_hidden`** points to a reference where the flow account may miss a field. A missing value can become `null` and clear
  the destination. Saving or reading one version checks the rule in force for this answer. Only a caller who can read the decision and
  its table can see this warning. It is left out of the stored list. Reading a definition grants no access to step outcomes.

  `step_may_be_skipped` is a reference to a step that may not have run ("If, else if, else" below).

  **`expect_unreachable`** is a call of an action whose step lists `action_refused`, when no allow row of the table in force of its target may judge a patch by a run of the flow.
  A call of an action on a record past its `From` is judged as a patch, so that table refuses it (403, an incident) before the `From` is checked, and the expect is never met. **Name the deny row that refuses it**, `{"row": "<key>"}` (above).

  - **What the scan binds.** Each row as a run acts: the action `patch`, `$request.kind` `service`, `$request.anonymous` false, no `$request.handler`, `$actor.id` the flow's id, every other fact (the run's chain, its token) unknown.
  - **When it is silent.** A row FALSE then (a person's edit, another flow's row) does not silence it; any other row does, a patch row apart from the action's included, so it may stay silent where a row holds for some runs only.
    With no table in force for the target, or rows it cannot bind so, it says nothing.
  - **Whom it tells.** The table is read only when the caller who saves may get its decision, as a step that names a decision is found (the start of z0 reads the tables it made).
    One the caller may not read gives no warning, so a save tells nothing of a table its caller cannot see.
  - **The stored warning is read by whoever may read the version**, whatever their right on the decision, as the decision id a step stores is.
    An app that lets callers who may not get a decision read flow versions leaves `warnings` out of the `fields` of every row that lets them read flow versions (a read shows the union of the rows that hold) ([policy-reference.md](policy-reference.md#the-fields-a-read-shows)).
- An `operationId` that is none lists the ones a step may call that are close to it.
- The schema of a definition is the entry `z0_flow_definition` of `components/schemas` in `/openapi.json`, and under `$defs` of the
  `input_schema` of a row of `/catalogue.json`; its conditions refer to `z0_condition`. The `definition` field links it.

### If, else if, else

A flow has no branch of its own: cases are plain steps, one after another, whose `when` say it. The first case has its condition `c1`, the second
`all[not c1, c2]`, and the else `all[not c1, not c2]`:

```json
{"trigger": {"type": "refund_request.create"},
 "steps": [
  {"stepId": "look", "when": {"field": "$input.amount", "gt": 1000}, "operationId": "create_review",
   "requestBody": {"refund_request_id": "$input.id"}, "outputs": {"review": "$response.body#/id"}},
  {"stepId": "tell", "when": {"all": [{"field": "$input.amount", "gt": 1000}, {"field": "$input.channel", "eq": "phone"}]}, "operationId": "create_call",
   "requestBody": {"review_id": "$steps.look.review"}},
  {"stepId": "hold", "when": {"all": [{"not": {"field": "$input.amount", "gt": 1000}}, {"field": "$input.channel", "eq": "web"}]}, "operationId": "hold_refund_request",
   "parameters": {"id": "$input.id"}},
  {"stepId": "pay", "when": {"all": [{"not": {"field": "$input.amount", "gt": 1000}}, {"not": {"field": "$input.channel", "eq": "web"}}]},
   "operationId": "create_payout", "requestBody": {"refund_request_id": "$input.id"}}]}
```

- **The first case whose condition is true runs**, and a later one that cannot be computed is not asked for. Where the answer hangs on a condition that cannot be
  computed, the run is an incident `when` at that step: it runs no else, and that step sends nothing.
- **Write the opposite of a condition as `not`.** `ne` says the same as the `not` of `eq`, but the save and the SDK compare how a condition is written: with `ne` the steps
  are plain steps, and a reference to the other one is a warning and no refusal.
- **A condition of a case nests at most two levels where another case follows**, and three with an else alone: the `all` and the `not` around it count among the
  [four of a condition](policy-reference.md#conditions-as-data). What a step asks beside its case adds the level of its `all`. Past that the save answers `too_deep` at the later case.
- **A condition of a case reads no `now`**: each step has its own instant, so the `not` of it in a later step may be asked of another.
- `readBranches` and `writeBranches` of the [SDK](../contrib/ui/web/packages/sdk/README.md) write this form and know it again.

**What the save says of a reference to a step that did not run.** A step whose `when` was false has no output. A run that needs one stops there as an incident,
or its undoing does where what undoes the step reads it.

- **Refused, `step_never_ran`, at the reference**: the step it reads surely did not run whenever this one does. One `when` has a condition and the other its `not`, each as
  the whole or as a member of an `all`. They are the same by their JSON (a number by its value, the members of an object in any order) and read no `now`.
  The reference stands in what is sent, waited for, listed or undone, or in the `when` as such a member itself.
  One beside other values of an `in` or a `has` is not refused.
- **A warning, `step_may_be_skipped`, at the reference**: any other reference to a step whose condition this step does not have too. A step has it with every member of its
  `all`, and with more beside them. One that reads `now` is never the same in two steps.
  Where both the `when` and a value of a step read such a step, each is warned of: repair the `when` first, and both go.
- A step in the body of an `each` runs under the `when` of the `each` too. A step that reads its own output is told nothing.
- A save lists at most 100 of these warnings.

## Trying a saved version

Open the version and follow its `preview` control. `POST /flow_versions/{id}/preview` works on a draft too.
You need `flow_versions:preview` and a read of the version showing `definition` and `flow_id`.
It reads one snapshot as you. It never starts a run, writes a record, sends a step or uses the flow's account.
This preview shows what you can see, but the flow's own account may see less and send something different or stop.
A batch with a preview takes only reads and no idempotency key.

- Send `{"record_id":"…"}` for a record you can read. A delete trigger can use a deleted record.
  The current record stands in for the input at delivery. The preview assumes a start because it cannot reconstruct an earlier event.
  A date trigger with a visible, empty date gives `not_matched`. No step runs.
- Send `{"record":{"amount":80,"status":"open"}}` for your own sample. Include `id` if a step reads it.
  Only a sample can include `old`. For an edit, try both images with `{"old":{"amount":120},"record":{"amount":80}}`.
  A missing field stops the check where it is read. Use `null` for an explicitly empty field.
- Send `{}` for a manual or scheduled flow. No record is available to its steps.

The answer gives `version_id`, the instant `at`, `trigger`, `complete`, `effects_sent` (always zero) and `steps` in order.
The source is `current` or `sample` where there is one. A supplied `old` is marked `sample`.
With enough sample data the trigger is `matched` or `not_matched`. An assumed start is `assumed`.
If the trigger cannot be checked, `unknown` comes with the place to look. Only a fully determined path has `complete: true`.

Each step has a `step_id` and `status`. A `compute` step gives `computed` with one value per cell in `outputs`.
For the fee example above, an amount of 80 gives `total` of 35080. A later call that reads `$steps.fee.total` uses that value.
If a cell fails, `field` names it, for example `/definition/steps/0/compute/total`. No partial result is returned.

A false condition gives `skipped`. An early end gives `ended`.
At the first operation, even a get, a list, an `each` or a table, `would_call` gives
`operationId`, `parameters` and `requestBody`. Each entry of `sources` names a `field` in the definition and the references it `reads`.
This says nothing about whether a real call would be allowed.

A wait or delay gives `waiting` and `future_unknown`.
A wait shows its condition and what a timeout would do. An explicit deadline or timeout gives a deadline.
When the app's default applies, `default_timeout` is true and no timeout or deadline is shown.
The clock stays still. Later steps are `not_evaluated`.

A step that cannot continue gives `blocked` with a `code` and a JSON Pointer in `field`.
An empty field you can always see is `null`. A field shown only under a condition can be hidden from you or empty.
Either way, its absence gives `not_shown` before any calculation or comparison, even a test for null.
If the app no longer declares a field or operation the version uses, the preview gives `operation_gone` at the reference.
Other codes are `missing_input`, `missing_output`, `when`, `value`, `end`, `too_large` and `limit`.

Wrong sources, extra members and invalid samples give 400. A refused preview gives 403.
An absent version or record and one you cannot see give the same 404.

In the SDK use `hm.previewFlow(control, input, { signal })`. Discard the answer when the caller, access, version or input changes.

## What a version needs

Follow the `requirements` control of a saved version. `POST /flow_versions/{id}/requirements` takes `{}` and needs
`flow_versions:requirements` and read access to that version. It saves nothing. In the SDK use `hm.requirements(control)`.
Each entry in `requirements` gives a phase, operation, resource, fields and verdict. One that is not `allowed` has a `reason`, where visible: a code, with the `field` it is about, and `from`, the status, where there is one.

Each visible entry has `sources`, one for every place that needs the same thing. For example,
`{"step_id":"a","field":"/definition/steps/0/requestBody/note"}` points to a value sent by step `a`. A trigger has just `field`.
An indirect get points to the reference, a child delete to the original delete, and waits, lists and undo calls to their own places.
A denial names a `row` only when that exact row is certain to refuse. All hidden needs share one `unknown` entry with reason `unseen`,
without a row or sources.

The account is the flow's own. A date scan needs list and get before the run. `allowed` means the current rule admits the operation
for every record in the starting state of that step. A reference adds a get and a cascade adds child deletes. Hooks and reserved operations can leave the answer unknown. `denied` means it refuses it. Treat `unknown` as a question to check, including conditions, membership and hidden information.
The report grants nothing. A scheduled next time, where given, is a projection.

Review the rule and the flow separately. If only the rule changed, it already applies to older runs.
Read both active version ids again. To go back, review and activate the earlier rule. Completed effects remain.

## A run

A matching write can start one run for each version it matched. The key is the event and the version.
A date uses the flow, record and due instant instead. The scan and a later edit of the record use the same key.

**Why did no run start?** Follow the saved version’s `skips` control. Send `{"record_id":"…"}` to `POST /flow_versions/{id}/skips`
with `flow_versions:skips`. In MCP use `skips`. In the SDK use `hm.flowSkips(control, {record_id})`.
The answer lists the 100 newest visible decisions in reverse time order, for example `{"items":[{"at":"2026-12-02T09:00:00Z","reason":"live_run"}]}`.

- `live_run` means another run held the place for that record. Ending it or turning the limit off cannot start the skipped run.
- `unread` means the flow could not read the record at delivery. Giving it access later cannot start that run either.
- `not_matched` means the conditions of a date trigger were not met at the due instant. An edit that leaves the date unchanged cannot start a run for that instant.
- Only the last seven days are shown. You must be able to read the version, the record and the fields the trigger needs.
  For `live_run` you must also be able to list and open the blocking run. The checks use the same snapshot.
  An empty list means there is no evidence to show you. The answer gives no count of hidden rows or identifiers.

The decision and any new run commit together. Contention, a timeout, a lost connection, a database without disk or memory, an unknown commit outcome
or a repeated unique or exclusion conflict make delivery wait without spending an attempt.
For other errors starting a run, an event spends an attempt each time and ends up dead in the outbox if the error persists.
A date scan logs the flow, version and record, continues with the other dates and advances its cursor.
Manual starts and schedules keep their own rules.

**`POST /flow_runs` starts one by hand**, with `{"flow_id" or "flow_version_id", "record_id"}`: exactly one of the first two (neither or both is a 422 `one_of`).
`flow_id` means the version in force of that flow, and the run made has both. A `flow_version_id` that is not the version in force of its flow is 422 `not_active`.

- **The starter must be able to read the record.** One they cannot read answers as one that is not there. One the flow's own account may not read is 422 `flow_not_allowed`, an answer of its own: the starter may read it, the flow may not.
- **The run's input** (of a flow with a trigger: one with none has no `$input`, above) holds only the fields that both the starter's get and the get of the flow's own account show.
  A field hidden from either is absent from the input, from the answer and from every later read, and a criterion on it is undetermined, so its value tells nothing.

**When a write triggers a run**, the engine first reads the record as the flow's account with the chain the run will have. That run does not exist yet, so the read has no token kind (`$request.token` is empty, so [the direct row](policy-reference.md#the-direct-row) fails) and carries the claim `trigger_key`.
**A table that admits the flow's reads only on `$request.token eq run` refuses it**, and the trigger then records `unread`.

**A step's `call`** is sent as the run, whose token is `run` (`$request.token eq run`), and never passes [the direct row](policy-reference.md#the-direct-row).
Only the engine gives that token: z0 drops a `token_kind` `run` and the claims `run_id`, `key`, `node` and `trigger_key` from every token a verifier accepts. So `$request.token eq run` always means a run of the engine.

**One run for a record.** A run copies the flow's `one_run_per_record` in the transaction that makes it, whatever the engine's request says.
While it is set, a flow has one live run (`running`, `paused`, `incident`, `compensating`) for a record, and a second trigger makes none.

A run keeps the version it started with, though another is activated.
Each call is one request with the key `Idempotency-Key` = run, step, try: an answer that is lost is sent again under the same key, so the
effect is made once. A refused call is an incident, with the steps already done kept on their rows; a call that no rule allows is never sent.

## Waiting

- The wait is made and its first look is taken in one SERIALIZABLE transaction: a record approved before the run reached the wait is seen at
  once, and a write at the same moment makes the database abort one side and the retry see the other.
- It waits on the **state** of the record, not on the event: an approval taken back before the run woke does not move it. A condition that
  cannot be computed (a field that is NULL) is "not yet"; the deadline ends it. The record is read as the flow's account reads it (its get, with
  the `fields` of its rows): a field hidden from the flow is as NULL to `until`, so the wait goes on to its deadline.
- **One decision for each try.** Two drives of a run may meet at a wait step, one judging its `when` TRUE and the other FALSE: a `skipped`
  row and a wait of the same step and try never both commit. `flow_waits` is unique on the run, the node and the try, as `flow_steps` is; the
  create of a wait reads the step rows of its try, and the create of a step row reads the wait of its try, each in its own SERIALIZABLE
  transaction, so of two that commit together the database aborts one and its retry is refused (422 `decided`), which the engine reads as
  "read the rows again". A step row over a wait is that wait's end and nothing else. No row of `flow_steps` or `flow_waits` is deleted.
- **One exit.** The wait ends `matched` or `timed_out` in a transaction that reads the record and the database's clock again, from `waiting`
  only: a timer that comes late, an event sent again and a timeout racing an approval change nothing. `timed_out` is written only when `until` is
  not true then. After `matched` the row of the next call is made, so the window of its key starts at the first send, not at the wait.
- **Two ways to wake.** Every write of a record some run waits for leaves an outbox row for the engine, and each waiting wait has a row of its
  own, left by its create in the same transaction: it looks at that wait alone, at the earlier of its deadline and the next whole period P after
  the wait was made (`z0.flow.wait_poll`, default 5 minutes, 10 seconds to 1 hour), and ends once the wait leaves `waiting`. A lost wake costs P
  at most, and each wait of a run times out at its own deadline. A write that leaves no event (a `Part` child's bump of its parent) is seen
  within P. A wait that ends leaves, in the same transaction, the row that drives its run on.
- **A timeout is an incident** (`wait_timeout`, kept on the step of the wait); nothing after the wait is sent. A wait that lists
  `expect: ["wait_timeout"]` is not: its step is `failed` with that code, and the run goes on. The deadline is absolute:
  `timeout` or `z0.flow.wait_timeout` (default 7 days) from the moment of entering, at most 90 days.
- **`timeout` or `deadline`, one of the two** (both is a fault `one_of` at the save). `deadline` is an instant:
  - an RFC 3339 literal with an offset, after the save and after the activation (`past_deadline`);
  - or `$input.<field>` or `$steps.<step>.<output>` of kind time. A date has no time of day, so it is refused, `not_an_instant`.

  **A deadline in a variable of the environment reaches no flow**, for a definition is data. Give the record a field of kind time that says when, and name it here as `$input.<field>`, or start a flow by it ("[Dates](#dates)").

  A reference is read once, when the wait is made, and never again: editing the record later moves nothing. Three cases then:

  - **Further than 90 days away**: it is cut to 90 days.
  - **NULL, or no instant**: it makes no wait. The step is `failed` with `wait_deadline_invalid` and the run an incident, and nothing after it is sent.
  - **Already past**: it is `timed_out` at once (an incident `wait_timeout`, or the run goes on when the wait lists it in `expect`) unless `until` is true then.
- A record deleted, or no longer readable by
  the flow's account, while the run waits ends the wait `gone` (`ended_code` says `wait_record_gone` for a record that is not there and
  `wait_read_refused` for one the account may not read), and the run in an incident with that code; one the account cannot read when the wait is
  made is `wait_read_refused` too.
- **The chain.** A run's `$actor.via` is the whole chain it acts through, so a row on it stops an agent through any number of flows. In it are the accounts its starter acted through (`started_via`), then the starter (`started_by`, the actor of the write).
  An agent acting for a person is `{actor: person, via: agent}`, so both are in it.
  - A flow started by another flow's write holds that flow's chain and that flow; a manual start holds the starter's own. A run of a schedule or of a date has no starter and an empty chain ("Schedules", "Dates").
  - A chain longer than 8 ids ends the run in an incident when it is driven (`chain`): flows that start one another with no end stop there. The save check sees only a flow that triggers itself.
- **Authority after waking.** The run is still the flow's account for its starter (`$actor.via`), judged by the tables of today. The person
  whose write woke it, the approver, is in no request of the run. "Approved before it is paid" is a row of the operation that pays, reading
  the record; a row on `$actor.via` that stops an agent also stops a flow that agent started (`examples/erp`, case 18: `TestCase18AssistantMode`).
  An operation removed from the app while a run waits makes the run an incident when it would send.
- **A policy names a flow.** A table writes `{"flow": "<name>"}` in place of the flow's id on `$actor.id`, `$actor.via` and the stamps
  `created_by` and `updated_by` (a run writes as its flow: `created_by eq {"flow": "F"}` is "a run of F made it"); the save of the
  version stores the id of the live flow of that name, when the saver may read it ([policy-reference.md](policy-reference.md), `$actor.id`). The name is
  resolved once: renaming the flow moves nothing, and a flow deleted and made again under its name is another account the table does not
  name. A flow's name never has the shape of an id.
- **A step writes no rule or flow.** Before you upgrade, `check` names a version in force or still followed by a run that calls such a write.
  Nothing changes the stored version. A run that reaches that step is refused. Put a version without the write in force and end the old runs before the switch.

## Schedules

```json
{"trigger": {"schedule": {"cron": "0 9 * * 4", "tz": "Europe/Paris"}}, "steps": [{"stepId": "wait", "delay": "1h"}]}
```

- **`schedule`** has exactly one of `every` (a Go duration of at least a minute) and `cron` (five fields: minute hour day-of-month month
  day-of-week; `*`, numbers, ranges `a-b`, lists and steps `*/n`, `a-b/n`) with `tz`, an IANA zone name that is required with `cron` and refused with
  `every`. A schedule has no `criteria` and no `fields` (it starts from no record), and no `$input`.
- **The instants are one sequence for every version.** `every` is the multiples of the interval counted from the Unix epoch, in UTC, never from
  the activation. `cron` is read in `tz`: a local time that does not exist (the clock jumps over it) runs at the instant of the jump, a local time
  that happens twice runs once, the earlier; with both day fields restricted a day matches if either does; an expression with no due instant in a
  year (30 February) is refused at the save.
- **One run for each due instant.** Activating a version leaves one row of the outbox for the engine, delivered at each due instant. Its run has the key `schedule:<flow>:<instant>`, which is unique.
  So two runners, two rows, or a new version activated between two instants make one run for an instant.
  - **The run is the record of the instant**: a schedule keeps no cursor. The run keeps its instant (`flow_runs.due_at`, set by the engine).
    The create of a run of the flow refuses, in its own transaction, an instant that a run of the flow already has or is before (422 `due_passed`). So a create that reads after another delivery committed a later instant makes no run.
    Two creates that overlap may both commit, and then both runs are made, in the serial order of their instants, as two deliveries in a row make them.
  - **A schedule is the flow's, not a version's.** While the versions in force one after another carry a schedule, every due instant from its start runs once (a missed window once, under the version in force when it fires). So a window missed before a handover runs after it.
  - **When no version in force carries a schedule**, the schedule ends with a task naming the first due instant not fired. A later activation starts a new schedule from its own instant and never fires what fell due before it.
- **The task of an end.** The activation that ends a schedule (of a version with no `schedule`, over one that had it) makes, in its own transaction, one row of `flow_tasks`.
  It holds the flow, the start of the schedule, and `due_at`, the next due instant after the later of the start and the latest run of the schedule.
  - **So no due instant is lost silently**, across any number of ends and new starts: each was run, or a task names the first that was not.
  - A task is unique on the flow and the start. No client and no handler makes one, none is written (`PUT` and `PATCH` have no route, a `POST` is 422), and a person closes one by deleting it, as the rows of the table of `flow_tasks` let them.
  - **The start** is `flows.schedule_started_at`, the instant of the activation that put a version with a schedule in force while none was. A handover to a version with one keeps it, one with none clears it, and no client writes it.
    The create of a run refuses a due instant at or before it (422 `before_start`), and the row of an earlier activation, delivered late, ends.
- **A window that was missed** (the engine was down, or a version was activated late) holds several due instants and makes **one** run, for the last of them. The row ends when its version is no longer in force.
- A run that is still live does not stop the next instant from making its run. **A schedule run has no starter**: `started_by` is empty and its chain
  empty, so it is the flow's own account alone and never passes [the direct row](policy-reference.md#the-direct-row); a row that stops an agent through `$actor.via` has nothing to stop in it.

## A threshold

```json
{"trigger": {"type": "refund_request.patch", "criteria": {"all": [{"field": "$old.amount", "gt": 10}, {"field": "$new.amount", "lte": 10}]}}, "steps": [{"stepId": "wait", "delay": "1h"}]}
```

An amount that goes from 12 to 8 starts one run; one that goes from 8 to 5 (already under) or from 12 to 11 (still over) starts none. Both rows are
the ones the write read and left in its own SERIALIZABLE transaction, so two writers racing on one record cross the level once. A Secret field is
refused on `$old` and `$new` as on `$input`.

## Dates

```json
{"trigger": {"at": {"resource": "invoice", "field": "due_at", "offset": "-72h"}, "criteria": {"field": "$input.status", "eq": "open"}}, "steps": [{"stepId": "wait", "delay": "1h"}]}
```

**A date that came due before the version was put in force makes no run:**

- **Which.** The trigger above, put in force on 28 December at 09:00 (`activated_at` of the flow): due 31 December 09:00 or earlier, no run, even if written later.
- **What to do.** List them, `GET /invoices?status=open&due_at_lte=2026-12-31T09:00:00Z` (`activated_at` less the `offset`), and start the flow on each by hand, `POST /flow_runs` with `{"flow_id", "record_id"}`.
- **Each new version draws the line again,** at its own activation. A flow that must leave none out, those written late too, asks for the dates itself: a schedule with an `each` over `{"status": "open", "due_at_lte": {"now": "72h"}}`, whose steps move the record to another status.
  The weekly payments of `examples/erp` do so.

How it works:

- **`at`** starts a run for each record of `resource` whose `field` plus `offset` (a Go duration, negative for before the date) comes due. The
  field is of kind time or date (a date is midnight UTC), no Secret, and declared `Filter()`: the scan asks the list for the records due in a range,
  which only an indexed field answers (`unindexed_read`). `criteria` reads the record as `$input` as for a write; `$old` and `$new` are refused (no write starts the run), and so is `fields`.
- **The scan** is the delivery of the row the activation leaves, made again at the next due date the flow's account reads (one page of the dates due within P, at READ COMMITTED), never later than P (`z0.flow.wait_poll`, default 5 minutes).
  - On a field declared `Sort()` that page is the one earliest date. On any other it is the first page of the list, so when more dates than a page fall within P the earliest may not be on it and comes up to P late.
  - A record written after that read with an earlier due is seen by its own row (below), or at most P late.
  - Each decision checks what the flow can list and open. A hidden record makes no run. Hidden fields stay out of the input.
  - The criteria are judged at the due on both paths, never at the instant of the scan.
- **The state of a scan is one row for each version**, in a table of its own that no write of a watched record reads. So a pass aborts no write that is open across it, and the pass of a version that was retired moves nothing of the version that replaced it.
  - The scan first moves the reach of the version (`flow_scans.scan_reach`, never back) to its instant.
  - Then it lists the records that came due since the cursor (`flow_scans.scanned_until`), each page at `SERIALIZABLE READ ONLY`. Each page lists only ids with no decision for that instant.
    One transaction records the page’s `unread` and `not_matched` decisions. Each possible start checks the record again in its own transaction.
    If a pass has to wait, a warning names the flow and the next pass resumes with the undecided records. The cursor advances when the window is complete.
- **A write whose date is already reached makes its run from its own row.** Each write of a record a date trigger in force watches leaves an outbox row in its own transaction.
  Its delivery makes the run when the date is at most the reach, however late the write commits (a date edited into the past, a write that waited). A date past the reach and within P is delivered again at the date, and makes a pass then.
- **The one write a date trigger costs** is the activation of a flow (or an owner's edit of one). A write that began before it and commits after a page that missed it is aborted by PostgreSQL and made again, and then has its row.
  One whose first try outlasted the write budget answers 503 and commits nothing.
- **A date at or before the activation makes no run**, on either path, whatever is edited later and whatever the cursor held: the dates of a version are those after its activation instant, and the activation instant itself is not covered.
- **One run for a record and an instant.** The key is `at:<flow>:<record>:<due instant>`. Changing the date before the run starts moves it to the new instant.
  Creating the run reads the record again and fails with `due_moved` if the date no longer matches the key. A run that already exists keeps its key and input.
- With `one_run_per_record`, a live run blocks another date for that record. The decision is `live_run`.
  A second scan or an edit that leaves the instant unchanged respects every decision, including `unread` and `not_matched`.
- **An `at` run has no starter either**: its chain is empty, the flow's account alone, never passing [the direct row](policy-reference.md#the-direct-row), and `record_id` is the record. An agent that may write the date field makes the flow act later with no agent in `$actor.via`,
  so a row that stops it on the run's calls has nothing to stop: to keep an agent from triggering an `at` run, write the row on the writes of the field. A
  person may also start an `at` flow by hand on a record (`POST /flow_runs`), as for a write: the criteria are judged on it and the starter is in the chain.

## Retry and terminate

- **`retry`** (from `incident`) makes the step that failed again, as the run's next try. Its row is a new one (try 2, the refused one stays) and its key is `run:step:2`, so the first try, which had no effect, is never confused with the second.
  - A step that was refused (a stored answer) or that surely did not land may be retried.
  - **A step that was sent and has no stored outcome is not**, of any try, a step, an undo or an item. A new try has a new key and no read finds the first effect.
    So `retry` is refused (a fault `outcome_unknown`) and the run stays an `incident` for a person to look at the target and `settle` the step (below), or `terminate`.
    Such a step is `outcome_unknown` (its send had no answer past the window its key is remembered in), or still `active` with a send (its answer lost while the run became an incident for another reason).
  - The same holds where the next try's row is made, in its own transaction: the engine never makes a row of a node over one of its rows that was sent and has no stored outcome.
    The write is refused, `outcome_unknown`, and the run becomes an incident `outcome_unknown` at that node.
  - The record the step acts on is read again before the new try, so the version it sends is today's. A wait that timed out waits again: a new wait row, a fresh deadline.
  - The run's `try` is the count of retries plus one, and every row the engine makes for the run carries it.
- **`compensate` and `terminate` are high impact**: nothing takes them back, so z0 UI, the explorer and an agent ask their person first
  ([schema.md](schema.md)). It is a mark and no rule: who may do either, an agent too, stays a row of `flow_runs`.
- **`terminate`** (from `running`, `paused`, `incident`) ends the run, `terminated`, and undoes nothing. A wait of the run that is still waiting becomes
  `cancelled` in the same transaction, so an approval that comes later wakes nothing. Who may do either is a row of `flow_runs`; the cancel of
  the wait is a step of the action and is judged as it, not by a row of `flow_waits`.
- **The run's token.** Every call a run makes carries the id of its run and the kind of its key: `forward` for a step, with its key `run:step:try`, and `undo` for the undo of a step, with its key `run:step:undo:try`.

  **The write of the operation it calls reads two rows in its own transaction, and takes effect only while both let it:**

  - **The row of the run**, `FOR SHARE`. With a forward key the run is `running`, or `compensating` with no plan yet, for the one step that was sent and not answered. With an undo key it is `compensating` with its plan and the step in it.
    So a send that is already on its way when `terminate` commits is refused (422, a fault `run_not_running`) and has no effect. A run that is not there refuses too.
  - **The row of the step** the call is of: it is of the run and the node and still `active`.
    So a request of an older try still in flight (its row answered, made `outcome_unknown`, or settled "not landed" and retried) is refused the same way, whatever the clocks.

  **The refusal is never kept under the `Idempotency-Key`**, and a key that already has an answer is replayed before the check. So the step the refusal left unknown is sent again, under the same key, if the run is run again.

  The row of a step, and a wait, are made only for a run that is running; the row of an undo, only for a run that compensates with its plan, for a step in it.
- **The sends of a step.** Each send of a call is recorded on its row before the request leaves, in a write of its own, by the database's clock: `sends` counts them, `sent_at` is the first and `last_sent_at` the latest.
  - **The request's deadline is 30 seconds**, counted both from the commit of that write on the engine's clock and from `last_sent_at` on the database's, whichever ends first. L is twice that: no request of the step lands after `last_sent_at` + L, whatever the skew of the clocks.
  - **The engine's clock must be within that deadline of the database's.** One ahead of it by more cancels every send before it leaves, so the step ends `outcome_unknown` with nothing sent (safe, but no run goes on).
  - **The step is sent again under its key** only while now + L is before `sent_at` + the window its key is remembered in (23 hours). Past it the same write makes the step `failed` with `outcome_unknown`, and nothing is sent.
  - A row that was never sent (made, then the run paused) is never unknown: it is sent at resume as a first send, whatever the clock.
- **A run that the driver cannot go on with** (it panics, or the api refuses a row of the run for a reason no waiting mends) is an incident, written in
  a transaction of its own; the other runs go on.
- **An incident says why.** The run keeps the step it stopped at (`node`) and the code (`incident_code`, at most 40 characters); the engine alone writes both.
  - **The code** is that of the step's refused call, or `when`, `value`, `end`, `chain`, `wait_timeout`, `each_too_many`, `each_too_large`, or `driver` (a fault of the driver, with no `node`).
  - **A call refused before it was sent** leaves ONE `failed` row of its step, `no` `{status, code}` (and its `row` for `not_allowed` by a deny row of the target's table), no effect, and no `expect` can walk past it but the row entry of that row (see **`expect`**).
    A row that has a title is kept with it, as `row_title`.
    Its code is `not_allowed` (the rules say no), `read_refused` (the account may not read the record) or `operation_gone`.
  - `retry` and `compensate` clear `node` and `incident_code`; `terminate` keeps them, the record of why the run ended. The rows of the failed tries stay: they are the history of the incidents.

## Pause and resume

- **`pause`** (from `running` only) stops a run where it is: the driver sends nothing and ends no wait for a paused run, and no row of a step
  is made. **`resume`** (from `paused` only) drives it on from the rows: one outbox row, and the step the run was at is done as if the run had
  never stopped. An action from a state the action does not take is a 422 `hook_refused` whose fault names the state ("a run that is running cannot
  be resumed"), after the table has been asked: a caller no row admits learns nothing of the run's state.
- The rows that open `pause` and `resume` are "Who may act on a run" below. The Hook of an action writes `paused_at` (the database's time of the pause,
  cleared by `resume` and by any action that leaves `paused`).
- **A pause keeps the stored end of a wait**, of either kind: a wait can be `timed_out` at the resume after a long pause, and `retry` then waits again with
  a new deadline. Nothing freezes. A `resume` that lands within one period P (`z0.flow.wait_poll`) after the deadline may see its wait end up to P late, by
  the wait's own row; that rests on the clock of the app and the database's being less than P apart.
- **A step in flight.** A call whose row was made just before the pause commits stays `active` and is not sent while the run is paused. A row
  that was never sent is sent at resume as a first send, however long the pause; one that was sent is sent again under its key only inside its
  window, and past it is `outcome_unknown`, which a person may `settle`, then `retry` (after "not landed") or `compensate` (after "landed"), or
  `terminate`. A step answer that was already on its way when the run was paused is still recorded; the next step is never started.

## Settle

A step that was sent and has no stored outcome (`outcome_unknown`, or `active` with a send on a run that is an `incident`) may have made its
effect: z0 cannot tell, and a new try would pay twice. A person looks at the target and says what became of it, with the action `settle` of the
run (from `incident`; `POST /flow_runs/{id}/settle` with `If-Match`):

```json
{"settlement": {"node": "pay", "landed": true, "outputs": {"payout_id": "po_123", "status": "paid"}}}
```

- `node` is the step's node (an item of an `each` is `<each>:<i>:<step>`, an undo `undo:<step>`); `landed` is true or false.
- It is taken **once**, for the latest row of the node that was sent and has no stored outcome; a second settle, a row that was answered or never
  sent, and a settle before `last_sent_at` + L (counted from the LAST send: a request sent again may land until then; the fault says the instant)
  are 422 (`not_unknown`, `never_sent`, `in_flight`). Two settles at once: one wins, the other is 422.
- **z0 trusts only the landed bit.** The outputs it stores are its own read, never the claim's, so a row that grants `settle` lends no authority over
  a record the flow did not name:
  - A call on the record its request names whose answer is that record (a get, an update, a patch, an action): the claim leaves `outputs` out, or carries **every
    output the step declares and no other**, and then an output that keeps the answer's `id` must be that record's id (else 422 `bad_claim`). Left out,
    nothing says which record the person looked at, so a page names it before it asks. Every output is then read
    from the record as the flow's account reads it, in the settle's transaction (a record it may not read, or that is gone, is 422 `bad_claim`). The
    read gives the record **as it is now**, not the answer the call had: a field changed since the call is stored at its current value.
  - Any other call (a create: z0's records keep neither the `Idempotency-Key` nor the request id they were made under, so z0 cannot tell which record
    the call made; an `evaluate`; a call that answers no record) and an undo: landed carries **no outputs**, and is 422 `bad_claim` when any
    `$steps.<step>.<output>` reference of the run's version reads one of the step (a cell, a later request, `when` or `end`, an `each`'s list, a wait's
    deadline, an undo, a step of the same item of an `each`). Such a step is settled "not landed", or the run is terminated.
- **Landed**: the step is `completed` with the outputs z0 read, as its answer (an `end` is judged on them), and the run goes on by itself. No `retry` ever sends a completed step again.
  - **How it goes on.** The settle wakes the engine, which makes the action `retry` as its own write and drives the run from the next step. That is one outbox row, and `retry`'s rules hold, so another step still unknown keeps the run an `incident`.
  - A run acted on after the settle (a person's `retry`, `compensate` or `terminate`) is that action's. If the engine stops before its action, the run stays an `incident` with the step completed, and a person's `retry` goes on from the next step.
  - `compensate` undoes the step, its undo reading the outputs z0 read; an undo settled landed is compensated with nothing sent.
- **Not landed**: the step is `failed` with the code `not_landed`, a definite no that no `expect` walks past, and the run stays an `incident`.
  `retry` (or `compensate`, for an undo) sends the step as the next try, under its own key (`run:step:<try+1>`), and `compensate` has nothing of a forward step not landed to undo.
- The row records who settled (`settled_by`, `settled_kind`, `settled_via`) and when (`settled_at`, the database's clock). The run keeps the claim
  (`settlement`).
- Look at the target after the instant z0 shows (`last_sent_at` + L), never before: a wrong "not landed" pays twice, and a wrong "landed" plans a
  refund of nothing.
- Who may settle is a row of `flow_runs` (`$request.action` `settle`, scope `flow_runs:settle`), as for every action: core's table lets an owner in person, and z0 itself
  asks no kind of principal. An app that wants a person to say it writes `{"field": "$request.kind", "eq": "person"}` in the row.

## Who may act on a run

The first tables open the acts on a stopped run to an owner in person ("The seven resources"), and nothing else is open until an owner adds the rows.
Each of `pause`, `resume`, `retry`, `terminate`, `compensate` and `settle` is a row of the table of `flow_runs` that names the action in `$request.action`.

For a token, the scope is `flow_runs:<action>`. It covers the cancel of the run's open waits that `compensate` and `terminate` make inside: no `flow_waits` scope is asked of the token, and the rows of `flow_waits` still judge each write.

**An action needs a `patch` row as well**, and `flow_runs:patch` for a token, whenever its Hook writes more than the status:

- `pause` and `resume` write `paused_at`, and any action that leaves `paused` clears it;
- `retry` and `compensate` write the run's `try`, and `compensate` also the mark that it compensates.

A write that is an action and edits another field asks the table twice, as the action and as a patch ([policy-reference.md](policy-reference.md#the-action-and-the-request-id)); name both.

- **The `patch` row opens no field.** With it a person still cannot change `status`, `try`, `plan`, `planned`, `compensation_started` or `paused_at` directly (only the engine writes them), and a body sent with an action is ignored.
- **The table is asked first**, so a caller no row admits learns nothing of the run's state: the same 403 (or the 404 of a run it may not read) whatever the state.

```json
{"key": "ops-compensate", "when": {"all": [{"field": "$actor.id", "eq": "admin"}, {"field": "$request.action", "in": ["compensate", "patch"]}]}, "then": {"effect": "allow"}}
```

`examples/refund` pauses nothing but compensates a run this way (`TestRefundCompensateAfterWait`): the row above on `flow_runs`, and a row on the
operation the undo calls that names the flow's id, since the undo is a call of the flow's account like any other.

## Compensate

`compensate` (from `running`, `paused` and `incident`) undoes what the run did: the `compensate` call of each completed step, last first, then the run is
`compensated` and each undone step too. It needs a step that declares `compensate` and was sent or done.

```json
{"stepId": "reserve", "operationId": "create_reservation", "outputs": {"rid": "$response.body#/id"},
 "compensate": {"operationId": "delete_reservation", "parameters": {"id": "$steps.reserve.rid"}}}
```

- **The plan** is made once, by the engine, in one write that reads the rows of the steps: the completed call steps that have a `compensate`,
  last first (`flow_runs.plan`, with `planned`). A wait is never in it, a step with no `compensate` is not, and a step that was refused or skipped
  has nothing to undo. The call reads what the step kept (`$steps.<step>.<output>`) and acts as the flow's account for the starter, judged by
  the tables of the day, like any call.
- **A step that was sent and has no answer** is not undone blind. `compensate` is refused (a fault `outcome_unknown`, before anything is written or cancelled) while the latest row of a step, an undo or an item, of any try, was sent and has no stored outcome.
  - **What to do**: wait for its answer. Or, once the run is an `incident`, a person looks at the target and settles the step ("Settle"), then `compensate` again, or `terminate` ends it.
  - **A row made before the action and sent after it** is sent again under its own key before the plan. Its kept answer is replayed, or the send lands (a forward key is taken while the run compensates and has no plan), or the api refuses it (then it is never undone).
  - **An effect that may be there is never left out of a plan.** The plan is refused (a fault `step_unknown`) while such a step is left, and (a fault `outcome_unknown`) while one is unknown past the window its key is remembered in.
  - An undo that turns unknown makes the run an `incident` `outcome_unknown` at `undo:<step>`, and is never sent again under the next key until it is settled.
- **Nothing to undo.** `compensate` of a run in which no step that declares `compensate` was sent or applied (no row `active`, `completed`,
  `compensated`, or `failed` with `outcome_unknown`) is 422 `nothing_to_undo`: the run stays as it was, a wait stays `waiting`, and `retry` and
  `terminate` still apply. A step in flight that is then refused leaves an empty plan: the run is an `incident` with the `incident_code` `nothing_to_undo`,
  never `compensated`; `terminate` ends it.
- **Each undo** is a row of `flow_steps` of the node `undo:<step>` and is sent under `run:step:undo:try`, `try` being the run's (the action
  adds one). The step's own row becomes `compensated` when its undo is completed.
- **A refused undo** makes the run an `incident` again, and `retry` is refused (the run never goes forward again): `compensate` again
  goes on with the same plan, with the next try, so the undos already done are not done again.
- **A run that began to compensate never goes forward again.** The action sets `flow_runs.compensation_started`, and it is never cleared. An incident met while
  compensating and before the plan is made (the driver failed, an operation was removed) is mended by `compensate`, which sets `compensating`
  again on the same try, and the compensation goes on from the rows; `retry` of a run that began to compensate is refused (`compensating`).
- **An `each`** is undone item by item: the `compensate` of each body step of each item that was done, the last item first and the steps of an
  item last first, before the steps that come before the each. The undo of an item reads that item as `$item` and its own outputs, goes under
  `run:each:i:step:undo:try`, and the plan names the node `<each>:<i>:<step>`.
- **From a run that waits** the wait becomes `cancelled` in the action's transaction, and the plan holds the steps before it.

## Not in this release

Waiting for a message that is no record,
several records in one step, parallel branches and a loop with no bound are not planned. z0 follows the execution of a
subset of BPMN 2.0.2 and does not claim conformance.
