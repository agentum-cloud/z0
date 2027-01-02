# Policy reference

Every rule, list and bound of the permission tables, in full. [policy.md](policy.md) teaches the model; read it first. [policy-example.md](policy-example.md) is the example of
`examples/policy`. This page is for looking a fact up: the row fields, the operators and functions, the sources a row
reads, the fault codes, the warnings of a save, the bounds and what a policy does not do.

## The table

A table is the `table` of a `decision_version`, and its resource is that of the `decision` the version is of ([how it is saved](#changing-a-table)). The example table here is the posts table of [policy.md](policy.md#a-permission-table).

- A row for the owners reads `$actor.owner` (["What a table sees of the request"](#what-a-table-sees-of-the-request)) and names no id.
- What z0 puts in force at the start is under [The first policy](#the-first-policy).

The parts of a table:

- `hit` is `PRIORITY`, `outputs` the `effect` (`deny`, `allow`) and optionally `fields`, `default` `{"effect": "deny"}`. `inputs` is an ordered
  list of named values a row reads as `$input.name`: an expression, an aggregate of another resource or a list ([Conditions as
  data](#conditions-as-data)).
- The JSON Schema of a table is the entry `z0_decision_table` of `components/schemas` in `/openapi.json`, and under `$defs` of the `input_schema` of a row of
  `/catalogue.json` (it refers to `z0_condition`): the shape only, the save judges the meaning.
- A row is `{"key", "title", "when", "then"}`. `title` may be left out: [a text for a person](#the-title-of-a-row). `when` is a condition (an atom, or `all` and `any` of them; left out: every request), `then` is
  `{"effect": "allow" | "deny"}`; an allow row may carry `fields`: what a get shows and a patch may change ([below](#the-fields-a-read-shows)).
- An atom names its source in the field: `$request.f` or `$actor.f` ([what a table sees of the request](#what-a-table-sees-of-the-request)),
  `$input.name`, `$old.f` and `$new.f` (the record before and after a write), or a field of the resource. The operators are `eq`, `ne`, `in`,
  `not_in`, `lt`, `lte`, `gt`, `gte`, `has` and `lacks`.
- How a row is judged (three values, deny wins, a condition on the record is a filter) is in [policy.md](policy.md#a-permission-table);
  a request no row allows takes the `default`.
- A table is checked when it is saved, against the app: names, closed domains, the comparison each kind takes and the
  bounds ([What a policy does not do](#what-a-policy-does-not-do)). Every fault is in the error with its JSON pointer and a code.

**A refusal of a table says why.** The 403, over REST, `/batch` and `/mcp`, is the problem with these members:

| Member | What it is |
|---|---|
| `code` | `forbidden`, or `undetermined` when the table could not be computed |
| `decision` | the table |
| `row` | the row's key |
| `row_title` | the row's title, left out where it has none |

One line of the log (`z0: refused`) names them with the request id and `version_id`, which the client sees only in `near` (below).
They are public text, never a value of a record or of an input, so name a deny row for what the caller must do (`needs-two-approvals`).
A write to a record the actor cannot get is 404 and a visitor 401, whatever the row says.

### The title of a row

A row may have a `title`: a text for a person, in any language, on one line, of 1 to 120 characters, with no control characters and not blank.

- **The key is the identity.** A flow [expects a refusal](flow.md) by it, and no page of z0 changes it. z0 UI says a row by its title, or by the words of its key where it has none.
- **It goes wherever a refusal or an answer names the row**, as `row_title`: the 403 and its `near`, `_refused`, `evaluate`, `/batch` and `/mcp`. (`title` of a problem is that of RFC 9457.)
  A step of a flow run that keeps the row of a refusal keeps the title it had then. One of `evaluate_decision` keeps the `row` of the answer, and no title.
- **Whoever is told the key is told the title, and nobody else.** Name no secret in it.
- **The engine does not read it.** Two rows that differ in it alone are the same row for `row_idle` and `touched`.

### Which condition to repair: `near`

When no deny row fired (or could not be judged), the 403 also carries `near`, whether or not an allow row is true on the record. So the caller reads the condition in the version and repairs the request.

| Member | What it is |
|---|---|
| `row` | the allow row of this request with the fewest told top-level conditions that are false or unknown; table order breaks a tie |
| `row_title` | its title, left out where it has none |
| `version_id` | the version of the table |
| `failed` | the JSON Pointers into its `table`, one for each such condition: `/rows/2/when/all/1`; an `any` group counts as one |

**A condition is told only if the caller could compute its truth by reads it may already make.** One that is not told is not judged, counted or named, whatever its value. A condition is not told when it reads:

- a field of the record the caller's get does not show, directly, or through `$old`, or `$new` on an update or a patch;
- another resource, unless the caller lists all of it and a get shows them each record with no field hidden;
- `$request.writers`, or the `writers` of other records.

So `near` (whether it is there, its `row`, its `failed`) is a function of nothing but the told facts and what the 403 says without it (`code`, `decision`, `row`, step-up), the decision whether to name included.

- The caller must be able to get the version, else there is no `near`.
- A row of the request is a candidate unless a condition on the request alone (the action, the actor, the token) rules it out, or it lists fields and the write changes another.
- No value is ever sent, no count, price or bound.
- It is computed only for a caller who may be told, with up to two reads of the record for each told condition that reads data, and there is no cap. It is never computed for the probe of a control in a hypermedia document.
- A deny row that fired, a step-up 401 and a visitor's 401 carry no `near`. On `/batch` and `/mcp` it is at the top level of the problem, as `row` is.

[What stays code](#what-stays-code-and-why) lists the checks outside the table.

### What stays a Hook

A check no table can say stays a [Hook](schema.md#hooks). Its error is the 422 `hook_refused`, `z0.InsufficientScope` asks for a scope, and `z0.ErrAsRule` refuses a create, an update or a patch as the table does.

A module asks the table a question with `z0.Allowed` and gets yes or no. The 403 of the API is the same for either no:

- one that `errors.Is` `z0.ErrUndetermined` says no row decided: the rows are silent on the request, or the resource has no table in force;
- one that is only `z0.ErrForbidden` says a deny row refused.

## Closed by default

z0 does not know who may do what in your application: that is a table. A resource with **no table in force is closed**: it refuses every
request (403 `forbidden`), over REST, the batch, MCP and the named actions alike, whoever asks. An app with no table on a resource starts, and
every start says so with lines on stderr naming the closed resources; a test of z0 produces them:

```text
z0: warning: single database login. Application SQL can change rules and flows. See docs/deploy.md for two logins.
z0: closed, no table: invoices, decisions, decision_versions, flows, flow_versions, flow_runs, flow_steps, flow_waits, flow_scans, flow_tasks, approval_requests, approvals
  every request to them is refused, until an owner chooses in the application who may use it, and what a module keeps for itself stays so: nothing in the code has to change (docs/policy.md, "Closed by default"; `<app> init --owner OWNER` declares the owner, and opens z0's own)
```

**What the 403 says.** To whoever is signed in the `detail` says that no rule is in force for the resource, and that an owner chooses in the application who may use it.
With no owner declared it says to declare one first. There is no `decision` and no `row`, which name the table and the row that refused. A visitor gets the 401 they always get.

Core's own resources (the two decision resources, the seven flow resources, the two approval resources and, in an app with a handler, `outbox_message`) are named too: they are closed until a table of theirs is in force. `ddl`, `migrate` and `generate` serve
nothing and print nothing. A table that denies refuses as well: an application opts in resource by resource, and a forgotten one is
closed, not open. There is no switch that opens a resource with no table. An app with a
table on some resources prints the same lines for the ones with none, for example:

```text
z0: warning: single database login. Application SQL can change rules and flows. See docs/deploy.md for two logins.
z0: closed, no table: customers, decisions, decision_versions, flows, flow_versions, flow_runs, flow_steps, flow_waits, flow_scans, flow_tasks, approval_requests, approvals
  every request to them is refused, until an owner chooses in the application who may use it, and what a module keeps for itself stays so: nothing in the code has to change (docs/policy.md, "Closed by default"; `<app> init --owner OWNER` declares the owner, and opens z0's own)
```

Reachable whatever the tables, as they are documents and transports, not resources: `/`, `/openapi.json`, `/_explorer`, `/healthz` and
the MCP `initialize` and `tools/list`.

## The first policy

A resource of yours begins closed, and an owner chooses its first rule: on the screen, where z0 UI has five ready-made ones ([ui.md](ui.md#choosing-who-may-use-a-resource)), or by [saving a version](#changing-a-table) through the API or MCP.
At the first install only z0 and its own modules bring tables, for their own resources. An application's plugins start closed too.

**The owners are declared by the deploy**: `Z0_OWNER` (a comma list), or `<app> init --owner OWNER` for one OWNER, after `<app> ddl` (it needs `DATABASE_URL`).

- OWNER is the actor id as given unless a module turns it into one (`Plugin.OwnerKey and Plugin.OwnerResolve`): `contrib/identity` finds or makes the verified user of an email address.
- `Z0_OWNER` on an app that wires no decision tables is refused at start (exit 2).
- Until an owner is declared nobody may change a table.
- Nothing else writes the owners: the force commands (`policy force-activate`, `settings force`) are gone.

**What the first tables of core let the owners do**, by a row on `$actor.owner`, and nothing else: they manage the two decision resources, the seven of the flows and the two approval resources.
Of the flows ([flow.md](flow.md)) they author and activate, start a run by hand and read what the engine writes.
One yes is asked: the row `a-person-confirms` on `activate` of `decision` and of `flow` ([below](#a-person-confirms-what-an-ai-puts-in-force)).
An app's own table lets the owners do more by such a row of its own, as the identity module does for users and invitations, and a hand-over moves it with no edit.

**Tables to begin from**: what the screen saves for one of its five, which `GET /decision_versions/{id}` shows, and the examples of [policy-example.md](policy-example.md).

### Declaring the owners, and a hand-over

A set of owners is the ids trimmed, sorted and without duplicates. The start declares a set once: a redeploy of the same set writes nothing.

**A set never declared before is a hand-over.**

- **Core's tables** are put in force again from code for the new owners: the two decision resources, the seven of the flows, the two approval resources and, in an app with a handler, `outbox_message`.
  Where another table is in force, [`check` and the start](operating.md#what-no-person-wrote) name what the hand-over will replace.
- So what the old owners wrote of them through the API ends with their set. Their versions stay as versions; none is in force unless it is the one the new tables activate.
- **Every other table** stays as it is.

**A set that was declared before** leaves the owners as they are. When it is not the last one declared, because an old release runs beside a new one, the start says so on stderr.

**When the declaration is written.** It is the first step of a start, committed before anything else of the start runs.
Even a later error of `Plugin.Start` leaves that declaration in place. At a first install an unmet need of a handler of z0 itself
refuses the declaration and leaves nothing, at the start and at `init --owner` alike.

**A new owner whose address is new.** The creation of that user is judged by the table of `user` that the identity module brings.
The old owners cannot change what that lookup may do by changing the live table.

**What a hand-over is for.** It names a new owner when the old one cannot get in. A departing owner who still has access and acts against the new one is handled by the organisation, since co-owners in the app are peers.

### First flows and later versions

A module of z0 may bring a flow that calls its own resources alone. The start makes the flow before its tables, so a table can name it.
Only a module new to this installation can put a flow in force at the start, and only if the same start puts every table it calls in force.

For an installed module, a new or changed flow and a replacement for one an owner deleted wait as drafts.
The start says "NOT in force" until an owner activates the version.
A table works the same way, with two exceptions.

- A [new resource of a module of z0](plugins.md#the-first-tables-of-a-plugin) gets its first table in force.
- Where any version, even a deleted one, records rows added at the start by an older application, the start offers no draft that would take them away.

To find the same table or definition again, the start compares the newest 500 live versions. A deleted version, or one beyond those, may be offered again.

On two logins the start finds a flow by its binding, even after a rename. It creates and binds a replacement in one transaction.
On one login it looks up a flow by name. After a rename it can make another under the old name with a draft alone.
If another flow already has that name, it can receive the draft instead. A table that uses a name likewise takes the id of the live flow with that name.
Read the table and check which flow it names before activation.

### Changing a table

| Resource | What it is |
|---|---|
| `decision` | one decision table; with `resource` (unique, fixed) it is the permission table of that resource |
| `decision_version` | the table, immutable: a version is created, read and deleted, never changed, and has no status. It is in force when `decision.active_version_id` names it |

The two approval resources, `approval_request` and `approval`, are core's too (see "Approvals" below).

A table is written and changed through the API like any record:

1. Create a version: `POST /decision_versions` with `{"decision_id", "table"}` and a `reason`. A version is never edited.
   A resource with no `decision` gets one first: `POST /decisions` with `{"name": "who-may-use-invoices", "resource": "invoice"}`.
2. `POST /decisions/{id}/activate` with `If-Match` (the revision of the decision) and `{"active_version_id": "<version>"}` puts it in force. No `If-Match` is 428, a stale one 412.

- Only `activate` on the decision moves `active_version_id`: a PATCH or PUT of it is 400 `immutable`.
- The version named must be a version of that decision and not the one already in force (422), and a version in force is not deleted (409 `referenced`).
- **`activate` is judged by the table in force before it, never by the candidate**, as an action of `decision`. A rollback is the activation of an older version.
- A permission table is never deleted: the first tables of the two resources have that deny row (`keep-the-permission-tables`).
- One owner is enough: a person who activates in person is asked for nobody's yes.
  An activation that needs another actor is a deny row on `activate` of `decision` that counts the votes of a cited request (see "Approvals" below).

When reading a different version, check `_replacement` on its document. It compares the current table with the saved one.
Check affected handlers and flows, including old versions still running. A `null` list or an `unknown` verdict means the check could not settle the question.

`touched` lists the callers and actions for which a changed row may count. A change to an input counts where the row uses it.
Changing the order or the keys alone changes no answer.

- `who` is `named` (with the id in `actor`), `others` (all other ids), `visitor` or `no_actor` (a module acting by itself). `visitors` says whether the app takes visitors.
- For each `owner` and `kind`, the `actions` listed have the same `before` and `after`. Each is `denied` (never), `allowed` (always) or `unknown` (it may be allowed). Even two `unknown` answers can mean a change, for example a limit lifted from 100 to 200.
  A caller with no id has the kind `unknown` and is no owner. What is denied before and after is left out, and so is what is allowed before and after in every field.
- `fields`, where `before` and `after` are two words: the fields that `after` is true of, when it is not true of all of them. A row that lets everybody read `customer` alone gives `allowed` with `["customer"]`.
  Where they are one word: the fields whose own answer is another one or, beside `allowed`, may be.
- The answer is about one question to the table. A change of state may ask two.
- `touched: null` means the comparison could not be made: a table or a field that you may not see, more than ten named ids, over 1,000 rows in a table, or `{"ref": "$actor.id"}` as the value that `$actor.id`, `$request.kind` or `$request.action` is compared with.
  A `Secret()` field is never compared, for no answer shows it.

Its `scope` is always `visible`. A failed scan gives `flows: null`. A short list gives no assurance about hidden work. A ready-made rule also replaces the whole table.

`GET /catalogue.json?view=rule&resource=invoice` gives what a row may read. The page of the resource and the compact view have its address in `rule`.
Its `names` have one entry for each field of the record and for each name of the actor and the request, as `$actor.id`.
Of a [private table](schema.md#private-resources) of a module they have the second alone, and not `$request.writers`: its rows read no record. An entry has:

- `kind`, whether it can be `empty`, the closed values in `enum` where there are any, and in `cmps` the comparisons it takes.
- `places`, of a field: `bare` (`amount`), `old` (`$old.amount`) and `new` (`$new.amount`). `empty` is said of `bare`. The other two are empty wherever there is no record before or after.
- `also`, by place: the comparisons it takes there beside `cmps`, as `in` of `$old.amount`.
- `refused`, by place: the actions whose rows cannot read it, as a generated field on a write.

The closed values of `$request.action` are the actions a row may name. To read one record use `get`, to read a list use `list`.
The operations of a file are none of them, and a save refuses them: `download_<field>` and `open_<field>` are asked about as a `get`, and `upload_<field>` as a `create` or an `update`.

### A ready-made rule

`GET /catalogue.json?resource=invoice&view=templates` gives the rules that fit the resource and the questions that go with them.
For a resource whose first table comes from a module of z0, `left_out` explains why no ready-made rule fits.

A client can send its choice in the `table` of `POST /decision_versions`, with `template` as its only member.
Each question has a closed answer, taken when the answer is missing. An unknown answer or a rule that does not fit is refused (422).
The version has the whole table and, in `template`, the choice with all answers filled in. Only the table decides, and only after activation.
A version written by hand or saved before this field existed has no such choice. Template names and questions may change in a minor release with release notes.

### Trying a table: evaluate

`POST /decisions/{id}/evaluate` computes a table and writes nothing. It needs a token. Who may ask is a row of the table of `decision` on the action `evaluate`; a token whose scopes are checked needs `decisions:evaluate`.
Bob, who is no owner, approves an invoice of 150, by a rule that is not saved yet:

```json
{"table": {"hit": "PRIORITY", "outputs": [{"name": "effect", "values": ["deny", "allow"]}],
           "rows": [{"key": "small", "when": {"all": [{"field": "$actor.owner", "eq": false}, {"field": "amount", "lte": 200}]}, "then": {"effect": "allow"}}]},
 "action": "approve", "record_id": "<id>",
 "facts": {"$actor.id": "<the id of Bob>", "$actor.owner": false}}
```

| Part | Members |
|---|---|
| The table | none for the one in force, `version_id` for a saved version, or `table` for one that is not saved |
| The record, as it is before the request | `record_id` for a stored one, or `record` for one that you make up; a `create` has neither |
| The request | `action` (every operation but `list`, and the actions of the resource), `new` (its body), `facts` (who makes it); of a value table `inputs` and `facts` |

**The answer** is what the rows say of the real request, judged by the code that judges it. So `download_<field>` and `open_<field>` are judged as a `get`, and are a `deny` too where that get leaves the file out of `fields` or you are shown that the record has none.
Where you are not shown the file, nothing tells you that there is none: the answer may be `allow` and the real one 404.
An `upload_<field>` is judged as a `create` or an `update` of a record that is not known yet, so any record will do, or one that you make up:

| Member | |
|---|---|
| `effect` | `allow` or `deny` |
| `row`, `row_title` | the key of the row that decided, or `default`, and its title |
| `version_id` | absent for a `table` |
| `near` | of a refusal that no deny row made, the allow row nearest and which of its conditions are not met, as [the 403 has it](#which-condition-to-repair-near), but judged on every condition |
| `approvable` | `true` where the request passes once others have approved it ([approvals](#approvals)); absent where it does not, and where the votes are compared with a field that you may not see |
| `state` | the record is in a state that the action does not start from: `{"field", "value", "from"}` |
| `hook_set` | the fields that the rows read and that the application fills in by itself at a write ([`HookSet()`](schema.md#a-field-that-the-hook-sets)): the trial does not know what it would put there |
| `fields` | the fields of the record that a get by the same subject shows |

A value table answers `outputs` in the place of `effect` and what follows it. A table that cannot be computed is 422 `undetermined`: the real request would be refused, unless the application itself fills in what is missing.
It has `approvable` and `hook_set` where they hold, and no `state`.

The 403 names in `near` only the conditions that its reader may be told of. The trial reads nothing else than you could, so it judges each of them, and may name another row or more conditions than the 403 of the same request.

A row that counts votes asks first whether `$request.approval_request` is cited, as [the examples](#approvals) do. With none cited the trial has no number of them, where the real request counts 0 as long as no vote is stored at all.
So without that test `{"field": "$input.votes", "lt": 1}` may hold for the request and not in the trial.

`allow` says that the rows let the request through, and no more. A Hook, a value that is taken, the scopes of a token or an action that a module keeps for itself may refuse it still, and the record may be another by then.

- **`new` is the body that the request sends,** and is checked as that is. A create, an `update`, a `patch` and an action with an input take one, `{}` too; without it the answer is 400. An `update` empties what it leaves out, but a Secret; a `patch` keeps it.
  No row reads a Secret or a file, so a trial does without one that the request needs. Send none.
- **A record that you make up** has each field that the table reads or the request sets, `null` where it is empty. A decimal is a number or a text: 80 or `"80.00"`. It is not among the records that a rule counts.
- **`facts` are who asks**, in place of you: `$actor.id` (`null` for nobody), `$actor.owner`, `$actor.via`,
  `$request.kind`, `$request.token`, `$request.scopes`, `$request.amr`, `$request.auth_age` (seconds), `$request.anonymous`, `$request.handler`, `$request.approval_request` and `$request.writers`.

  Without `facts` it is you. Nobody is a visitor, whom only a row marked `anonymous` lets in; with a `$request.handler` it is that module as itself.
  In an app with no sign-in nobody is no visitor: say `"$request.anonymous": false`.
- **All that the table reads is said, and nothing else.** A 400 `invalid_body` lists in `errors` each thing that is missing (`required`), and each fact that nothing reads for this action (`not_read`).
  Each stands at its place in the body: `/facts/$actor.owner`, `/record/amount`. So no answer is of Bob with the rights of whoever tries it.

- **The eyes are yours.** What the table reads of a stored record has to be a field that your own get shows you on every record, by the rules in force and with your token, and what it counts a list that you could make.

  Else nothing is computed: 422 `not_shown`, whose `field` is the condition in the table (`/rows/0/when/all/2`) or the member of the body, and whose `version_id` is the version that has it. It is said before any record is read. Try it on a record that you make up.
  For a list that you may not see whole the code is `list_not_shown`: no record helps, and nobody can tell you what the table says.
- **Somebody else is tried on a stored record** by whoever may get their own record: a user, a key, a flow. One who is hidden and one who is not there are the same 404. Somebody who signs in elsewhere and has no record here is tried on a record that you make up.
- **A `restore` or an `erase`** finds a deleted record. On one that is live the trial is a 404, though a real `restore` of it answers 200 and changes nothing.
- **Whoever may not read a rule may not try it.** A `version_id` whose `table` your read does not show ([the fields a read shows](#the-fields-a-read-shows)) is a 403, and one you may not get at all a 404. A `table` is for whoever may save a version of this rule, and its faults are those of the save, under `/table`.
  The version in force that you may not read answers you about your own request on a stored record, as the request itself does, with no `near`.
  Where it would read what you may not see, or who wrote the record, that answer is `undetermined`, and does not say why.
- The control `evaluate` of a decision has the bodies in its `description`, and a refusal says the one that fits.

**A value table in force is a function of the application.** For whoever may ask it, it is computed on all the records that it counts, whether or not they may see them. **Grant `evaluate` only to who may learn its outputs.** A version, a `table`, and one with `facts` read no more than you could.

### A value table

It has no `resource`. Its members are `hit` (`FIRST` or `PRIORITY`), `outputs`, `inputs`, rows and an optional `default`, of literals.

- **An output** is `{"name", "type"}` of `int`, `decimal`, `string` or `bool`, or `{"name", "values"}`, a closed list a `PRIORITY` table ranks.
- **An input** is computed (`{"name", "value"}`) or given by the caller of `evaluate` (`{"name", "type"}`).
  Its types are `int`, `decimal`, `string`, `bool`, `time` as RFC 3339 (compared at the microsecond it is stored at), `date` as `2006-01-02`, and `id`, the text of a UUID, which takes `eq` and `in` only.
  A value of another form is 400 `inputs/<name>: a time is required`.
- **A row's `then`** gives each output a literal of its type or, for an output with no `values`, a term of the table's inputs, as a DMN output entry is:
  `{"+": [{"*": [{"-": [{"ref": "$input.gross"}, 10000]}, 0.2]}, 1500]}`.

**A term or a literal.** An object is a term of the [value grammar](#conditions-as-data), and a literal is never an object, so a `then` cannot be misread.
A flow step writes an object as itself `{"literal": ...}`, and a `json` field of a step takes that form alone, no term and no reference ([flow.md](flow.md#the-definition)).

- A term reads `$input.<name>` alone, and its kind fits the output's type (`wrong_type`: an `int` takes a whole term, with no division and no fraction).
- The winner's terms are computed once it is chosen. One that cannot be computed, or computes NULL, makes the table 422 `undetermined` with that row's key, never the default and never a later row.
- The reads of each row's output terms count with its `when` in the 16 reads a save allows, every row's.
  A table that needs more takes what it reads as an input the caller gives, computed by a flow step before it.

### Rows the code asks for

What some rows must say, because the code asks them:

- **The trial row.** An allow row for a request with NO actor (`$actor.present` false) that is no visitor (`$request.anonymous` false)
  is the open door of a trial on one machine. An app with no login whose rows admit such a request listens only on
  loopback; elsewhere it refuses to start unless `Z0_ALLOW_NO_SIGN_IN=1` says so (the start check of [auth.md](auth.md) asks the rows).
- **Confirm by a person.** A row that wants a person who acts for themselves tests the kind (`person`) and the documented direct row ([below](#the-direct-row)): an empty chain and a token kind that a person's own login makes.
  So a person acting through an agent, an agent, a service and a request with no actor are each refused. A kind row is not a proof of sign-in (see [what a table sees of the request](#what-a-table-sees-of-the-request)).
  Only a verifier sets the token kind. A principal that code builds and passes to `z0.As` or `z0.AsHandlerFor` has its `token_kind`, `auth_time` and `amr` dropped,
  so a write made that way never passes the direct row and has no `$request.amr` or `$request.auth_age`.
- **The hide row** (an example the app writes, `examples/settings-approval`; no start check asks for it). It is for an app that holds the settings resource and wants a Redacted value read and written by few.
  - Add, on `setting`, a deny row for every action on a record whose `redacted` is true, its condition sparing the actors who may reveal it (a deny row wins over every allow row).
  - No scope shows a Redacted value: the scopes of the module are the Catalogue's.
  - The column `redacted` is never written by a client. Core stamps it on every row at each start from the declarations of that release, and the module at each write; true for a key that is Redacted or not declared.
- **The keys of `contrib/identity`.** A key is core's create of `api_keys` (`POST /api_keys`), judged by the rows of `api_key` with the caller's own credentials, so the rows see the caller's kind, token and agent chain. Whatever the rows say:
  - a key never makes a key, and a caller reached through an agent never mints;
  - a caller that is not a person mints only a key of its own kind (the Hook of `APIKey` refuses it);
  - a key stays within its minter's token (a trigger), and no row changes the members of a key the verifier reads (a Hook refuses it).

  The key limit is the deny row `key-limit`. The fresh login of a mint is the module's; a row `login-required` on `$request.auth_age` may only tighten it.
- **The OAuth clients.** `trusted`, `pkce_required` false and the `person` ceiling of an `oauth_client` are judged by the rows: the `register` row states the safe values in its conditions, and an admin's row lists the `fields` a patch may change.
  - The secrets of a client are the module's alone (the Hook's field code `module_only`).
  - The [identity module](identity.md#clients) can make the client of the application’s own pages once. It gives no client to an AI.
- **The consent** is a create of `oauth_grants`, judged for the user of the browser session, with the kind of that session lowered to the client's ceiling, a trusted client's too.
  What a token of the grant may be is the lower of the client's ceiling and the session's kind, taken by the provider at every issue, so a row cannot widen it.

### Who writes a rule

On a protected database a rule about rules, flows, their versions, scheduled tasks or their approvals names people directly.
It can list only those definitions and requests and votes about them. Business records, runs, steps, waits and scans are writable by business SQL.
A save names the offending list.

A rule or a flow is written by a request from outside, of a person or of an agent they let in, and by the start of z0 itself. The rows say who among them; the code of the application is refused before any row is asked:

- `z0.Do` as anybody and at any time: an owner, a handler, in a route, a `Start`, a `Prune` or a timer, also with the context of a request;
- the `api` of a handler, and a step of a flow (the save of such a flow is a 422 `module_resource`);
- a Hook that asks its `Writer` for one below another record, whoever writes that record: the whole request is refused.

It holds for `decision`, `decision_version`, `flow` and `flow_version`, for a request of approval about one, its cancel and its delete, and for a vote on such a request. The approval of any other write is code's to ask for and to give, as the rows say.
The answer is 403 `forbidden`, whose text says that only a request writes rules and flows, and nothing of the transaction is written. In a `/batch` and over `/mcp` each write is the caller's own.

- What z0 derives from such a write goes with it: the scan row of a version that is deleted, the task of a schedule that ends.
- The hourly pass of [retention](schema.md#erasing-by-age) leaves these records where they are.
- A decision is computed by code and by a flow as ever (`evaluate`), and `z0.Allowed` says what a request of that person would meet.

What this does not stop is in the [threat model](threat-model.md).

### A person confirms what an AI puts in force

The first tables of `decision` and `flow` have one more deny row, `a-person-confirms`. An `activate` by whoever is no person is refused unless the request it cites (["Approvals"](#approvals)) has a yes of a person. No person is:

- an agent: whoever comes through `/mcp` with a person's login is one, and so is `Z0_ACTOR` of `<app> mcp`;
- a key, or a service;
- a token that acts through an agent or a client (`$actor.via`);
- a handler as itself.

An AI with draft scopes stops after saving. An agent also allowed to ask for approval and activate may cite the approved request for `activate_decision` or `activate_flow`.
The person may be the owner whose AI it is: the row counts the approving votes of persons and does not ask `by_author`. A person's own `activate` needs no yes.
A flow and a handler write no rule at all ("Who writes a rule"). The row as it stands is in `internal/decision/seeds/decisions.json`:

```json
{"name": "confirmations", "value": {"count": {"resource": "approval", "where": {"all": [
  {"field": "approval_request_id", "eq": {"ref": "$request.approval_request"}}, {"field": "verdict", "eq": "approve"},
  {"field": "created_kind", "ne": null}, {"field": "created_kind", "eq": "person"}, {"field": "created_via", "eq": null}]}}}}
{"key": "a-person-confirms", "then": {"effect": "deny"}, "when": {"all": [{"field": "$request.action", "in": ["activate"]},
  {"any": [{"field": "$request.kind", "in": ["agent", "service"]}, {"field": "$actor.via", "intersects": {"ref": "$actor.via"}}, {"field": "$actor.present", "eq": false}]},
  {"any": [{"field": "$request.approval_request", "eq": null}, {"field": "$input.confirmations", "lt": 1}]}]}}
```

- **A caller of no kind is not asked for a yes, so an AI that comes with such a token passes for its owner, on `/mcp` too.** Name the kind ([auth.md](auth.md#with-an-openid-connect-provider)), and the row holds from the next request.
  - The kind is `unknown` in an app with no sign-in, with a middleware that calls `z0.WithActor`, and for a token whose verifier leaves `Principal.Kind` empty (`contrib/identity/oidc` without `WithKindClaim`).
  - In an app where every caller is unknown nobody could give the yes, and a row that asked for it would shut the owner out for good. A table cannot see whether that is so.
  - The same holds where only some are. Beside `contrib/identity`, whose logins are persons and vote, two activate alone: a token of an outside provider given to `id.Linked` with no kind claim, and a key made before keys had a kind.
- **An owner who wants an AI to do it alone** puts a version of the table without the row in force.
- **Whoever the table of `approval` lets vote may say the yes.** Core's own lets the owners. An app that opens the votes to more people for approvals of its own should keep these two operations to its owners there.
- **An app that runs already** keeps the tables it has: a start changes none of them, and a hand-over puts the new ones in force. To have the row, an owner saves a version of the tables of `decision` and `flow` with
  the input and the row above, and activates it.
- **Copy the inputs with the rows.** A table of your own made from the rows of core's keeps core's `inputs` too, beside your own: a row that reads an input the table does not have is refused at the save (422).

## What each operation does

- **get, update, patch, delete, restore of an id**: the record is looked up and tested against what the table allows for that operation.
  - A record outside it, one that is not there and, for update, patch and delete, one that is deleted all answer 404 with the same body: nobody learns that an invisible record exists.
  - A visible record whose operation the table denies answers 403.
  - Restoring a live record that is visible says ok and changes nothing.
  - A write to an id reads the record first: an id with no record answers 404 and the table is not asked.
  - A get of a deleted record asks the table twice, first as for a live one, then with `IncludeDeleted` set; a refusal of the second is a 404.
- **a refusal of a record the actor cannot get**: a write to an id that the table refuses answers 404, like an absent id, when a GET of the record would not return it.
  - The table refuses when it denies, when the new record is outside what it allows, or when the merged record is not valid.
  - To know it the table is asked once more for a live record (as a get, without `IncludeDeleted`) and twice more for a deleted one (as a get, then with `IncludeDeleted`).
  - It is a 403 (or the 400 of an invalid patch) only for a record the actor can get.
  - A create has no record to hide and is always 403, or the 422 of its hook, or the 403 `insufficient_scope` of a hook that asks for scopes.
- **list**: what the table allows is ANDed to the filters of the query before the page is cut, so a page is never short of the records
  it should hold. What a list returns, a get returns under the same table. The cursor is bound to the filters including the
  table's: when a table changes, the cursors made before it stop working.
- **create, update, patch**: the new record must satisfy what the table allows, else 403 and nothing is written. A
  user cannot put a record out of their own reach, or into another team's. For an update and a patch the new record is
  tested first, then the old one: a visible record that a patch would move out of reach answers 403, one whose old
  state is outside it answers 404.
- **every id a write names** (check A): a `Ref` must name a record the actor can *get*, under the table of the target's own
  resource. One they cannot get, a closed resource or an absent one all answer 400 `unknown_reference`, as if absent, when the write
  names it; an edge the record already named, that is live and that the rows hide from the actor, is 403.
- `POST /batch` and the MCP `run` tool call the same code as the resource paths: a delete a table refuses is refused in a batch item
  (403, and the batch is rolled back) and through MCP as it is on `DELETE`.

## The fields a read shows

An allow row of a permission table may list `fields`: what a get of a record it allows shows.

- A record shows the union of the `fields` of the get's allow rows true on it. A row with no `fields` gives every field; `created_by` and `updated_by` are fields a row may name.
- A field shown by none is absent from the answer, never `null`. The id, the version and the other stamps are always shown.
- **The mask is the get's on every read path.** A list shows of each record what a get of it shows. An expanded edge is masked by its target's get, and a hidden edge expands nothing.
  The answer of a write shows what a get of the record shows now, and an idempotent replay is masked by the get's rows at the replay, not by those of the first answer.
- The controls of a hypermedia document are probed on the masked record, so a row whose condition reads a hidden field offers as if the field were empty.

**In the OpenAPI document**, which is made before anyone asks:

| Schema | What it requires |
|---|---|
| of an answer (`<name>`) | no declared field, only `id`, `version`, `created_at` and `updated_at` |
| of the body of a replace (`<name>_replace`) and of a create (`<name>_create`) | what the server needs the body to say: a field that is not Optional, has no Default and is set by no Hook (a Secret is required in a create only) |

### A write that names a hidden field

**A guarded field the mask hides on a record is outside the writes of that caller**, so no answer of a write tells a value it cannot read (Lean `MaskWrite.noninterference_any_order`).

A guarded field is one whose stored value some check of a write reads to decide. z0 derives the set from what each check declares, never from a list:

- a Strict field, and an Enum an action moves (a PATCH that makes an edge is that action);
- an Immutable, HookSet, Generated or File field;
- the field and `Input` of an action `Only` gives a module.

A write (PATCH, PUT, a `/batch` patch or update, MCP, `Tx.Patch`, `Tx.Update`) whose body names one is the 400 `unknown_field` of a member that is no field, whatever the value, before every other check.
A replace that leaves it out keeps its stored value, a required one too and one off its Default, so a GET then a PUT of what it showed is not refused for it.
Only the action's route, `Tx.Action` or its `/batch` operation moves a hidden Strict field or one an action `Sets`.

**Any other field the mask hides is one the caller may write**, as it writes a shown one: a PUT that leaves it out gives it its Default, or none. A Secret and a field z0 makes (a digest, its hint) are kept by a write that leaves them out.

**Which mask.** The one the answer of the write shows: the get's on the stored record, every field when no get row shows it.
An action the request names writes its `Input` as the action's row allows, shown or not. A Hook's Writer, a step and a handler's own write see every field.

**A hidden field is judged by where its value came from**, never by comparing the value with the stored one.

- Check skips a hidden field a PATCH leaves out (its value is the store's). So a stored value that breaks a limit raised since survives a write by a caller who cannot see the field, as a Secret's does.
- A value the body sends is checked whatever is stored.
- The field changes when, and only when, the body names it (or the Hook changes it), for a value sent again as for a new one.
  A row that lists `fields` counts it, a `Ref` asks the token's `<target>:read` (below, "Scopes"), and the depth of a self edge is checked.

**What the masked write does not hide:**

- **A row whose condition reads a field the caller's get hides** (`$old.f`, `$new.f`, or `f` in a write row) answers by that field.
  Every answer tells its principals whether the condition holds, one bit, never the value. A save warns such a row (`reads_hidden`, below).
- **A `z0.Unique`, a CHECK or a probe key** over a hidden field and a field the caller writes answers 409 by the hidden value.
- **An action's `From`** reads its field: the action's route, its `action_refused` and its control tell the invoker the state its mask hides.
- A Secret is a class of its own: a write that names it writes it, one that leaves it out keeps it.
- The ETag is the version, never a hash of the content, so `If-Match` tells nothing hidden.

### A row that lists `fields` for a write

A row that lists `fields` for a patch or an action is asked the fields the write changes and no others, and a changed field it does not list refuses the write.
Not counted are a hook-set field (no body writes one) and, for an action, its own field and its `Input` (the action is judged as the action).

**A caller whose mask hides a field that the list leaves out can never PUT the record, only PATCH it.** A PUT writes every field the caller may write (one it leaves out takes its Default), so it counts that field as changed whatever the value.
A PATCH that leaves it out keeps it. That is the intended answer. A hidden guarded field, a Secret and a field z0 makes are kept by a PUT that leaves them out, so they never block it.

**`writable`.** The `patch` control of a hypermedia document also says which fields the person may change ([hypermedia.md](hypermedia.md#6-controls)).
They are the fields a patch body may name, in the order of the schema, that a true allow row of the patch gives and the get shows. A row that lists no `fields` gives every one.
Not among them are a generated, immutable, hook-set, digest or strict field, nor a hint.

- **It is a hint, never a permission.** The patch is judged again, so a deny row, a row that reads `$new` or a hook can still refuse a listed field, and a field the list leaves out passes when nothing refuses it.
- **Absent** only when nothing limits a field: a true allow row of the patch and one of the get list no `fields`, and the mask hides nothing on the record.
  Beside a mask that hides a field the member is a list, never absent.
- **`[]`** when the probe has no verdict: a row that cannot be judged, a token without the scope, a step-up, a rule that failed. The control stays and offers no field.
  A table that leaves a row undecided on the record keeps the control, with `[]`. A control the probe denies for sure is left out, with no member.
- It comes from the one evaluation of the probe: no extra rule call, and at most one read per distinct limiting-row or mask condition that reads data, per record.

### A hidden field in a list

A hidden field reads as empty wherever a client names it, so neither a filter, a sort nor a cursor tests its value.

- **A filter** matches no record that hides the field: `?rank=3` finds none of them, nor does a search, `?name_contains=a` on a `Search()` field: an empty page.
  A filter an empty field passes matches every record that hides it, whatever its value: `?rank_ne=3`, `?note_null=true` (`?note_null=false` matches none of them).
- **A sort** places such a record as NULL: last ascending, first descending, records of one value by id, on both stores.
- **A cursor** made on such a record holds `null`, never the value.
- **A page's byte bound** weighs each record as masked, so how many records a page holds does not depend on a hidden value either.

**The filters on a hidden field are byte-safe, not timing-safe.** The time of an answer may grow with the hidden records whose value holds the text, and whether a list ends in time or in the 503 `timeout` may too.

The mask is the same condition in the statement of the list and in the answer, so pages over hidden values return every record once.
On PostgreSQL the list selects a hidden value as NULL, so it never leaves the database. A mask condition not expressible in SQL hides its field on every record (fail closed: no value is read to be judged after).

**A row's condition may read a field that the row does not show.** A row `rank eq 3` that shows only `title` lists exactly the records of rank 3, so the list tells the rank it hides.
The mask hides values from the answer and from the client's filters, not what the rows' own conditions select (no Lean law covers this case).
So a field that must not be learned at all is read by no condition of a row that may show the record.
may show the record.

## What a table sees of a write

A resource may declare a `Hook()` ([schema.md](schema.md#hooks)). It runs after the new record is built and before the table, so the table sees the record the hook left: a hook that fills the owner from the actor is judged as filled.

| The hook returns | Where the actor can get the record | Where not |
|---|---|---|
| an error | 422 `hook_refused` and its text | the 404 of any refusal (the text is not sent) |
| `z0.InsufficientScope` (wrapped or not) | 403 `insufficient_scope`, the `scope` member and the challenge; on a create too | 404 |

- A scope the challenge cannot carry is the 403 `forbidden`, logged.
- The hook is not asked about an absent id. On a delete and a restore it is asked too, to refuse only.
- A resource that is closed still runs its hook on a create, and the answer to a create its hook refuses is a 422, not the 403 of the closed resource.
- A record that fails its fields after the hook is the 400 `invalid_record` of any record that fails them (a 404 where the actor cannot get it).

A row reads the record as `$old.f` (as it is stored, read raw) and `$new.f` (what the write would leave):

| operation | `$old` | `$new` |
| --- | --- | --- |
| get, list | none | none |
| create | none | the new record, as the hook left it |
| update, patch | the live record | the new record: system fields stamped, a patch merged and checked, and left by the hook |
| delete | the live record | none |
| restore | the record, deleted or not | none |

A field of an absent record is NULL. The table is asked once for a write, after the record is found and the new one built. The values are
in the form a client sees: an `Int` is a number, a `Time` and a `Date` are strings, a `Ref` is the id as a string; `created_by` and
`updated_by` are there as for any record. A row that says what a locked record is:

```json
{"key": "locked-stays", "when": {"all": [{"field": "$request.action", "in": ["update", "patch", "delete"]}, {"field": "$old.locked", "eq": true}]}, "then": {"effect": "deny"}}
```

A table that reads another record in a write conflicts with a concurrent write of that record (the transaction runs again): that is the
invariant holding.

**A `Generated` field** ([schema.md](schema.md#generated)) has its value from the database after the table judges a write, so the record a write is judged on holds the old value (or none, on a create).
A row that may judge a write and reads such a field is refused at save, code `kind` at `/rows/<j>/when`.

- A row may judge a write for any action but get, list, a read, delete, erase and restore: `$request.action` decides.
- It reads the field bare, as `$record.f` or `$new.f` (a value, or the field of an atom, in the `where` of a read too), or by an input that reads one of them, directly or through another input.
- `$old.f` reads the stored value and is saved, and so is a get or list row.
- A table in force that a deploy makes such (a field turned `Generated`) closes its resource at start, as a field the release dropped does (Lean `Seams.judge_sees_stored`).

### A write that a Hook asks for

A Hook that writes other records through `z0.WriterFrom(ctx)` ([schema.md](schema.md#hooks)) makes each write be judged as a write of its own, by the table of its resource, for the actor of the write that asked for it.
A person who may submit an invoice and may not write the ledger gets the 403 of the line, and the submit writes nothing.

- **No row can tell that a write was asked for by another** (`z0.Request.Outer` is not an atom). The action of the inner write is its operation unless it is itself an action.
- **Under a handler's write** (its `api`, or `z0.Do` with `z0.AsHandler`) the inner write keeps the handler's name.
  So a row that names `$request.handler` admits what the Hooks of the resources it writes write too (the `check` warning `handler_alone`), and a write of another party is refused by its own row.
- **The delete of an OAuth client** of `contrib/identity` is an example: its Hook deletes each grant of the client as an inner write.
  So a person who deletes a client needs a row of the grant's table that lets them delete those grants; with none the delete of the client is refused ([identity.md](identity.md), "A client's delete ends its secret and every live grant of it").

## The action and the request id

`$request.action` is the name of the action (`z0.Act`) when the write is one, else the operation: `get`, `list`, `create`, `update`, `patch`, `delete` or `restore`.
The route `POST /orders/{id}/pay` makes it `pay`, and so does a PATCH that makes the same edge. So a row that gates `pay` cannot be skipped by `PATCH {"status":"paid"}`.

**It is the action the final record makes**, set after the Hook and before the table (an action with a target before one with none), as a PATCH of the same body is.
The no-target route `reopen` whose body ends in `paid`, where `pay` is a declared edge, asks the table, the scope check and the outbox about `pay`, never `reopen`.

- **The name of a route is only a check.** A route with a target needs the record to be in its `From`, a no-target route that the write changes the field.
  A Hook that turns the route's value into another leaves the route judged by that `From` alone, and the action is the one the Hook's record makes.
- **A write that is an action and edits another field** asks the table twice, as the action and then as a patch, and both must allow.
- **The version is judged after the table** on every write, an action route too: a stale `If-Match` on a record whose table denies the action is a 403, not a 412.
- **The control of an action** in a document is asked with the same action, `$new` equal to `$old` with the field set to where the action goes and the input fields left out.
  An absent input is unknown: allow when some value would pass. Only a denial, or a record the table leaves out, hides the control.

**The names an action may not take.** An action and an operation share one namespace by design: a row names the act by one string, so a grant for an action called `list` would be the grant of the list.
Reserved are every operation (`get list create update patch delete restore`) and `read`, `search`, `batch`, `mcp` and `healthz`. The list is built from the action constants, and a test fails when one is added and not reserved.

**`Request.ID`** is the id of the request (a UUID version 4), the same for every item of a `/batch`, in `Event.RequestID` and the `X-Request-Id` header of the answer: one id from the request to the approval and the outbox event.

## The visitor

A request with no `Authorization` header is a **visitor** when the app gives `z0.WithAnonymous()` (it needs `WithAuth`; [auth.md](auth.md) "Anonymous reads").
Such a request has `$request.anonymous` true, no actor and no `Principal`; any other request has it false, and an empty actor alone is not a visitor (the
stdio `mcp` command and an app with no middleware have it too).

**A visitor reads only through an allow row marked `"anonymous": true`**, so the opt-in is visible in the data. A row that is not marked, even one with no condition or one that reads `$request.anonymous`, admits a signed-in caller and never a visitor.

- The mark is a boolean member of an allow row of a permission table only: a deny row and a value-table row refuse it. The two decision resources have no marked row.
- A deny row still fires for a visitor.
- A table that does not admit the visitor answers 401 with the challenge, never 403.
- A visitor's write has no route (401). A module may ask one through `z0.Allowed` with the zero `Principal` (identity's dynamic registration does), and only a marked row admits it. z0 ships no such row for a write.

A row for the published posts of the posts table ([policy.md](policy.md#a-permission-table)):

```json
{"key": "visitor-published", "anonymous": true, "when": {"all": [{"field": "$request.anonymous", "eq": true}, {"field": "$request.action", "in": ["get", "list"]}, {"field": "status", "eq": "published"}]}, "then": {"effect": "allow"}}
```

A record outside it is a 404 for a get, as for any actor, and the list leaves it out. `examples/policy/blog_test.go` runs it (a visitor lists the published post only
and gets 404 for a draft, a visitor's write is 401, a bad token is 401, an author lists their own drafts too).

## Scopes

z0 derives the scope names from the schema, so they are typed once: one for each operation of the catalogue of a resource.

| Scope | The operation |
|---|---|
| `<plural>:read` | a get |
| `:list`, `:create`, `:patch`, `:delete`, `:restore` | the operation of that name |
| `:update` | a PUT |
| `:<name>` | every declared action (`orders:pay`), every read row core declares that is no list or get (`decisions:evaluate`), and a Digest's `activate` and `regenerate` |
| `:upload_<field>`, `:download_<field>`, `:open_<field>` | a File field's |
| `routes:<ID>` | a plugin's route behind the token that overrides no action, by its operationId |

- **`z0.Scopes(schema.All)` lists them**, and so does the OpenAPI description of the bearer scheme. A module that mints tokens takes its allowed scopes from that list instead of a second typed one.
- The one source is the Scope column of `z0.Operations`.
- **A plugin's route** has no Scope field. It is a row of `z0.Operations(schemas, plugin)` (`route: true`, no resource; the catalogue leaves it out), and `z0.Scopes(schemas, plugin)` lists its scope. The OpenAPI description of the route and of the bearer scheme name it.
  A route has no permission table behind it, **so its scope is its only gate**: a token without it, checked or not, is refused before the handler (403 `insufficient_scope`).
  A token that holds it is checked as one that holds any name of the catalogue.

### When a token's scopes are checked

**Automatically when the token carries a name the catalogue knows**: the names the schemas derive and the ones they declare (`Scopes() []string`). A request with no `Principal` is not checked.

- **A token that holds none** is judged by the table alone, or by a row that reads `$request.scopes`, so the check never refuses what the IdP's own names would.
  `openid profile email offline_access` are protocol scopes, outside the catalogue; so is a token of an IdP whose names are its own, or one with no scope.
- **The verifier may ask for the check whatever the token holds**, by `Principal.CheckScopes` on the `Principal` it returns: `return z0.Principal{Actor: sub, Scopes: scopes, Audience: aud, CheckScopes: true}, nil`.
  A token so marked that holds no name of the catalogue is refused.
  `contrib/identity/oidc` sets it on every outside token but one issued to the app's login client (`oidc.WithLoginClient`), and the identity module for every key.
- **A scope never grants what the table denies.** The check runs after the table, and only when it allowed: a denial is a `403 forbidden` and its control stays hidden, so the probe never offers an action to a token whose user the table refuses.
- **A token that lacks the scope** is refused with `403 insufficient_scope` naming those it lacks. A record the actor cannot get is a 404. The control stays in the document so a client can step up.
- A scope the schema does not derive (`openid`) counts for nothing. A row may also read the scopes of the token (`$request.scopes has`), checked or not.

### Which scope a request needs

**The scope of what it is, by its exact name `<plural>:<op>`: no scope implies another.** A key with only `notes:read` has its delete refused, `403 insufficient_scope`. A token that pays and reads an order holds `orders:pay` and `orders:read`.
A create answers 201 with its record, and reading it again needs `<plural>:read`. No scope reads a Secret, which is in no answer.

- **An action** needs its name, by the route or by a write that makes the edge. An action and another edit need the action's scope and `update` (a PUT) or `patch` (a PATCH).
  The reads an action's own route makes of the records its record already names are covered by its scope.
- **The read a write makes to find its record** is covered by its own scope, so a token holding the scope of the write and not `<plural>:read` still writes.
- **One challenge names every scope.** A refusal names, once each, every built-in scope the token lacks, so one step-up is enough.
  The scopes a `Hook` asks for with `z0.InsufficientScope` come in a challenge of their own, because the hook runs before the table.
  If that is more than 32, it is a plain `403 forbidden`: a challenge is never cut short.

**One action, one scope for the edges.** What a `Ref` of a write asks ([schema.md](schema.md), "Edges"):

| The `Ref` | What is asked |
|---|---|
| the client's body names it and the write changes it: a create, a PUT or a PATCH body, an action's Input, a `/batch` item, an MCP `run` | the token for `<target plural>:read`, and the rows of the target |
| a `Ref` a Hook fills, one the body sends again unchanged, and a Hook's own write | the rows of the target alone |
| any, at a create and a restore | the rows |
| one an update or a patch of a live record keeps, left out of the body and unchanged | nothing |
| one the caller's get hides, which the body names, sent again too | the token for `<target plural>:read` as well, so the answer does not say whether the guess was the stored target |

The set of names is the body's, taken before the Hook runs, so no Hook adds to it.

**What a refused write tells.** One refused on a record the rows hide from the actor answers the 404 of an absent id. A token that passes the scope check for every ask of the write is told what the rows say.
Any other reads under `<plural>:read`: it is told which scope it lacks (403) only when it holds `:read` and the rows let it get the record.
A token with no scope of the resource gets the 404 of an absent id whatever the state of the record.

## Conditions as data

A condition is a tree written as JSON: the `when` of every row is one. So a flow, a grant or a table can hold it as data, check it before it is published, and bind it to the values of one run.

Its operators, its inputs and how it is judged are Promised, the table that holds it too, and the codes of its faults where a flow holds it ([stability.md](stability.md)).

No Go name of z0 reads or judges one: z0 checks it when the table or the flow that holds it is saved, and binds it at every judgement.
There is one evaluator: a bound condition is a filter of constants, which the Go check of a write and the SQL compiler of a list and a get judge alike.

### The grammar

One node is one object.

| Node | Form |
|---|---|
| an atom: the field and exactly one operator | `{"field": "amount", "gt": 500}` |
| a group, never empty | `{"all": [...]}`, `{"any": [...]}` |
| a negation of one node | `{"not": node}` |

**The operators** are `eq`, `ne`, `in`, `not_in` (a list of 1 to 200 values), `gt`, `gte`, `lt`, `lte`, `has`, `lacks` and, between sets, `intersects`, `subset`, `superset` (["Sets"](#sets)).

- `"eq": null` asks that the field is empty and `"ne": null` that it holds a value.
- `has` and `lacks` read a set, whose kind is `[]` and the kind of its members (`[]string`). Only a slot holds one, no record field; a text field that holds a chain of ids is read as one by the set operators (["Sets"](#sets)).

**The field** is one of:

- a field of the record;
- `$old.f` or `$new.f`, the record before and after a write, NULL when absent;
- `$request.f` or `$actor.f`, a value of the environment;
- `$input.x`, a named input (below);
- inside the `where` of an aggregate, a field of the related record.

**A value** is one of:

- a JSON literal;
- `{"ref": "$trigger.amount"}`, a whole value of a slot (`$trigger.f`, `$actor.f`, `$input.f`, `$request.f`, `$steps.<name>.f`): no deeper path;
- `{"now": "-72h"}`, the instant of the run plus a fixed duration of hours, minutes and seconds. A day, a month or a year is refused, because they are not a fixed length;
- arithmetic, `{"+": [a, b]}` with `-`, `*` and `/`: two operands, each a value;
- a function (below).

**How values compute:**

- Numbers are exact: a decimal is read as a decimal, never a float (`1.0` and `1.00` are one value). A division is cut at 12 decimal places.
- An instant is compared as an instant in any zone, a string as its bytes in Unicode NFC.
- `x / 0` cannot be computed and `x / null` is NULL. A comparison with a value that cannot be computed is NULL (never TRUE, even for `eq null`).
- **One ceiling.** Every arithmetic result and numeric aggregate must fit 1,003 characters in plain decimal form, including the sign and point. Trailing fractional zeroes do not count. The list, get and write all check intermediate results.
  A product beyond the ceiling fails even if a later division would bring it back in range. Testing a failed expression for NULL gives UNKNOWN.
  A generated column or check cannot use a subquery to reuse operands. The compiler refuses a `round`, `min`, `max` or `split_part` that expands past 1 MiB of SQL in such a definition.

**Upgrading an existing schema.** Run `migrate check` before changing servers. For wide expressions in `GeneratedAs` or a `Check`, use `migrate diff` to regenerate the SQL and inspect both the column and the constraint.
PostgreSQL rewrites a stored column when its expression changes and checks existing rows when replacing a constraint. Allow time for the table locks. Review data first on a copy, including values that now fail in the middle of a calculation.

A failed generation produces NULL. A SQL CHECK accepts UNKNOWN, so use a required column where NULL would be unsafe. Apply the migration before enabling traffic and run `migrate check` again. To roll back, restore the matching expressions and verify stored values before switching back.

### Functions

A value may be `{"name": [arguments]}`, one list with as many values as the function takes. An argument is any value, and a function may be the argument of another.

- A `null` in gives NULL out, but an argument outside the function's domain cannot be computed, even beside a NULL.
- A text holding U+0000 or invalid UTF-8 cannot be computed on (PostgreSQL holds neither).
- A text argument is a `String`, a number argument an Int or a Decimal.

| function | value |
|---|---|
| `round: [x, S]` | `x` to `S` places, a tie going to the even neighbour (2.345 to 2 places is 2.34, 2.355 is 2.36, -2.5 to 0 is -2). `S` is a literal whole number from 0 to 12, else `wrong_type` at save |
| `trim: [x]` | `x` without the spaces (U+0020 only) at both ends |
| `length: [x]` | the code points of `x` |
| `abs: [x]`, `min: [a, b]`, `max: [a, b]` | numbers (`min` and `max` of an object are the aggregates) |
| `concat: [a, b]` | the two texts; one computed when the condition is bound (both known) and longer than 4,000 characters is refused (`too_large`) |
| `split_part: [x, d, n]` | the `n`-th piece of `x` split on `d`, `""` past the end; `d` is not empty and `n` a whole number from 1 to 2^31-1, else it cannot be computed |
| `fold: [x]` | `x` through the app's `WithSearchFold` (accents and case by default: `fold("Nguyễn")` is `nguyen`). There is no `upper` or `lower` |
| `date: [t, zone]` | the calendar date of the instant `t` in the IANA zone `zone`; an unknown zone, `""` and `"Local"` cannot be computed |

A function that takes a text takes an `Email` too (its stored, lower-case text, so PostgreSQL and Go compute the same answer) and gives a `String`; an `Email` compared with a `String` stays `kind_mismatch`.

**Over a field of the record** stand the eight above `fold`: `round`, `trim`, `length`, `abs`, `concat`, `min`, `max` and `split_part`. PostgreSQL computes them with the answers of Go.

**`fold` and `date` have no SQL twin.** Go computes them when the condition is bound, so their arguments are literals, `ref`s and `now`, never a field of the record (`kind_mismatch` at save).
`date` is for the places a flow judges a condition (`when`, `end`, `criteria`, `until`) and is refused in a permission table (`kind_mismatch`).
The zone database is the one the binary carries (`time/tzdata`), so a zone means the same on every host.

### Inputs and aggregates

The `inputs` of a table are an ordered list of named values, `[{"name": "approvals", "value": ...}]`, and `$input.approvals` reads one. An input reads only the inputs before it.
Saving or activating a version checks each reference. For `input_forward_reference` move the named input earlier.
For `input_cycle` remove the dependency on itself, including any indirect dependency. Reading a version already in force keeps the saved order.
A value is an expression, or one aggregate over another resource:

- `{"count": {"resource": "refund_approvals", "where": cond}}`
- `{"sum" | "min" | "max" | "mean" | "median": {"resource": r, "field": f, "where": cond}}`

An aggregate or a list (below) stands only in the value of an input, never in a row.

**Its `where`.** A plain field is a field of the related resource, and `{"ref": "$record.f"}` a field of the record judged: `{"field": "refund_id", "eq": {"ref": "$record.id"}}`.
`$record.f` is the value of `eq`, `gt`, `gte`, `lt` or `lte` only. Both fields are declared, not Secret and of one kind; an order needs an int, a decimal, a time or a date; a NULL on either side matches nothing.

**A deny row over an aggregate answers whoever asks.** The table is judged before the references of a write are checked, and a 403 names the row.
So a person who may read none of the records learns what they add up to: they ask for 30, then for 40, and see at which the row `not-enough` refuses.

- Put a deny row before it that refuses who may not ask, by who they are and not by the sum. Of the deny rows that fire, the first in the table is the one that is named.
- `spend-your-own` in [Keep a balance right](balances.md#the-rules-for-the-owner) is such a row. Test it with one text for every number.
- A request that no allow row could admit by the request and the actor alone is refused before a sum is asked: then there is nothing to learn.

**A row on an `$input` filters a read.** So whoever it refuses gets no 403: a list is a 200 with nothing in it and a get a 404, also where the input reads no field of the record.
A list is a 403 when the request and the actor alone refuse it.

**It reads the live records of `resource` as the store holds them**, not through the rule of that resource. `where` is judged in three values for each record: FALSE leaves a record out, TRUE takes it,
and a record whose `where` cannot be computed makes the whole aggregate not computable, never "no match".

| Aggregate | Over nothing (no record, or none whose `where` is TRUE) | Over a NULL |
|---|---|---|
| `count` | 0 | it reads no field |
| `sum` | 0 | cannot be computed, never the aggregate of the rest |
| `min`, `max`, `mean`, `median` | cannot be computed | cannot be computed |

- So a deny row `sum gt L` with `L ≥ 0` does not fire over nothing, and an allow row `sum lte L` matches.
- `mean` is the sum over the count and `median` the mean of the two middle values, cut at 12 places.
- Aggregates and lists count together in the bounds of a scope (["The ceiling of the core"](#what-a-policy-does-not-do)).
- An aggregate or list over `outbox_message` is refused at save: its rows are the outbox's, which no SERIALIZABLE transaction reads ([outbox.md](outbox.md)).
- The bind inlines each input. A list and a get run an aggregate as a correlated subquery in the statement of the scope, and a write on the stored and the new record in Go, one read of the transaction for each aggregate.

### Lists

The value of an input may be a list of the records or ids of another resource. It is read in two places only, and anywhere else is refused (`value_not_scalar`):

- on the right of `in` or `not_in`, as `{"field": "folder", "in": {"ref": "$input.ancestors"}}` (not inside a literal list);
- as the `from` of a later `path`.

**`{"values": {"resource": r, "field": f, "where": cond}}`** is the value of `f` in every live record of `r` that `where` takes, empty values left out. `f` is not Secret, a JSON or a file.

**`{"path": {"resource": r, "edge": e, "from": v}}`** is `from` and every ancestor of it along the self edge `e` of `r`. `from` is an id (a value, such as `{"ref": "$record.folder"}`) or a list input of ids.
A soft-deleted record is walked too: deleting a folder does not take away what is above it.

- **With `"down": true`** the path goes the other way: `from` and every descendant of it, the rows that point at one reached (`parent_id = id`), soft-deleted ones too. It is for a self edge only, so `down` with a `key` is refused (`kind_mismatch`).
  `r` is in the downward walk from `x` exactly when `x` is in the upward walk from `r`. The lists differ only where a record's own field is empty:
  `department_id in $input.managed_down` is NULL when `department_id` is NULL (as `NULL in` any list with members), where the upward form counts the grants above it and reads 0 over nothing.
- **With `"key": k`** the resource is a join resource. A step goes from a row's `k` to its `edge`, both pointing to one resource, through live rows only, so deleting (unlinking) a row removes what came through it.
  It walks only a resource that declares the unique pair of its two edges, in either order: `z0.Unique("child", "parent")`, as the many-to-many recipe of [schema](schema.md) does.
  Over two edges to one resource with no unique pair, an event such as `transfers(from, to)`, the save refuses it `kind_mismatch`, the detail naming the `z0.Unique` to declare.

**What an empty or a broken list answers:**

| The list | `in` | `not_in` | `NULL in` | `NULL not_in` |
|---|---|---|---|---|
| empty (an empty `from` is the empty list) | FALSE | TRUE | FALSE | TRUE |
| with members | by the members | by the members | NULL | NULL |
| not computable, because a `from` or a `values` cannot be computed | NULL | NULL | NULL | NULL |

Like an aggregate, a list reads the records as the store holds them, not through their rule, and `where` reads `$record` and the inputs before it, lists included.

**How deep a walk goes.** At most K steps from its start, K the setting `z0.policy.path_depth` (default 64, 1 to 1024, read at the start). A cycle stops, and a cycle within K computes. A chain of exactly K steps is computed.
**When the walk finds an id not seen before K + 1 steps away the whole list is not computable, never the shorter list**, so a deny row refuses and an allow row grants nothing.
A table deeper than K, or a lower K later, fails closed on reads.

**A write that would make a chain too deep is refused `422 chain_too_deep`.** It is a write that sets a self edge: a create, an update, a patch or a named action.

- The steps above the new parent, plus one, plus the height of the subtree it moves must be at most K. Both are read inside the write's SERIALIZABLE transaction:
  two actions that are each within K alone and together pass it are not both kept, and one is retried and refused.
- The detail names the field and no number. The caller may not read the records above the new parent, and K or a depth would measure them; the refusal itself still tells that the sum passes K.
- With a cycle the sum is an upper bound, so a write may be refused whose walk would compute.
- **A join resource (`key`)** that declares the unique pair is checked the same way, so the check covers every walk a table can make.
  A create, a restore or a change of either edge that makes a live link is refused when the steps above its parent, plus one, plus the height below its child pass K. Only live links count, and where walks meet the sum is an upper bound too.

```json
[
  {"name": "mine", "value": {"values": {"resource": "grant", "field": "folder_id", "where": {"all": [{"field": "user", "ne": null}, {"field": "user", "eq": {"ref": "$actor.id"}}]}}}},
  {"name": "up", "value": {"path": {"resource": "folder", "edge": "parent_id", "from": {"ref": "$record.folder_id"}}}}
]
```

The `ne null` matters: without it one live grant with no `user` leaves `mine` not computable for every request ("What makes a `where` uncomputable", below). A field declared required needs none.

**What a walk costs:**

- **A path over a join resource needs an index on its key edge.** z0 declares one for every edge (`z0.To`), so a database that matches `migrate diff` has it, and the start only warns when it is missing.
  Without it every step of the walk scans the whole join table: on 10,000 links, a list of 1,000 records took 3.8 s against 31 ms.
- **A walk goes by rounds and extends each id once**, in the round that first meets it, so a dense graph reads each link once.
  100 nodes linked each to each, 9,900 links, K = 64: 3 ms, against 137 ms when an id was walked again at each depth. A chain 64 deep takes under 1 ms.
- **A self edge** walks up by the primary key, and down by the index z0 makes on the edge's column. It is a full one, since a walk and the depth check of a write read deleted rows too.
  With a live index alone every step scanned the table: 480 ms against 0.65 ms, down 65 steps of 200,000 rows.
- **After a bulk load, run `ANALYZE` on the walked table.** With statistics from before the load PostgreSQL may scan the whole table at every step (a chain of 4,000: 910 ms against 3 ms),
  and under SERIALIZABLE such a scan conflicts with every write of the table.

### What makes a `where` uncomputable

The `where` of an aggregate or of `values` is judged for every live record, in three values (below).
**One record for which it is neither TRUE nor FALSE makes the whole input not computable**, a `count` and a list included; it is never "no match". A rule that reads it then refuses: an allow does not match, a deny fires. The usual causes:

- a field of the related record that is empty, compared with anything but `eq null` or `ne null`;
- a value compared with that is empty or cannot be computed: a field of `$record` that the record judged leaves empty, a division by zero, an input or a list that cannot be computed;
- `in` or `not_in` of a list holding a NULL that matches nothing, or of a list that cannot be computed.

FALSE still decides an `all` and TRUE an `any`. So this leaves out the rows with no team instead of refusing:

```json
{"all": [{"field": "team_id", "ne": null}, {"field": "team_id", "eq": {"ref": "$record.team_id"}}]}
```

It does not help when the record judged has no team. "Is there one" written as a `count` of 1 or more is refused by one such record too, even beside a record that matches.

### What a save refuses and what it warns

A save of a decision version (a create) first resolves the flows a table names (`flow_ref_misplaced`, `unknown_flow`: the sources `$actor.id`, `$actor.via` and the stamps `created_by` and `updated_by`). Then it checks the table against the app and does one of two:

- **it refuses it**: 422 `hook_refused`, whose `detail` names the first fault, with the JSON Pointer of the row or the input it is in, and says how many more there are;
- **it keeps it with its warnings**: `decision_version.warnings`, a list of `{field, code, detail}` (`field` a JSON Pointer, as a fault's). The save writes it (a client's value is replaced), and a GET, a list, the explorer and MCP show it.

**The bounds** are counted for each action, at the worst the table can give it (["The ceiling of the core"](#what-a-policy-does-not-do)): 16 aggregates or lists that name the record judged (a correlated read), or read one that does.

**`unindexed_read`**: a read (an aggregate or `values`) that no index narrows.

- **Narrowed** means that a top-level conjunct of its `where` is `F eq v`, `v` a constant or a `$record` field, and `F` leads an index z0 declares; `in` does not narrow.
  Such an index is on the id, an edge, a `Unique()`, a `Filter()` or `Sort()` field, or the first name of an `Indexes()` entry, `z0.Fields` included.
- **A correlated one is refused** at its input, because it runs once for each record of a list. The detail names the resource and the field and how to declare the index (`z0.Fields(...)` in `Indexes()`).
- **One that reads only the caller and the request is a warning**: it runs once a request.
- **An allow row of a get or a list** that tests `F in` an uncorrelated list, where `F` leads no index, warns at its `when`.
  So does [who wrote it in a list of people](#who-wrote-a-record-beside-a-list-of-people), with an index of `created_by` too, which does not serve it.
- **Where the field leads an index already**, as `id` always does, the detail says that the comparison does not narrow, and declaring an index changes nothing: write the read as below.
- The check asks the function the store narrows the SQL by, so the two agree. A `path` is narrowed by its walk; one with a `key` is refused unless the resource it walks declares the unique pair of its key and edge (above).

A list binds the members of each uncorrelated list its scope tests, so PostgreSQL answers each branch of an `any` of allow rows by its own index.
When the column of each branch leads an index, a list reads index entries in proportion to the actor's matches plus one page, not the table.
z0 claims this work bound; it does not claim to close timing channels (planner statistics, shared buffers).

#### A list by who asks, then the count

"Nobody releases a pay run that has a bill of theirs in it": the lines of the pay run name its bills. Written from the record to who asks, the second input is refused.
It counts bills by `id` with an `in`, so it would read every bill for each pay run of a list:

```json
[{"name": "run_bills", "value": {"values": {"resource": "pay_run_line", "field": "supplier_bill_id", "where": {"field": "pay_run_id", "eq": {"ref": "$record.id"}}}}},
 {"name": "own_bills", "value": {"count": {"resource": "supplier_bill", "where": {"all": [
  {"field": "id", "in": {"ref": "$input.run_bills"}}, {"field": "created_by", "eq": {"ref": "$actor.id"}}]}}}}]
```

Turned round it is saved, and says the same. The list is of who asks and names no record, so it is read once a request. The count goes by a field of the record with `eq`, and the edge `pay_run_id` leads an index:

```json
[{"name": "my_bills", "value": {"values": {"resource": "supplier_bill", "field": "id", "where": {"field": "created_by", "eq": {"ref": "$actor.id"}}}}},
 {"name": "own_bills", "value": {"count": {"resource": "pay_run_line", "where": {"all": [
  {"field": "pay_run_id", "eq": {"ref": "$record.id"}}, {"field": "supplier_bill_id", "in": {"ref": "$input.my_bills"}}]}}}}]
```

The row is the same for both: `{"field": "$input.own_bills", "gte": 1}` in a deny row. The save still warns of the list, which reads every bill once a request, until `z0.Fields("created_by")` is in `Indexes()` of the bill.
With that index the first way is saved too, for its `created_by` narrows then; it reads all the bills of who asks again for each pay run.

These are warnings only:

- **`row_idle`** means removing this allow row leaves access unchanged. The warning gives its `field` in the table, a `detail` and in `by` the keys of the rows that are why: for each caller and action, one that refuses or one that already allows it. With none in `by`, nobody can meet its conditions.
  Two identical rows give one warning. A save gives at most 100 of them, and a dry run of `/batch` gives them too.
  Where the check cannot tell, it stays silent: over ten named ids or 1,000 rows, and where `touched` would be `null` for a reference to `$actor.id`.

- **`null_unguarded`**: a field that can be empty, compared with anything but `eq null` or `ne null`, with nothing beside it that decides the empty case (`F ne null` in an `all` around it, `F eq null` in an `any`).
  - Such a field is an `Optional()` one with no `Default`, or a system column such as `created_via`.
  - It is warned in the `where` of a read (also a `$record.f` that can be empty) and in the `when` of a deny row. An allow row is never warned.
  - A NULL never lifts a deny row (it refuses), so what is lost is access, without notice.
  - **In the `where` of a read a deny row reads, `ne null` is no plain fix**: it leaves the empty records out of the read and may lift the deny. The warning says so.
- **`person_not_direct`**: an allow row on a high-impact action (one with no `$request.action` covers every action) whose `when` names the kind `person` and has no `$request.token` atom. A delegation or a flow run of that person passes it too.
  If only the person's own login may, add [the direct row](#the-direct-row) (`not (via intersects via)` and `$request.token in [session, access, key, oauth]`).
- **`handler_alone`**: an allow row whose `when` names `$request.handler` and has no `$request.action` atom. Every Hook of the resources the handler writes runs with it ("A module's rows" below).
- **`reads_hidden`**: a row that may judge a patch or an update and reads a field (`$old.f`, `$new.f` or `f`) that some get or list row of the same table leaves out of its `fields`, or a get row that reads a field its own `fields` leave out.
  - Such a row tells its principals that field's bit with every answer ("The fields a read shows").
  - Refusing it is no rule of z0: a clerk may edit the customers that are not VIP without seeing the flag, and learns only that bit.
  - It is a scan of the atoms over every caller, so it may warn where the caller who reads the field sees it.
- **`write_after_decided`**, "a write allowed after the deciding state": the record can be written after the state that decided it (paid, cancelled, locked).
  - It is an allow row that may judge a patch, an update or a delete, of a resource whose actions move a field `f` from their `From`, with no atom on `f`, and that holds at a sink of `f`: a state some action leads to and none leads out of.
  - An atom on `f` is `$old.f`, or `f`, which a write is judged by on the record it finds as well as on the one it leaves. `$new.f` is one only when `f` is `Strict`, so only an action moves it and a write leaves it as it is.
  - **The fix**: name the states the row allows in, `{"field": "$old.status", "in": [...]}` (a create has no `$old`: put it beside the create in an `any`), or add the frozen deny row.
  - A state reached before the sink that still decides (approved, then paid) is intent, not in the graph, and is not seen.

`write_after_decided` does not warn:

- a write that deny rows with such an atom on a state field freeze, each sink of that field kept by a deny row that may hold there on that write.
  One frozen row, `{"field": "$old.status", "ne": "new"}` on update and patch, or one row for paid and one for cancelled.
  `{"field": "$old.status", "eq": "new"}` and `"eq": null` hold at no sink and freeze nothing, nor does a field with no sink;
- a write that a deny row refuses at every state (`$request.action eq delete` alone: no record is ever deleted);
- a row one of whose top-level conjuncts (the row's `when`, or a member of its `all`) is `$request.handler`, a module's code; inside an `any` or a `not` it is not;
- the actions: each is guarded by its own `From`.

`person_not_direct` and `handler_alone` are a scan of the row's atoms, not an analysis of its `all` and `any`: a row that names the atom anywhere is not warned.
So any `$request.token` atom, whatever it tests, silences `person_not_direct`: it does not prove the row asks for a login.

### What is refused when the document is read

**A flow** that is refused has every fault, up to 20, in the `errors` of its 422 `hook_refused`: the code, and the JSON Pointer of the member at fault.
**A table** also gives `errors`. A fault in a row's `when` keeps its code and points to the operand at fault, for example `/table/rows/0/when/eq/ref`. The following faults prevent a save.

- a document that is not JSON, or over 256 KiB, and a repeated member name;
- two operators in one node, and an unknown member (`unknown_key`): `neq`, `nin`, `nor` (a `not` takes one condition), and `exists` (the node is gone);
- an empty group or list, and an `in` or `not_in` of over 200 values;
- a list, an object or `null` as a value (but the `null` of an `eq` or a `ne`);
- more than 327 nodes, and a nesting deeper than its place takes: 4 in a flow, 3 in the `where` of an input.
  The `when` of a row takes 2, as `{"all": [a, {"any": [b, c]}]}`, and 1 where the row lists `fields`, for the rows are joined under levels of their own.
  To write one flatter: an `all` in an `all` is one `all`, a `not` over an `all` is an `any` of the opposites, and what needs more is two rows. The refusal says so, and names the row or the input.

There is no function but the four operations, the aggregates and the built-in functions above (an app adds none), and no expression language.
Any other computed value is the output of a step of a flow, a `Generated()` field or a Hook, and the condition compares it.

The canonical form z0 writes (members in a fixed order, no space) parses to the same condition:

```json
{"all":[{"field":"amount","gt":{"ref":"$trigger.amount"}},{"field":"placed","gte":{"now":"-72h"}}]}
```

A bad document and its faults, as the `errors` of a flow name them (there each pointer begins with the place of the condition, `/definition/steps/0/when`):

```json
{"errors":[{"field":"/all/0","code":"two_operators","detail":"a condition has one operator, not 2"},{"field":"/all/1","code":"missing_operator","detail":"a condition has one of eq, ne, lt, lte, gt, gte, in, not_in, has, lacks, intersects, subset, superset, all, any or not"},{"field":"/all/2/gte/now","code":"calendar_unit","detail":"\"-3d\" has a calendar unit: use hours, minutes and seconds (a day is 24h only on some days)"}]}
```

The codes of a document:

- its form: `invalid_json`, `too_large`, `too_deep`, `too_many_nodes`, `too_many_members`, `duplicate_key`, `unknown_key`;
- a node: `two_operators`, `missing_operator`, `missing_field`, `empty_group`, `empty_list`, `list_too_long`;
- a value: `wrong_type`, `value_not_scalar`, `bad_reference`, `bad_duration`, `calendar_unit`, `bad_name`, `forbidden_character`;
- the `until` of a wait of a flow: `now_in_until`, when it reads `now` ([flow.md](flow.md)).

A save meets three of them before the condition is read: a body that is no JSON, or repeats a member name, is 400 `invalid_body`, and a text with a NUL is 400 `invalid_record`.

### The check, at the save

The save says whether the condition can ever be judged. It knows the fields, and the kind of each, of the record the atoms test, of every slot (`$trigger`, `$actor`, `$input`, `$request`, `$steps.<name>`) and of the resource an aggregate asks.

| Code | What is checked |
|---|---|
| `unknown_path` | every field and reference is declared |
| `kind_mismatch` | a reference has the kind of the field it is compared with (but `$actor.id`, a string, may be compared with a reference field, and who wrote a record with an id or a list of them, below), and the operator suits that kind |
| `scale_exceeded` | a decimal literal has no more fraction digits than the field's scale |
| `bad_value` | in the tables and the flows z0 saves: a text compared with an Enum field is a value of it |
| `secret_field` | a Secret field is neither tested nor referenced |

**Which operator suits which kind:**

- `in` and `not_in` on a record's field: only an id, a reference, an enum, an `Email`, `created_by`, `updated_by`, `created_kind` or `created_via`.
  The list of an `Email` is of literals, each read as its stored lower-case form at save and refused `kind_mismatch` if it is not an address, so `email in ["Ann@X.com"]` matches `ann@x.com`.
- **Who wrote a record beside the id of a person**: `created_by` or `updated_by`, `$record.`, `$old.` and `$new.` of them too, is a text and an edge is an id. Two ways compare them, in a row and in the `where` of an aggregate or a list, either way round:
  - `eq` and `ne` of one: `{"field": "user_id", "eq": {"ref": "$record.created_by"}}` in the `where` of a count is "the warnings of whoever made this invoice".
  - `in` and `not_in` of [a list input](#lists): `{"field": "created_by", "in": {"ref": "$input.people"}}`, `people` the `values` of an edge or of `id`, or a `path`;
    and `{"field": "user_id", "in": {"ref": "$input.voters"}}`, `voters` the `values` of a `created_by`.

  Anything else of the two is refused `kind_mismatch`: a list written out, an input that is one id, `created_kind`, `created_via`, another text field, a `path` that starts from who wrote. So is all of it in a flow and in a `Check`.
  What it answers is [below](#who-wrote-a-record-beside-a-list-of-people).
- `has` and `lacks`: only a set. A set takes no other comparison but `eq null` and `ne null` and the set operators of ["Sets"](#sets) (`intersects`, `subset`, `superset`, `eq`, `ne`, and `in` and `not_in` over a set value).
- `gt`, `gte`, `lt`, `lte`: only an integer, an instant, a date or a decimal.

A flow passes no inputs, so it has no aggregate: it judges the record in hand and never reads the store (its `input` is its own slot).

#### Who wrote a record, beside a list of people

`eq` and `ne` of one id answer as `in` and `not_in` of a list of that one.

A `created_by` names a person of the list when it is their id, in capitals or not. The id of a flow, of an AI with an account of its own, or a name such as `auth0|x` that an outside issuer gave, names nobody of it: `in` is FALSE and `not_in` TRUE.

- **"No member wrote it" admits more than what people outside wrote.** `created_by not_in $input.people` is TRUE of what a flow of a member wrote, and their AI with an account of its own.
  In an allow row put `{"field": "created_kind", "eq": "person"}` beside it. `created_kind ne service` keeps the flow out and lets that AI in.
- **What a member's AI writes for them bears their name**, so `in` is TRUE of it. `created_kind eq person` asks for what was written with a person's own token.
  A program that a person signed in to and that may act as one writes with that kind too, and with itself in `created_via`: ask `{"field": "created_via", "eq": null}` as well, as for [a yes of the control group](policy-example.md#a-yes-of-the-control-group).
  `contrib/identity` gives nobody a token that is another person's. With another issuer that is the issuer's to hold.
- **An empty `created_by`**, a write of a handler, is NULL against a list with people in it, so a deny row fires on `in` and on `not_in`.
  In the `where` of a count one such record makes the whole count [uncomputable](#what-makes-a-where-uncomputable). In a list of who wrote records it is left out. But for that the two ways round say the same.
- **A count by `$record.created_by` holds for a create**, whose record is the one that the write leaves: who will have written it is who asks. A `values` of the record by its `id` finds none then, for it is not stored yet, and a count over that list is 0.
- **Beside one id the index of the edge serves**: `user_id eq $record.created_by` leaves the column as it is, so a list may count it for each record. `created_by eq $record.user_id` reads the text in lower case, and is refused there as [a read that no index narrows](#what-a-save-refuses-and-what-it-warns).
- **An index of `created_by` does not serve it**, for the text is read in lower case. A count that a field with an index narrows by `eq` as well, as the votes of one request are, reads no more than before.
  - A list narrowed by this alone reads the table, 52 ms on 200,000 rows, and the save warns `unindexed_read`.
  - An index made by hand serves it: `CREATE INDEX CONCURRENTLY ON papers (lower(created_by)) WHERE deleted_at IS NULL`.
    Run it on the database and keep it out of the directory of the migrations: `migrate check` would refuse it, and the next `migrate diff` would drop it. The start warns that it is not declared, and serves.
  - The other way round the index of the edge serves a list, while the list of who wrote has 200 entries or fewer, one for each record. Beyond that, and in the `where` of a count, it does not.

### The bind, at every judgement

z0 reads every reference from its slot and every `now` as the instant of the judgement plus its offset, and gets a filter of constants (and of the aggregates of the inputs, inlined).

- **The instant** is the one of the request or of the transaction. A transaction that the database runs again keeps it, so a window `placed > now-72h AND placed <= now` has one edge.
- **The condition is bound again for every judgement**, in the transaction that judges: a bound filter is never kept.

**A fault of the bind is an error of the run, which stops, and never a filter that is false:**

- an undeclared path (`unknown_path`);
- a value of another kind than the field's, checked again on the value found because a release may have changed a type (`kind_mismatch`);
- a Secret as the field or the reference, read from the declaration given now (`secret_field`);
- an object or a list as a value (`value_not_scalar`: a value is never read as a condition);
- a decimal literal with more fraction digits than the scale (`scale_exceeded`, never rounded; a value read from a reference is compared as the number it is).

**A reference to a step that did not run** (skipped, disabled, or failed and continued) is no fault: it is undetermined, a NULL.
So inside `all` with a FALSE member the whole is FALSE, inside `any` with a TRUE member it is TRUE, and otherwise undetermined. A NULL is never the zero value of Go.

### Three values

A condition is TRUE, FALSE or NULL, as in SQL, and a get, a list or a flow keeps what is TRUE. **On a deny row a NULL denies: only FALSE lets the record through.**

| | Answers |
|---|---|
| a comparison with an empty field or a NULL value | NULL. `eq null` and `ne null` are TRUE or FALSE, but in a flow NULL for the output of a step that did not run, and for `$old` or `$new` where the start has none |
| `all` | FALSE if one part is, TRUE if all are, else NULL |
| `any` | TRUE if one part is, FALSE if all are, else NULL |
| `not` | of TRUE FALSE, of FALSE TRUE, of NULL NULL (as `NOT` in SQL) |
| `in` | TRUE if a value matches, else NULL if the list holds a NULL; `not_in` is its negation |
| `has`, `lacks` | of an empty set FALSE and TRUE; of a NULL set both are NULL |

`not` never turns a NULL into an answer: an allow row on `not c` does not match when `c` is NULL, and a deny row on it fires. The set operators of ["Sets"](#sets) are three-valued the same way.
The bind folds an atom on `$request` or `$actor` into a constant and simplifies `all`, `any` and `not`.

**The slots of a flow's condition** are filled by three: the trigger record, read again through the table of its resource as the principal that runs; `$steps` with outputs that passed the table; and `$input` from whoever started the run ([flow.md](flow.md)).

**A record in hand.** The Go check of a write judges the stored record and the new one as a store holds them: a string for text, a decimal, an instant, a date, an id and an enum, a number for an Int, a bool.
A value of another shape in a field the condition reads is a fault that names the field, never a panic and never a false. An allow row on `{"field": "region", "eq": "x"}` lets its caller list and read the orders of region x alone.

### Sets

A set is a list of texts (ids, scopes, login methods, token kinds) with no order and no repeat. Its sources are:

- **the slots that are sets**: `$actor.via`, `$request.writers`, `$request.scopes`, `$request.amr`;
- **a text field that holds a chain of ids**, `created_via`, on the left of a set operator. It is read split at the separator core writes, which a client cannot send.
  In an aggregate's `where` the system chain column `created_via` is NULL for a direct write and reads as the empty set;
- **the field `writers`** of a resource whose schema has `Writers()`: a set of each writer and each agent they acted through. A NULL column is a NULL set. A row may name it, a client's filter or sort may not;
- the values below.

**A NULL set, or a set with a NULL member, is NULL**: every operator is three-valued, so an allow row on it does not match and a deny row fires.

**In the `where` of an aggregate** `{"ref": "$row.f"}` is a member of a set that names a field `f` of the aggregated row (a text or a set field), as `$actor.id` names the actor's. Outside an aggregate's `where` it is refused:

```json
{"field": "created_via", "intersects": {"set": [{"ref": "$row.created_by"}, {"ref": "$row.writers"}]}}
```

The left of an atom in the `where` stays a field of the row. So "the actor is one of the accounts of the row" is written as two atoms under an `any`: `created_by in {"set": [$actor.id, $actor.via]}`, and `created_via intersects` the same set.

| operator | TRUE when |
|---|---|
| `has` / `lacks` | the set holds the one value / does not (a set on the left, one value) |
| `in` / `not_in` | the one value on the left is in / is not in the set on the right (a set value or an input list) |
| `intersects` | the two sets share a member |
| `subset` / `superset` | the left is within / holds the right (the empty set is within every set) |
| `eq` / `ne` | the two sets are the same / not the same, order and repeats not counted (`eq` of a text field and a set stays a `kind_mismatch`) |

- **Emptiness** is `{"field": "$request.writers", "eq": {"set": []}}`: TRUE for a known empty set, NULL for a NULL one.
- **Disjoint** is `{"not": {"field": "a", "intersects": {"ref": "b"}}}`: no second name. An empty set does not intersect itself, so `not (via intersects via)` on `$actor.via` says "the request came through no agent".

**A value that is a set** stands on the right of a set operator and as a member of another set:

| Value | What it is |
|---|---|
| `{"set": [a, b]}` | each member a text, a `ref` to a text or to a set, flattened into it, or another set value; at most 200 |
| `{"union": [a, b]}`, `{"intersection": [a, b]}`, `{"difference": [a, b]}` | of two sets |
| `{"size": a}` | the number of distinct members of `a`, a number that `eq`, `gt`, `gte`, `lt` and `lte` compare; NULL for a NULL set |

- `{"field": "$actor.id", "in": {"union": [{"ref": "$request.writers"}, {"set": ["root"]}]}}` is NULL when `$request.writers` is NULL, whatever the id.
- The literal members are checked at save against the domain of the field they meet: a scope the catalogue does not know is refused, as for `has`.
- A set operand that is no set or an operation of other than two sets is `wrong_type` or `kind_mismatch` at its pointer. Each set value is a node of the bounds.
- SQL runs the same operators with PostgreSQL's array operators (`&&`, `<@`, `@>`), each operand bound once so a nested value does not grow the statement as a power of its depth.

## Approvals

The model is in [policy.md](policy.md), "Approvals", and the grants example in [policy-example.md](policy-example.md). A write that needs the approval of another actor is a deny row over a count of votes on a request. Core has two resources for it.

**An `approval_request`** names one operation and is `open`, then `used` by the one run it allows, or `cancelled` (the action `cancel`; a client never sets `used`).

| Member | What it is | Who sets it |
|---|---|---|
| `operation` | one operation of the catalogue | the requester |
| `record_id` | the record it applies to, stored in its canonical lower-case form | the requester |
| `input` | what the run must send | the requester |
| `reason` | why it is asked, in words for whoever votes: optional, 500 characters, not changed later. It is no part of the `input`, core matches no run with it, and an erase of the record masks it with the `input`, and the reasons of its votes too | the requester |
| `expires_at` | its end | the requester |
| `resource`, `record_version` | the resource, and the version of the target it was made for | core |
| `authors` | the requester and the chain it acts through, and the makers of the records of an Immutable resource that the input names by an edge; never the writers of the target | core |

**An `approval`** is a vote, immutable: `verdict` `approve` or `reject`, an optional `reason` for the one and for the other, the edge `approval_request`, and `by_author`, which core sets when the voter's account is one of the request's `authors`.

- **An account has one live vote per request.** A person and their agent are one account: the actor with the chain it came through. Deleting the vote withdraws it while the request is `open`.
- A vote or a withdrawal that the table refuses to the caller is refused the same whatever the request is.

#### The `input` of a request

**What no answer may hold** (a `Secret` field, or the `value` of a Redacted setting) the `input` shows as `true` ("set"). Core keeps the one-way digest of its value in `secrets`:
core's SHA-256 digest, a Secret field of the request, in no answer, filter or event, and sealed at rest under the key encryption key with the rest of `secrets` ([schema.md](schema.md#secret)).

- The run is refused (409) when its body has another value, leaves the member out, or `secrets` holds no digest of it.
- A request that hides nothing keeps `secrets` NULL and needs no key.
- **Which members are hidden is decided when the request is made**: one made before a release marks its key Redacted keeps the value readable.

**Of a replace (PUT)** the `input` is what the write makes: a `Default` its body leaves out is in it.
Some fields with a `Default` must be named, because the PUT gives them by the caller's mask and the stored value would keep them; else 422 `required` at `/input/<field>`.
They are the ones whose stored value a check reads: the field of an action, an `Input` of an action `Only` gives a module, an `Immutable` or `Strict` one.
A caller whose table hides the field sends a PATCH, since a PUT that names it is `unknown_field`.

#### The run that cites it

A run **cites** the request: the header `Approval-Request: <id>` on a write. A `/batch` item carries the member `approval_request` (a top-level header there is 400 `invalid_header`), and the MCP `run` takes the member too.

In the write's own transaction core checks that:

- the request is `open` and unexpired, and was made by the same actor, via and kind;
- its operation, resource and record are the run's, and the target's `version` is still `record_version`;
- the prepared body equals `input`.

Otherwise the answer is 409 `approval_refused`, the same for a foreign request, and the detail names nothing.

Then the table in force judges the write with `$request.approval_request` bound to the citation. When the write commits the request is marked `used` in that same transaction: a second run is 409, and a write that fails and rolls back leaves it `open`.

**The citation widens nothing**: the token's scope and every other row still apply.

- `$request.approval_request` is NULL when there is no citation, and for a `z0.Do`, `Tx.Action` or flow step, which cite nothing, but the first write of an override's first `Do` (below).
- **A read with the header binds it too**, so the controls of a record show what the votes unlock. A get binds it for the record the request names and for the principal that made it (actor, via and kind) alone, and a list binds none.
- **It is bound to the resource and the principal of the write.** A question a Hook asks inside it meets NULL when it is for another resource, another record or another principal.
  A citation of a create, which has no record, binds no question about a stored one.
- **An action a module serves itself** (an override, [plugins.md](plugins.md)) is cited the same way on its route and on MCP; it does not run in `/batch`.
  Its handler's first `Do`, as the request's own principal, must begin with the action itself on its record. That one write binds the request and marks it used.
  Anything else is refused with nothing written; later writes cite nothing.
- **Core's actions on the outbox** bind the request in a SERIALIZABLE transaction of their own that reads no outbox row, against the row's `revision` ([outbox.md](outbox.md)).

#### What waits for the approval of others is said

When the table refuses a write now and would allow it to one approved run, three places say so:

- the hypermedia document of the record lists the write in `_approvable`: `name`, `operation` (what a request names) and `fields` (what the `input` takes);
- its 403, on every route, says `"approvable": true`;
- over MCP a `run` of it, which sends nothing without a control, answers that it waits for the approval of others, and which operation to ask for (not for a create, whose list says nothing of it).

**A token that asks for the approval holds `approval_requests:list`, `approval_requests:create` and `approval_requests:read`**, beside the scope of the write: to find the requests, to make one and to see whether it was approved.
The 403 `insufficient_scope` of one that lacks any of them says so.

**It grants nothing.** To know it, core asks the whole table once more as for a run whose request the others have approved: a request is cited, the count of its approving votes is met where the vote of somebody else can be one of them, and whatever else reads the approval is unknown.
So a person whom no vote lets in (the writer of the record, where four eyes are asked) is told nothing, and an unusual row can make the word missing and never false.

**It is missing too where it would tell the person something that they may not read**: a row that hangs on a hidden field, or on a read of other records that they could not make themselves.
They could make a count, a sum or a list of values where their rows of that resource, for the list and for the get, show them each record it picks and each field it tests or adds up. The rows in force alone say so, and no record is asked.

Of a record that the read picks, only what the `where` says at its top is known: that a field equals `$actor.id` or a value written out. So a row that asks anything else of the record, a `null` too, takes the word away.

- A field that may be empty counts as known with `{"field": ..., "ne": null}` beside it. One record that has it empty, whoever's it is, makes the whole count [uncomputable](#what-makes-a-where-uncomputable). `created_by` may be empty too.
- A read that tests the `writers` of records is told to nobody, for no answer has them.
- A `path` is told to whoever lists all records of the resource it walks.
- A count whose one test is that such a field is `$actor.id` is always told: it says no more than how many records name the person.
- A list that a fact of the person opens whole ("whoever is a clerk reads the clerks", a count of records about them) is told where that fact holds.
- Where people read their own records alone, a row of those records that asks an `$input` too ("who has left reads nothing") takes the word away. Ask the input in the table that counts them.

So the count of one's own memberships in a department is told to whoever may read their own memberships ([departments](policy-example.md#departments)).

And it says that an approval may be needed: where a row hangs on what the person may not see, the word is there also when nobody has to approve.

Three things follow for who writes a table:

- a rule that asks both for votes and for a second factor (or a new sign-in) says neither, until one of the two is there;
- votes that are tested against a list read from records (an approval by a member of a team, say) give no word, though the votes work;
- the word is in the document of one record read by itself, and in the answer of a write, never in a list, which would ask the table twice for each row. A create has no record, so only its 403 says it.

A read that cites the request has the control once the votes allow it, and the control has `Approval-Request` among its `headers`, so a client runs it as any other.

#### The steps that somebody else takes

The hypermedia document of one record lists in `_refused` the actions that move a field of it, that its state takes, and that the table refuses this caller now. Each has:

- `name`, and `sets`, the field it moves;
- the `decision` and the `row` that the 403 of the same request names, so a client can explain a refusal such as `a-person-decides`. The row is `default` where no row allows the step and no deny row refuses it. `row_title` stands beside it where [the row has a title](#the-title-of-a-row).
  It says what refuses the step, and not that nothing else would: where a deny row is true ("never your own request"), it is named also for a person whom no row allows to approve at all.

<picture>
  <source media="(prefers-reduced-motion: reduce) and (prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/agentum-cloud/z0-media/main/v0.9.0/short/refusal-still-dark.webp">
  <source media="(prefers-reduced-motion: reduce)" srcset="https://raw.githubusercontent.com/agentum-cloud/z0-media/main/v0.9.0/short/refusal-still-light.webp">
  <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/agentum-cloud/z0-media/main/v0.9.0/short/refusal-dark.webp">
  <img src="https://raw.githubusercontent.com/agentum-cloud/z0-media/main/v0.9.0/short/refusal-light.webp" width="600"
    alt="A refusal names its rule. Bob&#39;s page of an invoice says: not possible for you now, Approve: Only an owner. He presses Read the rule, and its line is marked.">
</picture>

The film shows a named deny row. Lan lets Bob read the rules, which a new application does not.

**It grants nothing, and tells nothing new.** A step stands there only where what the caller may read settles which row refuses it. Whether it stands there says no more than they could compute.

- It is left out where a row that has a part in the answer hangs on a hidden field, on a shown one that is empty and may be hidden, or on a read of other records that they could not make themselves.
  An empty field is shown for sure where the condition that shows it is true and each field it reads has a value: `created_by` is the caller, on a record of their own.
- It is left out where one row refuses the record as it is and another the record that the step leaves: which of them the 403 names may hang on any other row.
- It is left out where such a row reads what the request brings, an `Input` of the action: with another value the write may pass.
- It is left out for a visitor, for an action that a module claims or serves, in a list, and where the write waits for an approval (above).
- **A count of the records about the caller is the exception,** as for an approval: `count(watch where who = $actor.id)` names its row though they may not list `watch`. Whom such a row is about reads its key on the page of the record, so do not call it `under-investigation`.
- The Hook of the resource is not run for it: one that changes what a row reads may still let the write pass.

The answer of a write says what the read of the same record says: its controls, `writable` and `_refused`.

#### Four eyes, and a person who confirms

One person using two assistants still counts as one person. Different users through one client can also overlap. For independent votes, sign in directly. Reconnecting the same client can still match an earlier request. Review it afresh.

The four-eyes row is data (the example table `internal/decision/apptest/testdata/examples/decisions-four-eyes.json`): an `activate` of a `decision` is refused unless a cited request has an approving vote that is not by an author.

```json
{"name": "votes", "value": {"count": {"resource": "approval", "where": {"all": [
  {"field": "approval_request_id", "eq": {"ref": "$request.approval_request"}},
  {"field": "verdict", "eq": "approve"}, {"field": "by_author", "eq": false}]}}}}
{"key": "needs-approval", "then": {"effect": "deny"}, "when": {"all": [
  {"field": "$request.action", "in": ["activate"]},
  {"any": [{"field": "$request.approval_request", "eq": null}, {"field": "$input.votes", "lt": 1}]}]}}
```

The `eq null` atom makes an uncited run a 403 `needs-approval` and not a 403 `undetermined`. The same shape protects a payment (`refund_order` on an order) or a setting (`PATCH /settings/{id}` of a key that needs it): change the `$request.action` and the resource.

**Four-eyes and "the AI proposes, a person confirms" are two policies, two rows of data.** For a refund an agent asked for, replace the `by_author` atom of the input by `{"field": "created_kind", "eq": "person"}`.
The person who owns the agent may then confirm it; the agent's own vote is refused by `approve-person-only`.

That row also lets a person confirm a request that same person made. That is intended, since four-eyes is the other row.
Where "a person confirms" is the policy, use a deny row limited to the runs of an agent (`$request.kind ne person`):

```json
{"name": "votes", "value": {"count": {"resource": "approval", "where": {"all": [
  {"field": "approval_request_id", "eq": {"ref": "$request.approval_request"}},
  {"field": "verdict", "eq": "approve"}, {"field": "created_kind", "eq": "person"}]}}}}
```

**A yes of one of a group** is a count of the votes whose `created_by` is in a list of people: [a yes of the control group](policy-example.md#a-yes-of-the-control-group) has the rule, and who may vote.

**The first tables** of `approval_request` and `approval` (`approval-requests-access`, `approvals-access`) let the owners read, create, cancel, vote and withdraw. They refuse a vote by a caller that is not a person (`approve-person-only`) and a withdrawal of another's vote (`withdraw-own-only`).
An app may remove or change the rows. A hand-over cancels every open request.

**The approvals of a table.** An activation of a `decision` (or a `flow`) is a cited write like any other: the row above on `activate` of the parent is what asks for another actor.

**An erase is as high impact as a delete.** Where a resource lists `OpDelete` in `HighImpact()`, its `erase` is high impact too (one row source, no second list).

- No Hook runs on an erase, because the record passed it on its delete. A hold on it is a row on `$request.action eq erase`; a table that never names `erase` admits none, since it is closed by default.
- A restore and an erase act on a deleted record, so an approval request for `restore_<resource>` or `erase_<resource>` names a deleted record; a live one is `unknown_reference`.
  It is judged by the requester's rows as their own get that includes deleted records would be.
- Its `record_version` is that record's: a restore and a delete in between move it, and the citation is refused.

## Own, shared or covered by a grant

"A user sees their own documents, the public ones and the ones a grant names" is three allow rows (an allow row takes the records it names; the
rows add up). A `Grant` that has the edge `To("doc", Doc{})` is a resource of your own; its records are the data of the grants, counted by an input of the table:

```json
{"hit": "PRIORITY", "outputs": [{"name": "effect", "values": ["deny", "allow"]}], "default": {"effect": "deny"},
 "inputs": [{"name": "grants", "value": {"count": {"resource": "grant", "where": {"all": [
  {"field": "doc_id", "eq": {"ref": "$record.id"}}, {"field": "grantee", "eq": {"ref": "$actor.id"}}]}}}}],
 "rows": [
  {"key": "own", "when": {"field": "owner", "eq": {"ref": "$actor.id"}}, "then": {"effect": "allow"}},
  {"key": "public", "when": {"all": [{"field": "$request.action", "in": ["get", "list"]}, {"field": "public", "eq": true}]}, "then": {"effect": "allow"}},
  {"key": "granted", "when": {"all": [{"field": "$request.action", "in": ["get", "list"]}, {"field": "$input.grants", "gte": 1}]}, "then": {"effect": "allow"}}]}
```

In a list and a get the scope is one SQL statement, with a correlated subquery of the live grants of each document for the aggregate. It holds no id: the
cursor of a page binds the shape of the scope, so a grant given to one reader never breaks the cursor of another.

- **Soft delete.** An aggregate reads live records only: a deleted `Grant` grants nothing, a restored one grants again.
- **A list is a scan.** A list the caller sees none of is answered by judging every record of the table: a path in the scope walks up to K steps for each.
  - **Narrow the scope by a condition on an indexed field of the record** (`z0.Fields` declares the index), so that the database reads few records.
  - Measured on PostgreSQL (10,000 approvals, a caller who manages an unrelated department, K = 64): 0.05 s for a chain 5 deep and 0.6 s to 3.6 s for chains 64 deep, varying with the load of the machine.
    One walk of a record gives both its members and whether the chain is within K. One that sees them all, or a get, costs a few milliseconds. The numbers are tuning, not promised.
  - `z0.store.list_timeout` (5 s) cancels a read past it, answered 503 `timeout` with `Retry-After: 30`: the same read would time out again at once, so the caller narrows it or sends it later.
- **A write.** What the table allows of a create, an update and a patch is tested on the new record, and of a get, an update, a patch and a delete on the stored one (`$old`).
  Without an aggregate that is a comparison in Go with no read. Each aggregate of the tree costs one read of the transaction (`Aggregate` over the live records that match its `where`), in the order of the tree and stopping at the first condition that decides it.
  **So keep the aggregates of a write table few and put the cheap conditions first.** There is no memo in a write: an item of `/batch` sees the grants the item before it wrote.
- **The controls of a document.** The same holds: the probe asks the table for each record of the page and each write control it would draw.
  A page of 200 records with 4 controls and a write scope of 16 aggregates (the bound) is up to 12,800 reads in one GET; a page of 50 with 3 controls and one aggregate, 150.
  The memo of a probe shares only equal reads (the same aggregate over the same filter), and the reads of an aggregate are of other records each time.
  **Keep the write scope of a resource that is drawn in lists to one aggregate.**
- **Raw.** An aggregate reads the records as the store holds them: the table of the counted resource does not apply, so a `Grant` the actor may not
  list still counts, and a `Grant` whose table hides it is not a hole.
- **Cost.** Index the `Ref` (`Filter()` on the edge's field gives the index `(doc_id, created_at, id)`) and the fields the filters name (the index `(grantee, created_at, id)`).
  On 100,000 documents and 100,000 grants (1,000 grantees), a reader's first page of 51 ran in 0.3 ms: the planner reads the grantee's grants into a hash and scans the documents in order.
  An `any` cannot use the index of one of its branches for the order. So a reader who sees almost nothing scans the whole table before it can say so: 8 ms at 100,000 rows, linear in the table.

## Separation of duties: the writers of a record

A resource whose schema has `Writers() bool` returning true keeps the distinct writers (`z0.Author{Actor, Via}`) that created or changed the record, or a part of it (an edge with `Part()`: the lines of an order, the options of a line).
A row reads them as `$request.writers` on an update, a patch, a delete and a restore. It is NULL on a create, a get and a list. The hook gets them as `Request.Writers`.

When an AI agent acts for a person, the write is recorded as `{Actor: person, Via: agent}`, apart from the person's own writes (`{Actor: person}`): the person is responsible and the agent is the instrument.

- **`$request.writers`** is the set of the ids of the writers and of the agents they acted through.
- **The requester's own side** of it is the set `{"set": [{"ref": "$actor.id"}, {"ref": "$actor.via"}]}`: the requester and every id of the chain they act through, the ids between the two ends included.
  That is the agent for an agent's own request, and the run's starter for a flow run.
- **`intersects` of the two sets is the question**, so no agent behind a person goes unseen.
  The names `$actor.writer` and `$actor.writer_via`, which named only the first and the last id, are gone: a save refuses them as unknown.

**The default, strict.** An AI write counts as the write of the person it acts for. The approver is none of the writers: the person who had an agent
write is a writer, and another person approves. The agent that wrote is a writer too, and so is the agent the approver acts through:

```json
{"key": "four-eyes", "when": {"all": [{"field": "$request.action", "eq": "approve"},
  {"field": "$request.writers", "intersects": {"set": [{"ref": "$actor.id"}, {"ref": "$actor.via"}]}}]}, "then": {"effect": "deny"}}
{"key": "approved-by-the-step-alone", "when": {"all": [{"field": "$request.action", "in": ["create", "update", "patch"]},
  {"field": "$new.status", "eq": "approved"},
  {"any": [{"field": "$old.status", "eq": null}, {"field": "$old.status", "ne": "approved"}]}]}, "then": {"effect": "deny"}}
{"key": "approved-stays", "when": {"all": [{"field": "$request.action", "in": ["update", "patch", "delete"]},
  {"field": "$old.status", "eq": "approved"}]}, "then": {"effect": "deny"}}
```

**The three rows go together wherever somebody may also change the record.** The first asks who wrote it before this request, and the others keep what was approved to what was seen:

- **The step stands alone.** A `PATCH` with a new amount and the status `approved` in one is asked about as the action and as the `patch`, and the second row refuses the `patch`.
  The step alone, by its route or by a `PATCH` of the status, passes.
- **What is approved stays.** The third row refuses an edit after it, to the writer and to who approved. Where a later state follows, as `paid`, name that too.

`TestTheStrictRuleOfTheExample` runs the first: Ana's agent drafts and submits, and Ana is refused, the agent is refused, Carol approves; Carol creates, Ana's
agent edits a line, Carol submits, Ana is refused and Dan approves. `TestTheApproversOwnAgentIsCountedByTheExample` runs the agent of the approver.
There is no row for a relaxation (the person who instructed an agent approving the agent's draft): the set cannot say that every writer is an agent of the approver.
A company of one person that lets a writer approve leaves the row out, and the set is still kept.

z0 takes the `Via` from `Principal.Via` (a string) and records no other fact of a principal; the kind is not stored. An anonymous write (no actor) adds nobody.
A row reads `$request.kind` and `$actor.via`. Nothing here makes only a person approve, since z0 cannot tell a person from an AI that holds the person's token ([auth.md](auth.md) "Who is calling").

The set is the record of who wrote, not a promise that the approval is bound to the lines: that is the version (`Part()`, [relations.md](relations.md#a-part-of-a-whole)), which an approval carries as its If-Match.

**Records written before the resource kept writers.** The set holds the writers from the moment the resource opted in (or a `Part()` edge
was added): an older row has NULL, and a NULL never lifts a deny row, so the row above refuses an approval of it to everyone. A table that needs the whole
history must not rely on the set for old records. Seed it once with the `created_by` and `updated_by` the row already has (it cannot know an agent, nor
the writers of lines written before `Part()`, who stay unknown):

```sql
UPDATE orders SET z0_writers = w.set
FROM (SELECT id, (SELECT jsonb_agg(jsonb_build_object('actor', a) ORDER BY o)
                  FROM (SELECT a, min(o) AS o FROM (VALUES (created_by, 1), (updated_by, 2)) v(a, o)
                        WHERE a IS NOT NULL GROUP BY a) d) AS set
      FROM orders) w
WHERE orders.id = w.id AND orders.z0_writers IS NULL;
```

## What a table sees of the request

A row can name these sources of a request. Every one of these atoms is judged once in Go, never in SQL.

| Source | What it is |
|---|---|
| `$request.action` | the action, else the operation |
| `$request.anonymous` | whether the request is a visitor's |
| `$request.approval_request` | the id of the approval request cited, or NULL |
| `$request.kind` | `person`, `agent`, `service` or `unknown`; never NULL |
| `$request.at` | the instant |
| `$request.writers` | the writers of the record ("Separation of duties") |
| `$request.handler` | the handler that wrote, or `""` |
| `$request.token` | the kind of the token |
| `$request.scopes` | the scopes of the token |
| `$request.amr` | how the login was proven |
| `$request.auth_age` | the age of the login, in seconds |
| `$actor.id`, `$actor.via` | who asks, and the agents they act through |
| `$actor.owner` | whether the actor is an owner of the app |
| `$actor.present` | true when the request has an actor, false when it has none, never NULL: test it for "not signed in" (`$request.anonymous` says "a visitor") |

**A row that allows the kind `unknown` admits a caller with no sign-in too**, the anonymous visitor included: a request with no kind reads as `unknown`.
Add an atom on `$request.anonymous` or `$actor.present` when a row is for the signed-in. A visitor is admitted only by a row marked `"anonymous": true`, whatever the row reads.

### The handler of a request

`$request.handler` is the Name of the handler whose `api` made the request, or the name of the module that wrote as itself. It is the empty string (not NULL) when there is none, so a deny row on one handler does not refuse a person.

- It takes the comparisons of a string (`eq`, `ne`, `in`, `not_in`), like `$actor.id`.
- The reference `{"ref": "$request.handler"}` is NULL when there is none, so a record field compared with it matches nothing, a stored `""` included.
- **A name must be one the catalogue knows**, beside its scopes: the Name of a handler the app registers (`z0.WithPlugin`, `z0_flow` among them). An unknown one (`z0_identty`) is refused when the version is saved, as an unknown scope is.
  A version in force whose handler has left the code stays in force, and the start warns `unknown_handler`.
- A Name beginning with `z0_` is core's alone (a contrib module's handler has a plain name, `identity`): every `WithPlugin` of one is refused at assembly.
- **The bookkeeping of the flow engine needs a row**, or closed by default buries it. The example `internal/decision/apptest/testdata/examples/flow-approval.json` has a row `engine` in its tables for `flow_run`, `flow_step` and `flow_wait`:
  `handler` `z0_flow`, the actions `get`, `list`, `create`, `update` and `patch` (it deletes and restores nothing).
  It lets in no client, no other handler and not the effect of a flow `call`, which is sent without the mark.

### The token and the login

**`$request.token`** is the kind of the token the request carries. It is NULL when there is no token, or the issuer set a kind outside the list, so a row that tests it fails closed.

| Kind | Who sets it |
|---|---|
| `access` | contrib/identity, on a login's token and on a token issued to a client alike: a row tells the two apart by `$actor.via` or the kind, never by the token |
| `key` | contrib/identity, on a key |
| `session` | contrib/identity, for a person's own browser: at the pages of the application (`Identity.Session`), and on the question the consent page asks |
| `run` | core's flow driver, never a verifier |
| `oauth`, `delegation` | an app's own verifier |

contrib/identity/oidc never copies a `token_kind` claim from an outside issuer, so an outside token reads NULL, and a deny row on it refuses.

**`$request.scopes`** is a set. A token with no scopes has the known empty set; no token has NULL.

- It takes `has` and `lacks` of ONE literal scope, the set operators of ["Sets"](#sets), and `eq null` and `ne null`. `has` and `lacks` stand only on a set.
- A scope must be one the catalogue knows: those of the operations of the schemas, and the ones the schemas declare in `Scopes() []string` (for example `notes:write` of a `Note` that declares it). An unknown scope name is refused when the version is saved.

**`$request.amr`** is how the login of the token was proven (RFC 8176), a set of method names. It takes `has` and `lacks` of one name, and `eq null` and `ne null`.

- contrib/identity writes `pwd`, `email`, `otp`, `hwk` and `mfa`, on its login tokens and on the browser session the consent question is asked for.
- NULL for a request with no token and for a token that says nothing of it (a key, an outside issuer's token). A `client_credentials` token has the known empty set.
- **The names are closed by the modules that declare them** with `Plugin.LoginMethods` (contrib/identity declares its five). A version that names another (`has "mfa "`, a typo) is refused at save, like a scope no resource declares.
  One already in force that names one closes its resource at the next start.
- While no module declares any, the names are an open string (an app on an outside issuer alone: the methods are that issuer's own), so a version that names another is saved.

**`$request.auth_age`** is the whole seconds from the login of the token (`auth_time`) to the request, an int (`lt`, `lte`, `gt`, `gte`). It is NULL when the token has no `auth_time`.

- **A row that means a person's fresh login asks `amr` or the kind too, never the age alone**: a `client_credentials` token has an `auth_time`, the time it was issued.
- An action for a person with a fresh second factor is a row of data: `internal/decision/apptest/testdata/examples/confirm-mfa.json`.
- `auth_time` is read as contrib/identity sets it (`int64`) and as an outside issuer's claim decodes from JSON (`float64`, `json.Number`; a fraction of a second is dropped).
- `amr` is read only as a `[]string`, so an outside token's decoded `amr` (`[]any`) is NULL, and a verifier that means it sets that type.

### Step-up

**When a stronger or fresher login would be allowed, the refusal asks for it**, of a token that says how its login was proven, and not over `/mcp`. The answer is `401 insufficient_user_authentication` (RFC 9470) with the `decision` and the `row` of the refusal, and a challenge:
`acr_values="http://schemas.openid.net/pape/policies/2007/06/multi-factor"`, `max_age="0"`, or both.
Else it is the plain 403.

To know it, when a table refuses a request (`forbidden`, never `undetermined`) whose token has a non-empty `amr`, core asks the same table again, on the same record, with one fact changed at a time: `amr` `pwd otp mfa`, then a login of age 0, then both.
The re-ask only reads, and no table output asks for it.

- **To require MFA, write a row on the table of `session` (the login), never a deny on every table.** A deny on every table locks out keys and agents (they never carry `amr mfa`) and leaves a person with no factor no way to enrol one.
  A row on `session` makes the login ask for the enrolment ([identity.md](identity.md), "A forced enrolment"; the pages show `mfa_enrol`).
- **A row on `amr` without `auth_age` lets an agent through** for the whole life of its token.
- **A row on `otp` rather than on `mfa` also accepts a mail login with a recovery code**: `["email","otp"]`, mailbox plus a recovery code, with no passkey and no authenticator at hand.
- A key (`amr` NULL) and a `client_credentials` token (`amr` empty) never get a challenge. Over `/mcp` a lifted refusal stays the plain 403.
- A row on the request alone challenges a list and a get. A row on a record field is a filter: the record is absent from a list and a get of it is 404, with no challenge.
  A write the re-ask lifts on a record the caller reads is the 401, and its control stays in `_controls`. A create is asked again on the record it would make, so a row on it may stand beside one on the login.

**The way back in.** A person who lost the factor is let back by an admin's reset (the action `reset_factors` of `user`; the command `z0identity mfa reset` is gone).
A table that shuts out everyone but the owners is replaced through the API by an owner.
One that shuts the owners out too is replaced by declaring a set of owners that was never declared before ("The first policy"), which puts core's tables back in force.

### The actor

**`$actor.id`** is the id of the actor, NULL with no actor (then folded). It takes `eq`, `ne`, `in` and `not_in` (a list of 1 to 200 ids); against constants it is judged once.

**A flow is named by `{"flow": "<name>"}`** where an id may stand: the value of `eq` and `ne`, a member of `in` and `not_in`. The save replaces it with the id of the live flow of that name, so the table holds the id and the judge never sees a name.

- A rename moves nothing; a flow deleted and made again of the same name inherits nothing.
- A name no flow has, or a flow the saver may not `get`, is `unknown_flow` (one answer for both). The object anywhere else is `flow_ref_misplaced`.
- The stamps `created_by` and `updated_by` (and `$old.` and `$new.` of them) take it the same way. A run writes as its flow, so "a run of flow F wrote this record" is `{"field": "created_by", "eq": {"flow": "F"}}`.
  No other service client matches it, as `created_kind eq service` would.

**`$actor.via`** is the ids an actor acts through, a set: `has` and `lacks`, and the set operators of ["Sets"](#sets). `{"flow": "<name>"}` stands as a value of `has` and `lacks`, as above.
A person acting for themselves has the empty set, a person acting through an agent has the agent's id; with no actor it is NULL.

- It is also the list of an `in` or a `not_in`: `{"field":"created_by","in":{"ref":"$actor.via"}}` ("the record was created by an agent this request came through").
- As a list it is never NULL: with no agent, and with no actor, it is `[]`, where `in` is false and `not_in` true even on an empty field. On a non-empty list an empty field is neither (a deny row on it refuses). Both stores judge it alike.

**`$actor.owner`** is whether the actor is an owner of the app now: its id is one of the set declared last (`Z0_OWNER`, `<app> init --owner`; ["The first policy"](#the-first-policy)).
`{"field": "$actor.owner", "eq": true}` stands in a row, in an input or in the `where` of one. It is a fact and no role: what an owner may do is what your rows say.

- **It says who the actor is, not who asks.** An agent that acts for an owner is one, and the run of a flow, a service and a visitor are not. Add [the direct row](#the-direct-row) for the owner in person.
- **It names nobody, so no table is edited at a hand-over.** The old owner's next request is refused by such a row and the new owner's is served, a session opened before included.
- It is false with no actor and when nobody was ever declared, and NULL when the set cannot be read: then an allow row on it grants nothing and a deny row on it refuses.
- It is read when the request is judged, in the transaction of the request, and is kept in no compiled table, no token and no run.
  A write that was judged before a hand-over committed may commit after it, as the one that came first; the same write begun after it is judged by the new set.

### The direct row

There is no `$actor.direct` (and no `$actor.writer` or `$actor.writer_via`: a row that names one is refused at save as an unknown name). "The actor acts for themselves" is a row of data, built from two facts:

```json
{"all": [{"not": {"field": "$actor.via", "intersects": {"ref": "$actor.via"}}},
  {"field": "$request.token", "in": ["session", "access", "key", "oauth"]}]}
```

- **The first conjunct** says the chain of agents is empty: an empty set does not intersect itself.
- **The second** says that the token kind is one a person's own login makes. Only a verifier sets it, so the verifier of an app whose rows use it sets `token_kind` on a login.

**Test it beside `$request.kind eq person`** where a person must act in person. The kind is the token's, and a person who acts through an agent keeps it.
And a machine passes both conjuncts: a `client_credentials` token (no Via, token `access`) and a service key (no Via, token `key`).

What it refuses:

| Request | Fails |
|---|---|
| an agent acting for the person | the first |
| a flow run (token kind `run`), a `delegation`, a kind outside the list, a request with no token kind | the second, whatever the chain |
| the engine's own reads: a principal with claims but no `token_kind` | the second |
| a principal that code passes to `z0.As` or `z0.AsHandlerFor`: both drop `token_kind`, `auth_time` and `amr` | the second |
| one with no actor | the first is NULL, so an allow row is not kept |

A deny row says it the other way round, the `any` of the two negations. It fires for every request that is not a direct login, and for one it cannot judge (a NULL denies):

```json
{"any": [{"field": "$actor.via", "intersects": {"ref": "$actor.via"}},
  {"field": "$request.token", "not_in": ["session", "access", "key", "oauth"]}]}
```

### A module's rows

A module of the app writes as its handler itself (`z0.Do(ctx, z0.AsHandler(m), ...)`, [outbox.md](outbox.md) "A module's own writes"), and that handler has only the authority the rows give it. No row lets it write a rule or a flow ("Who writes a rule").

**A row that admits it names the handler and never the kind.** Its request has no actor, the kind `unknown`, and `$request.handler` the name the handler was registered under.
A row on `$request.kind eq service` does not admit it, and a table that has no row for it refuses it.

**The start asks for the rows.** The app registers the handler with `z0.WithPlugin(z0.Plugin{Name: name, Handler: z0.Handler{Needs: needs}})`, which lists in `Need{Resource, Op}` each write the handler makes. Op is one of:

- a write operation;
- the name of an action of the resource, which a row asks by that name: `Need{"invoice", "approve"}`;
- `get`, the read of a record as the handler, which check A of a handler's write makes of the target of an edge it names: `Need{"user", z0.OpGet}`.

A name that is none of them is refused at assembly, and so is a write of a rule or a flow (`decision`, `decision_version`, `flow`, `flow_version`), which no row could let a handler make. The start, `check` and an activation name each missing row, its handler, resource and operation.
For your plugin this is a warning. The handler's own write is refused until an owner puts the row in force.
For a handler of z0 itself it stops the start, fails `check` and refuses an activation (422), leaving the current version in force.
This check asks without a record. A row that refuses a particular record can still refuse the write.

The row that fixes it, for a module `ledger` that creates and updates `invoice`:

```json
{"key": "ledger", "when": {"all": [{"field": "$request.handler", "eq": "ledger"}, {"field": "$request.action", "in": ["create", "update"]}]}, "then": {"effect": "allow"}}
```

**Write the rows of a module for each resource and each action it writes, never on `$request.handler` alone**: a row on the handler alone lets every Hook that runs in its `Do` write anything the row covers.
And a row must name its handler: with no `$request.handler` atom it does not tell a handler from a client.

- **What the check sees.** It reads the table without a record, so a row that needs one (a condition on a field) counts as present. A deny row that matches is reported as "denied".
- **A write the rows refuse later** (a row removed or a deny row added after the start) fails the `Do` with `ErrForbidden` and is logged with the module, the resource and the operation.
  On a record the rows do not let the module read it fails with `ErrNotFound`, as for a person (a caller who may not read a record is not told it exists), and is logged the same way, at warning level.
- **A name is the module's alone**: `WithPlugin` of the same name, two modules of one name and the flow engine's name are refused at the start.
- **The writes a Hook asks for** (its `Writer`) inside a module's `Do` are the module's own: they keep its mark, are judged under the same rows, and have the write that asked for them as `Outer`.
  A Hook of another resource, a third party's too, that asks for a write the module has no row for is refused, and the `Do` fails with `ErrForbidden`.
  The writes a Hook asks for inside a handler's `api` call are judged unmarked.

### A fact a module checked itself

A module that checks a fact with its own code (a code it sent, a one-time password it verified) writes the result as itself, and no table decides it.
`Handler.Confirms` lists the actions of the handler's `Only` that confirm such a fact (`z0.Need{Resource, Op: action}`). The handler's own write of one is admitted before any row is asked, so it needs no row, allow or deny, and no `Need`. The app's tables stay about people.

It is admitted only when all of these hold. Its `Only` owner is the request's handler; and each of the others, when it does not hold, sends the write to the rows:

- **The write is a PATCH of that action**: a route to it, `Tx.Action`, or a PATCH whose edge is that action. A PUT that makes the edge goes to the rows.
- **Nobody is behind the request**: no actor, no agent, the kind `unknown`, and not a visitor. `AsHandlerFor` with a person, an agent or the empty principal goes to the rows.
- **It is an outer write**: a Hook's write inside the module's `Do` goes to the rows.
- **The record holds no effect of another action** of the resource: another action's Input or edge goes to the rows.

What stays:

- A missing record is still 404, and the version, the key check of `Only` and the check of the token still run.
- An action of `Only` that is not in `Confirms` (an administrator's `disable`, an `invite`) is judged by the rows, so give it a row and list it in `Needs`.
- New refuses a `Confirms` entry that is a write operation, or is not in the same handler's `Only`.

### The record in an aggregate

A condition in the `where` of an aggregate may compare with a field of the record asked. So "a member of the team of this record" is an input of data, read by the row as `{"field": "$input.member", "gte": 1}`:

```json
{"name": "member", "value": {"count": {"resource": "membership", "where": {"all": [
  {"field": "team_id", "eq": {"ref": "$record.team_id"}}, {"field": "user", "eq": {"ref": "$actor.id"}}, {"field": "active", "eq": true}]}}}}
```

- **Where it stands.** The reference is the value of a comparison (`eq`, `gt`, `gte`, `lt`, `lte`), the related field on the left, nothing else: not an `in`, a row or an input that reads no record.
- **The field** exists on the resource and is of the kind of the related field, and a Secret field is refused. An order needs an int, a decimal, a time or a date on both sides:
  `{"field": "approval_limit", "gte": {"ref": "$record.amount"}}` is "a seat whose limit covers this amount". Two decimals are compared as the numbers they are, whatever the scale of each column.
- **A NULL on either side matches nothing**: a record with no team is read by nobody, a membership with no team grants nothing, and a seat with no limit approves nothing.
- **A list and a get** run it as one correlated subquery in the statement of the scope, so a record the rule refuses can be neither counted, filtered nor ordered. The aggregate counts as one in the bounds.

Take a resource `payment` with an edge to its `invoice`, and a rule by which whoever is signed in records one. By it whoever wrote the invoice may pay it too.
These two members, added to the table of `payment`, refuse that. Whoever may pay needs a row to read the invoice:

```json
{"inputs": [{"name": "mine", "value": {"count": {"resource": "invoice", "where": {"all": [
  {"field": "id", "eq": {"ref": "$record.invoice_id"}}, {"field": "created_by", "eq": {"ref": "$actor.id"}}]}}}}],
 "rows": [{"key": "not-my-invoice", "then": {"effect": "deny"}, "when": {"all": [
   {"field": "$request.action", "in": ["create", "update", "patch"]}, {"field": "$input.mine", "gte": 1}]}}]}
```

**Which record is judged:**

| The write | The record |
|---|---|
| a create | the new one |
| an update, a patch and a named action | the new one and the stored one (a patch is the stored record merged with the patch) |
| a delete and a restore | the stored one |
| an item of a `/batch` | what the items before it wrote, in the same transaction, which is also where the related records are read |

**`{"ref": "$actor.id"}` against a reference field** is also the value of `eq` or `in`, `id` included (`record.id eq $actor.id`: the record the actor is).

- An actor id that is a UUID is compared in lower case, as a reference is stored. One that is not a UUID names no record: it is bound as the nil UUID, which no record holds, so an allow row matches nothing and a deny row still fires on a NULL reference.
- **A client may choose the id of a create**, except on a resource that declares `Actor()` (a flow, a user, a key): z0 draws their ids, so no record of another resource can wear an actor's id.
  So `record.id eq $actor.id` names the actor's record on those resources. On any other it does only where create of that resource is the provisioner's, or its create row says `id eq $actor.id`.

## What stays code and why

A policy kept as data leaves no rule of who may do what in Go. What remains is mechanism, each part with the reason it cannot be a row:

- **Fail closed**, because a missing or broken table must never read as permission.
  - A resource with no table in force is closed (403 over every road), a table that cannot be computed refuses, and a head that cannot be read refuses.
  - With no version in force every resource is closed, and the way in is the first tables.
  - The assembly gives every resource the one judge before the app serves. So no public way of building an app (`z0.New`, `z0.Run`, a public `Route`, the batch, MCP and the named actions) reaches a resource with no table.
- **Attenuation of a key.** The rows of `api_key` say who may mint; the code only limits what a row can grant, because a row that could widen a key beyond its maker would make the mint a way round every other row.
  - A key's scopes and audiences stay within its minter's at the mint, and its kind is never above its minter's and never `person`.
  - A minter reached through an agent never mints (the chain is not recorded on the key), and a key never makes a key.
  - The fresh login of a mint (a login older than 10 minutes gets the 401 step-up) is the module's too.
- **The question of a settings write**: the Hook of the settings resource asks the rows about a write first (`z0.ErrAsRule`) and answers the same 403 for every key, so the answer does not tell which keys are Redacted or exist.
  Who may write which key, and who reveals a Redacted value, are rows; the scope of a write is the one core derives for the operation.
- **The first tables and the order of an activation**: `activate` is judged by the table in force before it, never by the candidate, and the first tables are put in force by z0 at the start. A table cannot say this about itself.
- **The actions of other modules** (`cancel` of an `approval_request`, for one) are ordinary actions judged by the rows of their resource, never the module's code.
  `$request.action` is the action's name, whatever the route (the edits the hook makes with it are asked as the action), and a deny row that fires on it refuses it.
  Who may cancel, how many votes count, who must be apart from whom and whether the caller is a person acting for themselves are rows.
  A deny row that cannot be decided (a NULL) denies. A resource no table names is closed, so with no table in force nobody acts.
- **The start probe is a snapshot**: the check of a no-user request runs once at start, against the version then in force. An activation while a no-auth app is serving can open it with no restart; run an app that serves the public behind `WithAuth`.

## What a policy does not do

- **The ceiling of the core: a bounded tree of conditions.** What a table allows for an action is an AND of conditions, and `any` (OR) and `all` (AND) nest inside it. A table that needs more is refused when it is saved.
  This is the one statement of these bounds, and the numbers are tuning, not promises.

  | For each action | At most |
  |---|---|
  | levels of nesting | 4 |
  | conditions: every node of the tree, an `any` and an `all` too, a `not`, and a set value | 327 |
  | aggregates or lists that name the record judged, or read one that does | 16 |
  | steps of a `path` | K, `z0.policy.path_depth`, default 64 |

  - **What counts.** A read of nothing but the actor and the request counts only its conditions. A read used in several places counts once, but one whose copies written out, each input it reads in full at each use, pass 327 nodes is refused too.
  - **A permission table has no row limit**: its rows are bounded by these, for each action, and its document by 256 KiB.
    That is the document as saved, each number counted as the store writes it, its exponent written out (`1e999` counts 1,000 bytes), so neither the judge nor an evaluate measures the stored version again.
  - **A value table has no row limit either.** Its document is bounded by 256 KiB, and the reads its rows make by 16 reads and 327 conditions, counted at save over all its rows, so a price list of literal rows saves at any length.
    Each row counts with its inputs written out in full: its distinct reads, nested ones and those of nothing but the caller's inputs too, and, for a row that reads, all its conditions. A read two rows share counts in each, as an evaluate asks it for each row.
  - **The parameters of a statement.** Within 256 KiB a table cannot bind PostgreSQL's 65,535 (327 rows of a 200-value `in` take 284,136 bytes). A statement over them, a scope with its filters, is refused 422 `too_many_parameters` by the store.
  - A `not` is three-valued like SQL: `not` of a NULL is NULL, so a NULL is outside what an allow row keeps, and a deny row fires on it too.
  - There are no per-grant attributes: "does grant A cover grant B" is a question for your own code, not a runtime need of the core. See "Own, shared or covered by a grant".
- **Accepted disclosures.** These stay:
  - A delete counts every live record that names the one deleted, the ones the actor cannot see too, so a 409 `referenced` can tell that an invisible record exists (check B).
  - A create that carries an id of its own, which exists outside the actor's reach, answers 409 `unique_conflict`.
  - A `Unique()` field, a one-to-one edge or a unique tuple (`Indexes()`) tells an actor the same.
    A create, an update, a patch or a restore with a value, or a pair, that a record they cannot see holds answers 409 `unique_conflict`, and any other value is accepted.
  - **A `Unique()` value is global.** For a value that is unique within a company, declare a unique tuple that includes the company (`Indexes()` with the edge to it).
    The per-company index costs little: 30 MB against 21 MB at 1,000,000 rows, at the same speed.
- **A record whose edge names a target that has left the actor's reach** can still be read, patched and deleted. A write that keeps the edge reads nothing of the target, and one that names it answers 400 `unknown_reference`, as for an absent target
  ([relations.md](relations.md#a-target-that-leaves-the-scope)).
- **A table cannot tell a deleted record from a live one.** No row field says `include_deleted`, and `deleted_at` is not in the
  vocabulary of a resource: the rows that judge a live record judge a deleted one, by its other fields. So a list with
  `include_deleted` and a get agree on every record (what a list shows, a get answers 200, and what it leaves out, a get refuses
  as it refuses an absent id), and a table cannot hide the trash from an actor who may read the live records.
- **A write answers with the whole record. Keep what a write is allowed inside what a get is allowed.** A table that allows a write on more records than it allows a get lets the actor read what they changed: a patch of a record they cannot get answers 200 with it.
  Then the status of a write (200 or 400 against 404) gives the record away, not only the body it returns, and a record the actor cannot get is no longer indistinguishable from an absent id.
- **A closed resource answers GET 403 but a write to an id 404.** A resource with no table while another has one, and a table
  that denies everything, refuse a get, a list and a create with 403; a patch, an update, a delete or a restore of an id
  answers 404, since the actor can get nothing there (the same as an absent id).
- **A restore asks the table as a restore**: with the action `restore` and `IncludeDeleted` false, `$old` the deleted record and `$new` none. The record it makes live is not tested again.
  - If the table refuses it, the answer is 403 when a GET of the deleted record would return it (the get with `IncludeDeleted` shows it), else 404, as for an id that is not there.
    So a table that refuses every read of deleted records makes a deleted record as absent for a restore, an update, a patch and a delete.
  - A restore that the table allows on a record the actor cannot read still reveals it (200 against 404): keep what a write is allowed inside what a get is allowed.
- **A table that reads can leak through its answer.** An aggregate reads raw: a table whose answer differs for a user
  because of a record that user cannot see (a membership of someone else's) shows that record's existence by the answer.
- **Malformed bodies are answered first.** A body that is not valid for the resource (a missing field, a value of the wrong
  type) is a 400 before any table is asked, also on a closed resource: the 403 is for a request that is valid.
- **A document offers a control only when the table would not deny it now.** For each record a hypermedia document draws, the table is asked for each of its write controls, read-only and in the snapshot of the read.
  A document draws a get, a list, an `_embedded` target, and the answer of a write, in a snapshot taken after its commit.

  | Control | What is asked |
  |---|---|
  | `update`, `patch` | `$new` equal to `$old`. An absent control means the table denies the unchanged write, so a row that denies by what `$new` changes may hide an edit it would allow |
  | `delete`, `restore` | as the table sees them |
  | `create` of the collection | with no `$new` |

  - A denial, or a record the table leaves out, leaves the control out. An error and `InsufficientScope` keep it, so a client that sends the request gets the 403 that carries the step-up.
  - **The offer is no promise.** The probe runs no Hook, so a control that a hook would refuse (with a 422, or with the 403 of `z0.InsufficientScope`) is offered, and a hook, a unique index, a stale version or the clock can still refuse the write.
  - The table is asked once for each control of each record, and each aggregate a row reads is a read. A plain JSON read asks nothing, and a document with controls never answers 304 on its version tag.
    <!-- ponytail: one read per distinct peer record per list; a batched read of the peers would make it one per list -->
- **What the controls cost.** One run of `TestHypermediaListCost` (`-args -listcost=postgres`, internal/decision/apptest), on a local PostgreSQL 18 over HTTP, on a laptop that was not idle (load average about 9).
  The table has one allow row (the actor made the record), and the resource six fields with three or four write controls per record.

  | A list of | Hypermedia | Plain JSON |
  |---|---|---|
  | 20 records | 11 ms | 0.9 ms |
  | 200 records | 133 ms; it moved between 84 and 133 ms in two runs of 10 | 3.8 ms |

  - The one read of the stored record that the controls of a record share is about 29% of the samples of a CPU profile, and the field mask about 10%; the rest was not split further. The read is a PostgreSQL round trip each, so it grows with the latency to the database.
  - The judge builds the vocabulary of a resource once, at assembly, not for each question. Before that a list of 20 took 21 ms and one of 200 took 216 ms (the same test and machine).
    Figures of other schemas, such as the 1.9 and 3.8 ms of an earlier plain JSON bench, are not comparable.
- **An idempotent replay shows only what a GET would.** A write repeated with the same `Idempotency-Key` of the same actor and the same request is sent its stored answer only if a GET of that record by the actor would be answered now.
  The same request has the same `If-Match` version too: a different one is `422 key_reused`, decided first.
  - The table is asked once as a get (once for each resource of a `/batch`). A denial, an error, or a resource with no table is `403 forbidden`, and a stored record outside what it allows is `404`, the answer of a GET of an absent id.
  - In a batch every record is tested by the table of its own resource, and one refusal refuses the whole replay, without saying which item.
  - A refusal keeps the key, so the replay answers again once the actor may get the record.
  - **The stored snapshot is tested, no row is read.** A record that was deleted or moved since still replays its first answer, so that a client that lost the answer to a create does not create twice.
  - The table asked is the get's, so under a table that allows the write and denies the get (a write-only resource) the replay of an answer that shows a record is `403` at once.
  - **An answer that shows no record is sent as it was kept.** For the `204` of a delete asked in plain JSON the table is not asked, so an actor who may no longer get or delete the record still learns that their own delete was done.
    A token whose scopes are checked and that lacks the delete scope of the resource is `403 insufficient_scope`.
    The same delete asked in hypermedia shows the record and is tested as above. A delete inside a `/batch` keeps no record, and nothing is asked for it.
  - No hook, field check or write row runs on a replay.
- **The anonymous actor has one key space.** Every unauthenticated client is the actor `""`, so two of them that send the
  same `Idempotency-Key` with the same request share one stored answer, if the table for `""` allows it.
- **A policy is not authentication.** The actor is what `WithActor` put in the context. An application that does not call it
  has the anonymous actor `""`, and its table decides what that means.
