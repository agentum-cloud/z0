# Declaring resources and running them

You declare resources and their fields as Go types. z0 serves them as an HTTP API with its OpenAPI 3.1 description,
[hypermedia](hypermedia.md), an explorer page and an [MCP server](mcp.md), and keeps your PostgreSQL schema in step through
migration files.

## 1. A resource

One file declares one resource. A type embeds `z0.Schema` and lists its fields in a `Fields` method:

```go
// Package schema declares the resources of the orders application.
package schema

import "github.com/agentum-cloud/z0"

// Order is one order of a customer.
type Order struct{ z0.Schema }

// Fields lists the fields of an order.
func (Order) Fields() []z0.Field {
	return []z0.Field{
		z0.String("number").MaxLen(100).Unique().Filter(),
		z0.Enum("status").Values("new", "paid", "shipped").Default("new").Optional().Filter(),
		z0.Int("total").Min(0).Optional().Filter(),
		z0.Bool("paid").Optional().Filter(),
		z0.Time("placed_at").Optional().Filter(),
		z0.Email("contact").Optional(),
		z0.Phone("phone").Optional(),
		z0.URL("website").Optional(),
		z0.Domain("domain").Optional(),
	}
}
```

`go generate` writes `var All = []any{Order{}, Product{}}`, the list of every such type in the package (there is no registry),
in `z0_gen.go`.

The program hands the list to `z0.Run`:

```go
// Command orders serves the resources of its schema package.
package main

import (
	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/examples/orders/z0/schema"
)

func main() { z0.Run(schema.All) }
```

## 2. Fields

A field is made by the function of its type; methods chain and say what it allows. It is required unless `Optional()` is called, as in ent.

| Function | Holds |
|---|---|
| `String(name)` | text |
| `Int(name)` | a whole number |
| `Bool(name)` | true or false |
| `Time(name)` | a point in time |
| `Email(name)` | an email address, kept in lower case |
| `Phone(name)` | a phone number |
| `URL(name)` | a web address |
| `Domain(name)` | a domain name |
| `Enum(name)` | text that is one of a list: `Values("new", "paid")` |

| Method | Effect |
|---|---|
| `Optional()` | a write may leave the field out or null; the column allows NULL |
| `Unique()` | no two live records have the same value; a write that would make one answers 409 |
| `Filter()` | a list can be filtered by `?name=value` (an Int or Time also by `_gt`, `_gte`, `_lt`, `_lte`); adds an index |
| `Sort()` | a list can be sorted by `?sort=name` or `?sort=-name`; adds an index. Only a required Int or Time |
| `Default(v)` | the value a create or a replace gives the field when the body has none |
| `MinLen(n)`, `MaxLen(n)` | bound a text field, in code points (a String has 4,000 as its default maximum) |
| `Min(n)`, `Max(n)` | bound an Int |
| `Values(v...)` | the values of an Enum; on any other field it is an error |

z0 adds these fields to every resource: `id` (a UUID v4), `version` (the ETag), `created_at`, `updated_at`, `deleted_at` and
`created_by`, `updated_by`, `deleted_by`. A client cannot write them and a schema cannot declare a field of the same name.

Names: a resource is named after its type in snake case (`Order` is `order`, `APIKey` is `api_key`), and its plural comes
from ent's English rules (`orders`, `people`). A schema that needs another plural adds a method:
`func (Order) Plural() string { return "orders_list" }`. Resource, plural and field names match `^[a-z][a-z0-9_]{0,39}$`. The
query names `limit`, `cursor`, `sort` and `include_deleted` are taken, and a filtered field cannot end in `_in`, `_ne`,
`_null`, `_prefix` or `_contains`.

### Text

Every text field (String, Email, Phone, URL, Domain, Enum) follows these rules.

- Length: `MinLen` and `MaxLen` count code points, not bytes: `例子` is 2.
- String size: at most 4,000 characters unless `MaxLen` says otherwise. With `Filter`, `Sort` or `Unique` it needs a `MaxLen`
  of 500 or less (a btree row holds 2,704 bytes in PostgreSQL); longer text declares a larger `MaxLen` and no index flag.
  A `MinLen` above the effective maximum is an error.
- Normalization: a value is converted to Unicode NFC before it is checked and stored, so `café` typed with one code point or
  with `e` and an accent is one value (a `Unique` field answers 409 for the second). Filter values, `Default` and `Values` too.
- Forbidden characters: control characters (U+0000-U+001F and U+007F-U+009F; a String may hold tab, line feed and carriage
  return) and bidirectional overrides and isolates (U+202A-U+202E, U+2066-U+2069) answer 400 `forbidden_character`, and the
  `detail` names the code point. Joiners, variation selectors and U+200E, U+200F are allowed.
- Domain names: a Domain may be typed in Unicode (IDNA lookup profile). It is stored and shown as lower case A-labels:
  `例子.广告` and `XN--FSQU00A.xn--4rr70v` are the same value, `xn--fsqu00a.xn--4rr70v`. An Email is checked the same way but
  stored as typed.
- Database: it must be UTF8; `serve` refuses another encoding at start, like a missing column.

## 3. Run

`z0.Run(schema.All, options...)` is the whole program: it reads `os.Args`, runs a command and exits.

| Command | Does |
|---|---|
| `serve` (the default) | serves the API until SIGINT or SIGTERM |
| `ddl` | prints the `CREATE TABLE` and `CREATE INDEX` statements |
| `mcp` | serves MCP on stdin and stdout, against the same store |
| `migrate diff [-dir D] NAME` | writes the migration that reaches the declarations; prints its path, or `no changes` |
| `migrate lint [-dir D]` | analyzes the migrations; prints each finding as `file:line code text` |
| `migrate check [-dir D]` | fails when the directory does not reach the declarations |

Exit codes: 0 done; 1 it could not (and `migrate lint` found something, or `migrate check` found a difference); 2 an
unknown command or flag. Flags come before `NAME`. `-dir` defaults to `z0/migrations`.

The environment says where the records are kept:

| Variable | Meaning |
|---|---|
| `DATABASE_URL` | a PostgreSQL whose tables your team made from `ddl` or the migrations |
| `Z0_STORE=memory` | keeps the records in memory, lost at exit |
| `PORT` | the port (`localhost:8080` when not set) |
| `Z0_SCHEMA_CHECK=warn` | `serve` starts although the database differs from the declarations, except for a missing unique index (section 5) |
| `Z0_DEV_DATABASE_URL` | the scratch database `migrate` replays the migrations on |

Exactly one of `DATABASE_URL` and `Z0_STORE=memory` is set. The development database is never `DATABASE_URL`: `migrate`
refuses a database that holds tables of its own, and leaves it empty again.

Options: `WithBasePath("/api")` when a reverse proxy removes a prefix before the request arrives; `WithoutExplorer()` leaves out
the explorer; `WithoutMCP()` leaves out `/mcp`. What is served:

| Address | What |
|---|---|
| `/` and each plural, such as `/orders` | the API, in JSON and in z0 Hypermedia |
| `/openapi.json` | the OpenAPI 3.1 document |
| `/_explorer` | a page that draws what it opens |
| `/mcp` | the MCP server, over HTTP |

There is no authentication yet: `/mcp` has the same exposure as the API.

## 4. The generator

`z0 generate [dir]` writes `z0_gen.go` in the package of `dir` (default `.`): every package-level struct type that embeds
`z0.Schema`, sorted by name. It reads the source and checks no field; the declarations are checked when the program starts.
Put the directive in any file of the package:

```go
//go:generate go run github.com/agentum-cloud/z0/cmd/z0 generate .
```

A new resource is a new file, then `go generate ./...`. In CI, `z0 generate -check [dir]` writes nothing and exits 1 when the
file is out of date.

## 5. Migrations and the check at start

z0 never runs DDL. `ddl` prints it; `migrate diff NAME` writes `<timestamp>_NAME.sql` and `atlas.sum` into the directory, in
the format of [Atlas](https://atlasgo.io), used as a library: no Atlas program is needed. The diff replays the directory on
the development database, compares the result with the declarations and writes what is missing. Your own tool applies the
files. A file starting `-- atlas:txmode none` holds `CREATE INDEX CONCURRENTLY` and must run outside a transaction: `-- +goose NO
TRANSACTION` in goose, `executeInTransaction=false` in Flyway, a file without a transaction in golang-migrate; Atlas reads
the directive. The other statements of that file then run without a transaction too. A failed concurrent build leaves an
INVALID index: drop it before running the file again. Run here on PostgreSQL: the error and the invalid index. Not run, taken from their documentation: the four tools.
`migrate check` also fails when `atlas.sum` does not match the files, and `migrate lint` runs Atlas's checks for
destructive, data-dependent and incompatible changes.

When `serve` or `mcp` starts on `DATABASE_URL`, it reads the tables of the declarations (and the table of idempotency
keys) in the schema `public` and compares them. These stop the start, and the message says what to run: a table or column
that is missing, a column of another type, a column that is NOT NULL although the field is optional, a missing unique
index, a column z0 does not declare that is NOT NULL without a default (every create would fail), a column of a required
field that already holds a null. These only print a warning: an undeclared column that allows null or has a default, an
undeclared index, a missing plain index, a nullable column of a required field with no null in it. `Z0_SCHEMA_CHECK=warn`
turns the first group into warnings too, except a missing unique index: without it two records may share a value the API
promises is unique. Tables z0 does not declare are never looked at.

## 6. Errors you will see

Declaration errors come all at once, one per line on stderr with exit 1, led by the file and line of the field:

```text
order.go:17: resource "order": field "total" cannot be sorted: Sort needs an Int or Time field that is not Optional
```

A line is also given for a type that does not embed `z0.Schema`, a missing `Fields` method, a duplicated field, an Enum with
no `Values` or a `Default` that is not one of them.

A request body must be valid UTF-8 JSON with no repeated member name (RFC 7493); otherwise the answer is 400 `invalid_body`, and the
`detail` names the rule and where it was broken.

## 7. What is not public

Only the names of `go doc github.com/agentum-cloud/z0` are public. The handler, the stores, the OpenAPI and hypermedia
documents, the MCP server and the migration code are in `internal/` and can change. There is no way to add a store or a
handler yet.

## 8. Where z0 differs from ent

z0 reuses ent's names and concepts where it has the same need.

- One builder type, `FieldBuilder`, has every method; ent has one builder type per field type. A method that does not apply
  (`Values` on an Int) is an error at start, not at compile time.
- `Field` is sealed: only the builders make one.
- There is no registry filled by `init`: the generated `All` is passed to `Run`.
- z0 generates no client: the API is made at run time from the declarations.
