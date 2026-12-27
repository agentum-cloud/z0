// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package z0 serves a business application from a declaration of its data: the web API with its OpenAPI 3.1 description, links and actions in the
// answers, an MCP server for AI agents, rules, workflows and an explorer.
//
// Start with the [quick start], or with an [example].
//
// # Declare your data
//
// A resource is a struct that embeds [Schema] and lists its [Field] values. This is an order, and what can be done to it:
//
//	type Order struct{ z0.Schema }
//
//	func (Order) Fields() []z0.Field {
//		return []z0.Field{
//			z0.String("number").MaxLen(100).Unique().Filter(),
//			z0.Enum("status").Values("new", "paid").Default("new").Strict(),
//			z0.Int("total").Min(0).Optional(),
//		}
//	}
//
//	func (Order) Actions() []z0.Action {
//		return []z0.Action{z0.Act("pay").Sets("status", "paid").From("new")}
//	}
//
// It is served at /orders. A resource may also have edges to others ([To]), a [Hook] that fills or refuses a record, and files ([File]).
// See [declaring data].
//
// # Run it
//
// The tool of this module lists the types of a package, from a directive in main.go:
//
//	//go:generate go tool z0 generate ./z0/schema
//
//	func main() { z0.Run(schema.All) }
//
// [Run] reads the command line: it serves the API, prints the tables, plans migrations and more ([operating]). [New] gives a [net/http.Handler]
// for a server of your own.
//
// # What every record has
//
//   - an id (a UUID v4), a version, and who created and last changed it, and when;
//   - a write names the version it read (If-Match), so an old copy never overwrites a newer one;
//   - a write sent twice within a day with one Idempotency-Key is made once;
//   - a delete hides the record, and a restore brings it back.
//
// A list takes filters, a sort and a cursor, for the fields that say Filter and Sort. POST /batch makes up to 100 changes in one transaction.
// Errors are RFC 9457 problems.
//
// # Say who may do what
//
// Rules are data, not Go: a table of rows for each resource, read in the transaction of every request, whether it comes over the API, a batch or MCP.
// A resource with no table in force refuses everything. An owner puts one in force and changes it, on a screen or through the API.
// [WithSeed] gives first ones: of a test, or where a [Need] asks for a row at the start.
// See [rules].
//
// # Know who is asking
//
// [WithAuth] checks a bearer token by a verifier of yours or of contrib/identity, a module with passwords, passkeys, a second factor, API keys and an
// OAuth and OpenID provider. See [signing in].
//
// # Act on what happened
//
// A workflow is data too: it starts from a write, a date or a schedule, waits for days, and can undo the steps that say how ([workflows]). For Go of your own, [WithPlugin]
// hands each write you name to a [Handler] as an [Event], after the commit and at least once ([events]).
//
// # Stability
//
// z0 is before v1.0.0: the Go names may still change, but for the few that [stability] lists as Promised. That page says the same of the routes, the
// commands and the tables, and names the test that holds each.
//
// [quick start]: https://github.com/agentum-cloud/z0#try-it
// [example]: https://github.com/agentum-cloud/z0/tree/main/examples/orders
// [declaring data]: https://github.com/agentum-cloud/z0/blob/main/docs/schema.md
// [operating]: https://github.com/agentum-cloud/z0/blob/main/docs/operating.md
// [rules]: https://github.com/agentum-cloud/z0/blob/main/docs/policy.md
// [signing in]: https://github.com/agentum-cloud/z0/blob/main/docs/auth.md
// [workflows]: https://github.com/agentum-cloud/z0/blob/main/docs/flow.md
// [events]: https://github.com/agentum-cloud/z0/blob/main/docs/outbox.md
// [stability]: https://github.com/agentum-cloud/z0/blob/main/docs/stability.md
package z0
