# Declaring resources and running them

You declare resources and their fields as Go types. z0 serves them as an HTTP API with its OpenAPI 3.1 description,
[hypermedia](hypermedia.md), an explorer page and an [MCP server](mcp.md), and keeps your PostgreSQL schema in step through
migration files.

## The first application in five steps

```sh
mkdir shop && cd shop
go mod init example.com/shop
go get -tool github.com/agentum-cloud/z0/cmd/z0
go get github.com/agentum-cloud/z0/contrib/policy
go tool z0 init -owner ann   # the one person who may change the policy
go generate ./...
createdb shop  # PostgreSQL 18 or later
export DATABASE_URL=postgres://localhost/shop Z0_OWNER=ann  # Z0_OWNER: the actor id of the one person the first policy counts
go run . ddl | psql "$DATABASE_URL"
go run github.com/agentum-cloud/z0/contrib/policy/cmd/z0policy migrations | psql "$DATABASE_URL"
go run .  # the first start puts policy/seed.json in force
```

The first policy is data, and it needs PostgreSQL: over the memory store (`Z0_STORE=memory`) no seed is put in force and the start warns that every resource is refused. A new app also has no sign-in:
until you wire one (`z0.WithAuth`, `docs/auth.md`) every request is refused, by design; `examples/orders` shows a trial login for a local try.

`z0 init -owner ID [-owner ID ...] [-anyone] [-meta person-only|four-eyes|policy-admin]` (the owner is `-owner` or `Z0_OWNER`, required: exit 2 and nothing written without one; repeat `-owner` to name more admins, and meta rows that need more admins than were named, `four-eyes` needing three, are refused with exit 2) refuses a directory without a `go.mod` (exit 2) and one that already holds `main.go`, `z0/` or `policy/` (exit 2, nothing
written). It writes `main.go` (the `go:generate` directive, `policy.Schemas(schema.All)` and `z0.Run` with `policy.Options`), `z0/schema/invoice.go` (one resource of
four fields, no rule), `z0/schema/schemas_gen.go`, `z0/migrations/` (a `.gitkeep`) and `policy/seed.json`: owner-only rows for the
resource and the meta rows chosen, as data. It needs `contrib/policy` in `go.mod` (`go get github.com/agentum-cloud/z0/contrib/policy`), runs and downloads nothing, and prints that a trial with no sign-in is not available until a later release.
The first start puts the seed in force, so it needs PostgreSQL (`DATABASE_URL`, the tables of `<app> ddl` and the SQL of `z0policy migrations`, the steps above) and `Z0_OWNER`, the actor id of the one person `people()` in `main.go` lists (1 to 128 characters, letters, digits and `. _ : @ | + -`; anything else stops the start). The owner is written into the seed as the only admin of the policy (`who` of the meta rows): only an admin drafts, approves and activates a change, and adding another admin is itself a change they approve. `-anyone` leaves `who` out instead, where every person who signs in may rewrite the policy (a trial only). `Z0_OWNER` is also the input of the lock-out check, which counts the admins: a policy the admins could not change again is refused. The start prints `policy population: <id> (from Z0_OWNER): ...` and says so; if nobody can sign in as a person, `policy force-activate` replaces the version in force (with no seed and no version there is nothing to force: put a seed at the absolute path the start warning names and restart). A change that needs more people than the one counted is refused ("could not be completed by the principals present"). The generated code never executes anything from the seed; add a sign-in (`docs/auth.md`).

## 1. A resource

One file declares one resource. A type embeds `z0.Schema` and lists its fields in a `Fields` method:

```go
// Package schema declares the resources of the orders application.
package schema

import "github.com/agentum-cloud/z0"

// Order is one order of a customer.
type Order struct {
	z0.Schema
}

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

// Edges lists what an order names: its customer, which must be live when the order is written.
func (Order) Edges() []z0.Edge { return []z0.Edge{z0.To("customer", Customer{})} }
```

A resource needs a rule: one with none is closed (`docs/policy.md`, "Closed by default"). `z0 init` writes `policy/seed.json` (the Go rule `Owned` of `docs/policy.md` is the escape hatch). The orders example keeps its policy as data too: `policy/seed.json`
holds owner-only decision tables, put in force at the first start (`contrib/policy/README.md`, "Decisions"),
so its resources carry no rule.

`go generate` writes the list of every such type in the package, so the program can name them (there is no registry):

```go
// Code generated by z0; DO NOT EDIT.

package schema

import "github.com/agentum-cloud/z0"

// All lists every schema type of the package; run go generate after adding or removing one.
var All = []z0.Interface{Customer{}, Order{}, Product{}}
```

The program hands the list to `z0.Run`:

```go
// Command orders serves the resources of its schema package. Who may do what is data: policy/seed.json, put in force at the first start.
package main

import (
	"fmt"
	"log"
	"os"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/policy"
	"github.com/agentum-cloud/z0/examples/orders/z0/schema"
)

//go:generate go tool z0 generate ./z0/schema

func main() {
	schemas, _, err := engine() // the resources and the three of the policy
	if err != nil {
		log.Fatal(err)
	}
	opts, err := options()
	if err != nil {
		fmt.Fprintln(os.Stderr, "orders:", err)
		os.Exit(2)
	}
	z0.Run(schemas, opts...)
}

// engine is the resources and the options of the policy: the first start puts the tables of policy/seed.json in force, beside those of the
// decisions themselves, which the owners manage.
func engine() ([]z0.Interface, []z0.Option, error) {
	return policy.Decisions(schema.All, policy.WithOwners("alice", "bob"), policy.WithSeedFile("policy/seed.json"))
}

// options is the engine (the first start puts policy/seed.json in force) and, only when ORDERS_DEV_LOGIN is set, the trial login of dev.go.
func options() ([]z0.Option, error) {
	if os.Getenv("Z0_STORE") == "memory" {
		return nil, fmt.Errorf("the policy is read from policy/seed.json at the first start, and the memory store does not run the seed: every resource would be closed. Use PostgreSQL (DATABASE_URL, see README.md)")
	}
	_, opts, err := engine()
	if err != nil {
		return nil, err
	}
	if os.Getenv("ORDERS_DEV_LOGIN") == "" {
		return opts, nil // no login: a request with no user is refused (put z0.WithAuth here in a real application)
	}
	login, err := trialLogin(os.Getenv("Z0_LISTEN"))
	if err != nil {
		return nil, err
	}
	return append(opts, login...), nil
}
```

## 2. Fields

A field is made by its type's function; methods chain and say what it allows. It is required unless `Optional()` is called, as in ent.

| Function | Holds |
|---|---|
| `String(name)` | text |
| `Int(name)` | a whole number |
| `Bool(name)` | true or false |
| `Time(name)` | a point in time: an instant, answered in UTC (a client's offset `+07:00` is not kept; use `Date` for a day) |
| `Date(name)` | a calendar day, a string `2026-11-28` (years 0001 to 9999); a time or an offset in it is 400; column `date`; filters `=`, `_gt`, `_gte`, `_lt`, `_lte`; sortable |
| `Decimal(name, precision, scale)` | an exact number, always a JSON string (`"12.50"`, never a number): at most `precision` digits, `scale` after the point; more is 400; answered with exactly `scale` digits; column `numeric(precision,scale)`; compared as a number; filters and sort as an Int |
| `Text(name)` | a long text, up to 1,048,576 characters (`MaxLen` may say less); column `text`; no index: it cannot be `Unique()` or `Sort()`, and `Filter()` matches it exactly without one; a request body is at most 4 MiB and 64 KiB (the limit applies to the encoded body: a Text sent with `\u` escapes takes up to 6 bytes a character) |
| `IP(name)` | an IPv4 or IPv6 address (no zone, no `/prefix`), answered in its canonical form (`2001:db8::1`); column `inet`; filter `=` only |
| `CIDR(name)` | an IP network such as `10.0.0.0/8`; one with host bits set (`10.0.0.1/8`) is 400, as PostgreSQL refuses it; column `cidr`; filter `=` only |
| `Email(name)` | an email address, kept in lower case |
| `Phone(name)` | a phone number |
| `URL(name)` | a web address |
| `Domain(name)` | a domain name |
| `Enum(name)` | text that is one of a list: `Values("new", "paid")` |

| Method | Effect |
|---|---|
| `Optional()` | a write may leave the field out or null; the column allows NULL |
| `Unique()` | no two live records have the same value; a write that would make one answers 409. A record that leaves the field out or null holds no value, so two of them do not clash |
| `Filter()` | a list can be filtered by `?name=value` (an Int, Time, Date or Decimal also by `_gt`, `_gte`, `_lt`, `_lte`; a Ref or an Enum also by `?name_in=a,b,c`); adds an index |
| `Sort()` | a list can be sorted by `?sort=name` or `?sort=-name`; adds an index. Only a required Int, Time, Date or Decimal |
| `Default(v)` | the value a create or an update gives the field when the body has none |
| `MinLen(n)`, `MaxLen(n)` | bound a text field, in code points (a String has 4,000 as its default maximum, a Text 1,048,576) |
| `Min(n)`, `Max(n)` | bound an Int |
| `Comment(text)` | says in 1 to 500 characters what the field is: the `description` of the field in the OpenAPI document and in the forms (`_fields`) of the hypermedia API, so the explorer and the MCP tools show it; it is not in the DDL, so a new text needs no migration |
| `Immutable()` | a create sets the field and no later write changes it: a replace or a patch that ends with another value (a hook's change too) is a 400 `invalid_record` with the code `immutable` at the field; the same value, or a patch that leaves it out, is fine; a delete and a restore are not affected; the explorer, `_fields` (`immutable`) and the OpenAPI description say so; z0 adds no database rule, a trigger is yours |
| `Part()` | the record is a part of the one the edge names, as a line is of an order: every write of it bumps the version of that one, in the same transaction ([relations.md](relations.md#a-part-of-a-whole)). Experimental |
| `Secret()` | the client writes the field and no answer holds it: see Secret below |
| `Values(v...)` | the values of an Enum; on any other field it is an error |

z0 adds these fields to every resource: `id` (a UUID v4), `version` (the ETag, which a write sends back in `If-Match`), `created_at`, `updated_at`, `deleted_at` and
`created_by`, `updated_by`, `deleted_by`, `created_kind`, `created_via`. A client cannot write them and a schema cannot declare a field of the same name.
`created_kind` and `created_via` (Experimental) say who made the record, beside `created_by`: the kind of the principal of the create (`person`, `agent`, `service`, or `system` for z0's own work) and the agent it acted through (`Principal.Via`). They are set at the create and never changed. Each is absent (NULL) when unknown or there was no agent, on every record made before the columns existed, and on rows a module writes with its own SQL, so `created_kind` `eq` or `in` never matches such a record. An existing table gets both columns from `migrate diff` (nullable); apply it, then deploy. One exception: a create may carry its own `id`,
a UUID v4 in lower case (anything else is 400 `invalid_id`; one already used, a deleted record's too, is 409); the `id` of a
record never changes, and one sent with an update is ignored. `POST /batch` makes up to 100 changes to any resources in one
transaction, each operation naming its `resource` (`orders`), so a customer with its own `id` and the order that names it
are made both or neither.

A batch may say `"dry_run": true` (the default is false; any other value is a 400 `invalid_batch`) to learn what it would do before doing it. It runs as a real batch does, in its transaction, with every Rule, scope, Hook, Writer write and check, then the transaction is rolled back and the answer is `{"dry_run": true, "results": [...]}` with the records as the transaction left them. A batch that would fail answers the problem the real one answers, with the same status, code and `errors` item. Nothing is kept: no record, no outbox row (so no handler runs) and no answer under an `Idempotency-Key`, which is why a dry run that sends the header is a 400 `invalid_header`. A sequence a trigger draws from (`nextval`) still advances, because PostgreSQL never rolls a sequence back, so a dry run leaves a gap in such a numbering; a numbering kept in a table rolls back with the rest. A dry run answers nothing a real batch would not: it needs the same rights, and a refused item answers its 403 or 404. What it generates is not reserved: an id, a version or a timestamp may differ when the real batch runs, so send your own ids if you need them to match. Only `/batch` has it (a single write is a batch of one), and the MCP `run` of the `batch` control passes it through.

```json
{"dry_run":true,"operations":[{"resource":"orders","op":"create","body":{"id":"44444444-4444-4444-8444-444444444444","number":"A-1"}}]}
{"dry_run":true,"results":[{"op":"create","record":{"created_at":"2026-12-02T10:00:00Z","id":"44444444-4444-4444-8444-444444444444","number":"A-1","updated_at":"2026-12-02T10:00:00Z","version":1},"status":201}]}
```

A deleted record is not found in plain JSON: its address answers 404, also with `include_deleted=true`. The z0 Hypermedia type shows it at the same address (200, with `deleted_at` and a `restore` control), so a client that opens a record learns it is deleted and can bring it back. This difference is deliberate (`TestADeletedRecordIsADocumentAtItsSelf`).

Names: a resource is named after its type in snake case (`Order` is `order`, `APIKey` is `api_key`), and its plural comes
from ent's English rules (`orders`, `people`). The OpenAPI document gives a resource the schemas `order`, `order_create` and `order_patch`, so a resource named `problem` or `z0_document`, or one whose name is another's `_create` or `_patch` (`Order` beside `OrderCreate`), is refused when the schema is declared. A type name with a run of three capitals or more followed by a single lower-case letter is refused when the schema is declared, because the last capital could end the acronym or start the next word (`PDFs` would be `pd_fs`): write the acronym with one capital (`Pdfs` is `pdfs`, `URLsMap` is refused, write `UrlsMap`: `urls_map`). Digits join: `S3Bucket` is `s3bucket`, `EC2Instance` `ec2instance`, `Order2Line` `order2line`, `B2BCustomer` `b2b_customer`, `OAuth2Token` `oauth2token`, `V2Order` `v2order`; an acronym is one word to the next capital: `XMLHTTPRequest` is `xmlhttp_request`, `AWSIAMRole` `awsiam_role`, `APIKey` `api_key`, `HTTPServer` `http_server`, `UserIDs` `user_ids`. A field name is written as a string (the pattern above) and is never converted, so it has no such case. A schema that needs another plural adds a method:
`func (Order) Plural() string { return "orders_list" }` (`Plural()` exists because z0 puts the plural in URLs). Resource, plural and field names match `^[a-z][a-z0-9_]{0,39}$`. The
query names `limit`, `cursor`, `sort`, `include_deleted`, `expand` and `id_in` are taken, and a filtered field cannot end in `_in`, `_ne`,
`_null`, `_prefix` or `_contains`. A field name never starts with `z0_`: the prefix is reserved for the tables, settings and columns of z0.

The plural rule is that of go-openapi/inflect, and only the words of `TestNamesAndPluralsAreFixed` are pinned: the plural of any other word may change with the library, so declare `Plural()` to fix one. Two spellings of a resource exist: `Event.Resource`, `Request.Resource` and the `resource` column of `z0_outbox` hold its NAME (`order`, as the `z0.Schema` type gives it), while a URL and the `resource` of an operation of `/batch` use the PLURAL (`orders`).

`?id_in=a,b,c` lists the records with those ids, on every resource; `_in` also works on a Ref and an Enum field with
`Filter()`. Its value is a comma list of one to 200 values, each as valid as one value of the field (a lower-case UUID v4, a
member of `Values`); an empty list, more than 200 values or a bad one (the answer names its position) is 400 `invalid_query`.
A repeated value changes nothing. A cursor is opaque: it is valid only for the filters and the sort of the list it came from (used with other
ones it is 400), and it is not promised across releases.

### JSON

`z0.JSON("data")` holds any JSON value (an object, an array, a string, a number or a boolean; `null` means absent) in a `jsonb` column. It takes `Optional`, `Immutable`, `Secret` and `Comment`; not `Filter`, `Sort`, `Unique`, `Enum` or `Default`: a [Hook](#hooks) checks its shape. A value is at most 1 MiB encoded and 64 levels deep; every fault is one item of one 400 `invalid_record`, at its own pointer (`/data/a/0`, code `too_deep`, `too_large`, `forbidden_character`, `wrong_type`). A repeated member name is a 400 `invalid_body` with its pointer, on REST, in a batch and through the MCP tool. Numbers stay exact: they are kept as text, written as PostgreSQL's numeric prints them (`1e2` is `100`, `-0` is `0`, `12.50` stays `12.50`), and a number over 1,000 digits once written out is refused. The members of an object come back sorted by name: the order a client sent them is not kept.

A `PATCH` merges inside the value as RFC 7396 says, like the whole API: a member set to `null` is deleted, an object merges member by member, and an array or a scalar replaces what was there (`"data": null` removes the field). A merge that ends past the caps is refused with the faults of a write.

A Hook sees the value as Go values and must write it back as the same: `map[string]any` for an object, `[]any` for an array, `string`, `bool`, `nil` for a `null` inside the value, and `json.Number` for every number (never `int` or `float64`: the value is then a 400 `wrong_type` at that member).

### Secret

`Secret()` is for what the client sets and only the app reads back: the hash of a password, a TOTP key, a PIN. The value is written by a create, a replace or a patch, kept by the store, and seen by a Hook and a Rule (`rec`, `Request.Old`, `Request.New`). It is in no answer: not of the write that set it, nor of its replay with the same `Idempotency-Key` (the kept answer is cut before it is stored), a get, a list, an embedded target (`?expand=` cuts with the target's own Secret fields), a `/batch` result, a hypermedia document, an event, or the MCP tools. OpenAPI and `_fields` mark it `writeOnly: true`; it is required in the create schema only, because no answer has it. The length of a page and its `next` do not depend on the size of a Secret.

- A PUT that leaves a Secret out keeps the stored value, so the client that reads a record and sends it back loses nothing; `null` removes it, or is a 400 when the field is required. A patch checks only the Secret members it sends: a stored value is not held to a limit raised later.
- A Secret cannot be `Filter`, `Sort`, `Unique` (alone or in an `Indexes()` tuple), `Immutable`, have a `Default` or `Values`, or be an edge: each would answer with its value, or say whether a guess is right. The schema is refused, exit 1, naming the field.
- A rule whose scope names a Secret (`Allow(Eq("pin", ...))`) is refused with a 403: the cursor binds a digest of the filter values, so a list scoped on a PIN would be an oracle of it.
- A module that copies the columns of a record (an audit trigger) asks each field `f.Info()`: `FieldInfo{Name, Kind, Secret}` (Experimental), and leaves a Secret one out.
- It is not encryption at rest: the column holds the value as sent, so hash a password in a Hook before it is stored. z0 scrubs no log: a Hook or a Rule that logs `rec` logs the value, and an error message of yours that holds it is shown. A write rule that decides on a Secret leaks one bit by its 403, and a rule that computes its scope from a Secret of a record it read, or a Hook that copies one into a public member, is the app's to avoid. The text of a database error (a `detail` that quotes the row) is a separate matter.

### Generated

`Generated()` is for a value the database provides: a number given by a `BEFORE INSERT` trigger, a total computed from the same row, a column default. The field is a plain nullable column of the migration; the trigger (or the default) is a hand-written file (see "Rules in the database").

- A client cannot write it. A create that names it (with any value, `null` too), and a replace or a patch that names it with a value other than the stored one, answer `400 invalid_record` with the field code `generated`; one that repeats the stored value is fine, so a client may send back what it read.
- z0 leaves its column out of the `INSERT` and the `UPDATE`, so the database provides it, and every write reads its row back (`RETURNING`): the answer of a create, a replace and a patch, its `ETag` and its outbox message come from the stored row, and so do a get and a list. A trigger that numbers a record is in the `201`.
- A replace or a patch never clears it. A create does not require it: it is `Optional()`. A Hook cannot set it: z0 puts back what it had.
- It cannot be `Secret()` or have a `Default`: the schema is refused, exit 1, naming the field.
- The memory store (`Z0_STORE=memory`, `InMemory()`) runs no trigger, so the field stays empty there.
- A trigger that changes a declared column of a stored row without bumping `version` (an `AFTER` trigger, a trigger of another table, SQL run around z0) gives two bodies the same strong `ETag`. A `BEFORE` trigger on the row being written is safe: z0 sets `version` in the same write.
- What the author gives the column survives the migrations: a trigger, a column default and a PostgreSQL generated column (`GENERATED ALWAYS AS`, with the column type z0 declares) in a hand-written file. `migrate check`, `diff` and the start check ignore the default and the generated expression of the column of a `Generated` field, so no `DROP DEFAULT` or `DROP EXPRESSION` is written. A field that is not `Generated` is still held to its declaration.
- A Rule and a Hook see the record z0 builds, before the database changes it: a scope on a `Generated` field (`Eq("region", "eu")`) never allows a create, and a trigger that changes a column the scope names can move the row out of the actor's scope after the check, although the answer shows it. Scope on fields the client writes.
- There is no `ReadOnly()`. A field the client cannot write and the database does not provide is kept by a Hook or a Rule, and `Generated()` is the one case z0 itself must know.

### Files

`z0.File("image").MaxSize(1 << 20).Accept("image/jpeg", "image/png")` declares a file field: the field names a stored file: a client writes it as the `id` of a file the same actor uploaded, and the record's own write claims it. The bytes go to `POST /{plural}/{field}/upload` as the raw body, with `Content-Type` one of `Accept` (exact types, no wildcard) and `Content-Disposition` naming the file (only its base name is kept). The answer is 201 with `id`, `name`, `size`, `content_type` and `sha256`. A file over `MaxSize` is 413, another type 415, and so is a body that is HTML or XML under a type that does not say so.

Who may upload: a person or a key (a visitor is 401), for whom the Rule of the resource allows a create or an update, and whose token, when it is checked, holds the scope of that same operation (`<plural>:create` or `<plural>:update`: a token with only `:create` does not upload where the Rule allows only an update). The Rule is asked before a row or a byte is written, with the actor and no record: any Allow passes, a narrowed one too, and a Deny, an error or a panic is 403 and stores nothing. A Rule that depends on the body or on a record is judged when a record claims the file, not at the upload. The Hook does not run at an upload. The bytes are kept in PostgreSQL (`z0_files` and `z0_file_chunks`) or in the `Storage` given to `WithStorage`; an upload that fails or is cut leaves no row and no byte. A slow client is cut: 30 seconds of silence, or less than about 16 KiB a second over the whole file. A browser on another site may upload only from an origin listed in `Z0_TRUSTED_ORIGINS`. The claim is one conditional statement of the database, so one file has one owner. It is refused, with one 400 `invalid_record` (field code `file_unavailable`, no reason given), when the file is another actor's, already held, not yet stored or absent, or when its stored type is not one of the claiming field's `Accept` or its size is over that field's `MaxSize`. Replacing or clearing the field frees the old file: its bytes stay for the sweep below.

A sweep deletes the files nobody holds, so a file that is uploaded and never claimed does not stay for ever. Every instance runs it hourly (a file is deleted once whichever instance runs it), and it removes a file only when no record holds it: a stored file never claimed, 24 hours after its upload; a file released by a record that replaced or cleared the field, 24 hours after the release (a released file can be read by nobody meanwhile, and the 24 hours start at the release, not at the upload); a pending upload, one that never finished, after the time its largest declared `MaxSize` takes at the slowest rate an upload is kept (16 KiB a second) plus an hour, and at least 24 hours, so an upload that still moves is never cut by the sweep. A file a record holds is never deleted, and neither is the file of a soft-deleted record (it comes back with the record). The sweep marks a file doomed in one statement that checks it is still unclaimed, then deletes its bytes, then its row: a claim that arrives meanwhile either wins before the mark, and the file stays, or finds the file gone and is the one 400 `file_unavailable`. One run marks at most 1000 files; the next hour takes the rest. If the `Storage` fails to delete a file, its row stays doomed and the next run tries it again, so a storage that is down delays the deletion and never leaves bytes with no row; an error is one line on stderr. `Close` stops the sweep and waits for the run in progress.

In every answer (a get, a list, a write's result, an embedded record) a File field shows the metadata of its file, `{"id", "name", "size", "content_type", "sha256"}`, or `null` when the record has none; the outbox message carries the id. To keep the file on a PUT, send the same object back (z0 takes its `id`) or the id alone; a PATCH that leaves the field out leaves it alone.

`GET /{plural}/{id}/{field}/download` answers the bytes as an attachment, and `GET /{plural}/{id}/{field}/open` shows them inline, only for `image/jpeg`, `image/png`, `image/webp` and `image/gif` (any other stored type is 406: download it). Both are the record's own get first: whoever may not read the record, or reads it deleted, gets the same 404 as for an id that is not there, so does a record with no file or bytes that are gone, and a visitor reads the file exactly where `Public()` lets them get the record. The answer carries the stored type (never one guessed from the name), `Content-Disposition` with the stored name, `ETag` (the sha256), `X-Content-Type-Options: nosniff`, `Content-Security-Policy: sandbox; default-src 'none'`, `Cache-Control: private` and `Vary: Authorization`. `Range` is served (206, a bad range is 416), `If-None-Match` is 304, and HEAD answers the headers. The record document offers `download_<field>` and `open_<field>` as controls when the record has a file (the open only for a raster), and the catalogue lists both rows.

### Text

Every text field (String, Text, Email, Phone, URL, Domain, Enum) follows these rules.

- Length: `MinLen` and `MaxLen` count code points, not bytes: `例子` is 2.
- String size: at most 4,000 characters unless `MaxLen` says otherwise. With `Filter`, `Sort` or `Unique` it needs a `MaxLen`
  of 500 or less (a btree row holds 2,704 bytes in PostgreSQL); longer text declares a larger `MaxLen` and no index flag.
  A `MinLen` above the maximum is an error.
- Page size: a list page holds `limit` records at most and fewer when they would take over 8 MiB together (always at least
  one), so a page of long texts has fewer than `limit` records; `next` is there all the same.
- Comparison: text has equality filters only, so no collation is involved.
- Normalization: a value is converted to Unicode NFC before it is checked and stored, so `café` typed with one code point or
  with `e` and an accent is one value (409 on a `Unique` field). Filter values, `Default` and `Values` too.
- Forbidden characters: control characters (U+0000-U+001F and U+007F-U+009F; a String may hold tab, line feed and carriage
  return) and bidirectional overrides and isolates (U+202A-U+202E, U+2066-U+2069) answer 400 `forbidden_character`, and the
  `detail` names the code point. Joiners, variation selectors and U+200E, U+200F are allowed.
- Domain names: a Domain may be typed in Unicode (IDNA lookup profile). It is stored and shown as lower case A-labels:
  `例子.广告` and `XN--FSQU00A.xn--4rr70v` are the same value, `xn--fsqu00a.xn--4rr70v`. An Email is checked the same way but
  stored as typed.
- Database: it must be UTF8; `serve` refuses another encoding.

### Edges

An edge is a reference from one resource to another. The resource that holds the key declares it in an optional `Edges` method (the example's `Order` above):
`z0.To("customer", Customer{})` gives the order a field `customer_id`, the id of a live customer, and the customer a link back to
its orders. The `Order` is the one that names, so an edge is one-to-many; `Unique()` makes it one-to-one.

| Method | Effect |
|---|---|
| `Ref(name)` | the name of the link back on the target (else the plural of the resource that holds the key); needed when two edges of one resource name the same target |
| `Optional()` | a write may leave `customer_id` out or null; the column allows NULL |
| `Unique()` | no two live records name the same target; a write that would make one answers 409 |
| `Immutable()` | a write sets the edge when it creates the record and never moves it: a PUT or a PATCH that changes it answers 400 `immutable` (404 where the actor cannot get the record); `_fields` and OpenAPI say so, as for any field |

What z0 does with it:

- A create, update, patch or restore that names a target that is not there, or is deleted, answers 400 `unknown_reference`; a missing
  required `customer_id` answers 400 like any required field. A record may name itself.
- A delete of a record that a live record names answers 409 `referenced`; delete the referrers first (a deleted record names nothing).
  Restoring a record whose target was deleted answers 400 `unknown_reference` until the target is restored.
- Both checks read inside the write's SERIALIZABLE transaction, so a write and a delete that cross end with exactly one of them refused.
- In the document, `customer_id` is a uuid string; `_links.customer` points to the customer, the customer has
  `_links.orders` (`/orders?customer_id=<id>`), and `_fields` types it `ref` with the address of the list to choose from
  (see [hypermedia](hypermedia.md)). `customer_id` is filterable, and indexed. The OpenAPI answers carry the links too.
- In the database it is `customer_id uuid NOT NULL REFERENCES customers(id)` with an index. The key proves that the target exists, and
  the checks above that it is live; a database that lost the key is reported by the check at start, not stopped.
- An edge has no `Comment`: only a field does.
- A declared field named `customer_id` next to the edge is refused, as is an edge whose target is not a resource of the list given to `z0.Run` (or `z0.New`).
- Adding an edge to a resource that has rows: a required column cannot be added to them (`go run . migrate lint` says so,
  MF103). Declare the edge `Optional()` first, fill the column with the ids of live customers, then drop `Optional()`.

### Writers

A method `ReadGuard() z0.Rule` (Experimental) is a rule asked of every get and list after the rules (a `WithRules` source, the `Policy()` or the closed rule) allowed it: a record must pass both, so it can only narrow, by a deny or an allow with filters, and it opens nothing the rules closed. It is for a guarantee about a field of the resource whatever the rules say (contrib/settings hides the value of a Redacted setting from a reader without the reveal scope), not for who may. It is asked of reads only: the answer of a write is not guarded, so a resource that hides records from readers must refuse their writes too (contrib/settings does, by the scope its Hook asks of every write).

A method `Writers() bool` that returns true makes the table of the resource keep who wrote each record: one more column, `z0_writers`
(a nullable `jsonb`: an array of `{"actor", "via"}`), holds the distinct writers that created, changed, deleted or restored the record, or a record that is a `Part` of it (at any depth of the chain),
in the order of their first write. A writer is an `actor`, the person or program the write was made for (what `created_by` holds), and a `via`, the agent that made it for them (absent when the actor acted themselves): a person and their agent are two writers, so a rule can count the person who only instructed an agent, or not. z0 takes the `via` from `Principal.Via` (a string) set by the verifier of `WithAuth` (a free claim named `via` is ignored), and records nothing else about a principal: its kind (person, agent, service) is a later seam. It is written in the same UPDATE as the write, never reset, never in an answer and never set by a
client, and a rule or a hook reads it as `Request.Writers`
([policy.md](policy.md#separation-of-duties-the-writers-of-a-record), as `[]z0.Author`). A resource that does not ask has no column and pays nothing. An
existing table that asks later gets the column from `migrate diff` (nullable). Its old rows keep NULL, the empty set: the set holds the writers from the opt-in on, so a rule that needs the history of old records must not rely on it; [policy.md](policy.md#separation-of-duties-the-writers-of-a-record) gives the statement that seeds it from `created_by` and `updated_by`. Experimental.

How to declare and use relations, with runnable examples (reading across, `expand`, a parent with its children, tenancy): [relations.md](relations.md).

A resource may have edges and no field: its `Fields()` returns nothing. A resource with neither is refused.

Many-to-many is a resource of two edges and a unique pair, a join resource (an `Order` has many `Tag`s and the other way round):

```text
type OrderTag struct{ z0.Schema }

func (OrderTag) Fields() []z0.Field { return nil }
func (OrderTag) Edges() []z0.Edge   { return []z0.Edge{z0.To("order", Order{}), z0.To("tag", Tag{})} }
func (OrderTag) Indexes() []z0.Index { return []z0.Index{z0.Unique("order", "tag")} }
```

Link is a create (`POST /order_tags {"order_id": ..., "tag_id": ...}`), unlink is a delete (`DELETE /order_tags/{id}`), and the same
pair twice answers 409 `unique_conflict`. The join is a resource like any other: it has its URL, its policy, its version and its
outbox events, and extra fields of the pair (a quantity, a note) are its fields.

### Indexes

A resource declares a unique constraint over several fields in an optional `Indexes` method:
`func (OrderTag) Indexes() []z0.Index { return []z0.Index{z0.Unique("order", "tag")} }`. A name is a field's, or an edge's (the
edge `tag` stands for its field `tag_id`). The single `Unique()` of a field is the constraint of one name.

- At most one live record holds a given value of all the names together. A write that would make a second answers 409
  `unique_conflict`, and its `detail` names the fields (`post_id and topic_id`). It checks a create, an update, a patch and a restore;
  an update that keeps its own values, a patch of a field outside the tuple, and a write onto a value that only a deleted record holds are accepted.
- A record that leaves any of the names out or null holds no value: two of them do not clash (PostgreSQL's `NULLS DISTINCT`).
- A deleted record holds nothing. The index is partial (`WHERE deleted_at IS NULL`) and its name is generated, not promised.
- At start an empty tuple, a name that is neither a field nor an edge, a name twice, a Text and more than 32 names are refused.
- Adding a tuple to a resource that has rows: `go run . migrate diff` writes `CREATE UNIQUE INDEX CONCURRENTLY`, `migrate lint`
  flags it (MF101) and the file fails with 23505 while two live rows hold the same values. Remove the duplicates first.

### Hooks

A resource declares `func (T) Hook() z0.Hook` to complete or refuse the record of a create, an update and a patch, and to refuse a delete and a restore. Use it to
fill the owner from the actor, to derive a field from others, or to refuse across fields:

```text
func (Doc) Hook() z0.Hook {
	return func(_ context.Context, req z0.Request, rec map[string]any) error {
		if req.Op == z0.OpCreate {
			rec["author"] = req.Actor // the owner comes from who acts, not from the body
		}
		if title, _ := rec["title"].(string); strings.TrimSpace(title) == "" {
			return errors.New("the title is blank") // 422 hook_refused, with this text
		}
		return nil
	}
}
```

The same hook is in `examples/policy`, and runs there. The contract:

- `rec` is a copy of the new record, with its system fields, in the form a client sees (an `Int` is a `json.Number`); the hook changes
  it, and the engine takes it back when the hook returns nil. `req` has `Resource`, `Actor`, `Op` and `Old` (the stored record; nil
  for a create). The hook changes nothing else but through the `Writer` below.
- An error it returns is the 422 `hook_refused` with its text. `z0.ErrStale` (wrapped or not; Experimental) is the 409 `stale_record` with the text, for a request that names a version another record is no longer at. `z0.ErrAsRule` (Experimental), returned on a create, is the rule's own refusal (a plain 403 where it would allow): a hook that reads other records asks `z0.Allowed` first and returns it for a no, so the answer tells nothing of them. `z0.InsufficientScope(scopes...)` (wrapped or not) is another exception: it refuses as a rule that asks for scopes does (403 `insufficient_scope`, the `scope` member and the step-up challenge, [policy.md](policy.md#what-a-rule-sees-of-a-write)), and a record the actor cannot get answers the 404 of any refusal.
- It can read: `z0.ReaderFrom(ctx)` is the `Reader` a rule gets (`Get`, `List`; raw, no policy applies), in the transaction of the write,
  so a record the write or the item before it in a `/batch` changed is read as changed (there is no memo). It is valid only inside
  the hook call: a `Reader` the hook keeps answers an error afterwards. Return an error of the `Reader` as it is, so that a
  serialization failure is retried (z0 returns it so, whatever the hook does with it).
  ```text
  lines, err := z0.ReaderFrom(ctx).List("order_line", 1, z0.Eq("order_id", rec["id"]))
  if err == nil && len(lines) == 0 {
  	err = errors.New("an order with no lines cannot be submitted") // 422 hook_refused, with this text
  }
  ```
- The hook of a create, an update or a patch (a named move is a patch) may **write other records**: `z0.WriterFrom(ctx)` is a `Writer` with
  `Create(resource, rec) (id, err)`, `Update(resource, id, rec)`, `Patch(resource, id, patch)`, `Delete(resource, id)` and
  `Restore(resource, id)`, the resource by its name as the `Reader` takes it. An invoice that is submitted writes its ledger lines:
  ```text
  func (Invoice) Hook() z0.Hook {
  	return func(ctx context.Context, req z0.Request, rec map[string]any) error {
  		if req.Move != "submit" {
  			return nil
  		}
  		_, err := z0.WriterFrom(ctx).Create("ledger_line", map[string]any{"invoice_id": rec["id"], "amount": rec["total"]})
  		return err
  	}
  }
  ```
  - *When.* A call checks what it can at once (the resource exists, the body is valid, the caps below) and **queues** the write. The queue
    runs after the write of the hook is stored, in the order of the calls, in the same transaction and as the same actor (and the same
    agent, instant and request id). A `Create` answers the id the record gets: the one in `rec`, else a new UUID version 4.
    A `Patch` of an edge is a move, as a client's patch is: `req.Move` of the hook of the inner resource names it, as it does for a raw
    `PATCH` of a client; there is no `Move` method and no bulk one (a loop). A body may hold Go numbers (`int`, `int64`, `float64`...): they
    are read as a JSON body would carry them. The Writer may be used from goroutines of the hook: its calls are serialized.
  - *What it runs through.* Each write goes through the code a client's write does: the Hook of its resource (which may write in
    turn), its Rule and scope (the actor needs the right to the ledger line, not only to the invoice, and a token needs the scope
    of `ledger_line:create`), its moves and `Strict`, the `Part` bump of its parents, its writers set and its outbox message.
    Nothing is skipped. The Rule sees the write that asked for it as `Request.Outer`
    ([policy.md](policy.md#a-write-only-through-another-write)). There is no `If-Match` and no `Idempotency-Key` on an inner write.
  - *What it sees.* The queue runs after the write is stored, so an inner write sees the record of the hook (a `Ref` to it resolves) and a Rule reads it.
    The answer of the client's write is the record read again after the queue ran: a `Part` line that bumped the invoice is in its
    `version` and `ETag`, equal to a `GET` right after.
  - *Caps (tuning, not promised).* The writes nest at most 4 deep below the client's write, a client's write asks for at most 1,000 in all, and a
    write to a record (resource, id) that the write already made, or an inner write already made, is refused. Each is a 422
    `hook_refused` with a fixed text, logged once at error level.
  - *Errors.* The first fault of an inner write fails the **whole** write, whatever the hook does with the error it gets (swallowing it
    changes nothing), and nothing is committed: not the record, not the lines, not an outbox message. The answer is what that write would answer
    alone: 403 (a Rule, or `insufficient_scope` with its challenge), 404, 409, or the 422 `hook_refused` of the hook of the
    inner resource with its text. A body the hook built that is not valid, or a move the moves or `Strict` refuse, is a 422 `hook_refused`
    "the hook wrote an invalid <resource>", not a 400: the client never sent it. A serialization failure runs the whole write again, and the lines are written once.
  - *Where it is valid.* Only inside the call of such a hook. The `Writer` of the hook of a delete or a restore, of a Rule, of any other
    context and one the hook kept after it returned answers `z0.ErrNoWriter` on every call. A replay of an `Idempotency-Key` runs no hook, so no line is written twice.
  - *The outbox.* Each inner write leaves its own message in the same commit, with the `RequestID` of the write that asked for it
    ([outbox.md](outbox.md)).
- Besides those writes the hook has **no side effect**: it is not a pure function of its arguments, a serialization failure runs it again and what it
  read may then differ. Other effects belong in the outbox.
- Order of a write: the record is stamped or merged, the **hook** runs, the fields are checked again (`id`, `version` and the
  other system fields are put back as the engine had them), the rule is asked once with `Old` and the record the hook left, and
  that record must be in the scope of the rule.
- An error of the hook is a 422 with code `hook_refused` and the text of the error, cut to 512 bytes and ended by `…` when longer, which is sent to the client: keep data out of it (`z0.InsufficientScope` is the exception above: a 403 with its challenge). Where the
  actor cannot get the record (a write to an id) it is the 404 of any refusal, and the text is not sent. A hook that panics
  refuses with the text "the hook failed" and the panic is logged at error level, never a 500. A record that fails its fields after the hook is
  the usual 400 `invalid_record`.
- A field the hook fills must be `Optional()` or have a `Default`: a body is checked for required fields before the engine, so it is
  a 400 before the hook runs.
- A delete and a restore run the hook **to refuse only**: `req.Op` is `z0.OpDelete` or `z0.OpRestore`, `req.Old` and `rec` are the stored record
  (`rec` a copy), and an error is the 422 `hook_refused` with its text ("a posted invoice cannot be deleted"; `z0.InsufficientScope` is the 403 or the 404 as above). A change the hook makes to
  `rec` is refused too: a 422 `hook_refused` with the text "the hook may only refuse a delete" (or restore) and one log line at error level,
  never a 500, so its author learns at once. Where the actor cannot get the record it is the 404 of any refusal. A restore of a record that is
  live changes nothing and asks no hook. An idempotent replay (the same `Idempotency-Key`) runs no hook. The probe that draws a hypermedia
  document runs no hook, so a control may be offered that the hook refuses. `/batch` and the MCP `run` tool call the same code.

A Hook that refuses a record can say which member is at fault: it returns a `z0.FieldError{Field: "/data/items/2/qty", Code: "too_small", Detail: "qty must be positive"}` (`Field` is a JSON Pointer into the record the Hook got), or several joined with `errors.Join`, possibly wrapped. The answer stays the 422 `hook_refused` and gains an `errors` member with one item (`field`, `code`, `detail`) for each, at most 20. A `FieldError` whose `Field` is empty or names nothing in the record is a bug of the Hook: it is logged and answered as a 500, never a 422 with no position. A plain error is answered as before. Each `Code` is cut to 64 bytes and each `Detail` to 512, ended by `…`: the client's answer does not depend on the size of a Hook's text.

### Moves

A schema names the steps of an Enum field with a method `Moves() []z0.Move`:

```text
func (Order) Moves() []z0.Move {
	return []z0.Move{
		z0.MoveTo("pay", "status", "paid").From("new"),
		z0.MoveTo("cancel", "status", "cancelled").From("new", "paid").Input("cancel_reason").HighImpact(),
		z0.MoveAny("reopen", "status"), // from any state, to the value of the body's `status`
	}
}
```

Each move is `POST /orders/{id}/pay` (a live record, `If-Match` required, an Idempotency-Key, a body of the Input fields only; no body, and no Content-Type, is the empty object, so a move with nothing to input, or only optional input, is posted bare), a control of the hypermedia document on a record whose value is in `From` (with `fields` for the input), an operation `pay` of `/batch` and a tool of MCP. A write that makes a declared edge by any route, a PATCH too, is that move: `Request.Move` names it for the Rule and the outbox (`Event.Move`). A write that makes the moves of two fields, or is not the move a route names, is a 400 `invalid_record` with the field code `move_refused`; a move plus an edit of another field asks the Rule twice (the move, then the plain `patch`) and needs both. A reason is a field (`cancel_reason`), named by `Input`. Refused at start: a name among `create get list update patch delete restore read search batch mcp healthz` or one that makes another operation's id, two moves with one name or one (field, from, to), a move that goes nowhere, a value outside the Enum, and an Input that is not a mutable field of the record, is the move's own field or is another move's. `HighImpact()` marks a move that pays, deletes or sends outside: for the code that activates and approves, and for a client, whose control for it carries `high_impact: true` (the catalogue, below).

`Enum("status").Values(...).Default("new").Strict()` closes the field: a record starts at the Default (a create with another value is refused) and the value then changes only by an edge a move declares (a `MoveAny` is every edge) or, from a value that is no longer in `Values`, back to the Default. A PATCH or a PUT that ends in any other value is the same 400 `move_refused`, said after the version, the Hook and the Rule; a PUT that leaves the field out sets the Default, so it is refused unless the record is at the Default or an edge leads there. A delete and a restore keep the value, and a `/batch` judges its items in order. Under two racing writes the loser is run again on the state the winner left: 412 with its `If-Match`, else `move_refused` or a legal second step. Strict is refused at start without a Default or a move, and on an Optional, Immutable or Generated field.

A move may say what it is for: `z0.MoveTo(...).Comment("Mark the order as paid")` (the same on `MoveAny`), one to 500 characters, refused at start when empty or longer. It becomes the `description` of the move's OpenAPI operation and of its row of the catalogue; a schema's optional method `Comment() string` says the same of the resource (the `description` of its OpenAPI component, and the fallback of every row of the resource). An app that declares none answers the same OpenAPI document as before.

How the status, the moves, the controls, anonymous reads, the retry and the outbox fit together is told in [lifecycle.md](lifecycle.md).

## 3. Run

`z0.Run(schema.All, options...)` is the whole program: it reads `os.Args`, runs a command and exits.

To embed z0 in a program of your own, `z0.New(schema.All, options...)` returns an `*App`: an `http.Handler` (the API, `/openapi.json`, the explorer and `/mcp`, behind the guard below) that you mount on your own server. `Close` stops what `New` started. `WithPool(pool)` hands it your `*pgxpool.Pool` (`Close` leaves it open) and `InMemory()` keeps the records in memory; with neither, the environment decides, and both are refused. `z0.WithActor(ctx, id)` puts the actor on a request context, in a middleware of yours: it fills `created_by` and `updated_by` and owns the `Idempotency-Key`s. A resource declares who may do what with a `Policy() z0.Rule` method: [policy.md](policy.md). `z0.WithHandler(z0.Handler{Name: "mail", Func: h, Resources: []string{"order"}})` hands every successful write of those resources (all when `Resources` is empty) to your function as an event, from the transaction of the write, at least once, with the API to write back through: [outbox.md](outbox.md).

| Command | Does |
|---|---|
| `serve` (the default) | serves the API until SIGINT or SIGTERM |
| `ddl` | prints the `CREATE TABLE` and `CREATE INDEX` statements |
| `mcp` | serves MCP on stdin and stdout, against the same store |
| `migrate diff [-dir D] NAME` | writes the migration that reaches the declarations; prints its path, or `no changes` |
| `migrate down [-dir D] [-n N] [-allow-destructive] NAME` | writes `D/down/<timestamp>_NAME.down.sql`, the SQL that goes back over the last N migrations (default 1); prints its path; z0 never applies it: see Going back |
| `migrate lint [-dir D]` | analyzes the migrations; prints each finding as `file:line code text` |
| `migrate check [-dir D]` | fails when the directory does not reach the declarations |
| `migrate hash [-dir D]` | rewrites `atlas.sum` for the files in the directory, after you added one by hand; prints `atlas.sum: written` |
| `settings force -reason TEXT KEY VALUE` | the operator's break-glass for an app that stores its settings in a resource (`WithSettingsResource`): writes VALUE (JSON text; `-` reads it from stdin) as the active override of KEY in one transaction, clears a pending proposal and appends one row to `z0_operator_log`; needs `DATABASE_URL`; see docs/settings.md |
| `policy force-activate -reason TEXT VERSION` | the break-glass of the policy engine (contrib/policy, `WithForceActivate`; with `policy.Decisions` the VERSION is `seed`, which puts the first decision tables back): puts a checked or retired version in force outside the API, in one transaction, with a trail row of kind `break_glass` and one row of `z0_operator_log`; needs `DATABASE_URL`; see docs/policy.md |

Exit codes: 0 done (`help`, `-h` and `--help` print the usage on stdout and exit 0); 1 it failed on contact (a database that does
not answer, a start check failed, a file it cannot read), a declaration error (the types do not make a schema), or it found something
(`migrate lint` found a finding, `migrate check` found a difference, `migrate down` found a statement that loses data and was not allowed); 2 it was refused before any contact, because the command line or the environment is wrong (an unknown command or flag, a
variable with a bad value, two variables in conflict, no store named). Flags come before `NAME`. `-dir` defaults to `z0/migrations`.

The environment says where the records are kept:

| Variable | Meaning |
|---|---|
| `DATABASE_URL` | a PostgreSQL whose tables your team made from `ddl` or the migrations |
| `Z0_STORE=memory` | development only: keeps the records in memory, lost at exit; it runs no trigger, so a rule that lives in a trigger does not run on it |
| `PORT` | binds `localhost:PORT` (`localhost:8080` when neither this nor `Z0_LISTEN` is set) |
| `Z0_LISTEN=host:port` | binds as given (`:8080` is every interface); with `PORT` too, `Z0_LISTEN` wins (a PaaS presets `PORT`) and `serve` says so on stderr |
| `Z0_ALLOWED_HOSTS` | comma list of the names accepted as `Host` besides `localhost` and IP addresses (the public name of a deployment behind a proxy that forwards it); each is matched exactly, in lower case, with no wildcard, against the `Host` of the request without its port: write a name (`app.example.com`); an entry that is not a plain name, only letters, digits, `-`, `_` and `.` (a wildcard, a port, a URL), is refused at start, exit 2, naming the entry |
| `Z0_SCHEMA_CHECK=warn` | `serve` starts although the database differs from the declarations, except for a missing unique index (section 5) |
| `Z0_TOKEN` | for the command `mcp`, and only with `WithAuth`: the bearer token of the process, verified once at start for the audience `<resource>/mcp`; a missing or refused one is exit 2, and `Z0_ACTOR` with it is exit 2 ([auth.md](auth.md)) |
| `Z0_ACTOR` | for the command `mcp` only: the actor of every call (what `WithActor` sets for a request); unset, there is no actor and a policy refuses, as for a request with none; a value with a NUL byte or invalid UTF-8 is exit 2. It is safe because the program serves only the process that started it, over its stdin: the operating system user who starts it is the trust boundary, and one who could set the variable could run `serve` against the same database anyway |
| `Z0_DEV_DATABASE_URL` | the scratch database `migrate` replays the migrations on; a malformed URL is exit 2 |

Without `WithAuth` there is no authentication, so `serve` asks every rule, before it binds a port, whether a request with no user may do anything, and says what it found (the texts are in [auth.md](auth.md) "A rule that lets a request with no user in"): open on loopback warns, open elsewhere refuses (exit 2) unless `Z0_ALLOW_NO_SIGN_IN=1`, closed says nothing (`New` and the stdio `mcp` command do not ask). The `Host` of every request, on any address, must be an IP address, `localhost` or a name of `Z0_ALLOWED_HOSTS` (a request with no `Host`, as HTTP/1.0 health checks send, is accepted: a browser always sends one) (else 403 `invalid_host`: a page of another site cannot reach the service by DNS rebinding), and a browser request from another origin is refused (403 `invalid_origin`): a front end served from another origin gets it on every write, so serve it from the same origin as the API, or list the origin of the front end in `Z0_TRUSTED_ORIGINS` (a comma list of exact origins, `https://app.example.com`: scheme, host and optional port, no wildcard; an entry that is not one is refused at start with exit 2). Inside Docker or behind a proxy the connection arrives on a non-loopback address and the rule is the same: set `Z0_ALLOWED_HOSTS=api.example.com` for the name clients use. A request by IP (`http://10.0.0.5:8080`) or `localhost` needs nothing.

Behind PgBouncer or another pooler, see "Behind a pooler" in the README. Exactly one of `DATABASE_URL` and `Z0_STORE=memory` is set; none or both is refused. The development database is never `DATABASE_URL`: `migrate`
refuses a database that holds tables of its own, and leaves it empty again.

Options: `WithBasePath("/api")` when a reverse proxy removes a prefix before the request arrives; `WithoutExplorer()` leaves out
the explorer; `WithoutMCP()` leaves out `/mcp`; `WithAuth(resource, verify, issuers...)` authenticates every path but the public ones ([auth.md](auth.md)); `WithMiddleware(mw)` wraps every path (section below); `WithSettings(...)` registers the choices an administrator may change ([settings.md](settings.md)); an app with no rule on a resource has it closed, and the start says so ([policy.md](policy.md) "Closed by default"). What is served:

| Address | What |
|---|---|
| `/` and each plural, such as `/orders` | the API, in JSON and in z0 Hypermedia |
| `/openapi.json` | the OpenAPI 3.1 document; its `info` has the last element of your module path as the title (a trailing `/v2` is skipped) and the module version as the version: `go run` gives `0.0.0-dev` (the MCP server says the same version), `go build` a pseudo-version per commit (`v0.0.0-<time>-<commit>`), and a tree with uncommitted changes adds `+dirty` |
| `/_explorer` | a page that draws what it opens |
| `/mcp` | the MCP server, over HTTP |
| `/healthz` | liveness: `200 {"status":"ok"}` (`GET` and `HEAD`, other methods 405), `Cache-Control: no-store` |

Without `WithAuth` there is no authentication and `/mcp` is as open as the API; with it every path but `/healthz`, `/_explorer` and the two metadata documents needs a bearer token ([auth.md](auth.md)).

`WithMiddleware(func(http.Handler) http.Handler)` is where authentication, a tenant, a request id or an access log go: z0 has none of them. The middleware runs after the 30 second deadline and the `Host` and `Origin` check (a request of a foreign `Host` never reaches it) and before every path: the API, `/openapi.json`, the explorer, `/mcp`, `/healthz` and the routes of `WithPublic` (there it sees no `Authorization` header and no principal). The two metadata documents of `WithAuth` are served by z0 outside it. Given several, the first given is the outermost. The call of `/mcp` to the API is inside the process and does not run it again, but the actor it set with `WithActor` arrives there. `Run` takes the option as `New` does and keeps its limits, graceful shutdown and commands. `nil` is refused (`New` returns an error; `serve` and `mcp` exit 2; `ddl` and `migrate` never open the store and do not check it). The command `mcp` does not run it: it has `Z0_ACTOR`.

- A middleware that wraps the `http.ResponseWriter` should give it an `Unwrap() http.ResponseWriter` method, so `http.NewResponseController` reaches `Flush` and the answer of `/mcp` is not held back.
- A `Cache-Control` that a middleware sets before the answer of a record is kept; z0 sets `private, no-cache` only when there is none.
- A middleware that panics gets no 500 from z0: `net/http` drops the connection.
- An authentication middleware also guards `/healthz`: let that path through, or the probe of the orchestrator fails; so are the `WithPublic` paths, which carry no token.

```
func authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			next.ServeHTTP(w, r)
			return
		}
		user, ok := verify(r.Header.Get("Authorization")) // your check: a token, a session, a certificate
		if !ok {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r.WithContext(z0.WithActor(r.Context(), user)))
	})
}

app, err := z0.New(schema.All, z0.WithMiddleware(authenticate))
```

`/healthz` is for the liveness probe of an orchestrator. It makes no database call (a probe that pinged the database would restart every replica during a database blip), needs no actor, is outside every policy and the closed default (it names no resource), and is in neither the OpenAPI document nor the entry of the hypermedia API. It stays behind the `Host` guard: a probe by pod IP or `localhost` passes, a probe by a proxy name needs that name in `Z0_ALLOWED_HOSTS`. Its plural is reserved: a resource named `healthz` is refused at start. Readiness is the check at start (section 5): the program does not listen until the database answers and matches the declarations.

## 4. The generator

`go tool z0 generate [dir]` writes `schemas_gen.go` in the package of `dir` (default `.`): every package-level struct type that embeds
`z0.Schema`, sorted by name. It reads the source and checks no field; the declarations are checked when the program starts.
Install it once with `go get -tool github.com/agentum-cloud/z0/cmd/z0`; `z0 init` puts the directive in `main.go`:

```
//go:generate go tool z0 generate ./z0/schema
```

A new resource is a new file, then `go generate ./...`. Forgetting `go generate` is silent: `serve` starts without the new
resource. In CI, `go tool z0 generate -check [dir]` writes nothing and exits 1 when the file is out of date.

## 5. Migrations and the check at start

z0 never runs DDL. `ddl` prints it; `migrate diff NAME` writes `<timestamp>_NAME.sql` and `atlas.sum` into the directory, in
the format of [Atlas](https://atlasgo.io), used as a library: no Atlas program is needed. The diff replays the directory on
the development database, compares the result with the declarations and writes what is missing. Your own tool applies the
files. A file starting `-- atlas:txmode none` holds `CREATE INDEX CONCURRENTLY` and must run outside a transaction: `-- +goose NO
TRANSACTION` in goose, `executeInTransaction=false` in Flyway; Atlas reads the directive. golang-migrate sends a file as one
string, which PostgreSQL runs as one transaction (a multi-statement `CREATE TABLE ...; CREATE INDEX CONCURRENTLY ...` string
answers `cannot run inside a transaction block`): give each concurrent index a file of its own, or set `x-multi-statement=true`.
The file's other statements then run without a transaction too. A failed concurrent build leaves an INVALID index: drop it
before a rerun. Checked on PostgreSQL: the transaction error, the multi-statement string and the invalid index. The settings
of the four tools are from each tool's documentation.
The order of the tables in the output of `migrate diff` and `ddl`, and the bytes of the DDL, are not promised; the naming RULE is: a table is the plural snake name of its resource, a field is a column of that name, an edge is the column `<edge>_id`. The names of indexes and constraints are generated and not promised: they may change. The start check finds a unique index by its columns and its predicate (`WHERE deleted_at IS NULL`), not by its name, so renaming one is harmless; a unique index that is not partial counts as missing.
`migrate check` also fails when `atlas.sum` does not match the files, and `migrate lint` runs Atlas's checks for
destructive, data-dependent and incompatible changes.

When `serve` or `mcp` starts on `DATABASE_URL`, it reads the tables of the declarations (and the table of idempotency
keys) in the schema `public` and compares them. These stop the start, and the message says what to run: a table or column
that is missing, a column of another type, a column that is NOT NULL although the field is optional, a missing unique
index, a table of `public` that the connection's `search_path` does not reach by its bare name (z0 writes no schema: a table of the same name in an earlier schema would answer every request, so `public` goes first; this stops the start even with `warn`), a column z0 does not declare that is NOT NULL without a default (every create would fail), a column of a required
field that already holds a null. These only print a warning: an undeclared column that allows null or has a default, an
undeclared index, a missing plain index, a nullable column of a required field with no null in it. `Z0_SCHEMA_CHECK=warn`
turns the first group into warnings too, except a missing unique index: without it two records may share a value the API
promises is unique. Tables z0 does not declare are never looked at.

### Going back

`migrate down NAME` writes the way back over the last migrations, for an operator who must undo a release. It replays the directory on the development database as `diff` does (left as found), takes the state the files make and the state the files before the last `-n` make (the declarations are not read), and plans the change from the first to the second with the planner of `diff`. The file is `<dir>/down/<timestamp>_NAME.down.sql`, in a folder of its own: `atlas.sum` and `migrate check` do not see it and do not change. Its header names the files it undoes, newest first.

z0 never applies it. Apply it with your own tool, then revert those migration files and the code that needs them, and roll back your tool's table of applied migrations with that tool: z0 keeps none. A file with `CREATE INDEX CONCURRENTLY` starts with `-- atlas:txmode none`, as the files of `diff` do; that line means nothing to a tool that wraps the file in a transaction (goose, golang-migrate), where the `CONCURRENTLY` statement then fails: run it by hand there. Two runs in one second with one `NAME` do not overwrite: the second is an error that names the file.

A statement that loses or may lose data is written after a line `-- DESTRUCTIVE: <code> <reason>`. What is detected: what `migrate lint` reports (`DS`: a dropped table or column; `MF`: a statement that may fail on data already there, such as a new unique index or a column made NOT NULL; `CD`, `BC`), and every change of the type of a column (`TC101`, whatever the width: a narrowing rounds or rejects data, `timestamp` to `timestamptz` reinterprets it). Without `-allow-destructive`, if the file has one, `migrate down` writes nothing, lists them on stderr and exits 1. `-n` above the number of files, or 0, and a directory whose `atlas.sum` does not match, are exit 2.

What `migrate down` does not undo, because Atlas neither inspects nor plans it: enum values (`ALTER TYPE ... ADD VALUE`), views (temporary and materialized too), functions, procedures and `DO` blocks, triggers, row-level security policies, extensions, sequences, domains, grants, and changes of data (`INSERT`, `UPDATE`, `DELETE`, `TRUNCATE`, a `WITH` that writes). When one of the last `-n` files starts a view, function, procedure, `DO` block, enum value or data statement, `migrate down` writes nothing, even with `-allow-destructive` (a file that adds a column and backfills it is refused whole), and exits 1. It exits 1 too when Atlas sees no change at all (a file that holds only a trigger, a grant, a sequence, a domain, an extension or a policy) or has no statement for the one it sees: it never says `no changes` for files it cannot read. Write that part of the way back by hand. A file it does write is the schema's way back only, and when a statement of it cannot run (a rename Atlas planned as an add, a `text` to `integer` change without `USING`) the replay on the development database fails first, nothing is written and the error says the planned undo does not apply.

### Hand-written files

Atlas, which writes the files, cannot write an extension, a trigger or a row-level security policy. Add them as a file of your own in the
directory, named so that it sorts after the file it depends on (`<timestamp>_NAME.sql`). `migrate check` then fails with `checksum
mismatch`, because `atlas.sum` does not know the file: run `migrate hash`. It rewrites `atlas.sum` from the files that are there, writes
no other file (it never edits a `.sql`), needs neither `Z0_DEV_DATABASE_URL` nor the resources, and in an empty directory writes the sum
of no files; a directory it cannot read is exit 1. A file that adds an extension or a policy leaves `check` at 0 and `lint` at 0
(tried with `CREATE EXTENSION IF NOT EXISTS pg_trgm; ALTER TABLE products ENABLE ROW LEVEL SECURITY; CREATE POLICY ...`).

A table the file creates in `public` is a table z0 does not declare, and `migrate diff` and `check` want to drop it
(`drop "audit" table`). Put it in a schema of its own, as the example below does: the comparison looks at the schema `public` only.
(Declaring the table as a resource works too, but then z0 owns its columns.)

**A module ships its tables in a schema of its own.** A package that needs tables that are not resources (no route, no OpenAPI, no MCP tool: password hashes, throttle counters) ships them as SQL files, which the application copies into its migration directory and blesses with `migrate hash`. The tables go in a schema named for the module, never in `public` under a prefix (`identity_password` in `public` is dropped by the next `migrate diff`). A foreign key to a resource is allowed:

```sql
CREATE SCHEMA identity;
CREATE TABLE identity.password (
  account_id uuid PRIMARY KEY REFERENCES public.accounts (id),
  hash text NOT NULL,
  updated_at timestamptz NOT NULL DEFAULT now());
CREATE FUNCTION identity.touch() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN NEW.updated_at = now(); RETURN NEW; END $$;
CREATE TRIGGER password_touch BEFORE UPDATE ON identity.password FOR EACH ROW EXECUTE FUNCTION identity.touch();
```

`migrate check`, `diff` and `lint` stay clean with this file, after a new module file is added in a later version and `migrate hash` is run, and when the resource gains a field; z0 starts and serves the resource only. The foreign key makes the diff that drops the resource fail to replay (`migrate lint` says so), which is the point. A transaction at SERIALIZABLE reads `accounts` and `identity.password` together as it reads any two tables. A test of the repository runs this block on PostgreSQL 18.

### The actor in the database

When the request carries an actor (`z0.WithActor`), z0 sets `z0.actor` in the transaction of that request, a write or a read
(each attempt of a retried write): `BEGIN ...; SELECT set_config('z0.actor', <id>, true)` is sent as one statement, so it costs no round trip of its own. An id that is not valid text (a NUL byte, invalid UTF-8) is refused with 400 `invalid_header` before any rule runs. The setting is local to the transaction: it is gone at
COMMIT or ROLLBACK, so a pooler in transaction mode never hands it to another request. With no actor z0 sends nothing. 16 writers creating and patching for 4 seconds on a loopback PostgreSQL made about 11.1k writes a second without an actor and 9.2k with an
actor set in a statement of its own; riding the BEGIN, 11.7k and 11.5k (medians of six runs, one laptop). A trigger or a policy you wrote reads it as

```sql
NULLIF(current_setting('z0.actor', true), '')
```

`true` makes a missing setting NULL, not an error, and `NULLIF` turns the empty string, which a reused connection reads after the
transaction that set it, into NULL as well. The setting is context, not a security boundary: any session of the role may `SET` it. Use it
to say who did a thing (an audit row), and enforce who may with a policy ([policy.md](policy.md)), a role and grants.

An audit trigger, as a hand-written file after the migration of `products`:

```sql
CREATE SCHEMA audit;
CREATE TABLE audit.log (id bigserial PRIMARY KEY, tbl text NOT NULL, at timestamptz NOT NULL DEFAULT now(), actor text);
CREATE FUNCTION audit.row() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN INSERT INTO audit.log (tbl, actor) VALUES (TG_TABLE_NAME, NULLIF(current_setting('z0.actor', true), '')); RETURN NEW; END $$;
CREATE TRIGGER products_audit AFTER INSERT OR UPDATE ON products FOR EACH ROW EXECUTE FUNCTION audit.row();
```

Run on PostgreSQL 18 (after `migrate hash`, `migrate check` and `migrate lint` exit 0, `migrate diff` says `no changes`): a `POST /products`
from a middleware that called `WithActor(ctx, "alice")` leaves a row with `actor = alice`; one with no actor leaves NULL; both
the same through PgBouncer in transaction mode.

### Rules in the database: triggers and refusals

A rule the database enforces (a ledger that must balance, a period that is closed) is a trigger or a CHECK constraint, in a hand-written file. When it refuses a
write, the answer is a **422** with the code `database_refused` (a problem of RFC 9457, in REST, in `/batch` with the index of the operation, and in MCP), and its `detail` is
one thing only: for a `RAISE EXCEPTION` of your function (SQLSTATE `P0001`), the message you wrote; for a CHECK constraint (`23514`), the name of the constraint. Nothing else
of the error is sent or logged by z0: not PostgreSQL's `DETAIL` (for a CHECK it is `Failing row contains (...)`, every column, a Secret too), not `WHERE`, not `HINT`. Every other class of error stays a 500
`internal_error`, with its text in the log only. A transaction that PostgreSQL cannot serialize is still run again (`40001`, `40P01`, and once `23505`, `23P01`) whatever your trigger does.

```sql
CREATE SCHEMA ledger;
CREATE TABLE ledger.balance (account bigint PRIMARY KEY, total bigint NOT NULL CONSTRAINT balance_not_negative CHECK (total >= 0));
CREATE FUNCTION ledger.apply() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NEW.period <= 202512 THEN RAISE EXCEPTION 'the period is closed'; END IF;
  INSERT INTO ledger.balance (account, total) VALUES (NEW.account, NEW.amount)
    ON CONFLICT (account) DO UPDATE SET total = ledger.balance.total + NEW.amount;
  RETURN NEW;
END $$;
CREATE TRIGGER postings_apply BEFORE INSERT ON postings FOR EACH ROW EXECUTE FUNCTION ledger.apply();
```

for a resource `Posting` with the `Int` fields `account`, `period` and `amount`. `POST /postings` with `period` 202512 answers `422 database_refused`, `detail` `the period is closed`; one that
would take the balance of its account below 0 answers `422 database_refused`, `detail` `balance_not_negative`; both leave no row. A test of the repository runs this block on PostgreSQL 18,
and `migrate check`, `diff` and `lint` stay clean with it. A rule that refuses at COMMIT, a deferred constraint trigger (`CREATE CONSTRAINT TRIGGER ... DEFERRABLE INITIALLY DEFERRED`, the way to check that the rows of one transaction balance), answers the same 422; a `/batch` it refuses has no `index` in `errors`, since no operation did it.

- **Write no data in the message of `RAISE`, nor in its `USING CONSTRAINT`.** The message (and the constraint name) is sent to the client as it is: `RAISE EXCEPTION 'balance of %', NEW.account` tells every caller the account. A fixed sentence, or a name, is safe.
- **A CHECK on a table z0 declares does not survive**: z0 owns the constraints of its tables, and the next `migrate diff` writes `DROP CONSTRAINT`. Put the rule in a trigger there, or the CHECK on a table of your own schema, as above.

### Operations: the timeouts of the role

At start z0 reads `statement_timeout`, `idle_in_transaction_session_timeout` and `lock_timeout` of its role and database. PostgreSQL's
default for each is 0, unbounded, so this is a warning, never a refusal: one line on stderr for each that is 0,

```
z0: warning: statement_timeout is 0 (unbounded): ALTER ROLE "app" IN DATABASE "shop" SET statement_timeout = '30s'
```

and none when all three are bounded. A request already has 30 seconds, but that bounds the client: a crashed client, or a pooler that
keeps the server connection after its client left, leaves a statement running or a transaction idle with its locks held, and only the
role's settings end it. Run the statement the line prints (the value is yours to choose) and restart.

## 6. Errors you will see

Declaration errors come all at once, one per line on stderr (exit 1), led by the file and line of the field (the path is relative to the working directory when the file is below it, else just the file name):

```text
order.go:17: resource "order": field "total" cannot be sorted: Sort needs an Int, Time, Date or Decimal field that is not Optional
```

A line is also given for a type that does not embed `z0.Schema`, a missing `Fields` method, a duplicated field, an Enum with
no `Values` or a `Default` that is not one of them, an edge whose target is not declared, and an edge named like a field.

A request body must be valid UTF-8 JSON with no repeated member name (RFC 7493); otherwise the answer is 400 `invalid_body`, and the
`detail` names the rule and where it was broken.

The order of the members of a JSON object, in an answer, a document or a record, is not promised.

### The catalogue

Everything the API can do is one list, and `z0.Operations(schemas)` returns it as data (the schemas are checked as `z0.New` checks them, with the same errors): for each resource `list`, `create`, `get`, `update`, `patch`, `delete`, `restore` and each move, and the `batch`, ordered as the paths of the OpenAPI description. REST, OpenAPI, the hypermedia controls and MCP are all built from the same list, so a tool that reads it (an admin screen, a workflow that names operations) cannot drift from them.

```text
ops, err := z0.Operations(schema.All)
for _, o := range ops {
	fmt.Println(o.ID, o.Effect, o.Scope) // cancel_order high_impact orders:cancel
}
```

An `Operation` has the `Resource` ("order", empty for `batch`), `Name` ("cancel"), `ID` (the `operationId` of OpenAPI), `Method`, `Path`, `Effect`, `Scope`, and for a move `From`, `To` and `Input`; `Idempotent` (takes an `Idempotency-Key`), `IfMatch` (takes an `If-Match`) and `Errors`, the codes of the problem documents it can answer, sorted: the codes of its own outcomes (a code that cannot hold for the resource is left out: no `unique_conflict` without a `Unique` field, no `referenced` on a record no edge names, no `hook_refused` on a resource with no Hook) and those its body, `If-Match`, `Idempotency-Key`, hook and write imply; the `batch` lists the union of what its operations can answer, so `hook_refused`, `referenced` and `unknown_reference` only in an app that has a Hook or an edge. A row leaves out the codes any request can meet: `unauthorized`, `forbidden` (of the policy; the `batch` lists it, as its operations are judged one by one), `insufficient_scope`, `body_too_large`, `not_acceptable`, `invalid_host`, `invalid_origin`, `internal_error`, `no_such_path` and `method_not_allowed`. `move_refused` is no problem code: it is the code of a field inside an `invalid_record` (also from a create, an update or a patch that breaks a `Strict` field), so no row lists it; read `errors` of the answer for it. A test makes the server answer each listed code, and checks that a row names no code the server never sends. `Scope` is the scope a token needs, the name the check of a token uses (`orders:cancel`), computed by the same function; `batch` has none, it needs those of its operations. Use it as the vocabulary of what a grant may allow: there is no second naming.

`Effect` says what an operation does: `read` changes nothing, `write` changes records (a delete can be restored), `high_impact` is a move declared with `HighImpact()`, or a delete the schema lists in its method `HighImpact() []z0.Op` (only `z0.OpDelete`; another operation or an empty list refuses the start). A delete can be restored, but an app may say its own is high impact: a posted document, a user. The row is the one source: the control of the operation carries `high_impact: true` (on a record), the OpenAPI operation `"x-z0-high-impact": true` (its variant in the request body of `/batch` too), the explorer asks before it runs one and the MCP instructions tell an agent to ask the person first; no other operation has a member. It changes no permission: it is information a client acts on, and who may press the control stays the Rule's. `external` (a call that leaves the transaction) and `pure` (no authority, no write, no outside call, no clock) are defined and reserved: no declaration sets them yet.

A tool decides by these members and not by an operation's `Name`. `Op` is what the resource's Rule is asked for the row (`list`, `get`, `create`, `update`, `patch`, `delete` or `restore`: a move is `patch`, a download or an open of a file is `get`; empty for `batch` and an upload). `Result` is what a success answers with: `record` (`z0.ResultRecord`), `page`, `file`, `batch`, or `none`, no record (a delete, whose plain JSON answer is an empty 204, and an upload, which answers the metadata of the file). `Idempotent` is true for every write of a record and for the `batch`, not for a read or an upload. `z0.ResourceName(s)` is the `Resource` of the rows of the schema `s` (`APIKey` is `api_key`), and `z0.ConditionFields(s)` lists what a condition on its records can name, as `[]z0.FieldInfo`: `id`, `created_at`, `updated_at`, `created_by`, `updated_by`, `created_kind`, `created_via`, the declared fields and the edges (`customer_id`), and the `Secret()` fields, marked `Secret`, which no condition may name (`secret_field`); a JSON field is listed, and no comparison reads it.

#### A node for a designer: forms, schemas, ports

A workflow designer, an admin screen or an agent draws every operation as a node from this one list, and nobody writes anything per node. Each row also has a `Label` ("Approve order", the summary of its OpenAPI operation), a `Description` (the move's `Comment`, else the resource's, else empty), a `Group` (the resource; empty for `batch`), `Fields` (the input form: the `_fields` entries the hypermedia control of the operation carries, as `z0.FormField`: name, type, required, options, bounds, `immutable`, description), `InputSchema` (the JSON Schema of the body, absent when it has none; for a patch a field may be `null`, which removes it) and `OutputSchema` (the JSON Schema of the success answer: the record, a page of records, or the batch answer; absent for none). Every `$ref` is inlined, so a row stands alone. The upload row of a File field takes the raw bytes of the file, so it has no `Fields` and no `InputSchema`; its `OutputSchema` is the metadata of the stored file. The OpenAPI description, the hypermedia forms and the catalogue are made by the same builders, so they cannot say different things; a test sends every example body to its route and checks the answer against the schema.

`Outputs` is always `["ok", "error"]`: a node has two ports. `error` carries the problem document, its code one of the row's `Errors`. There is no port per value of a Strict field: a branch on the state of a record is a switch on the field of the `ok` output, so there is one way to branch, not two.

#### GET /catalogue.json

The same list is served read-only as `{"operations": [...], "problems": [...], "resources": [...]}`, in the order of `z0.Operations`, under the access rule of `/openapi.json` (a token under `WithAuth`, a visitor only under `WithAnonymous`; no hypermedia document, no link from the entry, no MCP tool: an agent reads it with `open`, or reads the OpenAPI description). `?resource=order` keeps the rows of one resource, so a client that reads in pieces gets each under a size limit; an unknown name, a repeated parameter or another parameter is a 400 `invalid_query`.

- `problems` has one entry for each problem code z0 answers with: `code`, `status`, `retry` and `fix`. `retry` is `no`, `same` (send the same request again, with the same `Idempotency-Key`: `contention`, `outcome_unknown`) or `after_read` (read the record for its version, then send: `precondition_failed`). A test makes the server answer every code and checks each against its row; `invalid_operation` is the item of the `errors` of an `invalid_batch`, and `not_acceptable` is the answer of the entry of the service only.
- `resources` has, for each resource, `actions` (the names a policy row uses: the name of every row, and `read` for a get and a list together), `fields` (what a `Where` of a policy accepts: every declared field but a Secret, and the system columns `id`, `created_at`, `updated_at`, `created_by`, `updated_by`, `created_kind` and `created_via`; for each its `kind`, its `enum` values, the comparisons its type takes (`eq`, `in`, and `gt`, `gte`, `lt`, `lte` for an Int, a Time, a Date and a Decimal) and `query: true` when the list's query string takes it too, that is a field declared `Filter()` or `id`, `created_at`, `updated_at`) and `implies` (what a scope name gives beyond itself: any scope of the resource gives its read, a token that holds only `create` reads only the records its actor created). All three are read from the code that checks them, never from a second list; a test builds a scope for every listed field and comparison on both stores.

Not in the catalogue: the settings of a flow node (its place on a canvas, notes, retry, `on_error`), an icon, and the settings registry (`x-z0-settings`). These are Experimental, like the rest of the catalogue: the member names may change in a minor release.

## 7. What is not public

Only the names of `go doc github.com/agentum-cloud/z0` are public. The handler, the stores, the documents, the MCP server
and the migration code are in `internal/` and can change. A store or handler cannot be added yet.

## 8. Where z0 differs from ent

- One builder type, `FieldBuilder`, has every method; ent has one builder type per field type. A method that does not apply
  (`Values` on an Int) is an error at start, not at compile time.
- `Field` is sealed: only the builders make one.
- There is no registry filled by `init`: the generated `All` is passed to `Run`.
- z0 generates no client: the API is made at run time from the declarations.
- Edges, for a reader who knows ent: `To` is many-to-one, with the key on the side that declares it (ent writes `To(...).Unique().Field("x_id")` for that). `Unique()` makes the edge one-to-one in both directions.
- `Ref` goes on the `To` edge and names the link back on the target; in ent the back edge is declared on the target with `From`.
- An edge is required, and `Optional()` adds NULL; in ent an edge is optional unless it is `Required()`.
- The key column is always `<name>_id` (the edge `customer` gives `customer_id`).
