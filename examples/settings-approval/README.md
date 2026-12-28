# examples/settings-approval: the settings module under permission tables

An application of `contrib/settings` whose policy is data: who reads and writes a setting, who asks for an approval and who votes. A module of its own, like
`examples/orders`.

At first only the owners (`Z0_OWNER=alice,bob`) read settings. Redacted settings are hidden even from them. In person they can change the visible settings except `z0.data.keep_for` and `z0.data.erase_after`. No change waits for a second person.
What follows is a policy that an owner puts in force over that, by requests, as the tests do: this example has no screens. [docs/settings.md](../../docs/settings.md#a-change-that-needs-approval) shows its row `needs-approval`.

- `shop.api.page`, `shop.api.burst` and core's two retention keys `z0.data.keep_for` and `z0.data.erase_after` are listed by the deny row
  `needs-approval` of `setting`: a create, an update, a patch, a delete or a restore of one is refused (403, the row's key) unless the request
  cites an `approval_request` that has a vote of `approve` by an account that is no author of it. The retention keys are as strong as a delete and
  an erase: a window makes the pass delete or erase every record past it, so they are listed here. The other keys apply at once.
- The change is an ordinary request. The requester makes the `approval_request` (`POST /approval_requests` with `operation` such as
  `patch_setting`, the `record_id`, the `input` the run will send and `expires_at`), another person votes (`POST /approvals`), and the
  requester runs the change with the header `Approval-Request: <id>`. The request is for that operation, record, version of the record
  and body only, runs once, and a vote of an account that made it (the requester, or an agent they act through) counts nothing: the table
  counts the votes with `by_author` false.
- Only a person acting for themselves votes: the row `approve-person-only` refuses an agent and a person acting through one. An agent may ask,
  and a person approves. A vote is withdrawn only by who made it (`withdraw-own-only`); the requester cancels a request (`cancel-own`).
- `shop.net.hosts` is Redacted: the deny row `hide` (every action, `redacted` is true) refuses it to every account but carol, whom its condition
  spares (a deny row wins over every allow row, so the exemption is in the deny row); so alice cannot read, create or delete it, and a request
  to change a record she cannot read is answered as one for an id that is not there.
- `shop.api.max` is an ordinary setting: it applies at once.

The login of `login.go` is a trial: the bearer token names the caller (alice and bob are persons and the owners, carol is the one the `hide` row spares, viewer only reads, bot is
an agent, viabot is alice acting through bot). Put your own login in its place.

The app serves the settings resource, so it needs a key encryption key (`z0.WithKeyEncryptionKey`): 64 hex digits in `SHOP_KEK`, kept out
of git. An approval request of the Redacted `shop.net.hosts` keeps the digest of its value sealed under it.

`go test ./...` runs against PostgreSQL (`Z0_TEST_PG`, skipped when none answers).
