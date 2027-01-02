# The audit trail

`contrib/audit` keeps one row for every committed write of the app's resources, in the transaction of the write: **the row exists if and only if the write committed**. A refused write, a retried attempt (after 40001) and a rolled-back `Do` leave nothing.

It is Experimental, a module of its own ([stability.md](stability.md), section 9). It holds no Hook and runs no code at a write: a trigger it prints writes the row, and core tells the trigger who wrote and what the write was.

```go
z0.Run(schema.All, append([]z0.Option{audit.Plugin(audit.Of(schema.All))}, myOptions...)...)
```

`audit.SQL(schema.All, off...)` prints the migration file:

- the function `z0_audit()`;
- one `AFTER INSERT OR UPDATE OR DELETE` row trigger for each stored resource of the list, but `audit` itself and the names in `off`.
  An edge may lead to a resource that is not in the list, a module's (`identity.User`);
- triggers for decisions and flows. Requests and votes keep their authors in the records themselves and have no trail triggers.

For protected databases use `audit.BusinessSQL` for application triggers. The installer owns the triggers on platform tables.

**To install it**, copy the file into the migration directory and run `migrate hash`, as for any hand-written file ([schema.md](schema.md), "Migrations and the check at start").
The statements are idempotent: print it again when a resource is added, and keep the new file.
`audit.Audit` is the resource `audit`, whose table is `audits`: the declaration (`z0 ddl`) makes it.

### What the start says

Without the triggers the application serves and writes, and its trail is empty. So each start compares the database with what `audit.SQL` prints for the resources the app serves, those of the modules too, and warns in the log:

- of each resource whose trigger is missing, is off, calls another function, does not run at every write, or was made for other fields: it lacks one that the resource has, or keeps one that is a `Secret` or a `Digest` now.
  A field more is no fault: it is of a version of the application beside this one;
- of a function `z0_audit()` that is missing, is another than this release prints, or is set to write into the `audits` of another schema than the application reads.

More than three resources with one fault are one line, which names them all. The repair is the same for each: print `audit.SQL` again, with the resources that are named, and apply it as a migration.
If you write your own trail generator, import `slices`, `github.com/agentum-cloud/z0` and its `contrib/identity` and `contrib/settings` packages in `z0/trail/main.go`.
Include only the modules you use. Skip a type already in `schema.All`, such as an extended user.

```go
records := slices.Clone(schema.All)
for _, s := range []z0.Interface{identity.User{}, identity.OAuthClient{}, settings.Setting{}} {
    if !slices.ContainsFunc(records, func(r z0.Interface) bool { return z0.ResourceName(r) == z0.ResourceName(s) }) {
        records = append(records, s)
    }
}
sql, err := audit.SQL(records)
```

Use `audit.BusinessSQL(records)` on separate logins. Run `go run ./z0/trail` and apply the output as a new migration.

**A trail of some resources alone** takes the same arguments as `audit.SQL`. Startup and `check` also name missing triggers on the installed modules' people, clients and settings. A resource of your own called `user` has no special treatment.

```go
audit.Plugin(audit.Of(schema.All, "note")) // the trail is of these resources, and notes are left out
```

**To refuse the start when the declared trail is incomplete**, add `audit.Required()`.

- Missing triggers for the three module resources above remain warnings, even with `Required`. Settings values stay out of the trail.
- The start and `check` both inspect triggers. An explicit exclusion of a module resource above gives a warning.
- A version that adds a field starts only after its migration of the trail. Apply that before the switch, as [Deploy](deploy.md#every-version-after-it) says.
- A role with `session_replication_role = replica` runs no trigger of the application, and the start does not see it.

**Where the start cannot look**, it says so and why: "cannot tell whether the trail is whole". The role of the application needs `SELECT` on `pg_catalog.pg_trigger` and `pg_catalog.pg_proc`, which every role has until somebody takes it away.
That is one warning, and the application starts. With `audit.Required()` it refuses the start, whatever the reason is.

A warning is no proof that nothing was lost: a write that was made while a trigger was away has no row, and none is made later.

## What a row holds

| Member | Holds |
|---|---|
| `resource`, `record_id` | the record written |
| `record_version` | the `version` the record has after the write; the rows of one record are its versions 1, 2, 3 with no gap (a filter field) |
| `op` | `create`, `update`, `patch`, `delete` or `restore` |
| `action` | the name of the declared action, when the write was one |
| `handler` | the handler or, for a Do as someone, the plugin name or `application`. A direct request leaves it empty |
| `request_id` | the request the write was part of: a Do's writes, a Hook's writes and a delivery's writes share the id of the request that made them; a Do of its own has an id of its own |
| `created_by`, `created_kind`, `created_via` | who wrote, as which kind, and through which agent: the settings `z0.actor`, `z0.kind` and `z0.via` ([schema.md](schema.md#the-actor-in-the-database)); none for a handler's write that has no actor |
| `created_at` | the instant the write stamped on the record (`updated_at`, and `deleted_at` for a delete, which leaves `updated_at` as it was), so a row of the trail and its event carry the instant of the request; a write core did not announce has no stamp and takes the `now()` of the transaction, raised to one microsecond above the record's own `updated_at` (never more than one second past `now()`, for `updated_at` is a column a raw writer can set) so that its row never sorts before the row that stamped the record. The rows of one record are ordered by `record_version`, then `created_at` |
| `changes` | a create: each field with its value; an update, patch or action: each field that changed, as `[old, new]`; a delete and a restore: `{}` |

**The history of a decision and of a flow** is its rows. A version of either is immutable, so what changed over time is the parent.
An activation leaves a row with `action` `activate` and `changes` `{"active_version_id": [old, new]}`, and the `record_version` is the revision the activation produced. Core's `decision` and `flow` hold no Secret field, and a test pins it.

**No revision is missing.** A write that moves the version of a record and no user field of it (the bump a `Part` child makes in its parent) leaves a row with `changes` `{}`. A write that changes neither leaves none.

**A `Decimal` is a number here** (`150.00`), as PostgreSQL writes it into JSON, and a text in the API (`"150.00"`). A program that compares the two makes both the same first.

A rule on audit rows can read `handler`. The original write still has the same `$request.handler` it had before. The outbox event carries the same `Kind` and `Via` ([outbox.md](outbox.md#what-an-event-holds)).

## Hidden fields

A row says who changed a field and to what, but for a value that it should not hold: there `{"changed":true}` stands, which says that the field changed, and not what to. It stands in the place of the whole field when the field is

- a `Secret` or a `Digest` field whose value the write changed: core compares the old value with the new one, opened, and names those fields
  in its announcement. The trigger cannot tell it itself (a Secret's column holds a fresh seal on every write), so a write core does not
  announce, the rewrap of a key rotation included, never names one, and a rewrap leaves no row. A Secret the write left as it was is not in
  `changes`;
- hidden by the policy: a field that some allow row of a get leaves out of its `fields`, in the table in force at the write, whatever that row's condition and whatever the writer sees.
  A reader of `/audits` may see less of the record than its writer did, and the row cannot mask inside `changes`. So the names are the table's: the union over its rows, the old record's and the new one's alike.
  Values stored before a later table stay as they were;
- of a resource that no row lets anybody get or list: every field of it. A row that lets a handler alone read it counts too, and then the values are kept;
- the `value` of a setting whose key is declared `Redacted`. Its `key` is there, a name and no value;
- any field of a write core did not announce, for its masks are unknown: raw SQL on a resource's table, a Part parent's bump, a write another trigger makes in the statement of an announced write.
  A write of that kind that changes no user field leaves no row. An announcement is for the one statement of its write: z0 clears it in the same batch, so a raw statement after an engine write in one `z0.Do` is not taken for it.

### A writer who may not read the record

The rules may let somebody write a record and not read it: a flow that adds people to a group, a person who approves an invoice that they see while it is new. Their row still says what they did. Each side of a change is looked at by itself:

| Side | It is in the row where |
|---|---|
| the new value | the writer may read the field on the record as it is now, or the value that is stored is the one they sent |
| the old value | the writer may read the field on the record as it was |

`{"changed":true}` stands for the other side, and once for the field when neither is there:

| The write | `changes` |
|---|---|
| a flow makes a member and may read none; a Hook fills `memo` in | `{"team_id":"7c9e…","user_id":"1b4e…","memo":{"changed":true}}` |
| a person approves what they see while it is new, and a Hook changes `memo` | `{"status":["new","approved"],"memo":["a",{"changed":true}]}` |
| somebody who may not read the record patches its `note` | `{"note":[{"changed":true},"b"]}` |
| an approval by somebody who sees the approved ones alone | `{"status":[{"changed":true},"approved"]}` |

**What counts as sent** is each member of the body, and the value that a declared action sets its field to. Of a create it is the Default of a field left out too, where a client may send that field; of a `PUT` it is not.

- It is compared with what is stored, after the Hook. A value that the Hook put in the place of the one sent is not in the row.
- A patch of a `JSON` field is merged into the value that is there, so it is in the row only where that value has no other member.
- What a Hook writes through its `Writer`, a cascade and a write of a handler are not what the actor sent: of a record that is kept from the writer they leave names alone. A step of a flow is the flow's own write.
- **So with what a module's code writes as a person** (`z0.As`): the code may have read what they may not, so none of it counts as sent. The sides that the person may read are in the row.
  A page of a plugin (`Plugin.Pages`) is another matter: what it sends through its `api` is the person's own request. Put no value there that you read around the rules.
- **An anonymous visitor is no actor**: a public form that nobody signs in to leaves names alone, unless visitors may read the record.
- A `Generated` field is never one that was sent. Declare a field so when a `BEFORE` trigger of yours rewrites it: the row has the value that is stored, and z0 cannot see that it is another than the one sent.

### Who learns what from it

**Whoever reads the trail** reads what was sent to a record, also to one that your rules keep from them. It is never a field that a row's `fields` leaves out, nor one of a resource that no row reads.
A record that a deny row keeps from everybody is another thing: some row reads its resource, so a value that is sent to it is in the trail.

**A writer whom you let read the rows of their own writes**, and not the record, learns from them:

- which fields their write changed, so also that a value they sent was there already;
- whether the value they sent is the one that is stored. A Hook that decides by something hidden whether to replace it so answers one question at each write, and so does the Default of a field that a create left out. A few patches of a `JSON` field find the names of its hidden members.

They never read the old value of what they patch, nor what a Hook made of it. A row belongs to the person: another program that acts for them, and sees less, reads the rows of all they wrote.

### To keep a value out of the trail

Decide it before you apply the `z0_audit()` that keeps what was sent: a row is never edited, so a value that is in one leaves it only by [an erase of its record](#who-may-read-it).

- **A field**: leave it out of the `fields` of each row by which its writers read the resource. The trail then has its name and not its value.
- **A new field, or one that has no value yet**, can be [`Secret()`](schema.md#secret). One that has values takes [two releases](schema.md#a-field-that-has-values-becomes-a-secret): the migration refuses the declaration alone.
- **A resource, out of the trail**: name it among those left out, in `audit.SQL` and in `audit.Of`, and drop the trigger it has.
- **A resource, from some readers**: a deny row in the table of `audit`, on its field `resource`.

## Who may read it

`audit` is a declared resource, judged by the rows of the policy like any other. The first table that comes with the module has one row, `audit-owners-read`: **the owners read the trail, and nobody else**.
An owner may change any rule, this one too, so the row gives them nothing they could not take. Everybody else gets a 403 of `/audits`.

In [z0 UI](ui.md#what-happened-to-a-record) whoever may read the trail finds on the page of each record who did what, and when. Nobody else's page says that there is one.

**An application that had the module before that row** keeps the table it has in force. The start saves the new one [as a draft](plugins.md#the-first-tables-of-a-plugin), and an owner reads it under Rules and puts it in force, or leaves it.

**What the owners read there is what everybody wrote**, also of a record that your rules keep from them. The values of [a field that a rule hides](#hidden-fields) are not in it. To keep the trail from the owners, or one resource out of it,
put a table in force that refuses it. To let more people read it an owner saves a new version under Rules and puts it in force.

**No row lets a request create, delete or erase a row**, and no code of the app touches the trail. `audit.Plugin()` registers the resource `Audit` and the handler `audit`, whose `Only` claims the create, the delete and the erase, so the engine refuses them before any row is asked.
The rows are never edited: the resource is Immutable. `audit.SQL` takes the list it is given: add `audit.Audit{}` to it.

**What removes a row.** Core's pass of retention (`z0_retention`, hourly) acts as that handler, if a row of the table of `audit` admits `$request.handler = audit` for the operation:

- it deletes the rows older than `z0.data.keep_for@audit`;
- it erases the deleted ones older than `z0.data.erase_after@audit`. Both are 0, never, by default.

**What an erase of a record masks.** The rows of a record are masked to names by the erase of that record: the trigger's DELETE branch keeps who and when, and writes one `erase` row.
Core itself masks `approval_requests.input`, its `reason` and those of its votes, and `flow_runs.input` in every erase, with or without this plugin ([schema](schema.md), "Erase"); the trigger masks only the trail.

**Copies kept by a flow.** Erasing a record leaves values in `flow_steps.outcome`. A call can keep a field as an output, a computation can
copy it into a cell, and an `each` can keep it in its list of items. The list can belong to another run whose input never named that record.
Treat the outcomes as separate copies when deciding what to keep and who can read them.

## What it does not record

- **A write that skips core's commit is not announced**: the redaction stamp and the purge. The trigger sees an update of the table and writes a row of names only; a row removed from the table leaves none (there is no `DELETE` trigger).
- A decision table's own history is its versions and the activations of its decision.
- A column a trigger of yours adds is not in `changes`: the fields are the resource's declared ones. A resource switched off with `off`, an Unstored resource, a [Private](schema.md#private-resources) resource and `audit` have no trigger.
- The function pins its `search_path` (`pg_catalog`, the schema the migration ran in, `pg_temp` last), so a temporary table named `audits` takes nothing.
- It is not a security boundary: any session that may write the table may write a row. The trail is made to say who did a thing; it is held by the grants of the database role as much as by the policy.

## Cost

The scan state of an `at` flow (`scan_reach` and `scanned_until`) is the engine's table `flow_scans`, which the trail does not keep (as it keeps no row of `flow_versions`, `flow_runs`, `flow_steps`, `flow_waits` or `flow_tasks`), so a pass leaves no audit row.

One `INSERT` into `audits` for each write, in the transaction of the write, and one `set_config` that rides the batch of that write (no round trip of its own).

Core never reads `audits`: its SERIALIZABLE paths scan none (TestNoCorePathReadsTheTrail), and the ids are v4, so the inserts of concurrent writes do not conflict.
**Keep conditions on `audit` to the request.** A row of the policy whose condition reads `audit` would make each write read the table every write inserts into.
