# Flows: `contrib/flow`

A flow is data: a name, and versions, each one an immutable JSON definition of nodes. The module checks every definition with one validator
that answers every fault at its JSON pointer, so an AI repairs a draft in one round. A version carries, written by the server and never
changed by a body, who published it, what it may call, whether that is high impact, and the scopes it may use. This release stores and checks
flows; nothing runs them yet. Experimental.

```go
schemas, err := flow.Schemas(schema.All) // the app's schemas and the module's; the catalogue of the app is what a definition is checked against
z0.Run(schemas, append(flow.Options(), policy.Options(...)...)...)
```

The module has no SQL of its own and no rule: its resources are closed until a policy engine (`contrib/policy`) rules them, and the moves
`publish`, `activate`, `renew` and `adopt` are refused (closed, never open) where no engine judges `flow_version`. Who may do each is the rows of the policy in force.
`flow.Schemas` refuses an app schema that has one of the module's names, and one catalogue is held per process.

## The resources

| Resource | What it holds |
|---|---|
| `flow` | `name` (unique, `[a-z][a-z0-9_-]*`), `title`, `description`, and the head `active_version`, written only by the `activate` and `retire` moves of a version of this flow. A flow with a head is not deleted. |
| `flow_version` | `flow`, `definition`, `digest`, `reason`, `status` (`draft published active retired discarded`), the stamps below, `adopted_from`. An edit is a new draft, never an update. Only a draft is deleted. |
| `flow_run`, `flow_step` | read by a client, written only by the engine: the handler named `flow.HandlerName` (`"flow"`) through its `api`, whose requests carry `Request.Internal` and `Request.Handler`. A client, another handler, a hook's `Writer` and a request sent with `z0.WithoutInternal` are refused. |
| `flow_connection` | `name`, `adapter`, `config`, and a `secret` that no read, list or event returns. A node names a connection by `name`. |
| `flow_task` | something a person settles (`stuck`, `parked`, `expired`); the move `resolve` (input `reason`) stamps `resolved_by` and `resolved_at` from the request. |
| `flow_trigger` | what starts a flow; its principal is stamped from the request that set it. |

A flow cannot call the module's own resources: they are not targets (`unknown_target`).

## The definition

```json
{
  "schema": 1,
  "on": "order",
  "nodes": [
    {"name": "capture", "kind": "call", "target": {"resource": "order", "control": "pay"},
     "compensate": {"resource": "order", "control": "ship"}},
    {"name": "send", "kind": "call", "after": ["capture"], "target": {"resource": "order", "control": "ship"},
     "retry": {"max": 3, "backoff": "5s"}}
  ]
}
```

At most 256 KB and 100 nodes. Unknown members are refused at any depth and a repeated key is refused. `on` names the resource whose record is
`$trigger`; `input` declares `$input` (`[{"name": ..., "kind": ...}]`). A node has a `name` (`[a-z][a-z0-9_]{0,39}`), a `kind`, and may have
`after` (earlier nodes only: the order of the list is the topological order, so a cycle cannot be written), `disabled`, `ui`, `note`, `sample`,
`connection`, `retry` (`max` 1 to 10 is required; `until` a condition; `backoff` a duration), `timeout`, `on_error` (`fail`, `continue` or a later node)
and `compensate` (at most one, on a `call` only).

| Kind | Members |
|---|---|
| `call` | `target` `{resource, control}`, both literal and a control of the app; `input` `{field: value}`, a value being a literal, `{"ref": "$trigger.f"}` or `{"now": "-72h"}`, checked against the target's field. |
| `wait` | `delay` or `for` `{resource, where}`; a `for` needs a `timeout`. |
| `switch` | `cases` (1 to 16 of `{when, then}`) and a required `default`; `then` and `default` name later nodes. |
| `fn` | `func`, a registered function; none is registered in this release, so every `fn` is refused. |

Durations are hours, minutes and seconds (`1h30m`, `45s`), more than zero and at most 90 days. A condition is the condition grammar of
[docs/policy.md](policy.md), judged in flow mode: no `exists`, no Secret field, every reference declared (`$trigger`, `$input`, `$actor`,
`$steps.<earlier call node>`). In a `switch` the atoms test the trigger's record; in `retry.until` the record the call answers; in `wait.for.where` the waited resource's.

Not in this release: `each`, sub-flows, parallel branches, AI steps, `decide`, expressions. A node of one of those kinds is `not_supported`.

### The answer of the validator

One refusal holds every fault, not the first: the `errors` member of the 422, each `{field, code, detail}` with `field` the JSON pointer into the
record (`/definition/nodes/3/retry/max`) and `detail` saying what is allowed (core keeps the first 20; `flow.Validate(def)` returns them all). The codes:
`syntax duplicate_key unknown_member schema too_large bad_name duplicate_name after_not_earlier unknown_node retry_unbounded retry_max wait_no_timeout
bad_duration target_not_literal unknown_target compensate_many compensate_on_wait switch_cases switch_no_default then_not_later not_supported
unknown_function unknown_connection`, and the codes of conditions (`not_refused`, `exists_in_flow`, `secret_field`, `unknown_path`, `kind_mismatch`...).
The same function runs at create, at `publish` and at `activate`.

## Publish, activate, renew, adopt

- **publish** (`draft` to `published`): the validator runs against the catalogue now, and the server stamps `published_by` (the actor), `published_via` (the agent
  acting for them, if any), `published_kind`, `published_token_kind`, `published_scopes` (the token's), `published_at`, `published_request`,
  `allow_list` (every call and compensate target, and the reads of the definition: `<resource>.list` for a `wait for` and `<resource>.get` for the trigger resource `on`, sorted;
  the module's own resources are not readable by a flow), `high_impact` (a target is a high-impact control), `scopes` (the publisher's scopes cut down to what the allow-list
  needs; a scope the publisher lacks is not a refusal here, the run is refused at the step) and `connections` (each connection a node names, as `name`, `id` and a SHA-256 of its adapter and its
  non-secret config: the secret is left out, so a rotation is legitimate). The publisher is the principal of the request, never a writer of the draft: an agent that
  writes the draft and a person that publishes it make the person the publisher. A body that names any of these, on any write, is refused (`server_field`).
- **activate** (`published` or `retired` to `active`, high impact): `confirm_digest` must be the version's `digest` (the person confirms this definition); the validator runs again and
  the `allow_list`, `high_impact` and `scopes` must equal the stored ones, and the connections must still be what they were at publish (another adapter, other config, a row deleted and made
  again under the name), else `catalogue_changed` naming the connection: a changed connection needs a new version (adopt, publish, activate). The version becomes the head of its flow and the previous head is retired.
  A version whose authority expired is not activated.
- **authority expiry**: `authority_expires_at` is `published_at` plus the setting `flow.authority.ttl` (1 hour to 365 days, default 90 days; `flow.WithAuthorityTTL` sets the default
  where the setting has no override; register the setting with `flow.Options()`).
- **renew** (`active`): the same actor that published, with a fresh request, re-stamps the token kind, the request and the expiry from the token they hold now; `published_by` stays. A renewal never widens: `scopes` and
  `published_scopes` are what they were, within what the renewing token holds (a scope regained since is not added), and a catalogue that changed what the version calls refuses it (`catalogue_changed`). A publisher whose token held a wildcard scope and who renews with explicit scopes ends with `scopes` empty (the stored wildcard is not held by the new token): the version fails closed at the step, and a new version restores it. Anyone else is told to adopt. The move has no state of its own, so each renewal flips the field `renewal` between `a` and `b`: send either.
- **adopt** (`published` or `active`): another person takes the version over: a new draft of the flow with the same definition and `adopted_from` set. They publish it (the stamps are theirs) and activate it. The adopter is the only writer the core records of the copy, so the copy carries `adopted_from_authors`
  (every writer of the version it was taken from, its moves included: the publisher, the activator and earlier adopters, as `actor` and `via`, and, for a copy of a copy, the whole chain; set by the module, never by a body): the policy engine counts them as writers of the copy, so
  where the meta rows ask the activation to be apart from the writers, neither the author nor the adopter nor anyone who approved the source activates it. This fails closed: a copy needs a person who touched none of its chain. `apart` separates the recorded writers, not the origin of the text: a definition pasted into a new draft is written by whoever pastes it. The version
  taken keeps its stamps and definition; only the field `adoption` flips between `a` and `b`.
- **retire** (`active`) and **discard** (`draft`) take authority away. Like every move of the module they are judged by the meta rows of the version in force (`flow.retire`, `flow.discard`) and by the
  deny rows of its tables; an activation retires the previous head, and the engine judges that write as `flow.retire`, so rows that list `flow.activate` without `flow.retire` refuse every activation over a head
  (the check flags such a document). A class of the meta rows that asks more than one confirmer refuses every move of the module that it governs (none gathers confirmations yet).
- **resolve** (a task, `open` to `resolved`): `reason` is required (1 to 500 characters; `reason_required`); `resolved_by` and `resolved_at` are the request's.
- **a connection a version names** is bound to it at publish, so the people who may write a connection row cannot change what an approved flow does. Deleting a connection that a version names is not refused here:
  the run of a version re-checks the binding (the same id and hash) before it sends to the connection, and a changed connection parks the run (a later release).
