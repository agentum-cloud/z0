// Package z0 turns a declaration of resources into a CRUD HTTP API, its
// OpenAPI 3.1 description and the PostgreSQL tables that hold the records.
//
// A resource is a plain struct value:
//
//	orders := []z0.Resource{{
//		Name: "order", Plural: "orders",
//		Fields: []z0.Field{
//			{Name: "number", Type: z0.String, Unique: true, Filter: true},
//			{Name: "total", Type: z0.Int, Optional: true, Filter: true},
//			{Name: "contact", Type: z0.Email, Optional: true},
//		},
//	}}
//
// From it, [Handler] serves the routes (list, create, get, PUT, PATCH, delete,
// restore) over a [Store], [OpenAPI] returns the matching OpenAPI document, and
// [SQL] returns the DDL, which is printed for a migration tool or a person to
// run and never executed by z0. [NewMemoryStore] keeps records in memory; the
// postgres package keeps them in PostgreSQL.
//
// A [Store] is storage only: it runs transactions (Do for writes, View for
// reads) whose [Tx] gets, lists, inserts and updates rows. The rules of the API
// (versions, If-Match, soft delete, system fields) are written once in z0 and
// run inside the Store's transaction, so a new Store does not repeat them. Its
// tests are in the storetest package.
//
// Every record has the system fields id (a UUID v4), version (its ETag),
// created_at, updated_at and deleted_at with the matching _by fields; a client
// cannot write them and a resource cannot declare a field of the same name.
// Delete hides a record and restore brings it back. A POST or PATCH sent with an
// Idempotency-Key is made once however often it is sent: the answer is kept with
// the write, in the same transaction, and replayed for a day (see [PurgeKeys]).
// POST /orders/batch makes up to 100 changes (create, update, patch, delete,
// restore) in one transaction, all of them or none. Errors are RFC 9457
// problems. A list takes filters (?total_gte=5), a sort (?sort=-total) and a
// cursor; which fields allow it is declared with Filter and Sort, and the
// indexes come from the same declaration.
package z0
