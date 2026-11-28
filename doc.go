// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package z0 serves a declaration of resources as an HTTP API with its OpenAPI 3.1 description, hypermedia and an explorer.
//
// A resource is a struct that embeds [Schema] and lists its [Field]s:
//
//	type Order struct{ z0.Schema }
//
//	func (Order) Fields() []z0.Field {
//		return []z0.Field{
//			z0.String("number").MaxLen(100).Unique().Filter(),
//			z0.Enum("status").Values("new", "paid").Default("new").Optional(),
//			z0.Int("total").Optional().Min(0),
//		}
//	}
//
// A new resource is a new file in the schema package, then go generate ./...: the tool of this module writes schemas_gen.go, the
// explicit list of every type that embeds [Schema], from the directive in main.go:
//
//	//go:generate go tool z0 generate ./z0/schema
//
// and the program runs the list (there is no registry):
//
//	func main() { z0.Run(schema.All) }
//
// CI keeps the list current with go generate ./... && git diff --exit-code.
//
// The resource is named after the type (Order is order, its plural is orders); a schema that has a Plural() string method names
// its own plural. Z0_STORE=memory keeps the records in memory.
//
// Every record has the system fields id (a UUID v4), version (its ETag), created_at, updated_at and deleted_at with the matching
// _by fields; a client cannot write them (but a create may carry its own id, a UUID v4) and a schema cannot declare a field of the same name. Delete hides a record and restore
// brings it back. A POST or PATCH sent with an Idempotency-Key is made once however often it is sent. POST /batch makes up
// to 100 changes, to any resources, in one transaction. Errors are RFC 9457 problems. A list takes filters (?total_gte=5), a sort (?sort=-total) and
// a cursor; which fields allow it is declared with Filter and Sort, and the indexes come from the same declaration.
//
// A resource may declare a Policy() [Rule]: who may see and change which records, decided inside the transaction of every request,
// REST, /batch and MCP alike; once one resource has a rule, a resource without one refuses everything (docs/policy.md).
//
// A resource may also declare a Hook() [Hook]: it fills or refuses the record of a create, an update and a patch before the rule sees it
// (docs/schema.md).
//
// [WithHandler] hands every successful write of the resources you name (of every resource when you name none) to a function of yours as an
// [Event], written in the transaction of the write and delivered at least once, retried with a back-off, so the function must do its
// effect once per [Event].ID. The function gets the app's API and writes back through it as an actor it picks with [WithActor], with the
// Idempotency-Key [Event].ID; a policy decides what that actor may do (docs/outbox.md).
//
// [WithMiddleware] wraps every path in a handler of yours, such as authentication that calls [WithActor]; it runs inside the Host check and
// the deadline, around every path.
//
// # Stability
//
// Until v1, a minor release may break the Go API; these do not change without a major release: the commands serve, ddl, mcp,
// migrate diff|lint|check|hash and exit codes 0 (done), 1 (could not do the work), 2 (the command line or the environment is wrong); the variables DATABASE_URL, Z0_STORE, PORT, Z0_LISTEN, Z0_ALLOWED_HOSTS, Z0_SCHEMA_CHECK,
// Z0_DEV_DATABASE_URL, Z0_ACTOR; -dir default z0/migrations; z0 init, z0 generate [-check], the file schemas_gen.go and its All; the media type
// application/vnd.z0+json, its control names and problem codes; the MCP tools open and run.
package z0
