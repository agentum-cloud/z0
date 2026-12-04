# examples/settings-approval: the settings module under the policy engine

An application of `contrib/settings` whose policy is data: who proposes, confirms and reads a setting is `policy/seed.json`, put in force at the
first start. A module of its own, like `examples/orders`.

- `shop.api.page` is high impact because the document lists it (`high_impact`): a new value is a proposal, and a person other than who proposed it
  (and never an agent) confirms. `shop.api.burst` is high impact because its declaration says so; the document does not list it and cannot lower it.
- `shop.net.hosts` is Redacted: a deny row hides it from a token without `settings:reveal`. The engine refuses to start an app that holds the
  settings resource with no such row in force.
- `shop.api.max` is an ordinary setting: it applies at once.

The seed holds meta rows that let only a person approve (admins alice and bob) and the rows of the settings. In it the `apart` of the classes
`widens` and `meta` is true (the four eyes of a settings confirm; a class that asks two approvals, which a settings confirm cannot gather, would leave it unconfirmable; and a
version that changes the meta rows is judged as `meta`, so that class must ask at least what `widens` asks, else one admin alone could take a key off
`high_impact` or drop the reveal row inside a meta change), and `shop.api.page` is added to `high_impact`.

The login of `login.go` is a trial: the bearer token names the caller (alice and bob are persons, carol may also reveal, viewer only reads, bot is
an agent, viabot is alice acting through bot). Put your own login in its place.

`go test ./...` runs against PostgreSQL (`Z0_TEST_PG`, skipped when none answers).
