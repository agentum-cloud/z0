# examples/settings-approval: the settings module under the policy engine

An application of `contrib/settings` whose policy is data: who writes, proposes, approves, confirms and reads a setting is `policy/seed.json`,
the decision tables put in force at the first start (`policy.WithSeedFile`). A module of its own, like `examples/orders`.

- A client writes a setting directly, or proposes (`proposal: set` with `proposed_value`, or `proposal: reset`). A confirm applies the stored
  proposal, never a value of its body. The rows decide which keys may be written directly.
- `shop.api.page` and `shop.api.burst` are listed by the deny rows `needs-approval*`: a create, a patch, a delete or a restore that would change
  the value in force is refused. They change by a proposal that another person approves (`POST /setting_approvals`, naming the `record_version`
  they read) and confirms. The row `approvals-missing` counts the approvals of the version the confirm applies, so an edit after the approval
  leaves it counting nothing; `stale-version` refuses an approval of any other version, and of a Redacted setting by a caller without `settings:reveal` (the same answer as for an id that is not there: an approval tells nothing of a setting the caller cannot read); `own-proposal*` keep the proposer from approving or confirming.
- Only a person acting for themselves approves, confirms or rejects; the row `proposer-withdraws` lets the proposer withdraw their own proposal, an agent included. A DELETE of a pending proposal ends it, so the row `pending-delete` refuses it as it refuses the reject.
- A reset of a listed key goes by a proposal (`proposal: reset`, approved, confirmed): the setting is then inactive and its approvals stay readable. A DELETE of an override that approvals name is 409 `referenced`.
- `shop.net.hosts` is Redacted: a deny row hides it from a token without `settings:reveal`.
- `shop.api.max` is an ordinary setting: it applies at once.
- `settings force` (the operator's command) is outside the rows by design; it bumps the version and clears the proposal, so approvals made
  before it apply nothing.

The login of `login.go` is a trial: the bearer token names the caller (alice and bob are persons, carol may also reveal, viewer only reads, bot is
an agent, viabot is alice acting through bot). Put your own login in its place.

`go test ./...` runs against PostgreSQL (`Z0_TEST_PG`, skipped when none answers).
