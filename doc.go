// Package z0 serves a declaration of resources as an HTTP API with its OpenAPI 3.1 description, hypermedia and an explorer.
//
// A resource is a struct that embeds [Schema] and lists its [Field]s:
//
//	type Order struct{ z0.Schema }
//
//	func (Order) Fields() []z0.Field {
//		return []z0.Field{
//			z0.String("number").Unique().Filter(),
//			z0.Enum("status").Values("new", "paid").Default("new").Optional(),
//			z0.Int("total").Optional().Min(0),
//		}
//	}
//
// The program lists its schema types and runs them:
//
//	func main() { z0.Run([]any{Order{}}) }
//
// The resource is named after the type (Order is order, its plural is orders); a schema that has a Plural() string method names
// its own plural. Z0_STORE=memory keeps the records in memory.
//
// Every record has the system fields id (a UUID v4), version (its ETag), created_at, updated_at and deleted_at with the matching
// _by fields; a client cannot write them and a schema cannot declare a field of the same name. Delete hides a record and restore
// brings it back. A POST or PATCH sent with an Idempotency-Key is made once however often it is sent. POST /orders/batch makes up
// to 100 changes in one transaction. Errors are RFC 9457 problems. A list takes filters (?total_gte=5), a sort (?sort=-total) and
// a cursor; which fields allow it is declared with Filter and Sort, and the indexes come from the same declaration.
package z0
