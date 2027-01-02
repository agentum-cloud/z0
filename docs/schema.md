# Declaring resources and running them

You declare resources and their fields as Go types. z0 serves them as an HTTP API with its OpenAPI 3.1 description,
[hypermedia](hypermedia.md), an explorer page and an [MCP server](mcp.md), and keeps your PostgreSQL schema in step through
migration files.

## The first application

With Go and Docker:

```sh
go run github.com/agentum-cloud/z0/cmd/z0@latest init shop
cd shop
docker compose up
```

[Learn z0 with one small app](start.md) goes on from there: the sign-in, a change of the resource, the rules and an AI agent.

**`z0 init [name] [--module PATH] [--owner ADDRESS]`** makes the directory `name` with a whole application in it. It asks nothing, and needs the network once, for the modules.

- It refuses a directory that is not empty (exit 2). When it cannot finish, it leaves nothing behind.
- `--module` is the path of the Go module, `example.com/name` by default. `--owner` is the address of the person who owns the rules, `owner@example.test` by default, whose mail only the inbox of `compose.yaml` gets.
- With no name it makes the application in the current directory, which may have a `go.mod`, and refuses one that has a file of its own to write.

| File | What it is |
|---|---|
| `main.go`, `deploy.go` | the `go:generate` directive, the modules (identity, mail, audit, settings, z0 UI) and `z0.Run`; what the environment says |
| `z0/schema/invoice.go`, `z0/schema/schemas_gen.go` | one resource with one action, and the generated list |
| `z0/migrations/`, `z0/trail/` | the SQL of the tables, and the command that prints the triggers of the [audit trail](audit.md) |
| `compose.yaml`, `.env` | the trial on your own machine: PostgreSQL, an inbox and the application, each on `127.0.0.1` alone; its ports, its keys and the name of its containers, made for it |
| `Dockerfile`, `.env.example` | the image, for a server too, and what a server sets |
| `README.md`, `AGENTS.md`, `.gitignore`, `.dockerignore` | how it runs; where an AI agent finds the [guide](../AGENTS.md) of the z0 version in `go.mod`; `.env` left out of git and of the image |

Who may use the invoice is in none of them: the owner chooses it in the application, which is closed until then ([start.md](start.md#1-run-it)).

**`<app> init --owner OWNER`** declares the owner, who alone may then put a rule in force ([policy.md](policy.md)), and puts the first tables of z0 and its modules in force.
It needs PostgreSQL: `DATABASE_URL`, and the tables of the migrations or of `<app> ddl`. The variable `Z0_OWNER` declares the owner at the start in its place.

- The same owner again writes nothing. One declared earlier changes nothing, and the command says so.
- **An owner never declared before is a hand-over**: the tables of the decisions are put in force for the new one, and the rules of your resources stay as they are.
- OWNER is the actor id as given, unless a module turns it into one (`Plugin.OwnerKey and Plugin.OwnerResolve`): `contrib/identity` finds or makes the user of an email address, whose address must be verified.
- A first start with no owner declared puts the tables of z0's modules in force. Nobody may change them until an owner is declared.

Nobody may use a resource you add until an owner chooses its rule. The generated code never executes anything from a table.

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
		z0.String("number").MaxLen(100).Unique().Title().Filter().Search(),
		z0.Enum("status").Values("new", "paid", "shipped", "cancelled", "returned").Default("new").Strict().Filter(),
		z0.Int("total").Min(0).Optional().Filter(),
		z0.Time("placed_at").Optional().Filter(),
		z0.Email("contact").Optional(),
		z0.Phone("phone").Optional(),
		z0.URL("website").Optional(),
		z0.Domain("domain").Optional(),
		z0.Text("note").Optional().MaxLen(2000),
		z0.Text("return_reason").Optional().MaxLen(2000).Strict().Comment("What was wrong, in the words of the customer."),
	}
}

// Edges lists what an order names: its customer, which must be live when the order is written.
func (Order) Edges() []z0.Edge { return []z0.Edge{z0.To("customer", Customer{})} }

// Actions lists the steps of an order, the only ways its Strict status changes: pay moves a new order to paid (POST /orders/{id}/pay, or
// a PATCH that makes the same step), ship a paid one to shipped. An order starts new. cancel ends a new order, and no action leads back:
// HighImpact makes every client ask the person first. return takes back a shipped one, and is the one thing that writes return_reason: it is
// Strict, and the Input of this action.
func (Order) Actions() []z0.Action {
	return []z0.Action{
		z0.Act("pay").Sets("status", "paid").From("new"),
		z0.Act("ship").Sets("status", "shipped").From("paid"),
		z0.Act("cancel").Sets("status", "cancelled").From("new").HighImpact(),
		z0.Act("return").Sets("status", "returned").From("shipped").Input("return_reason"),
	}
}

// Writers keeps who wrote an order, and the agent each acted through, so a row of the policy can read them ($request.writers).
func (Order) Writers() bool { return true }
```

Who may use it is no part of the declaration. That is a permission table, data in the database, which an owner puts in force; a resource with none is closed ([policy.md](policy.md#closed-by-default)).
In the example Alice, an owner, [chooses it on the screen](../examples/orders/README.md#run-it).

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
// Command orders serves the resources of its schema package. Who may do what is data in its database, which an owner puts in force: the program brings none, so
// a new one is closed until somebody has chosen (README.md).
package main

import (
	"fmt"
	"os"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/examples/orders/z0/schema"
)

//go:generate go tool z0 generate ./z0/schema

func main() {
	opts, err := options(os.Getenv)
	if err != nil {
		fmt.Fprintln(os.Stderr, "orders:", err)
		os.Exit(2)
	}
	z0.Run(schema.All, opts...)
}

// options is, only when ORDERS_DEV_LOGIN is set, the trial login of dev.go with the screens of screens.go, which need somebody signed in.
// It reads the environment through getenv (os.Getenv in main), so a test gives it its own.
func options(getenv func(string) string) ([]z0.Option, error) {
	if getenv("ORDERS_DEV_LOGIN") == "" {
		return nil, nil // no login: a request with no user is refused (put z0.WithAuth here in a real application)
	}
	login, err := trialLogin(getenv("Z0_LISTEN"))
	if err != nil {
		return nil, err
	}
	pages, err := screens(schema.All, trialSession)
	if err != nil {
		return nil, err
	}
	return append(login, pages), nil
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
| `Filter()` | a list can be filtered by `?name=value` and `?name_ne=value` (an Int, Time, Date or Decimal also by `_gt`, `_gte`, `_lt`, `_lte`; a Ref or an Enum also by `?name_in=a,b,c`; an Optional field also by `?name_null=true` or `false`); adds an index |
| `Search()` | on a String that is `Filter()`: a list can be searched by any part of the text, `?name_contains=duong`; adds a column `name_fold`, its index and the PostgreSQL extension `pg_trgm`; see Search below |
| `Sort()` | a list can be sorted by `?sort=name` or `?sort=-name`; adds an index. Only a required Int, Time, Date or Decimal |
| `HookSet()` | a client body never writes the field: the Hook (or the engine's own writes) does. Read-only in the OpenAPI document. See [A field that the Hook sets](#a-field-that-the-hook-sets) |
| `Default(v)` | the value a create or an update gives the field when the body has none |
| `MinLen(n)`, `MaxLen(n)` | bound a text field, in code points (a String has 4,000 as its default maximum, a Text 1,048,576) |
| `Pattern(re)` | the whole value of a text field must match the RE2 expression (it is anchored); a value that does not is 400 `wrong_type` with the pattern in the detail; a bad expression, or a field that is not text, is refused at start |
| `Min(n)`, `Max(n)` | bound an Int or a Decimal by a whole number: a value past the bound is a 400 `invalid_record` with the code `too_small` or `too_large` at the field, and the bound is the `minimum` and `maximum` of the field in OpenAPI and `_fields`. A Decimal is compared exactly (never as a float), and its bound is also a CHECK of the table, `<plural>_<field>_check` (with the field's `Check`, when it has one), so the module's own SQL cannot write past it (the column of a `Secret` Decimal holds seals, and [their check](#sealed-at-rest) alone); `z0 migrate diff` adds it |
| `Comment(text)` | says in 1 to 500 characters what the field is: the `description` of the field in the OpenAPI document and in the forms (`_fields`) of the hypermedia API, so the explorer and the MCP tools show it; it is not in the DDL, so a new text needs no migration |
| `Label(text)` | names the field in words for people (a form, a column head): the `label` of the field in the forms (`_fields`) of the hypermedia API and in the catalogue's forms, and the `title` of its schema in the OpenAPI document; the name stays the key. It is 1 to 500 characters on one line, with no control character and no bidirectional override (the rule of a text value), else an error of the schema naming the field; it is not in the DDL. `_fields` lists every field of the resource, masked ones included: the label, the name and the Comment of a field are schema text, no secret, and a mask hides values only. |
| `Title()` | the field that names a record of the resource to a person (a list row, a link, a choice): `title` is true on its entry in `_fields` (not JSON Schema's `title`, which is the `Label`) and `x-z0-title` on its OpenAPI schema. A resource has at most one, and a Secret, JSON or File field cannot be it: each is an error of the schema, with the field named. The field may be masked or Optional, so a record can lack its title member (a UI falls back to the id). |
| `Immutable()` | a create sets the field, and then it is changed only by an [action](#actions) the request names, whose `Input` holds it: any other replace or patch that ends with another value (a hook's change too, and an action a PATCH makes without naming it) is a 400 `invalid_record` with the code `immutable` at the field, said after the version, the Hook and the table (a caller the table refuses gets its refusal whatever the stored value); the same value, or a patch that leaves it out, is fine; a delete and a restore are not affected; the explorer, `_fields` (`immutable`) and the OpenAPI description say so; z0 adds no database rule, a trigger is yours |
| `Part()` | the record is a part of the one the edge names, as a line is of an order: every write of it bumps the version of that one, in the same transaction ([relations.md](relations.md#a-part-of-a-whole)). |
| `Secret()` | the client writes the field and no answer holds it: see Secret below |
| `Digest(prefix)` | a String that z0 makes, shows once and keeps only as a digest: see [Digest](#digest). |
| `HintOf(digest, n)` | the field holds the first `n` characters (1 to 16, prefix included) of the value of the Digest field `digest`, to tell one key from another in a list. Optional; a body that names it is a 400 `generated`. |
| `Values(v...)` | the values of an Enum; on any other field it is an error |

**The fields z0 adds to every resource.** A client cannot write them, and a schema cannot declare a field of the same name.

| Field | What it is |
|---|---|
| `id` | a UUID v4 |
| `version` | the ETag, which a write sends back in `If-Match` |
| `created_at`, `updated_at`, `deleted_at` | the instants |
| `created_by`, `updated_by`, `deleted_by` | the actors |
| `created_kind` | the kind of the principal of the create: `person`, `agent` or `service`. A handler's own write has none, so it is empty |
| `created_via` | the agent it acted through (`Principal.Via`) |

**`created_kind` and `created_via`** are set at the create and never changed. Each is absent (NULL) when unknown or there was no agent, on every record made before the columns existed, and on rows a module writes with its own SQL.
So `created_kind` `eq` or `in` never matches such a record. An existing table gets both columns from `migrate diff` (nullable); apply it, then deploy.

**A create may carry its own `id`**, a UUID v4 in lower case. Anything else is 400 `invalid_id`; one already used, a deleted record's too, is 409. The `id` of a record never changes, and one sent with an update is ignored.
A resource that declares `Actor()` (`flow`, `user`, `api_key`) takes none: z0 draws its id, and a create that names one is 400 `invalid_id`.

### Several changes at once: `/batch`

`POST /batch` makes up to 100 changes to any resources in one transaction, each operation naming its `resource` (`orders`). So a customer with its own `id` and the order that names it are made both or neither.

**A dry run.** A batch may say `"dry_run": true` to learn what it would do before doing it. The default is false; any other value is a 400 `invalid_batch`.

It runs as a real batch does, in its transaction, with every table, scope, Hook, Writer write and check. Then the transaction is rolled back, and the answer is `{"dry_run": true, "results": [...]}` with the records as the transaction left them.
What an operation meets is answered as in the real batch, a refusal with the same status, code and `errors` item.

- **What it does not see.** What PostgreSQL checks only at the commit, for a dry run has none: two records that clash on a `Deferred()` tuple, or a deferred trigger of yours that raises, answer 200 in the dry run and are refused in the real batch.
- **Nothing is kept**: no record, no outbox row (so no handler runs) and no answer under an `Idempotency-Key`, which is why a dry run that sends the header is a 400 `invalid_header`.
- **A sequence a trigger draws from** (`nextval`) still advances, because PostgreSQL never rolls a sequence back, so a dry run leaves a gap in such a numbering. A numbering kept in a table rolls back with the rest.
- **It answers nothing a real batch would not**: it needs the same rights, and a refused item answers its 403 or 404.
- **What it generates is not reserved.** An id, a version or a timestamp may differ when the real batch runs, so send your own ids if you need them to match.
- Only `/batch` has it (a single write is a batch of one), and the MCP `run` of the `batch` control passes it through.

```json
{"dry_run":true,"operations":[{"resource":"orders","op":"create","body":{"id":"44444444-4444-4444-8444-444444444444","number":"A-1"}}]}
{"dry_run":true,"results":[{"op":"create","record":{"created_at":"2026-12-02T10:00:00Z","id":"44444444-4444-4444-8444-444444444444","number":"A-1","updated_at":"2026-12-02T10:00:00Z","version":1},"status":201}]}
```

### A deleted record

It is not found in plain JSON: its address answers 404, also with `include_deleted=true`.
The z0 Hypermedia type shows it at the same address (200, with `deleted_at` and a `restore` control), so a client that opens a record learns it is deleted and can bring it back.
This difference is deliberate (`TestADeletedRecordIsADocumentAtItsSelf`).

### Names

A resource is named after its type in snake case (`Order` is `order`, `APIKey` is `api_key`), and its plural comes from ent's English rules (`orders`, `people`). Resource, plural and field names match `^[a-z][a-z0-9_]{0,39}$`.

**Two spellings of a resource exist.** `Event.Resource`, `Request.Resource` and the `resource` column of `z0_outbox` hold its NAME (`order`, as the `z0.Schema` type gives it). A URL and the `resource` of an operation of `/batch` use the PLURAL (`orders`).

**To fix a plural**, or to have another, add a method: `func (Order) Plural() string { return "orders_list" }`. It exists because z0 puts the plural in URLs.
The rule is that of go-openapi/inflect, and only the words of `TestNamesAndPluralsAreFixed` are pinned: the plural of any other word may change with the library.

**How a type name becomes a name:**

- An acronym is one word to the next capital: `XMLHTTPRequest` is `xmlhttp_request`, `AWSIAMRole` `awsiam_role`, `APIKey` `api_key`, `HTTPServer` `http_server`, `UserIDs` `user_ids`.
- Digits join: `S3Bucket` is `s3bucket`, `EC2Instance` `ec2instance`, `Order2Line` `order2line`, `B2BCustomer` `b2b_customer`, `OAuth2Token` `oauth2token`, `V2Order` `v2order`.
- A run of three capitals or more followed by a single lower-case letter is refused when the schema is declared, because the last capital could end the acronym or start the next word (`PDFs` would be `pd_fs`).
  Write the acronym with one capital: `Pdfs` is `pdfs`; `URLsMap` is refused, write `UrlsMap`: `urls_map`.
- A field name is written as a string (the pattern above) and is never converted, so it has no such case.

**Names that are taken:**

- The OpenAPI document gives a resource the schemas `order` (an answer), `order_replace`, `order_create` and `order_patch`.
  So a resource named `problem` or `z0_document`, or one whose name is another's `_replace`, `_create` or `_patch` (`Order` beside `OrderCreate`), is refused when the schema is declared.
- The query names `limit`, `cursor`, `sort`, `include_deleted`, `expand` and `id_in`. A filtered field cannot end in `_in`, `_ne`, `_null`, `_prefix` or `_contains`.
- A field name never starts with `z0_`: the prefix is reserved for the tables, settings and columns of z0.

### Filters of a list

| Parameter | What it lists |
|---|---|
| `?id_in=a,b,c` | the records with those ids, on every resource |
| `?name_in=a,b,c` | on a Ref and an Enum field with `Filter()`: those with one of the values |
| `?name_ne=v` | "not equal to v". A record whose field is empty is not equal to it (SQL's `IS DISTINCT FROM`, not `<>`); add `&name_null=false` for "holds a value other than v" |
| `?name_null=true`, `?name_null=false` | the records whose field is empty, and those that hold a value |

- **`_in`** takes a comma list of one to 200 values, each as valid as one value of the field (a lower-case UUID v4, a member of `Values`). A repeated value changes nothing.
  An empty list, more than 200 values or a bad one (the answer names its position) is 400 `invalid_query`.
- **`_ne` uses no index**, so pair it with an indexed filter: a list filtered by it alone, or by a field the caller's mask hides, reads the whole table.
- **`_null`** with any other value is 400 `invalid_query`, and so is `_null` on a field that is not Optional. Such a field is never empty as stored: the parameter does not exist, as `_in` on an Int.
- A field the caller's mask hides reads as empty in every filter ([policy-reference.md](policy-reference.md#the-fields-a-read-shows)).
- **A cursor is opaque.** It is valid only for the filters and the sort of the list it came from (used with other ones it is 400), and it is not promised across releases.

### A field that the Hook sets

`HookSet()` is for a field no client body writes.

**A body that names it** is a 400 `invalid_record` with the code `generated`:

- on a create with any value, the Default's too, as the body is judged before the defaults go in;
- on a replace or a patch unless it repeats the stored value. It is said after the version, the Hook and the table, so a caller the table refuses gets its refusal whatever the stored value;
- on an `activate` or a `regenerate` with any value.

A replace or a patch that leaves it out keeps the stored value, never the Default.
Whether it may stay empty is as for any field: `Optional()` may stay null, a `Default` is where it starts, and with neither it is required after the hook (and a required one needs a Hook).

**What the Hook must know.** The Hook owns what it puts there.

- **The Hook of a replace or a patch may receive a client's value in the field**, and the write is refused after it. So a Hook does not take that value as its own state.
  A HookSet field the caller's mask hides is outside its write, and the Hook gets the stored value ([policy-reference.md](policy-reference.md#the-fields-a-read-shows)).
- **Its change is no edit of the request**, since no body writes it. An action whose Hook changes it is asked of the rows as the action alone, not as a patch beside it.
  So a Hook that copies a request value (an Input, say) into a HookSet field makes that value writable under the action's rows alone.
- **The same holds for a `Ref`.** The token's `<target>:read` is asked only for a Ref the client's body names and changes ([policy-reference.md](policy-reference.md) "Scopes").
  So a Hook that sets a Ref from another request value (an Input, a text field it resolves) takes the target's read scope on itself, for example by `z0.InsufficientScope("<target plural>:read")`. The rows of the target judge the edge all the same.
- **Such a Hook resolves the value through the caller's get, never by a raw read alone.** It reads the candidate and asks
  `z0.Allowed(ctx, z0.Request{Resource: "<target>", Op: z0.OpGet, Old: candidate}, z0.PrincipalFrom(ctx))`. It answers a refusal as no match, so a hidden target resolves as an absent one.
  A raw read would tell the caller what it cannot see: the target the record already names is kept and not judged again (the write commits), another hidden one is judged (400).

### Strings

`z0.Strings("recovery_codes")` is a list of texts for the `Answer` of a [Route](plugins.md): its OpenAPI schema is an array of strings.

It is answer-only. A schema that declares it in a stored resource does not start (a list is no column).
Neither does a route that puts it in its `Body`, because a request list has no size bound (a `MaxItems` is added when a route first reads one).

### JSON

`z0.JSON("data")` holds any JSON value in a `jsonb` column: an object, an array, a string, a number or a boolean; `null` means absent.

- It takes `Optional`, `Immutable`, `Secret` and `Comment`; not `Filter`, `Sort`, `Unique`, `Enum` or `Default`. A [Hook](#hooks) checks its shape.
- A value is at most 1 MiB encoded and 64 levels deep. Every fault is one item of one 400 `invalid_record`, at its own pointer: `/data/a/0`, code `too_deep`, `too_large`, `forbidden_character` or `wrong_type`.
- A repeated member name is a 400 `invalid_body` with its pointer, on REST, in a batch and through the MCP tool.
- **Numbers stay exact.** They are kept as text, written as PostgreSQL's numeric prints them (`1e2` is `100`, `-0` is `0`, `12.50` stays `12.50`), and a number over 1,000 digits once written out is refused.
- The members of an object come back sorted by name: the order a client sent them is not kept.

A `PATCH` merges inside the value as RFC 7396 says, like the whole API: a member set to `null` is deleted, an object merges member by member, and an array or a scalar replaces what was there (`"data": null` removes the field). A merge that ends past the caps is refused with the faults of a write.

A Hook sees the value as Go values and must write it back as the same: `map[string]any` for an object, `[]any` for an array, `string`, `bool`, `nil` for a `null` inside the value, and `json.Number` for every number (never `int` or `float64`: the value is then a 400 `wrong_type` at that member).

### Secret

`Secret()` is for a value the app reads back and no one else may: a TOTP key, a PIN, a token for a provider. A create, a replace or a patch writes it, the store keeps it, and the code that owns the resource sees it (below).

**A value that is only compared is not a Secret.** A random key is a [Digest](#digest) (a SHA-256 is enough for 256 random bits). A low-entropy one such as a password is a hash a module keeps (argon2id).
A password hash belongs in a module's own table, not in a resource: see "A module declares its tables, and ships its rules as one SQL file", as `contrib/identity` does.

**It is in no answer:**

- not in the one of the write that set it, nor in its replay with the same `Idempotency-Key` (the kept answer is cut before it is stored);
- not in a get, a list, an embedded target (`?expand=` cuts with the target's own Secret fields), a `/batch` result, a hypermedia document, an event, or the MCP tools.

OpenAPI and `_fields` mark it `writeOnly: true`. It is required in the create schema only, because no answer has it. The length of a page and its `next` do not depend on the size of a Secret.

**No row of a table reads it.** One that names a Secret, as its field or in a reference, is refused when the table is saved (`secret_field`).
The cursor binds a digest of the filter values, so a list scoped on a PIN would be an oracle of it.

**A client that changes a secret uses a new `Idempotency-Key`.** The fingerprint that tells an `Idempotency-Key`'s request from another covers that a Secret member is sent and its JSON type, never its value, so it holds nothing to guess.
So a replay with the same key and a different Secret value (in a create, a replace, a patch or a `/batch` operation) is answered as a replay, with the stored answer, not refused as `key_reused`. Every other difference still is.

**In an approval.** An `approval_request` for a write that sets a Secret member shows it as `true` in its `input` and keeps only a digest of the value ([Approvals](policy-reference.md#approvals)).
That SHA-256, in `approval_requests.secrets`, is the one digest of a Secret that core stores. The field is a Secret itself and so sealed at rest (below).

#### Who sees a Secret

**The code that owns the resource**, and a resource has one owner: the plugin that declares it in its `Schemas`, or the app for a resource of its own. An app type that replaces the plugin's, under the same name, keeps that owner. That code is:

- the resource's Hook (`rec`, `Request.Old`, `Request.New`) and the Hook of every resource of the same owner;
- the `Match` of the plugin's handler, and a `z0.Do` as that handler (`AsHandler`, `AsHandlerFor`).

**A `z0.Do` of `z0.As` is the code it starts from:**

| The code | Its `As` opens |
|---|---|
| a plugin's: its Hook, `Match`, `Func`, route, `Start`, `Prune`, `Pages`, `Session.Verify`, `Storage`, `OwnerResolve` | the plugin's Secrets and never the app's: z0 marks every context it hands to a plugin's code as that plugin's |
| the app's own: its `main`, its Hooks, its middleware and handlers | the app's and no plugin's: it carries no plugin's mark |
| the verifier given to `WithAuth`, and core's own work (the flow engine's steps) | none |

In their raw reads (`ReaderFrom`, `Tx.Get`, `Tx.List`) and in `Request.Outer` a Secret of a resource another owner declares is left out, as a get leaves it out. No code reads one of core's own.
No row changes it: a raw read asks no row.

#### Writing and declaring one

- **A PUT that leaves a Secret out keeps the stored value**, so the client that reads a record and sends it back loses nothing. `null` removes it, or is a 400 when the field is required.
- A patch checks only the Secret members it sends: a stored value is not held to a limit raised later.
- **A Secret cannot be** `Filter`, `Sort`, `Unique`, `Immutable`, in any index (alone or in an `Indexes()` tuple, plain or unique), the field of a `Unique(...).WhereNull`, or an edge, nor have a `Default` or `Values`.
  Each would answer with its value, or say whether a guess is right, and the sealed column could serve none of them. The schema is refused, exit 1, naming the field.
- **A module's own SQL never compares a Secret column either** (`WHERE col = $1`): a sealed column holds a fresh nonce on every write. A value SQL looks up is a [Digest](#digest), z0's or one the Hook sets.
- A module that copies the columns of a record (an audit trigger) asks each field `f.Info()`: `FieldInfo{Name, Kind, Secret}`, and leaves a Secret one out.
- **A field that has values takes two releases to become one**, and the migration refuses the short way: [below](#a-field-that-has-values-becomes-a-secret).
- **z0 scrubs no log**: a Hook that logs `rec` logs the value, and an error message of yours that holds it is shown. A Hook that copies a Secret into a public member is the app's to avoid.

#### A field that has values becomes a Secret

`.Secret()` on a field declares it and changes no value. So a field whose column holds text as it was sent takes two releases, and nothing of z0 seals that text for you, `rewrap` neither:
whoever can write to the database could then plant a value of their own, such as a key of a second factor, and have the application seal it.

**The migration stops the short way.** `migrate diff` writes a check for the column of every Secret, `<plural>_<field>_sealed`, which takes NULL and what has the form of a seal. Where text stands, PostgreSQL refuses it, and the version that runs goes on:

```text
ERROR: check constraint "invoices_note_sealed" of relation "invoices" is violated by some row
```

The file runs in one transaction, so nothing of it is left. (Not one that begins with `-- atlas:txmode none`, as where the same diff adds an index: write the Secret in a migration of its own.) `check` and the start name the missing check too.
To go back, take `.Secret()` off, delete that file and run `migrate hash`.
**Did a version that ran have `.Secret()` on the field already?** Leave it there, and take [the other way](#a-secret-that-holds-plain-text): the column holds what was sealed since beside the old text.

**1. A second field, in one release.** Here the `note` of an invoice, which the pages, the Hooks and the rules of this version no longer write.
A field that is required becomes `Optional()` in the same release, for its value moves out of it:

```
z0.String("note").MaxLen(200).Optional(),
z0.String("secret_note").MaxLen(200).Optional().Secret(),
```

Deploy it, with its migration first. The version before it can still write `note`: stop it before the next step.

**2. Seal what is there.** Your own code writes the second field through the engine. A program beside your `main.go` that makes the application with `z0.New` and the same options can call this, for somebody who may patch every invoice:

```
// sealNotes moves the note of every invoice into its sealed field, a hundred to a transaction.
func sealNotes(ctx context.Context, app *z0.App, as z0.Principal) error {
	for left := true; left; {
		err := z0.Do(app.Context(ctx), z0.As(as), func(tx z0.Tx) error {
			notes, err := tx.List("invoice", 100, z0.NotNull("note"))
			if err != nil {
				return err
			}
			for _, n := range notes {
				if _, err := tx.Patch("invoice", n["id"].(string), map[string]any{"secret_note": n["note"], "note": nil}); err != nil {
					return err
				}
			}
			left = len(notes) > 0
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}
```

- It can be stopped and run again: it goes on with what is left, and with each `note` that somebody has written since. This version still takes the field, from its API too.
- What stands in `note` counts as the newest and takes the place of what is sealed. So a page or a Hook of yours that writes `secret_note` sets `note` to `null` in the same write.
- Each invoice gets a new version by that person, an event for the handlers and the flows, and a line in the audit trail: `secret_note` by its name alone, and the old `note` once more by its value, as the trail keeps every field that is no Secret.
- A deleted invoice is not patched, and its note goes with the column. Restore it first if you need it.

**3. The old field goes, in the next release:** take `note` out as [every field that is dropped](deploy.md#a-field-is-dropped), the code first and the column last.
Between the two, when nothing that runs takes a `note` any more, call `sealNotes` once more, from the program of step 2 as it was built. What is not sealed then is lost with the column, so look first:
`SELECT count(*) FROM invoices WHERE note IS NOT NULL AND deleted_at IS NULL` has to be 0.

**The old text is still readable:**

- in the dead rows of the table until their space is used again (`VACUUM FULL` or pg_repack ends that), and in every backup, replica and WAL archive made before;
- in [the audit trail](audit.md), whose rows are never edited;
- in the `input` of each request for approval, and of each run of a flow, that was given it.

A secret that somebody else may have read is better changed than sealed.

**Nobody needs the old values?** Clear the field through the engine before the migration that brings the check.
The version that still runs is then refused each new `note`, 422, until the new one has taken its place.

z0 says the name of the check and no value, but **PostgreSQL's own log quotes the refused row, the new note with it** (`DETAIL: Failing row contains`). Stop the old version first, or set `log_error_verbosity = terse` for its role, which leaves that line out.
[The way back](deploy.md#the-way-back) to that version needs the check dropped.

**The other way is the same way.** A Secret that shall be read again needs a second field too. If you only take `.Secret()` off, the column shows its seals, and it takes no value until the migration has dropped the check.

- **The check knows a seal by its form and not by a key.** A text that is itself base64 of 40 characters or more and begins as a seal does, as a few kinds of token do, passes it and then opens nowhere: write no such field by SQL.
- **The table is locked while PostgreSQL reads it**, for reads too: about 2.6 seconds for a million values of 68 characters (measured on one laptop; 13 seconds for 10 million rows of which half had a value).
  For a large table end the statement with `NOT VALID`, which reads nothing, and put `ALTER TABLE invoices VALIDATE CONSTRAINT invoices_note_sealed;` in a file of its own, applied after it. That one lets everybody read and write. Then `migrate hash`. Until it has run, the start is refused.

#### A Secret that holds plain text

Up to v0.10.0 `.Secret()` on a field with values passed. What was written before stands in the column as text, what came since is sealed, and the check of the next migration is refused.
**Do not take `.Secret()` off:** whoever may read an invoice would see the old text, and `sealNotes` would seal once more what is sealed. The field stays as it is, and one release is enough.

**1. Put the old text aside,** in a table that z0 does not know: no answer has it, nor the audit trail. This goes to the head of the migration that brings the check (here of the `note` of an invoice), then `migrate hash`:

```sql
CREATE SCHEMA aside;
CREATE TABLE aside.invoices_note (id uuid PRIMARY KEY, note text NOT NULL);
WITH moved AS (
  UPDATE invoices SET note = NULL
  WHERE note COLLATE "C" !~ '^A[Q-Za-f][A-Za-z0-9+/]{2}([A-Za-z0-9+/]{4}){8,}([A-Za-z0-9+/]{4}|[A-Za-z0-9+/]{3}=|[A-Za-z0-9+/]{2}==)$'
  RETURNING old.id, old.note)
INSERT INTO aside.invoices_note SELECT id, note FROM moved;
```

The pattern is that of the check. All of it happens or nothing, and what is sealed is not touched. The version that runs goes on, and those invoices can be changed again; until step 2 a Hook finds their note empty.
Only the operator needs access to the recovery table. Is the field required? Make it `Optional()` first, in a release of its own on the z0 you have.

**2. Seal it,** right after the new version has started. Stop all other writers until recovery ends. A concurrent write could be overwritten between the read and the patch.
The operator runs a separate maintenance program as someone who may patch every invoice. Give only that program a pool for recovery.
In the application module mark each file that imports pgx with `//z0:database offline recovery of old notes`. The recovery table is cleared only after the engine commits.

```
// sealAside runs offline. Only the operator touches the separate recovery table.
func sealAside(ctx context.Context, app *z0.App, as z0.Principal, recovery *pgxpool.Pool) error {
	for {
		rows, err := recovery.Query(ctx, `SELECT a.id::text, a.note, i.note IS NULL
   FROM aside.invoices_note a JOIN invoices i USING (id)
   WHERE i.deleted_at IS NULL LIMIT 100`)
		if err != nil {
			return err
		}
		notes, err := pgx.CollectRows(rows, pgx.RowToStructByPos[struct {
			ID, Text string
			Free     bool
		}])
		if err != nil || len(notes) == 0 {
			return err
		}
		err = z0.Do(app.Context(ctx), z0.As(as), func(tx z0.Tx) error {
			for _, n := range notes {
				if !n.Free {
					continue
				}
				if _, err := tx.Patch("invoice", n.ID, map[string]any{"note": n.Text}); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		// A restart after the commit sees a sealed note and skips it.
		for _, n := range notes {
			if _, err := recovery.Exec(ctx, `DELETE FROM aside.invoices_note WHERE id=$1`, n.ID); err != nil {
				return err
			}
		}
	}
}
```

It can be stopped and run again. A field of another type than text needs its value made from the text there. A note that somebody emptied after step 1 comes back, for nothing tells it from one that was put aside.

**3. Look, then drop it.** `SELECT count(*) FROM aside.invoices_note` counts what is left, the notes of deleted invoices: restore those you need and run step 2 again. Then `DROP SCHEMA aside CASCADE;` in a migration of your own.
The old text [is still readable](#a-field-that-has-values-becomes-a-secret) where the page says so above, in the backups for one.

#### Sealed at rest

The column of a Secret holds no value as sent. z0 seals each value with AES-256-GCM under the app's key encryption key (KEK), with a fresh 96-bit nonce on every write.
**A dump of the database, a backup or a replica opens nothing without the KEK.** The text of a database error (a `detail` that quotes the row) holds the seal, never the value.

- **A seal is bound to its address**: the resource, the field and the id of the record (the additional data is their names joined by a NUL byte, which no name holds).
  A value copied by SQL to another record, to another Secret field or to the record of the same id of another resource does not open there: the write that reads it fails (500), and the error names the resource, the field and the id, never the value.
- **The column** is `text` whatever the field's type: a version byte, the nonce and the box, in base64. A NULL stays NULL. A write seals afresh, so an update never puts back the bytes it read.
  The CHECK `<plural>_<field>_sealed` takes nothing else, so your own SQL cannot leave text there: it is a refusal that names the check.
- **Only the reads of a write open a value**, and they hand it to the code that owns the resource alone (above). A get, a list and every other read selects no Secret column, so a value that does not open fails no read.
- **Renaming.** The address is in the seal: a rename of the resource, of the field, or a change of a record's id makes its values open nowhere. Rename back, or read the values under the old name and write them under the new one before the rename.

#### The key encryption key

`z0.WithKeyEncryptionKey(current, previous...)` takes keys of 32 bytes each. Give it from the environment in development (an `.env` file kept out of git) and from the platform's secret manager in production.
It is never a setting, a row, a log line or an error text. A key that is not 32 bytes, or the option given twice, is refused at start (exit 2).

**An app needs one** when a resource it runs declares a Secret field (its own or a plugin's), or when it serves the settings resource, whose Redacted values an approval keeps as sealed digests.
Without it `serve`, `mcp`, `rewrap` and `New` refuse to start, exit 2, naming the field or the resource.

- Core's `approval_request` alone needs none: its `secrets` holds a value only for a Secret field or a Redacted setting. `ddl` and `migrate` seal nothing and need none.
- An app let start without a KEK where it needs one stores nothing it would seal: the write fails and no row is left.

**To rotate it** in a rolling deploy:

1. Give every instance the new key in `previous`, beside the current old one. An instance that lacks it fails on a value another already sealed under it.
2. Deploy the new key as `current` with the old one in `previous` on every instance. A value sealed under a previous key opens, and every write seals under the current one.
3. **Once every instance holds the new key**, run `<app> rewrap` (or `App.Rewrap`). It seals every Secret value of every resource again under the current key, deleted records included, a batch of 100 rows to a SERIALIZABLE transaction. A text that is no seal it names and leaves as it is.
4. **Drop a previous key only after a rewrap that fails on nothing.** It prints how many values it sealed and fails, naming each address, when a value opens under no key given (another key, or a value moved by SQL).

Each value opens and is sealed again at its own address. The update sets that column only where it still holds what was read, so a write made meanwhile wins. A rewrap moves no version, writes no event and leaves no audit row.

**Old copies.** A rewrap re-seals the live rows only. The old seals stay in the table's dead rows until the space is reused, and in every backup, file snapshot and WAL archive made before it.
After the rewrap, run `VACUUM FULL` (or pg_repack) on each table with a Secret field and rotate out the backups made before it. **Destroy the old key only after the last of them expires**: until then it opens what they hold.

**A wrong key.** The start does not check that the KEK opens what the database holds.
An app deployed with a wrong current key starts and answers reads, and fails at the first write of a record that holds a sealed value (500, naming its address), while every create seals under the wrong key.
Keep that key as a `previous` one beside the right `current` until a `rewrap` has sealed again what it sealed.

### Digest

`z0.String("key").Digest("z0k_")` is a key that z0 makes, shows once and keeps only as a digest, such as an API key. The client never writes it, the column never holds it, and no read, event or Hook sees it.
An optional `z0.String("hint").HintOf("key", 8)` beside it holds the first characters of the value (prefix included), so a list tells one key from another.

**What an app must do** (a module that makes its resource a Digest resource, such as an API key table):

- Its tables need a row for `activate` as well as `create`, or every person's create stays `pending` with no value.
- The rule that bounds who may create (a login not older than some minutes, a limit on keys) must cover `activate` too, or a stale login makes an active key at create, which the same rule would have refused at `activate`.

**What `Digest` declares.** The field is hidden as a Secret is (no answer, event or Hook holds it), Unique, Optional (a pending record has no digest) and `MaxLen(64)`.
It is not sealed: a one-way digest of 256 random bits needs no key, and the consumer finds a record by it (`WHERE digest = $1`). The same holds for its previous digest (`PreviousOf`).

The schema is refused, exit 1, naming the field, when:

- the field is not a String, is `Filter`, `Sort`, `Immutable`, `Generated` or `HookSet`, or has a `Default`, an `Enum` or a `MinLen`;
- it is in a `Unique` tuple (a plain index of it is allowed);
- the prefix is not up to 16 letters, digits and `_`;
- the resource has a second Digest field.

**A body that names the field or its hint** (create, replace, patch or action), whatever the value, the stored digest too, is a 400 `invalid_record` with the code `generated`.
So is a body that names `created_at`, which the window below runs on.

**A password hash** does not belong here: it is one the app checks, and belongs in a module's own table, as [identity](identity.md) keeps it.

#### A digest the module makes itself

`z0.String("token_digest").Digest("").HookSet()`: its Hook (or its own SQL) sets the field to the lowercase hex SHA-256 of a value it drew, such as a token it mails, and finds the record by it (`WHERE token_digest = $1`).

- z0 neither makes nor shows the value. The field has no activate, no hint and no previous digest, and a resource may have several.
- It is hidden as a Secret is, stored as written (never sealed, so `Indexes()` may hold it), Optional, not Unique, `MaxLen(64)` with the `Pattern` `[0-9a-f]{64}`.
- A body that names it is a 400 `generated`, as for any HookSet field. A prefix, or another declaration a Digest refuses, is refused (exit 1).

#### The stored form

This is the contract a verifier relies on. The value is the prefix and 43 characters of base64url (no padding) of 32 bytes from `crypto/rand`. The column holds the lowercase hex SHA-256 of the whole value, prefix included, 64 characters.

A verifier looks a presented value up with `WHERE col = encode(sha256($1::bytea), 'hex')`; a record with no digest (NULL) matches nothing.
z0 has no lookup of its own. **The module that checks the key keeps that SQL, and filters out a record that is deleted or not `active`.**

#### Who gets the value

**Only a person who acts for no one**: a known principal of kind `person` with no `Via`. A person via a person gets none either.
It is shown by the create of a person whose table also allows `activate`, or by `activate`.

| Who creates | What happens |
|---|---|
| a person who acts for no one | the value, where the table allows the `activate` too |
| an agent, a service, a principal of unknown kind, any MCP token | the record with no value, no digest and no hint: it is `pending` and cannot be used |
| a person, through a route that cannot answer the value | refused, and nothing is made: `/batch` answers 400 `generated`, and a create of a Hook's Writer fails the write that ran the Hook (422 `hook_refused`; the reason `generated` is in the log) |
| no principal | refused |

A `Do`'s `Tx.Create` and `Tx.Action("activate")` answer the value, under the field's name, to such a person as the routes do, to no one else. `Tx.CreateIfAbsent` of a Digest resource is refused.

**Where the value is:** in the `201` of the create and the `200` of `activate`, as a member of the record named as the field, in the plain and the hypermedia answer, with `Cache-Control: no-store` and `Pragma: no-cache`. And in the record `Tx.Create` and `Tx.Action("activate")` return.

**Where it never is:** a get, a list, `?expand=`, a `/batch` result, the `ETag`, an event or outbox row, `Match`, the MCP tools, a kept answer of an `Idempotency-Key`, and any Hook.
A Hook sees the record with no value in the field, and what it writes into the digest or the hint is undone.

**In OpenAPI** those two answers have the schema `<name>_issued`: the record and the member, `readOnly`, a `pattern` of the prefix and the 43 characters. No other schema has it.
The name is reserved, so a resource called `<name>_issued` beside a Digest resource `<name>` is refused at start.

**A replay** of the create with the same `Idempotency-Key` answers `201` with the record and no value, with `Idempotent-Replayed: true`.
A client that lost the value deletes the record and makes another, or, when the resource declares a previous member, regenerates it.

#### Activating a pending record

`POST /{plural}/{id}/activate` (`If-Match` required) makes the value of a pending record, and shows it once, to the person who runs it. The table is asked the action `activate`.

| Answer | When |
|---|---|
| 403 | any principal that is not a person acting for no one |
| 400 `action_refused` | a record that already holds a digest |
| 404 | once 24 hours have passed since the record's `created_at`, on the request's own clock; and a record the caller's table or scope does not let them get |
| 400 `unknown_field` | a member of the body that is not one of the `Input` fields of a declared action named `activate`; the body is checked as a patch is |

**A pending record is soft-deleted once its 24 hours have passed**, by the service, in a pass every hour. That delete runs no Hook, no rule and leaves no event or outbox row.

**A resource may declare an action `activate`** (its status `pending` to `active`). It is then made in the same write, so its Hook, rule, version and outbox rows see one patch.

- The status of that action must be `Strict`. The action has a target, its `From` holds the Default of the status, and no other action leads to its `To` (no other with that `To`, none with no target on the status). Else the schema is refused at start.
- The activate is core's own write. Any other route to it (a `PATCH` that makes that step, a Hook's Writer that activates a record) is refused as every write of an `Only` entry is: a 403, or a 404 where the caller may not get the record.
- Its `Input` is core's to write too: a create or a `PATCH` that sets it is a 400 `immutable`. The OpenAPI lists `immutable` among the field codes when an action that `Only` gives has an `Input`.
- The create of an agent, a service or a flow is stored at the Default (`pending`). No create can name `active`, and a Hook that sets it makes the create a 400 `action_refused`.

**The create of a person does both in one write**, on every Digest resource. The Hook and the table are asked the create, and then the activate on the record as it would be stored, its status at the `To` of the declared action:

1. The Hook, with `Request.Action` `activate` and `Old` the pending record, as the route `activate` asks it.
2. The table, the action `activate`, on the record the Hook left.

| The activate | What is stored | The outbox |
|---|---|---|
| both allow | the record with its digest and that status, and the value is shown | the create's row and the activate's, a `patch` with the action `activate`; both carry version 1, the version of the stored record, where the route `activate` makes version 2 |
| the Hook returns an error, or the table denies it, or the token lacks its scope | the record `pending` with no digest, and no value is shown. A missing scope gives no `WWW-Authenticate` challenge, not a 403. The person's own `activate` is refused as well | only the create's row; the writes the Hook asked for while it was asked the activate are dropped |

**What the Hook of a Digest resource must know.** It runs twice in a person's create, so a Hook that guards `activate`, or completes the record on it, guards and completes that create too.

- **It writes a given record through its Writer in one of the two calls only**, and tells them by `Request.Action`. A second write of a record one write already wrote fails the create with a 422.
  So does a panic of the Hook, or a Writer call it makes that is refused, in the activate call.
- A Hook that returns nil on the activate, on the route as on a create, but leaves the status at another value than the `To` of the action, or sets the digest or the hint, is a 422 `hook_refused`, and nothing is stored.

#### Regenerating a value

`POST /{plural}/{id}/regenerate` (`If-Match` required, an empty body) draws a new value and shows it once as `activate` does.
It keeps the digest it replaces in the previous member until the instant of the request plus the setting, and drops an older previous digest at once.

It exists only for a Digest resource that declares both:

- `z0.String("secret_previous").PreviousOf("secret", setting)`, an optional member, `setting` a `*z0.Setting[time.Duration]` with a Min of 0;
- `z0.Time("secret_previous_until").UntilOf("secret")`.

It is a person's action like `activate`: no `Via`, and a row of the table judges it as the action `regenerate`.

- Both members are z0's alone: a body that names one is a 400 `generated`, a PUT or PATCH that leaves them out keeps them, and a Hook cannot set them.
- A draw equal to any live current or previous digest of the resource is drawn again.
- A consumer that looks a value up accepts the current digest, and the previous one while `until` is after its clock. `z0.DigestOf(value)` is the encoding it compares.

### Generated

`Generated()` is for a value the database provides: a number given by a `BEFORE INSERT` trigger, a total computed from the same row, a column default.
The field is a plain nullable column of the migration; the trigger (or the default) is a hand-written file (see "Rules in the database").
A value computed from the same row is better declared with `GeneratedAs` (below), which needs no file.

- **A client cannot write it.** A create that names it (with any value, `null` too), and a replace or a patch that names it with a value other than the stored one, answer `400 invalid_record` with the field code `generated`.
  One that repeats the stored value is fine, so a client may send back what it read.
- **The answer has the stored value.** z0 leaves the column out of the `INSERT` and the `UPDATE`, so the database provides it, and every write reads its row back (`RETURNING`).
  The answer of a create, a replace and a patch, its `ETag` and its outbox message come from the stored row, and so do a get and a list. A trigger that numbers a record is in the `201`.
- A replace or a patch never clears it. A create does not require it: it is `Optional()`. A Hook cannot set it: z0 puts back what it had.
- It cannot be `Secret()` or have a `Default`: the schema is refused, exit 1, naming the field.
- **A trigger that changes a declared column of a stored row without bumping `version`** gives two bodies the same strong `ETag`: an `AFTER` trigger, a trigger of another table, SQL run around z0.
  A `BEFORE` trigger on the row being written is safe: z0 sets `version` in the same write.
- **What the author gives the column survives the migrations**: a trigger, a column default and a PostgreSQL generated column (`GENERATED ALWAYS AS`, with the column type z0 declares) in a hand-written file.
  `migrate check`, `diff` and the start check ignore the default and the generated expression of the column of a `Generated()` field, so no `DROP DEFAULT` or `DROP EXPRESSION` is written.
  A field that is not `Generated` is still held to its declaration, and so is the expression of a `GeneratedAs` field.
- **A table and a Hook see the record z0 builds, before the database gives the value.** So a row of a permission table that may judge a write and reads a `Generated` field is refused at save, code `kind` ([policy-reference.md](policy-reference.md#what-a-table-sees-of-a-write)).
  - A write is a create, a replace, a patch or an action. The row reads the field bare (`region eq "eu"`), as `$record.region` or `$new.region`, in the `where` of a read too, or through an input.
  - `$old.region`, the value stored before the write, is read, and so is the field in a get or list row.
  - A trigger that changes a column a row names that is not `Generated` can still move the record out of the actor's reach after the check, although the answer shows it. Such a column is the trigger's to declare `Generated`.
- There is no `ReadOnly()`. A field the client cannot write and the database does not provide is kept by a Hook, and `Generated()` is the one case z0 itself must know.

#### A value computed from the record

`GeneratedAs(expr)` is a `Generated` field whose value is `expr`, a value of the condition grammar ([policy-reference.md](policy-reference.md#conditions-as-data)) over the fields of the same record.
It is compiled at start to a PostgreSQL generated column (`GENERATED ALWAYS AS (...) STORED`):

```
z0.Int("qty"), z0.Decimal("price", 10, 2),
z0.Decimal("total", 12, 2).GeneratedAs(`{"*":[{"ref":"$record.qty"},{"ref":"$record.price"}]}`),
z0.String("login"), z0.String("domain").GeneratedAs(`{"split_part":[{"ref":"$record.login"},"@",2]}`),
```

- Everything said of `Generated()` above holds. The value is the one the grammar computes, by the SQL twins a list filter uses; one that cannot be computed (a division by zero) is stored NULL.
- **`expr` reads `$record.f` alone.** Not `$actor`, `$request`, `$input`, `$old`, `$new`, `now`, a read of records (an aggregate, `values`, `path`), a set or a `date`; and no Secret, Digest, hint, other `Generated` or system field.
- **The field** is a `String`, `Text`, `Int` or `Decimal` of the kind `expr` computes, on a resource that has a table (not `Unstored`).
  It has no `Enum`, `Pattern`, `MinLen`, `MaxLen`, `Min` or `Max`: z0 checks those on a value a body writes, and PostgreSQL would store a computed value they refuse. Each is refused at start, exit 1, naming the field.
- **A number keeps at most the scale of its column** (an `Int` 0, a `Decimal` its scale). More is refused with "wrap it in round(…, S)": PostgreSQL would round the value to store it, and the stored value would not be the one computed.
  A literal has the places it is written with, a field its column's, `+` and `-` the larger, `*` the sum, `round(x, S)` S, `length` 0; a division has none.
  A value past the column (over `bigint`, over `numeric(p, s)`) refuses the write with the 422 of a database rule.
- **`migrate diff`** writes the column with the table, `ADD COLUMN ... GENERATED ALWAYS AS (...) STORED` to a table that exists, and `ALTER COLUMN ... SET EXPRESSION AS (...)` when the expression changes (PostgreSQL rewrites the table under a lock while it runs).
  - An existing column that is not generated cannot become one (a fold, which is no generated column, can): the diff is refused, "declare a new field".
  - A `DROP COLUMN` of the same table comes after the `SET EXPRESSION`, so the old expression may read the column dropped.
  - The start check compares PostgreSQL's print of the declared expression with the database's, and says when they differ.

**The app's fold of a field.** `{"fold":[{"ref":"$record.title"}]}` is the one form that is no SQL: the app's fold ([WithSearchFold](#search)) of a `String` field, which z0 writes with every write of the record, as the folded text of a `Search` field.

- An app that declares a fold has the table `z0_folds` (`table`, `column`, `mark`), which names the field each fold column was folded from. A database without it does not start.
- **When a column's row there is missing or names another field**, the start folds every row of that column again, a batch of rows to a transaction, and writes the row in the transaction of the last batch.
  That is a new fold, a fold of another field, an existing column made the fold (whose values a client wrote are replaced), or a rollback to a release that folds a column the release after it left plain.
- A start whose rows all match folds only the rows whose fold is NULL. The start deletes the row of a column that is no fold now.
- **A rule may trust the fold of rows z0 wrote since, with two limits.** `App.RefoldSearch(ctx, resource)` (below) closes both.
  - A change of a fold's field, or of the app's fold, needs every replica of the old release stopped before the new one starts, or a `RefoldSearch` once every replica runs the new release.
    A replica of the old release keeps writing the old fold, and no start can see it.
  - A write to the field or the column from outside z0 (psql, `COPY`, a data migration written by hand) leaves the fold stale until a `RefoldSearch`.
- **A row the start or `RefoldSearch` writes** gets a new `version` (its `ETag`) but keeps its `updated_at`, and writes no event or outbox row, as a migration that changes rows writes none.
  So a reader that syncs by `updated_at` reads the fold columns again after a release that changes a fold, or after a `RefoldSearch`.

#### A CHECK on the table

`Check(cond)` is a `CHECK` constraint of the table, `cond` a condition of the grammar over the fields of the record, read as `GeneratedAs` reads it:

```
z0.Int("qty").Check(`{"field":"qty","gt":0}`),
z0.Time("end").Check(`{"field":"end","gte":{"ref":"$record.start"}}`),
```

- **PostgreSQL alone judges it.** A write that makes it FALSE answers the 422 of a database rule named by the constraint, `<plural>_<field>_check`. Unknown passes, as in SQL: a comparison with an empty field breaks nothing, and `ne null` asks for a value.
- `migrate diff` adds it with `ALTER TABLE ... ADD CONSTRAINT`, which reads the whole table under a lock and fails when a row breaks it.
- On a `Private` resource a field with a `Pattern` or an `Enum` has its check already: a `Check` there is refused, as on an `Unstored` resource, which has no table.
- **A `Check` should not read a field the app masks.** Its refusal tells the writer whether its condition holds: a writer who cannot see `salary` learns from a 422 whether `salary < cap`.

### Files

`z0.File("image").MaxSize(1 << 20).Accept("image/jpeg", "image/png")` declares a field that names a stored file. To set it:

1. Send the bytes to `POST /{plural}/{field}/upload` as the raw body, with `Content-Type` one of `Accept` (exact types, no wildcard) and `Content-Disposition` naming the file (only its base name is kept).
   The answer is 201 with `id`, `name`, `size`, `content_type` and `sha256`.
2. Write the field of the record as that `id`. The record's own write claims the file, which the same actor uploaded.

**Reading it.** In every answer (a get, a list, a write's result, an embedded record) a File field shows the metadata of its file, `{"id", "name", "size", "content_type", "sha256"}`. A record with no file has no such member. The outbox message carries the id.

**To keep the file on a PUT**, send the same object back (z0 takes its `id`) or the id alone. A PATCH that leaves the field out leaves it alone. Replacing or clearing the field frees the old file: its bytes stay for the sweep below.

#### An upload

**Who may:** a person or a key (a visitor is 401), for whom the table of the resource allows a create or an update.
A checked token holds the scope of the upload, `<plural>:upload_<field>`, no other: it covers the table's ask for a create or an update ([policy-reference.md](policy-reference.md) "Scopes").

- **The table is asked before a row or a byte is written**, with the actor and no record. An allow passes, a narrowed one too; a deny or an error is 403 and stores nothing.
  A row that depends on the body or on a record is judged when a record claims the file, not at the upload. The Hook does not run at an upload.
- **A file over `MaxSize` is 413, another type 415**, and so is a body that is HTML or XML under a type that does not say so.
- The bytes are kept in PostgreSQL (`z0_files` and `z0_file_chunks`) or in the `Storage` given to `Plugin.Storage`. An upload that fails or is cut leaves no row and no byte.
- A slow client is cut: 30 seconds of silence, or less than about 16 KiB a second over the whole file.
- A browser on another site may upload only from an origin listed in `Z0_TRUSTED_ORIGINS`.

**The claim** is one conditional statement of the database, so one file has one owner. It is refused, with one 400 `invalid_record` (field code `file_unavailable`, no reason given), when the file:

- is another actor's, already held, not yet stored or absent;
- has a stored type that is not one of the claiming field's `Accept`, or a size over that field's `MaxSize`.

#### A download

`GET /{plural}/{id}/{field}/download` answers the bytes as an attachment. `GET /{plural}/{id}/{field}/open` shows them inline, only for `image/jpeg`, `image/png`, `image/webp` and `image/gif`; any other stored type is 406: download it.

**Both are the record's own get first.** Whoever may not read the record, or reads it deleted, gets the same 404 as for an id that is not there. So does a record with no file or bytes that are gone.
A visitor reads the file exactly where a row admits them to the get of the record.

- **The headers** are the stored type (never one guessed from the name), `Content-Disposition` with the stored name, `ETag` (the sha256), `X-Content-Type-Options: nosniff`,
  `Content-Security-Policy: sandbox; default-src 'none'`, `Cache-Control: private` and `Vary: Authorization`.
- `Range` is served (206, a bad range is 416), `If-None-Match` is 304, and HEAD answers the headers.
- The record document offers `download_<field>` and `open_<field>` as controls when the record has a file (the open only for a raster), and the catalogue lists both rows.

#### The sweep

A sweep deletes the files nobody holds, so a file that is uploaded and never claimed does not stay for ever.
**A file a record holds is never deleted, and neither is the file of a soft-deleted record**: it comes back with the record.

| What no record holds | When it is deleted |
|---|---|
| a stored file never claimed | 24 hours after its upload |
| a file released by a record that replaced or cleared the field | 24 hours after the release, not after the upload; a released file can be read by nobody meanwhile |
| a file of an erased record | 24 hours after the erase, which releases it |
| a pending upload, one that never finished | after the time its largest declared `MaxSize` takes at the slowest rate an upload is kept (16 KiB a second) plus an hour, and at least 24 hours. So an upload that still moves is never cut by the sweep |

- Every instance runs it hourly, and a file is deleted once whichever instance runs it. One run marks at most 1000 files; the next hour takes the rest.
- It marks a file doomed in one statement that checks it is still unclaimed, then deletes its bytes, then its row.
  A claim that arrives meanwhile either wins before the mark, and the file stays, or finds the file gone and is the one 400 `file_unavailable`.
- If the `Storage` fails to delete a file, its row stays doomed and the next run tries it again. So a storage that is down delays the deletion and never leaves bytes with no row. An error is one line on stderr.
- `Close` stops the sweep and waits for the run in progress.

### Text

Every text field (String, Text, Email, Phone, URL, Domain, Enum) follows these rules.

- Length: `MinLen` and `MaxLen` count code points, not bytes: `例子` is 2.
- String size: at most 4,000 characters unless `MaxLen` says otherwise. With `Filter`, `Sort` or `Unique` it needs a `MaxLen`
  of 500 or less (a btree row holds 2,704 bytes in PostgreSQL); longer text declares a larger `MaxLen` and no index flag.
  A `MinLen` above the maximum is an error.
- Page size: a list page holds `limit` records at most and fewer when they would take over 8 MiB together (always at least
  one), so a page of long texts has fewer than `limit` records; `next` is there all the same.
- Comparison: text has equality filters only (and, on a `Search()` field, any part of its folded text, compared by bytes), so no collation is involved.
- Normalization: a value is converted to Unicode NFC before it is checked and stored, so `café` typed with one code point or
  with `e` and an accent is one value (409 on a `Unique` field). Filter values, `Default` and `Values` too.
- Forbidden characters: control characters (U+0000-U+001F and U+007F-U+009F; a String may hold tab, line feed and carriage
  return) and bidirectional overrides and isolates (U+202A-U+202E, U+2066-U+2069) answer 400 `forbidden_character`, and the
  `detail` names the code point. Joiners, variation selectors and U+200E, U+200F are allowed.
- Domain names: a Domain may be typed in Unicode (IDNA lookup profile). It is stored and shown as lower case A-labels:
  `例子.广告` and `XN--FSQU00A.xn--4rr70v` are the same value, `xn--fsqu00a.xn--4rr70v`. An Email is checked the same way but
  stored as typed.
- Database: it must be UTF8; `serve` refuses another encoding.

### Search

`Search()` on a String that is `Filter()` lets a list be searched by any part of the field: `?name_contains=duong` lists the records whose `name` holds that text at any place ("Ánh Dương", "Công ty Dương Minh"), in the case and accents the fold ignores.

- **It is one run of letters**: `anh duong` does not find "Dương Ánh", and there is no ranking and no search over several fields. One letter is enough ("单" finds "订单").
- White space at the two ends of the typed text is left out, so a list does not empty while a person types on; the spaces inside count as typed.
- **It is an error of the schema** on a Secret, an Enum, a Digest, a Generated field or a field that is not `Filter()`, and a field cannot be named `name_fold` beside a searched `name`.
  The database gives a Generated field its value after z0 has folded what it writes, as a trigger of your own that rewrites a searched field would too: its folded text is that of the value z0 wrote.

**The column.** The table keeps the folded text of the value in a column `name_fold` (text, always NULL-able, last).

- It is written in the transaction of every write of the field (the API, a restore, a batch, a Hook, a Writer, `z0.Do`), and filled for the rows that were there before at the start of the app. No record, event, outbox row, export, cursor or OpenAPI document holds it.
- A search matches the folded text of the value as the list shows it. A record that hides the field (a mask) never matches: the page is empty as for a field that is null everywhere.
  The search control of an actor whose rows show the field on no record offers no search by it.

The column has a GIN index over the live rows (`gin_trgm_ops`, of the PostgreSQL extension `pg_trgm`), which holds the groups of three letters
of each text. It changes how fast a search is, never what it finds (a fold of your own gives small letters: in a database of ICU's rules the index reads a
capital sigma another way):

- `migrate diff` and `ddl` write `CREATE EXTENSION IF NOT EXISTS pg_trgm` before the first such index. The role that applies the file needs
  `CREATE` on the database, and is no superuser; where an administrator made the extension before, the line does nothing. An app that declares
  no `Search()` gets no extension. In a schema of its own (some hosts keep it in `extensions`) it works when that schema is on the
  `search_path` of the role that applies the file.
- Without the extension or the index the app starts, says so in one warning for each index, and answers the same by reading every row.
- A text of one or two letters is in no group of three, so it is found by reading every row too: about 10 ms for 300,000 rows, on the machine it
  was measured on. A list that takes longer than `z0.store.list_timeout` is the 503 `timeout`.
- In a database whose `LC_CTYPE` is `C`, the index holds ASCII letters and digits only: a text of other letters is found by reading every row. Make
  the database with the `LC_CTYPE` of a UTF-8 locale, such as `en_US.UTF-8`, to have them in it.
- A value that repeats itself is slow to search, by its length times the length of the text: 2,000 records of 2,000 folded signs each (500 of `⁗`, which
  folds to four), searched for 84 of that sign and a `!`, took 2 s. Where strangers may create records, keep the `MaxLen` of a searched field short,
  lower `z0.store.list_timeout`, and limit the requests of a person at the proxy.
- Every write of the field writes the index: in the same measurement an insert took 14 µs where it took 9 with no index.

**The fold** is one function, applied to the value when it is written and to the typed text. It is a function of its text alone.

The default is no language's: the compatibility decomposition of Unicode, full case folding and the combining marks removed. So `NGUYỄN`, `Nguyễn` and `nguyen` are one text, and a letter that is no base letter plus a mark (`đ`) stays as it is.
It is the Unicode full case folding of `golang.org/x/text` (`Straße` folds to `strasse`), and its choice for a script such as Cherokee, whose letters it does not fold to one case, is the library's.

**An app whose language needs another rule** gives `WithSearchFold(func(string) string)`, with its own table as data: z0 ships the table of no language.
z0 runs an app's fold on a few fixed texts at start and refuses (naming `WithSearchFold`) one that:

- panics, changes between calls, gives invalid text, is not its own fold, or empties a word;
- gives a text more than 32 times as long as its input (and 32 bytes more);
- does not fold a part of a text to a part of its fold.

**That last rule is what makes "any part finds it" true, and the few texts do not prove it for every one.** So a fold of yours has no rule for the first or the last letter of a word (a title case, a final sigma) and drops no article.
And it does not end with the composed form (NFC), which joins a Korean letter with the one after it, so that `하` would not find `한국`.

The same `WithSearchFold` is the function `fold` of the permission tables and the flows, and the fold of a `GeneratedAs` field. There the default ends
with the composed form, so that a literal of a rule (`"한국"`) is written as a person types it; only the search leaves it out.

**After a change of the fold, fold again.** The folded text is stored, so the app that writes it must be the app that searches it. Once every replica runs the new release, `App.RefoldSearch(ctx, "mug")` writes the folded text of every record of that resource again.
It works in batches and while the app serves, and is safe to run twice. It is needed after:

- **a release that declares the `Search()`**, before the filled column is trusted. A release that does not know the column leaves it NULL on a record it creates: the record is missing from every answer of a search until a later start fills it.
  It keeps the old text when it changes the value: the record answers to its old text;
- **a change of the function given to `WithSearchFold`**, or of the version of `golang.org/x/text` the default comes from: the stored texts are the old ones.

**The parameter.** The text is at most 256 bytes as typed (400 above). `name_contains` is given once, may go with `name=` (both hold) and is no filter when it folds to nothing.

**The pages.** A page of a search is in the order of the list, and a cursor holds the sort key and id of the last record. A write between two pages may repeat a record already given or skip one whose text or sort key moved, as in any list.

#### The choices of an edge

The filter of an edge (`customer_id`, `customer_id_in`) in the search control says where its choices are. `options` is `{"href", "value", "search"}`:

| Member | What it is |
|---|---|
| `href` | the list of the target |
| `value` | the member to send, `id` |
| `search` | when the target has a `Title()` field that is `Search()`, the parameter that searches it (`name_contains`) |

So a client searches the target by what a person types and pages it otherwise.

- A person who cannot list the target gets no `options` on that filter: the same decision as a list of it, once for each target.
- One whose list shows the title on no record gets no `search`. A title shown on some records, or a list that is a tenant filter, keeps it: `search` is only an offer, and the server finds by the title only the records the person may read.
- The catalogue (`Operations`) has no person. The `Query` of an operation that answers a page is the fields of its search control, the options of every target present. `List`, `MinItems` and `MaxItems` of a field say that a value is a comma list.
- The OpenAPI document gives the same as `x-z0-options` on the parameter; its `href`, like the paths of that document, is from the root of the service, without the prefix of `WithBasePath`.

### Edges

An edge is a reference from one resource to another. The resource that holds the key declares it in an optional `Edges` method (the example's `Order` above):
`z0.To("customer", Customer{})` gives the order a field `customer_id`, the id of a live customer, and the customer a link back to
its orders. The `Order` is the one that names, so an edge is one-to-many; `Unique()` makes it one-to-one.

| Method | Effect |
|---|---|
| `Ref(name)` | the name of the link back on the target (else the plural of the resource that holds the key); needed when two edges of one resource name the same target |
| `Optional()` | a write may leave `customer_id` out or null; the column allows NULL |
| `Unique()` | no two live records name the same target; a write that would make one answers 409 |
| `Immutable()` | a write sets the edge when it creates the record, and then only an [action](#actions) the request names, whose `Input` holds the edge, moves it (its permission row judges that action). Any other PUT or PATCH that changes it answers 400 `immutable` (404 where the actor cannot get the record); `_fields` and OpenAPI say so, as for any field |
| `HookSet()` | no client body writes the edge: the Hook of the resource sets it, as [the field's](#a-field-that-the-hook-sets). The rows of the target judge it as any edge the write makes, and the token is asked no `<target plural>:read` for it. A Hook may set it from the write its Writer is called for (`req.Outer`, say the record an action of another resource posts) |
| `Cascade()` | a delete of the target deletes the live records that name it: see [A delete that cascades](#a-delete-that-cascades). Without it the delete is refused while a live record names the target (restrict, the default) |

**A name that looks like an edge and is none.** A `String` field named like an edge (`record_id`) says so with `NotEdge()` and a `Comment` that tells what it is: the key of another system, the id of a record of a resource that varies, a name made for a flow.
A field named `x_id` with neither fails the repository's gate (`internal/repo/notedge_test.go`), so a reference is never left unchecked by accident. A `NotEdge` with no `Comment` is an error of the schema.

What z0 does with it:

- **A write judges the edges it names.** A create and a restore judge every edge. An update or a patch judges an edge its body names, whatever the value (the stored one sent again too), and one whose value it changes (the Hook's).
  - An edge it keeps (left out of the body and unchanged) is not judged, and nothing of its target is read. That target is live while the record names it (the delete below is refused), and the writer's access was judged when the edge was made.
  - A judged edge whose target is not there, is deleted, or is one the actor cannot get answers 400 `unknown_reference` at the field, one answer for the three.
  - A missing required `customer_id` answers 400 like any required field. A record may name itself.
  - A body-named edge the write changes also asks the token `<target plural>:read` ([scopes](policy.md#scopes)).
- **A delete of a record that a live record names** answers 409 `referenced`, unless the edge is `Cascade()`. Delete the referrers first, or in the Hook of the delete through its Writer (the check reads the state after the Hook's writes).
  A deleted record names nothing. Restoring a record whose target was deleted answers 400 `unknown_reference` until the target is restored.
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

#### A delete that cascades

With `Cascade()` a delete of the target deletes each live record that names it by its own delete: judged by its own rows with the delete of the target as `Outer`, with its Hook, audit row and outbox message, as the same actor and in the same transaction.

- **A child that cannot be deleted refuses the whole.** One the actor cannot get, or whose rows or Hook refuse its delete, is 409 `referenced` as a restrict referrer is, and nothing changes.
  The detail names the resource and the edge, never a record; a Hook's reason is logged at error level, not shown.
- **The token's scope covers the children**: a token with only `teams:delete` deletes the members the rows allow, as a Hook's writes are. The rows still judge each one.
- **There is no cap on their number.** The children of an edge are a set, as a set delete's members are ([outbox.md](outbox.md#writes-over-a-set)), and count against no cap of the request: a client with more than a thousand grants goes with its delete, in its one transaction.
- **What bounds a cascade is its depth and its time.** More than 4 levels is 409 `referenced`: delete the deepest first. Each child costs about five statements.
  The request's 30-second deadline cancels the statement on the server, and the role's `statement_timeout` ends one statement (see "Operations: the timeouts of the role"). A cascade that runs past it fails whole and writes nothing.
- A record two edges or two paths reach is deleted once, whatever the order of the declarations.
  A record the same request already wrote (a `Do`, a Hook's Writer) is not deleted by the cascade, and while it stays live the delete is 409 `referenced`.
- **A restore of the parent does not restore the children.**
- The foreign key stays `NO ACTION`: the chain is z0's, never the database's.

### Writers

A method `Writers() bool` that returns true makes the table of the resource keep who wrote each record. A row reads them as `$request.writers` and a hook as `Request.Writers`, `[]z0.Author` ([policy-reference.md](policy-reference.md#separation-of-duties-the-writers-of-a-record)).

One more column, `z0_writers` (a nullable `jsonb`: an array of `{"actor", "via"}`), holds the distinct writers that created, changed, deleted or restored the record, or a record that is a `Part` of it (at any depth of the chain), in the order of their first write.
It is written in the same UPDATE as the write, never reset, never in an answer and never set by a client.

- **A writer** is an `actor`, the person or program the write was made for (what `created_by` holds), and a `via`, the agent that made it for them (absent when the actor acted themselves).
  A person and their agent are two writers, so a row can count the person who only instructed an agent, or not.
- z0 takes the `via` from `Principal.Via` (a string) set by the verifier of `WithAuth` (a free claim named `via` is ignored). It records nothing else about a principal: its kind (person, agent, service) is a later seam.
- A resource that does not ask has no column and pays nothing.
- **An existing table that asks later** gets the column from `migrate diff` (nullable). Its old rows keep NULL: the set holds the writers from the opt-in on, so a table that needs the history of old records must not rely on it.
  [policy-reference.md](policy-reference.md#separation-of-duties-the-writers-of-a-record) gives the statement that seeds it from `created_by` and `updated_by`.

### Resources with a rule of their own

A method `Unstored() bool` that returns true declares a resource with no table, no route, no OpenAPI path and no
link of the entry (so `/mcp` cannot reach it): a module asks about it through `z0.Allowed`, and its permission table judges it (with
none in force it is closed). The catalogue's vocabulary names it, so a row can be written for it. It needs no table or route: `New`
refuses one that is the target of an edge or declares an edge, a `File`, `Writers`, `Public` or `Actions`, with one fault naming them.

A method `Actor() bool` that returns true declares a resource whose record id becomes an actor: a `Principal.Actor` or
`Via` (core's `flow`, identity's `user` and `api_key`). z0 draws every id of it, and a create that names an `id` from outside answers 400
`invalid_id`, on every road (REST, `/batch`, `/mcp`, a flow step, a Hook's Writer): a record of another resource could otherwise be given the id
of a user and act as it. Only a handler's [z0.Do] write (one under [AsHandler] or [AsHandlerFor]) may name the id (identity draws a user's own); an app's Do as a person may not. A new resource of this kind carries it.

A method `Immutable() bool` that returns true declares a resource whose records never change once created: a record may be deleted, never updated, patched or restored.

- **There is no such route**: a PUT or PATCH of a record answers 405, and its restore path does not exist. Nor is there an OpenAPI path, a control, a batch operation, a `/mcp` tool, or a row of the catalogue for it.
- **Off HTTP too.** `z0.Do` (`Tx.Update`, `Tx.Patch`, `Tx.Restore`, `Tx.Action`) and the Writer of a Hook refuse every write of such a record but a create and a delete, with a Go error (an `engine` refusal that says the resource is Immutable) and no wire code of its own.
  So a write over HTTP whose Hook's Writer updates, patches or restores such a record answers 422 `hook_refused` with that message.
- **Who declares it.** Core's `decision_version` and `flow_version`: a version of a table or of a flow is never changed. A new content is a new version, put in force by the action `activate` of its parent, `If-Match` required ([policy.md](policy.md), [flow.md](flow.md)).
  Core's `approval`, which is withdrawn by its delete and never comes back, and contrib/audit's `audit`.
- `New` refuses an Immutable resource that declares an action or a `Digest` field, since the one write of either is a patch and could never run.
- The rule is one predicate, `Resource.Changes(op)`, which the catalogue and the engine both read.

A method `NoRestore() bool` that returns true declares a resource whose deleted records never come back. It is a mark of the schema, not a row: no table can reopen it. Every other operation stays.

- **The catalogue has no restore row for it**, so there is no restore route (its path answers 404), scope, OpenAPI operation, control, `/batch` restore, `/mcp` tool, flow step or approval of one.
- `z0.Do`'s `Tx.Restore` and a Hook's Writer refuse it with a Go error that says the resource is NoRestore. `z0.Allowed` answers no to a restore of it, whatever a row says.
- **Who declares it.** Identity's user, API key, invitation, client, client secret, grant and signing key: a revoked credential stays revoked. An Immutable and a Private resource are NoRestore too, as identity's session and login identity, which are Immutable.

A Hook can call `ReaderFrom(ctx).Count("invoice", filters...)` or `Sum("invoice", "amount", filters...)` on its reader.
The same methods on `tx` in `Do` cover every live match, beyond the list limit. Count returns an integer and Sum returns text at the field's scale.
They use the filters of List, including `NotNull("note")`. Secret fields cannot be summed. These reads bypass the actor's read rules and field masks.
Do not expose them to callers who cannot see the underlying records.

### Private resources

Only z0's own modules can declare a private table. Identity uses one for a credential or token. An application's own table is an ordinary resource, closed until the owner chooses access.

- It has no operation: no route (every path of it answers 404), no scope, no OpenAPI path, no `/batch`
  operation, no `/mcp` reach, no approval and no flow that names it (a trigger, a step or a read). `z0.Do`'s writes and reads
  (`Tx.Get`, `Tx.List`), a Hook's Reader and Writer, `z0.Allowed` and an input of a table that names it are refused.
- Its name stays in the vocabulary of the tables, so it has a permission table, and that table judges its delete. The catalogue's
  vocabulary page (`/catalogue.json?resource=<name>`, linked from its compact view) is the one place the name appears: no other document
  links it, and that page marks none of its fields `query`, since it has no list. A row of it may name
  the action `delete` (or `erase`) only, and read the principal and the request alone (`$actor.*`, `$request.*` but
  `$request.writers`): a field of the record (bare, `$record`, `$old`, `$new`), an input and a field a row gives are refused when the table
  is written. So one judgement holds for every record of it.
- `New` refuses on it a Hook, an action, `Scopes()`, a `File` or `Digest` field, a `Part` edge, `Writers`, `HighImpact`, `Unstored`,
  `Immutable` and `ReadOnly`, and refuses any edge of any resource that targets it and a handler's `Only` (so `Confirms`) entry that
  names it. It may have edges to its parents. It is NoRestore.
- **A sealed `Secret` String field stays in the module.** Only its handler can seal and open the value at the record's address.
  - It is the store's own seal (AES-256-GCM under the app's key encryption key, the resource, the field and the id as its additional data). So a value moved to another record opens nowhere, a dump holds no value in clear, and `App.Rewrap` seals it again under a new key.
  - An app's own Private resource with such a field is refused at `New`: no code of the app may seal it.
- Since no engine write checks a row of it, its table holds in the database what the declaration says: the defaults of `id` (a UUID v4),
  `version`, `created_at` and `updated_at` and of each field's constant `Default`, a CHECK for each `Pattern` (anchored) and `Enum`, and its
  uniques over every row, a deleted one included (the module finds a row it ended by its digest; none comes back).
- **A parent's delete reaches it through a `Cascade()` edge as ONE judgement and ONE statement.** When a live child names the parent, the child's delete is judged once, as the deleter, with the parent's delete as `Outer`. With no live child, nothing is asked.
  - A refusal is the parent's 409 `referenced` with nothing written.
  - An allow is one `UPDATE … SET deleted_at, deleted_by WHERE <edge> = $id AND deleted_at IS NULL` in the parent's transaction, whatever the number of children, after the parent's own write and before its check of the records that name it.
  - A routed child of the same parent is still deleted one record at a time, with its own Hook, judgement, audit row and outbox row.
- No write of it leaves an audit row, a version of a parent or an outbox row: contrib/audit has no trigger on its table, a handler with
  empty `Resources` does not cover it, and the start refuses a `Plugin.Handler` that names it. A `keep_for@<name>` setting is refused (only a parent's
  cascade deletes a record of it); `erase_after@<name>` erases its deleted records.
- The module's insert, and its update of an edge column, reads in its own statement that each parent it names is live, as core's check of
  an edge does.
  Under SERIALIZABLE that insert and the parent's cascade then conflict (one is run again), so no live row names a deleted parent. A
  row with no parent edge needs no such read.
- Its table is in the app's schema like any other: a resource of the app with its name or its plural is refused at start.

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
`func (OrderTag) Indexes() []z0.Index { return []z0.Index{z0.Unique("order", "tag")} }`. A name is a field's, an edge's (the
edge `tag` stands for its field `tag_id`), or the system column `created_by`: one record per author, as a review of one
document by one actor (`z0.Unique("doc", "created_by")`). The single `Unique()` of a field is the constraint of one name.

- At most one live record holds a given value of all the names together. A write that would make a second answers 409
  `unique_conflict`, and its `detail` names the fields (`post_id and topic_id`). It checks a create, an update, a patch and a restore;
  an update that keeps its own values, a patch of a field outside the tuple, and a write onto a value that only a deleted record holds are accepted.
- A record that leaves any of the names out or null holds no value: two of them do not clash (PostgreSQL's `NULLS DISTINCT`).
- A deleted record holds nothing. The index is partial (`WHERE deleted_at IS NULL`) and its name is generated, not promised.
- At start an empty tuple, a name that is neither a field nor an edge, a name twice, a Text and more than 32 names are refused.
- Adding a tuple to a resource that has rows: `go run . migrate diff` writes `CREATE UNIQUE INDEX CONCURRENTLY`, `migrate lint`
  flags it (MF101) and the file fails with 23505 while two live rows hold the same values. Remove the duplicates first.

A tuple may be limited to some records, and checked at the commit; by three methods:

- `z0.Unique(...).WhereNull("revoked_at")`: the tuple holds a value only while that field is null (a grant is one per person and client
  while it is not revoked). The field must be `Optional`.
- `z0.Unique(...).WhereIn("status", "active", "next")`: the tuple holds a value only while the field is one of the values, all of its `Enum`
  (one active and one next key for each algorithm).
- `z0.Unique(...).Deferred()`: the database checks the tuple when the transaction commits, not at each write, so one transaction may pass
  through a clash (retire the active key, then activate the next) and end clean; a clash left at the commit is 409 as any other (the
  write is run again once first). It is a PostgreSQL exclusion constraint (`EXCLUDE (a WITH =, b WITH =) ... DEFERRABLE INITIALLY
  DEFERRED`), which an index cannot be, so `migrate diff` adds it with `ALTER TABLE` (no `CONCURRENTLY` exists for a constraint: the table is locked
  while it is built) and `migrate check` and the start check tell a constraint that checks at each write.

At most one of `WhereNull` and `WhereIn` for a tuple; the limit is added to the live one (a deleted record holds nothing), and a
`z0.Fields` index has none of these. `migrate diff` and `check` find a unique index or constraint written by hand by its columns and its
predicate, never its name, so a hand index of the same tuple is the declared one.

`z0.Fields(names...)` in the same method declares a plain index (not unique) over the names, in that order, partial over live records
like the index of `Filter()`: `func (Order) Indexes() []z0.Index { return []z0.Index{z0.Fields("owner", "status")} }`. It
constrains nothing and opens no filter or sort of the API (`?owner=` stays 400); it serves a policy that reads the table by its first
name, and the check of a policy counts the first name as indexed (an edge, a `Unique`, a `Filter` or a `Sort` field already is). The
same faults as a unique tuple are refused at start, and two indexes of one name. `migrate diff` and `ddl` write it; a database that
lacks it starts with a warning.

### Hooks

A resource declares `func (T) Hook() z0.Hook` to complete or refuse the record of a create, an update and a patch, and to refuse a delete and a restore (the hook of a delete may also write through its `Writer`). Use it to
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

The contract:

- `rec` is a copy of the new record, with its system fields, in the form a client sees (an `Int` is a `json.Number`); the hook changes
  it, and the engine takes it back when the hook returns nil. `req` has `Resource`, `Actor`, `Op` and `Old` (the stored record; nil
  for a create). The hook changes nothing else but through the `Writer` below.
- An error it returns is the 422 `hook_refused` with its text. Two errors are answered another way:
  - **`z0.ErrAsRule`**, returned on a create, an update or a patch, is the table's own refusal (a plain 403 where it would allow). A hook that reads other records asks `z0.Allowed` first and returns it for a no, so the answer tells nothing of them.
  - **`z0.InsufficientScope(scopes...)`** (wrapped or not) refuses with the 403 `insufficient_scope`, the `scope` member and the step-up challenge ([auth.md](auth.md#scopes-a-hook-asks-the-client-steps-up)).
    A record the actor cannot get answers the 404 of any refusal.
- It can read: `z0.ReaderFrom(ctx)` is the `Reader` (`Get`, `List(resource, limit, filters...)` with `z0.Eq`, `Gt`, `Gte`, `Any` and `All`; limit 1 to 200, oldest first; live records only; raw, no table applies), in the transaction of the write,
  so a record the write or the item before it in a `/batch` changed is read as changed (there is no memo). It is valid only inside
  the hook call: a `Reader` the hook keeps answers an error afterwards. Return an error of the `Reader` as it is, so that a
  serialization failure is retried (z0 returns it so, whatever the hook does with it).
  ```text
  lines, err := z0.ReaderFrom(ctx).List("order_line", 1, z0.Eq("order_id", rec["id"]))
  if err == nil && len(lines) == 0 {
  	err = errors.New("an order with no lines cannot be submitted") // 422 hook_refused, with this text
  }
  ```
- The hook of a create, an update or a patch (a named action is a patch) may **write other records**: `z0.WriterFrom(ctx)` is a `Writer` with
  `Create(resource, rec) (id, err)`, `Update(resource, id, rec)`, `Patch(resource, id, patch)`, `Delete(resource, id)` and
  `Restore(resource, id)`, the resource by its name as the `Reader` takes it. An invoice that is submitted writes its ledger lines:
  ```text
  func (Invoice) Hook() z0.Hook {
  	return func(ctx context.Context, req z0.Request, rec map[string]any) error {
  		if req.Action != "submit" {
  			return nil
  		}
  		_, err := z0.WriterFrom(ctx).Create("ledger_line", map[string]any{"invoice_id": rec["id"], "amount": rec["total"]})
  		return err
  	}
  }
  ```
  - *When.* A call checks what it can at once (the resource exists, the body is valid, the caps below) and **queues** the write.
    The queue runs after the write of the hook is stored, in the order of the calls, in the same transaction and as the same actor (and the same agent, instant and request id).
    - A `Create` answers the id the record gets: the one in `rec`, else a new UUID version 4.
    - A `Patch` of an edge is an action, as a client's patch is: `req.Action` of the hook of the inner resource names it, as it does for a raw `PATCH` of a client. There is no `Action` method and no bulk one (a loop).
    - A body may hold Go numbers (`int`, `int64`, `float64`...): they are read as a JSON body would carry them. The Writer may be used from goroutines of the hook: its calls are serialized.
  - *What it runs through.* Each write goes through the code a client's write does, and nothing is skipped: the Hook of its resource (which may write in turn), its table, its actions and `Strict`, the `Part` bump of its parents, its writers set and its outbox message.
    - The table asks the actor for the right to the ledger line, not only to the invoice, so a row of the ledger line can ask `$request.scopes has "ledger_lines:create"`. The token's scope names stay in `$request.scopes` for a row that asks for one.
    - **The scope of the token is checked once, for the action the client asked, and that scope covers the writes the action makes inside.** A token that holds `invoices:submit` submits, ledger line included, and needs no `ledger_lines:create`.
    - **An inner write is judged by the rows alone**, so a Hook that writes a target the client picked, or answers an inner read, widens its action to what the rows allow.
    - No row sees the write that asked for it. There is no `If-Match` and no `Idempotency-Key` on an inner write.
  - *What it sees.* The queue runs after the write is stored, so an inner write sees the record of the hook (a `Ref` to it resolves) and a row reads it.
    The answer of the client's write is the record read again after the queue ran: a `Part` line that bumped the invoice is in its
    `version` and `ETag`, equal to a `GET` right after.
  - *In code.* A module's own code (a cookie page, a CLI, a job) writes the same way with `z0.Do(ctx, z0.As(p), func(tx z0.Tx) error { ... })` (`As` drops `p`'s `token_kind`, `auth_time` and `amr`, so the write never passes the direct row of [policy-reference.md](policy-reference.md#the-direct-row): only a verifier sets them)
    (PostgreSQL only): `tx.Create`, `Update`, `Patch`, `Delete`, `Restore` and `Action` run at once through the same code, as
    `p`, in one SERIALIZABLE transaction, with these caps; see
    [outbox.md](outbox.md#a-modules-own-writes-z0do).
  - *Caps (tuning, not promised).* The writes nest at most 4 deep below the client's write, a client's write asks for at most 1,000 in all (a `POST /batch` is one client write for this count: all its operations together and their Hook writes; the children of a cascade count against no cap), and a
    write to a record (resource, id) that the write already made, or an inner write already made, is refused. Each is a 422
    `hook_refused` with a fixed text, logged once at error level.
  - *Errors.* The first fault of an inner write fails the **whole** write, whatever the hook does with the error it gets (swallowing it changes nothing), and nothing is committed: not the record, not the lines, not an outbox message.
    - The answer is what that write would answer alone: 403 (a table, or `insufficient_scope` with its challenge), 404, 409, or the 422 `hook_refused` of the hook of the inner resource with its text.
    - A body the hook built that is not valid, or an action the actions or `Strict` refuse, is a 422 `hook_refused` "the hook wrote an invalid <resource>", not a 400: the client never sent it.
    - A serialization failure runs the whole write again, and the lines are written once.
  - *Where it is valid.* Only inside the call of such a hook: a create, an update, a patch or a delete. A delete's writes run after the
    delete is stored and are judged with the delete as `Outer` (which has no `New` and no action). The `Writer` of the hook of a restore, of any other
    context and one the hook kept after it returned answers `z0.ErrNoWriter` on every call. A replay of an `Idempotency-Key` runs no hook, so no line is written twice.
  - *The outbox.* Each inner write leaves its own message in the same commit, with the `RequestID` of the write that asked for it
    ([outbox.md](outbox.md#what-is-promised)).
- Besides those writes the hook has **no side effect**: it is not a pure function of its arguments, a serialization failure runs it again and what it
  read may then differ. Other effects belong in the outbox.
- Order of a write: the record is stamped or merged, the **hook** runs, the fields are checked again (`id`, `version` and the
  other system fields are put back as the engine had them), the table is asked once with `$old` and the record the hook left, and
  that record must be one the table allows.
- **An error of the hook is sent to the client: keep data out of it.** It is a 422 with code `hook_refused` and the text of the error, cut to 512 bytes and ended by `…` when longer (`z0.InsufficientScope` is the exception above: a 403 with its challenge).
  Where the actor cannot get the record (a write to an id) it is the 404 of any refusal, and the text is not sent.
  A hook that panics refuses with the text "the hook failed" and the panic is logged at error level, never a 500. A record that fails its fields after the hook is the usual 400 `invalid_record`.
- A field the hook fills must be `Optional()`, have a `Default` or be `HookSet()`: a body is checked for required fields before the engine, so it is
  a 400 before the hook runs. `HookSet()` is the one that is also closed to the client: it may be `Optional()` or have a `Default`, and without
  either it is required after the hook (a Secret or a JSON field takes no Default).
- **A delete and a restore run the hook to refuse only**: `req.Op` is `z0.OpDelete` or `z0.OpRestore`, `req.Old` and `rec` are the stored record (`rec` a copy).
  - An error is the 422 `hook_refused` with its text ("a posted invoice cannot be deleted"; `z0.InsufficientScope` is the 403 or the 404 as above). Where the actor cannot get the record it is the 404 of any refusal.
  - A change the hook makes to `rec` is refused too: a 422 `hook_refused` with the text "the hook may only refuse a delete" (or restore) and one log line at error level, never a 500, so its author learns at once.
  - A restore of a record that is live changes nothing and asks no hook.
- **What runs no hook**: an idempotent replay (the same `Idempotency-Key`), and the probe that draws a hypermedia document, so a control may be offered that the hook refuses. `/batch` and the MCP `run` tool call the same code.

#### Which member is at fault

A Hook that refuses a record can say it: it returns a `z0.FieldError{Field: "/data/items/2/qty", Code: "too_small", Detail: "qty must be positive"}`, or several joined with `errors.Join`, possibly wrapped. `Field` is a JSON Pointer into the record the Hook got.

- The answer stays the 422 `hook_refused` and gains an `errors` member with one item (`field`, `code`, `detail`) for each, at most 20. A plain error is answered as before.
- **A `Field` that is empty or names nothing in the record is a bug of the Hook** (a declared field the body left out may be named): it is logged and answered as a 500, never a 422 with no position.
- Each `Code` is cut to 64 bytes and each `Detail` to 512, ended by `…`: the client's answer does not depend on the size of a Hook's text.

### Actions

A schema names its actions with a method `Actions() []z0.Action`: the steps of an Enum field, and named commands with no `Sets`:

```text
func (Order) Actions() []z0.Action {
	return []z0.Action{
		z0.Act("pay").Sets("status", "paid").From("new"),
		z0.Act("cancel").Sets("status", "cancelled").From("new", "paid").Input("cancel_reason").HighImpact(),
		z0.Act("reopen").Sets("status"), // from any state, to the value of the body's `status`
		z0.Act("rebook").Input("ref"),   // no Sets: a named command that writes its Input alone, on any record
	}
}
```

Each action is `POST /orders/{id}/pay`, on a live record, with `If-Match` required, an Idempotency-Key, and a body of the Input fields only.
No body, and no Content-Type, is the empty object, so an action with nothing to input, or only optional input, is posted bare. It is also:

- a control of the hypermedia document, on a record whose value is in `From` (on every record, for an action with no `Sets`; with `fields` for the input);
- an operation `pay` of `/batch`, and a tool of MCP.

**A write that makes a declared edge by any route, a PATCH too, is that action**: `$request.action` names it for the table and the outbox (`Event.Action`).
An action with no `Sets` has no edge, so no PATCH makes it: only its route, `Tx.Action` or its `/batch` operation is that action.

**`action_refused`.** These writes are a 400 `invalid_record` with that field code:

- one that makes the actions of two fields;
- one that is not the action its route names. It is judged on the record the Hook leaves: a Hook that turns it into another action, or into none, is refused too.

An action plus an edit of another field asks the Rule twice (the action, then the plain `patch`) and needs both.

**`Input`.** A reason is a field (`cancel_reason`), named by `Input`. An Input may be an `Immutable` field: the action the request names is then the one write that changes it, judged by that action's row.
A write on its route that also makes another action's edge is judged as that action, and changes no `Immutable` field (400 `immutable`).

**`HighImpact()`** marks an action that pays, deletes, sends outside or cannot be taken back. It is for the code that activates and approves, and for a client, whose control for it carries `high_impact: true` (the catalogue, below).

**`Comment(text)`** says what the action is for: `z0.Act(...).Sets(...).Comment("Mark the order as paid")` (the same with no target), one to 500 characters, refused at start when empty or longer.
It becomes the `description` of the action's OpenAPI operation, of its row of the catalogue and of its control. z0 UI and an agent read it to the person before the action is done, **so write what happens to whom** ("The customer is told, and the goods go back").

**`ScopeDescription(text)`** explains an action to the person considering a grant. The action name already determines both identifiers.

```text
func (Invoice) Actions() []z0.Action {
    return []z0.Action{
        z0.Act("approve").Sets("status", "approved").From("new").
            ScopeDescription("Mark a new invoice as approved."),
    }
}
```

For this action the OpenAPI operation is `approve_invoice` and the scope is `invoices:approve`. The consent page shows “Approve invoice” with the explanation. Changing the explanation leaves the code, catalogue, grants and rules alone.
If the action would grant new powers, give those powers a distinct scope and ask for consent again.

Identity labels generated operations using the schema's singular and plural. For an invoice these include “List invoices”, “View invoice”, “Replace invoice” for PUT and “Edit invoice” for PATCH. The scope for viewing one is `invoices:read`.

A scope used by a rule alone has no action. An optional method on the same resource describes these extra names.

```text
func (Invoice) Scopes() []string { return []string{"billing:audit"} }

func (Invoice) ScopeDescriptions() map[string]string {
    return map[string]string{"billing:audit": "Request access to billing audit details."}
}
```

Use only exact names from this resource's `Scopes()`. A description needs one unambiguous owner. Shared extra names without text keep their codes.
Both forms take literal UTF-8 text of 1 to 500 Unicode code points, with some non-space text and no control characters. Braces and markup display as written.

A schema's optional method `Comment() string` says the same of the resource: the `description` of its OpenAPI component, and the fallback of every row of the resource. An app that declares none answers the same OpenAPI document as before.

**Refused at start:**

- a name among `create get list update patch delete restore read search batch mcp healthz`, or one that makes another operation's id;
- two actions with one name or one (field, from, to), an action that goes nowhere, and a value outside the Enum;
- an action whose own field is `Immutable`, `Generated` or `HookSet`;
- an Input that is not a field of the record, is a field no body writes (`Generated`, `HookSet`, a `Digest` or its hint), is the action's own field, or is another action's.

#### A field that only an action changes: `Strict()`

**On an Enum:** `Enum("status").Values(...).Default("new").Strict()` closes the field. A record starts at the Default (a create with another value is refused).
The value then changes only by an edge an action declares (a `Sets` with no target is every edge) or, from a value that is no longer in `Values`, back to the Default.

- A PATCH or a PUT that ends in any other value is a 400 `action_refused`, said after the version, the Hook and the table.
- **A PUT that leaves the field out sets the Default**, so it is refused unless the record is at the Default or an edge leads there.
- A delete and a restore keep the value, and a `/batch` judges its items in order.
- Under two racing writes the loser is run again on the state the winner left: 412 with its `If-Match`, else `action_refused` or a legal second step.
- **The documents say it, so that a form needs no guess.** The entry of the field in `_fields` has `strict: true` (and `x-z0-strict` in OpenAPI), and the control of each action that changes it has `sets` (the `Sets` of its `Operation`).
  So a client offers the field read-only and the action as the way to change it.

**On any other field**, and on an edge (`z0.To(...).Optional().Strict()`), that no action `Sets`: `Int("credit").Default(0).Strict()` with `z0.Act("grant").Input("credit")`.
A record starts at the Default, or empty for an `Optional()` field with none. A create (its body, the Default, and the Hook's answer) that ends elsewhere is the 400 `action_refused`.

- **The value then changes only by the route** (or `Tx.Action`, or the `/batch` operation) of an action whose `Input` holds it.
- **Any other write that ends with another value is the 400 `action_refused`**, back to the Default too: a PUT, a Hook (a Hook's own write too), a `/batch` patch, and a PATCH, one that makes the edge of another action whose `Input` holds it included.
  It is said after the version, the Hook and the table: a caller the table refuses gets its refusal, a stale `If-Match` its 412, whatever the stored value.
- One that repeats the stored value (a GET, then a PUT of what it showed) is fine. The values are compared as the field's type compares them (an Int, a Bool, an id).

**Refused at start** is a `Strict` field that:

- is `Immutable`, `Generated`, `HookSet`, `Secret`, a `Digest` or a hint, or has neither a Default nor `Optional()`;
- no action sets and no action's `Input` holds;
- an action sets, and that has no Default or is `Optional()`.

How the status, the actions, the controls, anonymous reads, the retry and the outbox fit together is told in [lifecycle.md](lifecycle.md).

### Erase

`POST /{plural}/{id}/erase` (`If-Match` at the deleted version) removes a deleted row for good.
It is judged by the table as a delete is (`$request.action` is `erase`), and it is high impact wherever the delete is.

| Refused | When |
|---|---|
| 409 `referenced` | another record still names it, a deleted one too |
| 409 `in_use` | a flow run still going names it: the run's `record_id`, or a member of its input that the schema declares a reference to the record |

**What it masks.** In its own transaction, and with or without `contrib/audit`, an erase masks the `input` of every approval request and flow run that names the record, to the names of its members: `{"note": {"changed": true}}`. Those are:

- the rows whose resource and `record_id` are the record's. The request of a create has no `record_id` until the create has run: the run stamps the id of the record it made into it, in its own transaction;
- those whose input holds the record's id in a member that is a reference to its resource (`{"from_id": "<id>"}`). A value that merely looks like the id, in a member that is no reference, is not a match.

Both searches read an index (a GIN `jsonb_path_ops` index on `input`, a full index on `record_id`), never the whole table.

In the same transaction, the erase masks each matching run's call outputs, computed cells and item lists in the same way.
[Another run's list](audit.md#who-may-read-it) keeps its copy if that run only listed the record.

An erase releases the files the record held (the [sweep](#files) deletes them after the 24 hours). A claim on `delete` in a plugin's `Only` covers `erase` of that resource too, unless an entry claims `erase` itself.

#### Erasing by age

| Setting | What the hourly pass of core (`z0_retention`) does |
|---|---|
| `z0.data.erase_after@<resource>` | erases the deleted records past it, and at least 8 days old, together with the records that name them, to a fixpoint |
| `z0.data.keep_for@<resource>` | deletes the records older than it |

**It leaves the rules and the flows** (`decision`, `decision_version`, `flow`, `flow_version`), the requests of approval about one and the votes on those, whatever their age.
Only a request of a person, or of an agent they let in, takes one out ([policy-reference.md](policy-reference.md#who-writes-a-rule)). The requests and votes about other writes go by their age.
A record whose delete is refused stays too, by its rows, its Hook or a record that names it, and the pass goes on with those behind it, until 10,000 or a few more have been refused; one line on stderr counts them.

**A writer of these two keys has the strength of a delete and an erase on the resource.** Hold the two keys with an approval row, as `examples/settings-approval` does (they are in its `needs-approval` list), so that a change needs a second person.

- **A round is one transaction** and takes at most `z0.data.erase_set_max` records ([settings](settings.md), "The settings of core").
  A due record whose closure alone is larger is skipped, with a line at Error that names it, and the pass goes on; the others wait for the next round.
- Each key of a resource is read on its own, so a refused `keep_for` delete does not skip the `erase_after` of the same resource in that pass.
- **The pass never erases before 8 days after the delete** (the outbox keeps a delivered row 7 days, plus one), so the message of the delete has gone out. An outbox row whose record is already gone means done, not an error ([outbox](outbox.md)).
- A [Private](#private-resources) row with a required `expires_at` is also kept until that instant, however old its delete: a used token stays for the reuse check until it ends.

**The windows follow the edges.** A record is erased only when no stored record names it. So `erase_after@r` is no longer than the window of each resource `r` names, and no shorter than the window of each resource that names `r` (0 is never, the longest).

- On a cycle of resources the first window is written alone (one by one, or in a `/batch`) and the second must equal it.
- `keep_for` is refused (422 at `/key`) on a resource another resource names, since a deleted record that is named could not be deleted: use `erase_after`.

## 3. Run

`z0.Run(schema.All, options...)` is the whole program: it reads `os.Args`, runs a command and exits.

**To embed z0 in a program of your own**, `z0.New(schema.All, options...)` returns an `*App`: an `http.Handler` (the API, `/openapi.json`, the explorer and `/mcp`, behind the guard below) that you mount on your own server. `Close` stops what `New` started.

- `WithPool(pool)` hands it your `*pgxpool.Pool` (`Close` leaves it open). For two logins give `WithPools(business, control)`. Mark the imports of an embedding as [the operating guide](operating.md#the-address-of-the-database) shows. Otherwise z0 reads the configured database addresses.
- `z0.WithActor(ctx, id)` puts the actor on a request context, in a middleware of yours. It fills `created_by` and `updated_by` and owns the `Idempotency-Key`s. Who may do what is the resource's permission table, never a method: [policy.md](policy.md).
- `_, opt := z0.WithPlugin(z0.Plugin{Name: "mail", Handler: z0.Handler{Func: h, Resources: []string{"order"}}})`, with `opt` given to `New` or `Run`, hands every successful write of those resources to your function as an event (all when `Resources` is empty).
  It comes from the transaction of the write, at least once, with the API to write back through: [outbox.md](outbox.md).

| Command | Does |
|---|---|
| `serve` (the default) | serves the API until SIGINT or SIGTERM |
| `ddl` | prints the `CREATE TABLE` and `CREATE INDEX` statements |
| `mcp` | serves MCP on stdin and stdout, against the same store |
| `check` | reads the database of `DATABASE_URL` and prints a line for each fault: what this program does not fit of a table in force, of a flow in force or that a run still follows, or of a `Need` of a handler of z0. An unmet need of your own handler is a note. A line that begins with `z0: check: ` is no fault: the sum, or a note: that a migration is missing, or [what is in force that no person wrote](operating.md#what-no-person-wrote). It writes nothing and starts nothing; see [deploy.md](deploy.md) |
| `migrate diff [-dir D] NAME` | writes the migration that reaches the declarations; prints its path, or `no changes` |
| `migrate down [-dir D] [-n N] [-allow-destructive] NAME` | writes `D/down/<timestamp>_NAME.down.sql`, the SQL that goes back over the last N migrations (default 1); prints its path; z0 never applies it: see Going back |
| `migrate lint [-dir D] [-n N]` | analyzes the migrations, with `-n` the last N alone (0: none); prints each finding as `file:line code text`; one that writes a rule or a flow is `Z0101` ([why](operating.md#migrations)) |
| `migrate check [-dir D]` | fails when the directory does not reach the declarations, or when a file writes a rule or a flow |
| `migrate hash [-dir D]` | rewrites `atlas.sum` for the files in the directory, after you added one by hand; prints `atlas.sum: written` |
| `rewrap` | seals every Secret value again under the current key encryption key, after a rotation, and does nothing else: no message, flow or plugin runs; prints the count, and is exit 1 while a value opens under no key given (see "Secret") |
| `init --owner OWNER` | puts the first tables of z0 and its modules in force, with OWNER as the one who may change them (needs `DATABASE_URL`); an owner declared before changes no owner, a new one is a hand-over; see the first steps above and docs/policy.md |

| Exit code | When |
|---|---|
| 0 | done; `help`, `-h` and `--help` print the usage on stdout |
| 1 | it failed on contact: a database that does not answer, a start check failed, a file it cannot read |
| 1 | a declaration error: the types do not make a schema |
| 1 | it found something: `check` or `migrate lint` a finding, `migrate check` a difference, `migrate down` a statement that loses data and was not allowed |
| 2 | it was refused before any contact, because of what it was given: an unknown command or flag, a variable with a bad value, two variables in conflict, no store named, or a wrong option, setting, scope name or plugin of the program |
| 2 | it asked the database, and what the program brings is wrong: a first table that does not check, or a Need of a handler of z0 that no row in force meets |
| 2 | `check` could not look, whatever the reason: no answer, no right to read, a table or a column of the rules themselves that is missing, a declaration error |

Flags come before `NAME`. `-dir` defaults to `z0/migrations`.

The environment says where the records are kept and how the service is reached:

| Variable | Meaning |
|---|---|
| `DATABASE_URL` | a PostgreSQL whose tables your team made from `ddl` or the migrations |
| `PORT` | binds `localhost:PORT` (`localhost:8080` when neither this nor `Z0_LISTEN` is set) |
| `Z0_LISTEN=host:port` | binds as given (`:8080` is every interface); with `PORT` too, `Z0_LISTEN` wins (a PaaS presets `PORT`) and `serve` says so on stderr |
| `Z0_ALLOWED_HOSTS` | comma list of the names accepted as `Host` besides `localhost` and IP addresses (the public name of a deployment behind a proxy that forwards it); each is matched exactly, in lower case, with no wildcard, against the `Host` of the request without its port: write a name (`app.example.com`); an entry that is not a plain name, only letters, digits, `-`, `_` and `.` (a wildcard, a port, a URL), is refused at start, exit 2, naming the entry |
| `Z0_SCHEMA_CHECK=warn` | `serve` starts although the database differs from the declarations, except for a missing unique index (section 5) |
| `Z0_TOKEN` | for the command `mcp`, and only with `WithAuth`: the bearer token of the process, verified once at start for the audience `<resource>/mcp`; a missing or refused one is exit 2, and `Z0_ACTOR` with it is exit 2 ([auth.md](auth.md)) |
| `Z0_ACTOR` | for the command `mcp` only: the actor of every call, and an [agent](auth.md#who-is-calling-the-kind) (a program that speaks for them, so what it would put in force waits for a person's yes); unset, there is no actor and a policy refuses, as for a request with none; a value with a NUL byte or invalid UTF-8 is exit 2. It is safe because the program serves only the process that started it, over its stdin: the operating system user who starts it is the trust boundary, and one who could set the variable could run `serve` against the same database anyway |
| `Z0_DEV_DATABASE_URL` | the scratch database `migrate` replays the migrations on; a malformed URL is exit 2 |

### Who may reach it

**Without `WithAuth` there is no authentication, and `/mcp` is as open as the API.**
So `serve` asks the table of every resource, before it binds a port, whether a request with no user may do anything, and says what it found (the texts are in [auth.md](auth.md) "A table that lets a request with no user in"):

| What a table lets in | What `serve` does |
|---|---|
| open, on loopback | warns |
| open elsewhere | refuses (exit 2) unless `Z0_ALLOW_NO_SIGN_IN=1` |
| closed | says nothing |

`New` and the stdio `mcp` command do not ask.

**The `Host` of every request**, on any address, must be an IP address, `localhost` or a name of `Z0_ALLOWED_HOSTS`. Else it is 403 `invalid_host`: a page of another site cannot reach the service by DNS rebinding.

- A request with no `Host`, as HTTP/1.0 health checks send, is accepted: a browser always sends one.
- **Inside Docker or behind a proxy** the connection arrives on a non-loopback address and the rule is the same: set `Z0_ALLOWED_HOSTS=api.example.com` for the name clients use.
- A request by IP (`http://10.0.0.5:8080`) or `localhost` needs nothing.

**A browser request from another origin is refused**, 403 `invalid_origin`: a page served from another origin gets it on every write.
Serve the page from the origin of the API, or let a server of the front end make the calls ([frontend.md](frontend.md)).

- `Z0_TRUSTED_ORIGINS` lets the writes of an origin through this check, and does no more. It is a comma list of exact origins, `https://app.example.com`: scheme, host and optional port, no wildcard. An entry that is not one is refused at start with exit 2.
- **The setting alone does not let a page of another origin call the API.** For a call with a token or a JSON body the browser asks for CORS first, which z0 does not answer for the API.

Behind PgBouncer or another pooler, see [operating.md](operating.md) "Behind a pooler". `DATABASE_URL` must be set (or `WithPool` given); none is refused.
The development database is never `DATABASE_URL`: `migrate` refuses a database that holds tables of its own, and leaves it empty again.

### The options, and what is served

| Option | What it does |
|---|---|
| `WithBasePath("/api")` | for a reverse proxy that removes a prefix before the request arrives |
| `WithoutExplorer()`, `WithoutMCP()` | leave out the explorer, and `/mcp` |
| `WithAuth(resource, verify, issuers...)` | authenticates every path but the public ones ([auth.md](auth.md)) |
| `WithMiddleware(mw)` | wraps every path (section below) |
| `Plugin.Settings` | registers the choices an administrator may change ([settings.md](settings.md)) |

An app with no rule on a resource has it closed, and the start says so ([policy.md](policy.md) "Closed by default").

| Address | What |
|---|---|
| `/` and each plural, such as `/orders` | the API, in JSON and in z0 Hypermedia |
| `/openapi.json` | the OpenAPI 3.1 document; its `info` has the last element of your module path as the title (a trailing `/v2` is skipped) and the module version as the version: `go run` gives `0.0.0-dev` (the MCP server says the same version), `go build` a pseudo-version per commit (`v0.0.0-<time>-<commit>`), and a tree with uncommitted changes adds `+dirty`. With `WithAuth` it asks for a token as the API does, and no option opens it |
| `/_explorer` | a page that draws what it opens |
| `/mcp` | the MCP server, over HTTP |
| `/healthz` | liveness: `200 {"status":"ok"}` (`GET` and `HEAD`, other methods 405), `Cache-Control: no-store` |

With `WithAuth` every path but `/healthz`, `/_explorer` and the two metadata documents needs a bearer token ([auth.md](auth.md)).

### A middleware of your own

`WithMiddleware(func(http.Handler) http.Handler)` is where authentication, a tenant, a request id or an access log go: z0 has none of them. Given several, the first given is the outermost.

**Where it runs.** After the 30 second deadline and the `Host` and `Origin` check (a request of a foreign `Host` never reaches it), and before every path: the API, `/openapi.json`, the explorer, `/mcp`, `/healthz` and the public `Route`s of the plugins.
At those `Route`s it sees no `Authorization` header and no principal. The two metadata documents of `WithAuth` are served by z0 outside it.

- **An authentication middleware also guards `/healthz`**: let that path through, or the probe of the orchestrator fails. Let the paths of the public `Route`s through too: they carry no token.
- The call of `/mcp` to the API is inside the process and does not run it again, but the actor it set with `WithActor` arrives there. The command `mcp` does not run it: it has `Z0_ACTOR`.
- `Run` takes the option as `New` does and keeps its limits, graceful shutdown and commands. `nil` is refused (`New` returns an error; `serve` and `mcp` exit 2; `ddl` and `migrate` never open the store and do not check it).
- A middleware that wraps the `http.ResponseWriter` should give it an `Unwrap() http.ResponseWriter` method, so `http.NewResponseController` reaches `Flush` and the answer of `/mcp` is not held back.
- A `Cache-Control` that a middleware sets before the answer of a record is kept; z0 sets `private, no-cache` only when there is none.

**A panic:**

| Where | What happens |
|---|---|
| inside z0's own handler (the API, with the rule or the `WithPlugin` function it calls) | 500 `internal_error`, and the log has one line with the type of the value, never the value |
| in a hook | 422 `hook_refused` (section on hooks) |
| in the `Func` of a plugin's `Handler`, which runs from the outbox and not in a request | it goes back to the message as an error, kept in `last_error` ([outbox.md](outbox.md)), and no HTTP answer carries it |
| in a middleware outside z0, or the handler of a public `Route` | they are `net/http`'s: the connection is dropped, and z0 logs the type only |

An authentication middleware:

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

### The liveness probe

`/healthz` is for the liveness probe of an orchestrator. It makes no database call: a probe that pinged the database would restart every replica during a database blip.

- It needs no actor, is outside every policy and the closed default (it names no resource), and is in neither the OpenAPI document nor the entry of the hypermedia API.
- **It stays behind the `Host` guard**: a probe by pod IP or `localhost` passes, a probe by a proxy name needs that name in `Z0_ALLOWED_HOSTS`.
- Its plural is reserved: a resource named `healthz` is refused at start.
- **Readiness is the check at start** (section 5): the program does not listen until the database answers and matches the declarations.

## 4. The generator

`go tool z0 generate [dir]` writes `schemas_gen.go` in the package of `dir` (default `.`): every package-level struct type that embeds
`z0.Schema`, sorted by name. It reads the source and checks no field; the declarations are checked when the program starts.
Install it once with `go get -tool github.com/agentum-cloud/z0/cmd/z0`; `z0 init` puts the directive in `main.go`:

```
//go:generate go tool z0 generate ./z0/schema
```

A new resource is a new file, then `go generate ./...`. Forgetting `go generate` is silent: `serve` starts without the new
resource. In CI, `go tool z0 generate -check [dir]` writes nothing and exits 1 when the file is out of date.

`go tool z0 generate z0/app/...` is for an app of modules. Run its result as `z0.Run(app.All)`.
It lists the exported schema types of every module package under `z0/app` in `app.All`, qualified by package.
A `seed/*.json` file stops the generator, which names the file. What is in force in the database stays.

Two module packages of one name are refused. Plugins stay outside `app.All`: `z0.Run(app.All, x.Plugin())`.

## 5. Migrations and the check at start

z0 never runs DDL. `ddl` prints it. `migrate diff NAME` writes `<timestamp>_NAME.sql` and `atlas.sum` into the directory, and your own tool applies the files.

The format is that of [Atlas](https://atlasgo.io), used as a library: no Atlas program is needed. The diff replays the directory on the development database, compares the result with the declarations and writes what is missing.

**A file that starts `-- atlas:txmode none`** holds `CREATE INDEX CONCURRENTLY` and must run outside a transaction, and its other statements then run without one too:

| Tool | What to do |
|---|---|
| Atlas | nothing: it reads the directive |
| goose | `-- +goose NO TRANSACTION` |
| Flyway | `executeInTransaction=false` |
| golang-migrate | give each concurrent index a file of its own, or set `x-multi-statement=true`. It sends a file as one string, which PostgreSQL runs as one transaction: a multi-statement `CREATE TABLE ...; CREATE INDEX CONCURRENTLY ...` string answers `cannot run inside a transaction block` |

**A failed concurrent build leaves an INVALID index: drop it before a rerun.** Checked on PostgreSQL: the transaction error, the multi-statement string and the invalid index. The settings of the four tools are from each tool's documentation.

**What is promised of the DDL.** The naming RULE: a table is the plural snake name of its resource, a field is a column of that name, an edge is the column `<edge>_id`.
Not promised are the order of the tables in the output of `migrate diff` and `ddl`, the bytes of the DDL, and the names of indexes and constraints, which are generated and may change (that of [the check of a Secret](#sealed-at-rest) has a row of its own in [stability.md](stability.md#2-database-contract)).
The start check finds a unique index by its columns and its predicate (`WHERE deleted_at IS NULL`), not by its name, so renaming one is harmless. A unique index that is not partial counts as missing.

`migrate check` also fails when `atlas.sum` does not match the files. `migrate lint` runs Atlas's checks for destructive, data-dependent and incompatible changes.

### The check at start

When `serve` or `mcp` starts on `DATABASE_URL`, it reads the tables of the declarations (and the table of idempotency keys) in the schema `public` and compares them. Tables z0 does not declare are never looked at.

**These stop the start**, and the message says what to run:

- a table or column that is missing, or a missing unique index;
- a column of another type, or one that is NOT NULL although the field is optional;
- a column z0 does not declare that is NOT NULL without a default: every create would fail;
- a column of a required field that already holds a null;
- the check of the column of a Secret that is missing, or was never validated: the column may hold [text that is not sealed](#a-field-that-has-values-becomes-a-secret);
- a table of `public` that the connection's `search_path` does not reach by its bare name. z0 writes no schema, and a table of the same name in an earlier schema would answer every request, so `public` goes first.

**These only print a warning:** an undeclared column that allows null or has a default, an undeclared index or check, a missing plain index, and a nullable column of a required field with no null in it.

`Z0_SCHEMA_CHECK=warn` turns the first group into warnings too, except three:

- a missing unique index: without it two records may share a value the API promises is unique;
- a table that the `search_path` does not reach;
- a function or a trigger of a plugin that is missing or is not the plugin's.

### Going back

`migrate down NAME` writes the way back over the last migrations, for an operator who must undo a release. **z0 never applies it.**

1. Apply the file with your own tool.
2. Revert those migration files and the code that needs them.
3. Roll back your tool's table of applied migrations with that tool: z0 keeps none.

**The file** is `<dir>/down/<timestamp>_NAME.down.sql`, in a folder of its own: `atlas.sum` and `migrate check` do not see it and do not change. Its header names the files it undoes, newest first.

- **How it is made.** It replays the directory on the development database as `diff` does (left as found), and takes the state the files make and the state the files before the last `-n` make (the declarations are not read).
  Then it plans the change from the first to the second with the planner of `diff`.
- **A file with `CREATE INDEX CONCURRENTLY`** starts with `-- atlas:txmode none`, as the files of `diff` do. That line means nothing to a tool that wraps the file in a transaction (goose, golang-migrate), where the `CONCURRENTLY` statement then fails: run it by hand there.
- Two runs in one second with one `NAME` do not overwrite: the second is an error that names the file.
- `-n` above the number of files, or 0, and a directory whose `atlas.sum` does not match, are exit 2.

**A statement that loses or may lose data** is written after a line `-- DESTRUCTIVE: <code> <reason>`. Without `-allow-destructive`, if the file has one, `migrate down` writes nothing, lists them on stderr and exits 1. What is detected:

| Code | What it is |
|---|---|
| `DS` | a dropped table or column |
| `MF` | a statement that may fail on data already there, such as a new unique index or a column made NOT NULL |
| `CD`, `BC` | the others that `migrate lint` reports |
| `TC101` | every change of the type of a column, whatever the width: a narrowing rounds or rejects data, `timestamp` to `timestamptz` reinterprets it |

#### What `migrate down` does not undo

**Write that part of the way back by hand.** Atlas neither inspects nor plans it:

- enum values (`ALTER TYPE ... ADD VALUE`), views (temporary and materialized too), functions, procedures and `DO` blocks, triggers;
- row-level security policies, extensions, sequences, domains, grants;
- changes of data (`INSERT`, `UPDATE`, `DELETE`, `TRUNCATE`, a `WITH` that writes).

It never says `no changes` for files it cannot read. It writes nothing and exits 1:

- when one of the last `-n` files starts a view, function, procedure, `DO` block, enum value or data statement, even with `-allow-destructive`. A file that adds a column and backfills it is refused whole;
- when Atlas sees no change at all (a file that holds only a trigger, a grant, a sequence, a domain, an extension or a policy) or has no statement for the one it sees.

A file it does write is the schema's way back only. When a statement of it cannot run (a rename Atlas planned as an add, a `text` to `integer` change without `USING`) the replay on the development database fails first, nothing is written, and the error says the planned undo does not apply.

### Hand-written files

Atlas, which writes the files, cannot write an extension, a trigger or a row-level security policy. z0 adds the one extension it needs itself (`pg_trgm`, for [Search](#search)). To add yours:

1. Put a file of your own in the directory, named so that it sorts after the file it depends on (`<timestamp>_NAME.sql`).
2. Run `migrate hash`. Until then `migrate check` fails with `checksum mismatch`, because `atlas.sum` does not know the file.

**`migrate hash`** rewrites `atlas.sum` from the files that are there and writes no other file (it never edits a `.sql`). It needs neither `Z0_DEV_DATABASE_URL` nor the resources. In an empty directory it writes the sum of no files; a directory it cannot read is exit 1.

**A file of yours writes no rule and no flow:** `migrate lint` and `migrate check` name the line of [one that does](operating.md#migrations).

A file that adds an extension or a policy leaves `check` at 0 and `lint` at 0 (tried with `CREATE EXTENSION IF NOT EXISTS pg_trgm; ALTER TABLE products ENABLE ROW LEVEL SECURITY; CREATE POLICY ...`).

**An index of an expression**, such as `lower(created_by)`, is no such file: `Indexes()` takes names of fields, so `migrate check` would refuse it and the next `migrate diff` would drop it.
Run `CREATE INDEX CONCURRENTLY` on the database and keep it out of the directory; the start warns that it is not declared, and serves.

**A table the file creates goes in a schema of its own**, as the example below does. In `public` it is a table z0 does not declare, and `migrate diff` and `check` want to drop it (`drop "audit" table`): the comparison looks at the schema `public` only.
The resource `audit` of [contrib/audit](audit.md) has the table `audits`, so a hand-made `audit` is no clash with it. Declaring the table as a resource works too, but then z0 owns its columns.

#### A module declares its tables, and ships its rules as one SQL file

The identity module's tables that have no route, no OpenAPI and no MCP tool (password hashes, tokens, throttle counters) are Private resources ("Private resources"). Core writes their DDL, `migrate diff` and `check` compare them, and a parent's delete ends them by its cascade.

The functions and triggers that hold the plugin's rules for every writer are `Plugin.SQL`, a function of the app's schemas that answers the text of one file (each function's body in dollar quotes, one function to a name).

- **`migrate diff`** writes it into the next migration, after the tables, under the mark `-- Z0:sql <plugin> <hex SHA-256 of the text>`, whenever the directory does not hold that digest last.
  Before it goes a `DROP TRIGGER` and a `DROP FUNCTION` of each that the text the directory last holds makes and the new one does not.
- `migrate check` fails while it is missing, and `ddl` prints it after the tables.
- A RAISE of the file uses an SQLSTATE of the class `Z0` (`Z0` and three characters, one per rule). Core answers it as a refusal of the database (422 `database_refused`, its message, never a value of the row) and keeps its code, which the plugin reads.

**The start compares the database with it** and refuses to start on any difference, naming it (no `Z0_SCHEMA_CHECK=warn` waives it):

- each function's body (`pg_proc.prosrc`) and its whole printed definition (volatility, security, settings, language, arguments, result);
- each trigger's printed definition, present, enabled and calling its function;
- every trigger that calls one of the file's functions where the file makes none: an older file's, or one added by hand.

**The app's database role needs the `TEMPORARY` privilege on the database.** The comparison makes a scratch copy of each function and trigger in the session's temporary schema (one transaction per object, rolled back).
A deployment that revokes it from `PUBLIC` must grant it back to that role, or the start refuses (each function and trigger "cannot be compared with its file").

#### An app's own hand-written tables go in a schema of their own

A table you add by a hand-written file goes in a schema named for it, never in `public` under a prefix (`identity_password` in `public` is dropped by the next `migrate diff`). A foreign key to a resource is allowed:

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

`migrate check`, `diff` and `lint` stay clean with this file, after a new module file is added in a later version and `migrate hash` is run, and when the resource gains a field. z0 starts and serves the resource only.

- The foreign key makes the diff that drops the resource fail to replay (`migrate lint` says so), which is the point.
- A transaction at SERIALIZABLE reads `accounts` and `identity.password` together as it reads any two tables. A test of the repository runs this block on PostgreSQL 18.

### The actor in the database

When the request carries an actor (`z0.WithActor`), z0 sets `z0.actor` in the transaction of that request, a write or a read (each attempt of a retried write). A trigger or a policy you wrote reads it as

```sql
NULLIF(current_setting('z0.actor', true), '')
```

`true` makes a missing setting NULL, not an error. `NULLIF` turns the empty string, which a reused connection reads after the transaction that set it, into NULL as well.

**The setting is context, not a security boundary**: any session of the role may `SET` it. Use it to say who did a thing (an audit row), and enforce who may with a policy ([policy.md](policy.md)), a role and grants.

The other settings are set the same way, in the same statement, each only when it has a value:

| Setting | What it is |
|---|---|
| `z0.kind` | the kind of the actor |
| `z0.via` | the agent they act through |
| `z0.handler` | the handler, or the name of the code behind a Do as a principal (`application` for the app). A direct request leaves it unset |
| `z0.request_id` | the id of the request, the one `Event.RequestID` and `X-Request-Id` carry |

With no actor, no kind, no Via, no handler and no request id z0 sets none of them. The two bounds of "Operations: the timeouts of the role" ride the same statement whatever the actor is.
A write that comes through the engine, but an erase, is also announced to a trigger, in the batch of that write and for that write only, in `z0.write` ([audit.md](audit.md)).

- **They are local to the transaction**: gone at COMMIT or ROLLBACK, so a pooler in transaction mode never hands them to another request.
- An id that is not valid text (a NUL byte, invalid UTF-8) is refused with 400 `invalid_header` before any rule runs.
- **They cost no round trip of their own**: `BEGIN ...; SELECT set_config('z0.actor', <id>, true)` is sent as one statement.
  16 writers creating and patching for 4 seconds on a loopback PostgreSQL made about 11.1k writes a second without an actor and 9.2k with an actor set in a statement of its own; riding the BEGIN, 11.7k and 11.5k (medians of six runs, one laptop).

The audit trail is `contrib/audit`: its `audit.SQL(schema.All)` prints the one function and the trigger of each stored resource that read these settings, as a migration file ([audit.md](audit.md)). The same settings serve a trigger of your own, read as above.

### Rules in the database: triggers and refusals

A rule the database enforces (a ledger that must balance, a period that is closed) is a trigger or a CHECK constraint, in a hand-written file.

When it refuses a write, the answer is a **422** with the code `database_refused`: a problem of RFC 9457, in REST, in `/batch` with the index of the operation, and in MCP. Its `detail` is one thing only:

| The refusal | `detail` |
|---|---|
| a `RAISE EXCEPTION` of your function (SQLSTATE `P0001`) | the message you wrote |
| a CHECK constraint (`23514`) | the name of the constraint |

Nothing else of the error is sent or logged by z0: not PostgreSQL's `DETAIL` (for a CHECK it is `Failing row contains (...)`, every column, a Secret too), not `WHERE`, not `HINT`. Every other class of error stays a 500 `internal_error`, with its text in the log only.
A transaction that PostgreSQL cannot serialize is still run again (`40001`, `40P01`, and once `23505`, `23P01`) whatever your trigger does.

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

for a resource `Posting` with the `Int` fields `account`, `period` and `amount`. Both of these leave no row:

- `POST /postings` with `period` 202512 answers `422 database_refused`, `detail` `the period is closed`;
- one that would take the balance of its account below 0 answers `422 database_refused`, `detail` `balance_not_negative`.

A test of the repository runs this block on PostgreSQL 18, and `migrate check`, `diff` and `lint` stay clean with it.

**A rule that refuses at COMMIT** answers the same 422: a deferred constraint trigger (`CREATE CONSTRAINT TRIGGER ... DEFERRABLE INITIALLY DEFERRED`), the way to check that the rows of one transaction balance. A `/batch` it refuses has no `index` in `errors`, since no operation did it.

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

On top of the role, z0 bounds every transaction it begins with two settings of PostgreSQL, set local to the transaction in the same statement
as its `BEGIN` (no round trip, no session state, so they hold behind a pooler in transaction mode and on a pool you give to `WithPool`):

- **`idle_in_transaction_session_timeout`, 5 s** (`WithIdleInTransactionTimeout(d)` changes it; zero or less is the default).
  - z0 sits idle inside a transaction only for Go code between two statements (a compile, a Hook, sealing), which takes milliseconds. So it fires for a Hook that calls out, a stopped debugger or a starved process.
  - The server ends the session (FATAL 25P03), and the locks and the old snapshot it held go with it. The write is not committed and the API answers 503 `timeout`, as for 25P04 below.
  - At 1 s a CPU-throttled pod fails by chance, at 30 s the bound protects little. A value past 24.8 days (an int of milliseconds) is that most.
  - **It replaces, for z0's transactions, the value set on the role or the database, a stricter one too**: give a stricter one with `WithIdleInTransactionTimeout`.
- **`transaction_timeout`**, set by `Run` for every write, and the module reads that run at REPEATABLE READ READ ONLY.

  | The work | The bound |
  |---|---|
  | a request | the time left to its deadline: 30 s from the start of a request; the retry budget of a write is inside it |
  | the app's own background work that no client waits for (the start's declaration, a plugin's `Start`, the hourly purge and prune, the erase pass, the file sweep, the outbox runners) | ten minutes, or the time left to its deadline when that is shorter |
  | a write of your program that has no deadline and is not that work | none |

  - Ten minutes is a bound against a runaway transaction, not against a slow one, so a `Start` that backfills for longer does it in several transactions. A deadline past 24.8 days is that most.
  - A try that runs past it is ended by the server (FATAL 25P04): the write is not committed, and the API answers 503 `timeout`. A COMMIT it ended is `outcome_unknown`, as any lost answer to COMMIT.
  - Each retry is a new transaction with its own. A `View` (a read) has the idle bound and its `statement_timeout`, not this one.

Both bound z0's own transactions only. A long-lived `pg_dump`, a `psql` session, a replication slot or a standby with `hot_standby_feedback` holds an
old snapshot that z0 cannot end: give operators and backups a role of their own, and do not set `transaction_timeout` on the role z0 connects as in
`postgresql.conf`.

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

Everything the API can do is one list, and `z0.Operations(schemas)` returns it as data (the schemas are checked as `z0.New` checks them, with the same errors).
It has, for each resource, `list`, `create`, `get`, `update`, `patch`, `delete`, `restore` and each action, and the `batch`, ordered as the paths of the OpenAPI description.

REST, OpenAPI, the hypermedia controls and MCP are all built from the same list, so a tool that reads it (an admin screen, a workflow that names operations) cannot drift from them.

```text
ops, err := z0.Operations(schema.All)
for _, o := range ops {
	fmt.Println(o.ID, o.Effect, o.Scope) // cancel_order high_impact orders:cancel
}
```

**An `Operation` has:**

| Member | What it is |
|---|---|
| `Resource`, `Name` | "order" (empty for `batch`), "cancel" |
| `ID` | the `operationId` of OpenAPI |
| `Method`, `Path` | the route |
| `Effect` | what it does: below |
| `Scope` | the scope a token needs, the name the check of a token uses (`orders:cancel`), computed by the same function; `batch` has none, it needs those of its operations |
| `From`, `To`, `Input`, `Sets` | of an action; `Sets` is the Enum field it changes, empty for an action that has none, such as the read `evaluate` |
| `Op` | what the resource's table is asked for the row: `list`, `get`, `create`, `update`, `patch`, `delete` or `restore`. An action is `patch`, a download or an open of a file is `get`; empty for `batch` and an upload |
| `Result` | what a success answers with: below |
| `Idempotent` | whether it takes an `Idempotency-Key`: true for every write of a record that the engine makes and for the `batch`, not for a read, an upload or an action that a route serves ([plugins.md](plugins.md)); the control of such a one says `"idempotent": false` |
| `IfMatch` | whether it takes an `If-Match` |
| `Errors` | the codes of the problem documents it can answer, sorted: below |

**A tool decides by these members and not by an operation's `Name`.** Use `Scope` as the vocabulary of what a grant may allow: there is no second naming.

**`Effect`** changes no permission: it is information a client acts on, and who may press the control stays the table's.

| Effect | What the operation does |
|---|---|
| `read` | changes nothing |
| `write` | changes records (a delete can be restored) |
| `high_impact` | an action declared with `HighImpact()`, or a delete (and its erase) the schema lists in its method `HighImpact() []z0.Op`: only `z0.OpDelete`; another operation or an empty list refuses the start |

A delete can be restored, but an app may say its own is high impact: a posted document, a user. The row is the one source, and no other operation has a member:

- the control of the operation carries `high_impact: true` (on a record);
- the OpenAPI operation carries `"x-z0-high-impact": true` (its variant in the request body of `/batch` too);
- the explorer asks before it runs one, and the MCP instructions tell an agent to ask the person first.

**`Result`** is `record` (`z0.ResultRecord`), `page`, `file`, `batch`, or `none`, no record: a delete, whose plain JSON answer is an empty 204, and an upload, which answers the metadata of the file.

**`Errors`** lists the codes of the operation's own outcomes, and those its body, `If-Match`, `Idempotency-Key`, hook and write imply. A test makes the server answer each listed code, and checks that a row names no code the server never sends.

- **A code may be added** in a minor release: take one you do not know by the status of the answer.
- **A code that cannot hold for the resource is left out**: no `unique_conflict` without a `Unique` field, no `referenced` on a record no edge names, no `hook_refused` on a resource with no Hook.
- **The `batch` lists the union of what its operations can answer**, so `hook_refused`, `referenced` and `unknown_reference` only in an app that has a Hook or an edge.
- **Left out are the codes any request can meet**: `unauthorized`, `insufficient_scope`, `body_too_large`, `not_acceptable`, `invalid_host`, `invalid_origin`, `internal_error`, `no_such_path`, `method_not_allowed`,
  and `forbidden` of the policy (the `batch` lists it, as its operations are judged one by one).
- **`action_refused`** is the code of a field inside an `invalid_record`, also from a create, an update or a patch that breaks a `Strict` field: read `errors` of the answer for it.
  It is the answer's own code, as `stale` is, only of a retry or a discard of an outbox row. So in `/catalogue.json` those two rows list both, and so does the `batch` of an app that has an outbox (`z0.Operations` leaves the outbox out).

**The names and the columns.** `z0.ResourceName(s)` is the `Resource` of the rows of the schema `s` (`APIKey` is `api_key`). `z0.Columns(s)` lists the columns of its records, as `[]z0.FieldInfo`:

- `id`, `version`, `created_at`, `updated_at`, `created_by`, `updated_by`, `created_kind`, `created_via`;
- the declared fields and the edges (`customer_id`). A JSON field is listed, and no comparison reads it;
- the `Secret()` fields, marked `Secret`, which no condition may name (`secret_field`).

#### A node for a designer: forms, schemas, ports

A workflow designer, an admin screen or an agent draws every operation as a node from this one list, and nobody writes anything per node. Each row also has:

| Member | What it is |
|---|---|
| `Label` | "Approve order", the summary of its OpenAPI operation |
| `Description` | the action's `Comment`, else the resource's, else empty |
| `Group` | the resource, as `Resource` says it; empty for `batch` |
| `Fields` | the input form, as `z0.FormField`: the `_fields` entries a document has for the operation |
| `InputSchema` | the JSON Schema of the body, absent when it has none; for a patch a field may be `null`, which removes it |
| `OutputSchema` | the JSON Schema of the success answer: the record, a page of records, or the batch answer; absent for none |
| `Outputs` | always `["ok", "error"]`: a node has two ports |
| `Flow` | what a [flow](flow.md) may do with it: `start` from it, call it in a `step`, both, or absent for neither. It is the answer of the check that a save makes, so a definition is not refused for an operation that is listed so, but for a step that would start its own flow |

- **`Fields`** are what a person fills in: the fields of the operation's input schema, but the system members z0 writes (`id`, `version`, `created_at` and the like), `required` as that schema says it.
  The `batch` and `evaluate` have an input schema and no `Fields`.
- **The `href` of a choice** is from the root of the service, as `Path` is. Under `z0.WithBasePath` or a prefix that was stripped the documents have the prefix, and the catalogue has not: put it before both.
- Each field has a name, type, required, options, bounds, `immutable` and description.
  A field also has what a form needs to draw the field without a guess: `strict`, `precision` and `scale`, `accept` and `maxSize`, `label`, `title`, each there exactly when the field declares it.
- **Every `$ref` is inlined**, so a row stands alone. The one exception is the recursive grammar of a flow definition, a decision table or a condition, which the row holds under its own `$defs`: `#/$defs/<name>`.
- **The upload row of a File field** takes the raw bytes of the file, so it has no `Fields` and no `InputSchema`; its `OutputSchema` is the metadata of the stored file.
- **The port `error`** carries the problem document, its code one of the row's `Errors`. There is no port per value of a Strict field: a branch on the state of a record is a switch on the field of the `ok` output, so there is one way to branch, not two.

The OpenAPI description, the hypermedia forms and the catalogue are made by the same builders, so they cannot say different things. A test sends every example body to its route and checks the answer against the schema.

#### GET /catalogue.json

The same list is served read-only as `{"operations": [...], "problems": [...], "resources": [...]}`, in the order of `z0.Operations`, under the access rule of `/openapi.json`: with `WithAuth` it needs a token, and a visitor is 401 under `WithAnonymous` too.
There is no hypermedia document and no MCP tool of it: an agent reads it with `open`, or reads the OpenAPI description.

| Parameter | What it answers |
|---|---|
| none | the whole list, which an app of any size has far over the MCP answer limit |
| `?resource=order` | the rows of one resource, so a client that reads in pieces gets each under a size limit |
| `?view=compact` | short rows, below |
| `?view=rule&resource=order` | what a row of the [rule](policy-reference.md) of one resource may read |
| `?view=templates&resource=order` | the ready-made rules that fit one resource |

The two parameters combine, each once. An unknown name, a repeated parameter or another parameter is a 400 `invalid_query`.

**The compact view** (the entry's `catalogue` link, relation `catalogue`) answers `{"operations": [...], "resources": [...]}`, with no schema and no `problems`.

- **A row** is `id`, `resource`, `name`, `method`, `path`, `effect`, `input` and `query` (the names of the fields of the form and of the search control), `from`, `to` and `flow`. A member is left out when it is empty.
- **`flow`** is what a [flow](flow.md) may do with the operation: `start` where one starts from it, `step` where a step may call it.
- **A resource** is its `name`, `actor: true` when its records act (`Actor()`: their ids are those of `created_by`; the full page says it too), the `href` of its full page (`/catalogue.json?resource=<name>`), and `rule`, the address of what its rule may read.
  That is an address a document gives, so an agent that never builds one reaches the full rows.

**`problems`** has one entry for each problem code z0 answers with: `code`, `status`, `retry` and `fix`.

| `retry` | What to do | Codes |
|---|---|---|
| `no` | not the same request again: do what `fix` says | every other |
| `same` | send the same request again, with the same `Idempotency-Key` | `contention`, `outcome_unknown` |
| `later` | narrow the request, or send it again after the `Retry-After` | `timeout`: a read past its limit, or a write whose first try outlasted the 2 s retry budget, which is slow and not contended |
| `after_read` | read the record for its version, then send | `precondition_failed`, `stale` |

A minor release may add a word of `retry`, and a code here and in the `Errors` of an operation. **Take a `retry` you do not know as `no`, and a code you do not know by the status of the answer.**

A test makes the server answer every code and checks each against its row. `invalid_operation` is the item of the `errors` of an `invalid_batch`, and `not_acceptable` is the answer of the entry of the service only.

**`resources`** has, for each resource:

- `actions`, the names a policy row uses: the name of every row, as `get` and `list`, but those of a file, which the rules are asked about [as a `get`, a `create` or an `update`](policy-reference.md#changing-a-table);
- `rule`, the address of what such a row may read;
- `fields`, what a condition may name: every declared field but a Secret, and the system columns `id`, `version`, `created_at`, `updated_at`, `created_by`, `updated_by`, `created_kind` and `created_via`. Each has:
  - its `name`, its `kind`, and the values of an Enum in `enum`;
  - `cmps`, the comparisons its type takes: `eq`, `in`, and `gt`, `gte`, `lt`, `lte` for an Int, a Time, a Date and a Decimal. `eq` and `in` stand for `ne` and `not_in` too, and a JSON field is listed with none, for no condition reads it;
  - `part`, on an edge that is a [`Part()`](relations.md#a-part-of-a-whole), the resource of the whole: `"part": "order"` on the `order_id` of a line. An edge that is none has no such member;
  - `query: true` when the list's query string takes it too, that is a field declared `Filter()` or `id`, `created_at`, `updated_at`.

Both are read from the code that checks them, never from a second list. A test builds a scope for every listed field and comparison on both stores.

**Not in the catalogue**: the settings of a flow node (its place on a canvas, notes, retry, `on_error`), an icon, and the settings registry, which is `x-z0-settings` of `/openapi.json` ([settings.md](settings.md)).

The names of the members, in Go and in the JSON, are promised, but for those [stability.md](stability.md) says something else of: `Group` and `Outputs`, `Flow`, `Route`, the `actor` of a resource and the `search` of a choice. More may be added.

## 7. What is not public

Only the names of `go doc github.com/agentum-cloud/z0` are public. The handler, the stores, the documents, the MCP server
and the migration code are in `internal/` and can change. A store or handler cannot be added yet.

**A read-only view** exists in core and is not declarable: a resource that is a database view, with no create, replace, patch (but its own actions), delete, Hook or Writers.
`outbox_message` is the one, the rows of the outbox as records. An app with a handler has it, and `<app> ddl` makes its view ([outbox.md](outbox.md), "Run a dead message again, or forget one").
It is judged by a permission table like any resource, and closed until one opens it.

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
