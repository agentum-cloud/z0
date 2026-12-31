# z0 Hypermedia

Media type `application/vnd.z0+json`, not registered.

A z0 service answers in this type when a client asks for it. A client that knows the entry URL and this document can
find every resource, read a record, see which actions that record allows now and what each takes, and do them.

The key words MUST, MUST NOT, SHOULD and MAY are used as in RFC 2119 and RFC 8174.

## 1. Negotiation

A client asks with `Accept: application/vnd.z0+json` and is answered with that `Content-Type`; without it the answer
is the plain JSON. Every answer of a negotiated address carries `Vary: Accept`, and an answer that is a document carries
`Cache-Control: private, no-cache` and, for a record, its entity-tag in the `ETag` header.
Request bodies are `application/json`, or `application/merge-patch+json` for a patch, as a control says. Errors are
`application/problem+json` (RFC 9457), in either case.

Each representation has its own entity-tag: `"3"` for the plain JSON of version 3, `"3.z0"` for this type. `If-Match`
accepts either.

## 2. What a client does

1. A client MUST ignore a member it does not know.
2. A client MUST NOT build a URL. It follows `_links` and runs `_controls`. An `href` is a URI reference (RFC 3986)
   beginning with `/`; the client resolves it against the URL it fetched.
3. To run a control, the client sends `method` to `href`, with `Content-Type` set to `type` when there is one, and
   **every** header in `headers`, known or not. It MAY add `Idempotency-Key` to a control whose method is
   not `GET` and that does not say `idempotent: false` (§6); a read ignores it. It sends nothing else the document did not give, and MUST NOT send credentials to a different origin.
4. A control the client does not know by name is run the same way, from its own members.
5. A field whose `type` the client does not know is shown and sent as the JSON value it has.
6. A control that is absent is not offered now: for the state of the record, or for the rights of the caller. The
   document does not say which. A client SHOULD NOT try it, and the server MUST refuse it anyway.

## 3. Documents

Every document is a JSON object. A member starting with `_` is reserved to this type, and no field of a resource can
start with one. A document has `_links`, and MAY have `_fields`, `_controls`, `_approvable`, `_refused` (§6) and `_items`. Every `href` is a
path from the root of the host, so nothing needs its name; it holds the prefix `http.StripPrefix` took off or `WithBasePath` names.

### 3.1 Entry

The handler's root. `item` lists the resources of the service, each with its `name`:

```json
{ "_links": { "self": { "href": "/" },
              "service-desc": { "href": "/openapi.json" },
              "service-doc": { "href": "/_explorer" },
              "item": [ { "name": "ticket", "href": "/tickets" },
                        { "name": "order",  "href": "/orders" } ] },
  "_controls": { "batch": { "method": "POST", "href": "/batch", "type": "application/json" } } }
```

`item` is the relation of RFC 6573. `batch` is the one control of the entry (§6.2).

The entry links the pages of the service, with the relations of RFC 8631: `service-desc` is the OpenAPI document
and `service-doc` the explorer (absent when turned off); `catalogue` is `/catalogue.json?view=compact`. A browser that asks the entry for
`text/html` (and not for this type, and not when `application/json` or `application/*` is weighted above it) is sent to `service-doc` with 303.

### 3.2 Record

The members of the record as the plain API gives them, the system fields included (§4); a field with no value has no member. Then:

```json
{ "id": "a1fe09b4-12a5-4524-9a1d-07f50be10220", "version": 1,
  "created_at": "2026-11-27T07:29:32.871803Z", "updated_at": "2026-11-27T07:29:32.871803Z",
  "title": "Printer jam", "status": "open", "priority": 3, "reporter": "ana@example.com", "done": false,
  "_links": { "self": { "href": "/tickets/a1fe09b4-12a5-4524-9a1d-07f50be10220" },
              "collection": { "href": "/tickets" } },
  "_fields": [ { "name": "title", "type": "string", "required": true, "minLength": 3, "maxLength": 20 },
               { "name": "status", "type": "string", "options": ["open", "closed"], "default": "open" },
               { "name": "priority", "type": "int", "minimum": 1, "maximum": 5, "default": 3 },
               { "name": "reporter", "type": "email", "maxLength": 30 },
               { "name": "done", "type": "bool", "default": false },
               { "name": "points", "type": "int", "minimum": 0, "maximum": 9007199254740991 } ],
  "_controls": {
    "update": { "method": "PUT", "href": "/tickets/a1fe09b4-12a5-4524-9a1d-07f50be10220", "type": "application/json", "headers": { "If-Match": "\"1.z0\"" } },
    "patch":  { "method": "PATCH", "href": "/tickets/a1fe09b4-12a5-4524-9a1d-07f50be10220", "type": "application/merge-patch+json", "headers": { "If-Match": "\"1.z0\"" } },
    "delete": { "method": "DELETE", "href": "/tickets/a1fe09b4-12a5-4524-9a1d-07f50be10220", "headers": { "If-Match": "\"1.z0\"" } } } }
```

`collection` is the list the record is in. A record that has an **edge** (a field of type `ref`, §5.1) has a link named
for the edge, `customer` for the field `customer_id`, to the record it names (`/customers/<id>`), and only when the field
has a value. The record at the other end has one link back, named for the plural of the resource that holds the key
(`orders`), to the list of those records: `/orders?customer_id=<id>`. `_fields` is the same for every record
of the resource (§5) and is there whatever controls are offered.

A **deleted** record has `deleted_at` and only the controls `restore` and `erase`; it has its `self` like any record, and in this type
that address answers it (in plain JSON it answers 404). It is seen at its `self`, in a list with `include_deleted=true`,
and as the answer of `delete` (§6).

### 3.3 Collection

```json
{ "_links": { "self": { "href": "/tickets?limit=2&status=open" },
              "first": { "href": "/tickets?limit=2&status=open" },
              "next": { "href": "/tickets?cursor=eyJrIjoi…&limit=2&status=open" } },
  "_fields": [ … ], "_items": [ { …a record… }, … ],
  "_controls": { "create": { "method": "POST", "href": "/tickets", "type": "application/json" },
                 "search": { "method": "GET", "href": "/tickets", "fields": [ … ] } } }
```

`first` is `self` without a cursor; `next` is absent on the last page and its cursor is opaque (valid only for the same filters and sort). A page holds `limit`
records at most, fewer over 8 MiB together (at least one); `next` says there are more. The same `first` and
`next` are in the `Link` header (RFC 8288), `<href>; rel="first"` and `<href>; rel="next"`, of the plain JSON answer too; the query keeps its parameters in alphabetical order. Every `_items` entry
is a record (§3.2) without `_fields`. An entry is a copy: its `self` is authoritative.

### 3.4 Expand

`GET /orders?expand=customer` and `GET /orders/<id>?expand=customer,payer` embed the record at the other end of an
edge (§3.2) in the document of each record returned, under `_embedded`, named for the edge:

```json
{ "id": "…", "customer_id": "0e5e…", "_links": { "self": { … }, "customer": { "href": "/customers/0e5e…" } },
  "_embedded": { "customer": { "id": "0e5e…", "name": "Ada", "_links": { … }, "_controls": { … } } } }
```

The embedded record is an entry of the list of its own resource (§3.3, with no `_embedded`: one hop).

The link is there only when the actor can **get** the target: the table of the target's resource is asked once for each edge, as for a get.
For a record whose edge is empty, or whose target is deleted or hidden from the actor, or for all when that rule refuses, the member is left out, never an error.

At most 4 edges, each once. A name that is no edge, a path (`customer.name`), a repeated name and `expand` in plain JSON (which has no `_embedded`) are `400` `invalid_query`.

The targets count in the 8 MiB of a page (§3.3): a page with `expand` holds the first records of the page without it, and `next` continues after the last.
The `ETag` of an answer with `expand` names the source record, for `If-Match`; it does not cover `_embedded`. One record takes `expand` too, with no control.

## 4. System fields

Every record has `id` (a UUID), `version` (an integer from 1, one more at every write), `created_at`, `updated_at`,
`deleted_at` (times), and `created_by`, `updated_by`, `deleted_by`, `created_kind`, `created_via` (strings, present when
known). They are read-only: a body that holds
them has them ignored. `_fields` does not list them.

The `id` never changes, but a create may
carry its own, a UUID version 4 in lower case (`_fields` does not list it, the create body of the OpenAPI document does). Any other
value is refused with `invalid_id` (400, field `/id`), and an id that is taken, a deleted record's included, with
`unique_conflict` (409, field `/id`).

## 5. Fields

`_fields` lists the fields of a resource, in the order they were declared. A field has:

| Member | Meaning |
|---|---|
| `name` | the member of the body |
| `type` | one of §5.1 |
| `required` | present and true when the operation's input schema requires it; absent means false |
| `default` | the value a create or an update gives when the body has none, or `null` |
| `options` | the only values it may have; for a `ref`, an object `{"href": "/customers", "value": "id"}`: the list the choices are in, and the member of its items that is the value |
| `minLength`, `maxLength` | bounds of a text, counted in characters |
| `description` | a sentence for people and agents that says what the field is; absent when its author wrote none |
| `immutable` | present and true for an `Immutable` field: only a create, or a control whose `fields` hold it, sets it; absent means false |
| `minimum`, `maximum` | bounds of an `int` |
| `strict` | true for a `Strict` field: only the actions that name it (`sets`, §6) change it (way back: schema.md, Strict) |
| `precision`, `scale` | of a `decimal`, always there: digits in all, after the point (0 allowed) |
| `accept`, `maxSize` | of a `file`, always there: the media types it takes, the most bytes |
| `label` | words for people; absent when none |
| `title` | (not JSON Schema's `title`) true on the field that names a record; absent otherwise |

`_fields` lists every field, masked ones too: names, labels and descriptions are schema text, and a mask hides values only. A `title` field may be masked or optional, so a record may lack it. A list shows the create body's fields, a record the replace body's, an action its own.

### 5.1 Types

| `type` | JSON form | Rule |
|---|---|---|
| `string` | string | any text |
| `int` | number | a whole number from −9007199254740991 to 9007199254740991 (RFC 7493) |
| `bool` | `true` or `false` | |
| `time` | string | RFC 3339 with an offset; answered in UTC with up to microseconds, trailing zeros dropped, e.g. `2026-11-27T08:04:05.123456Z` |
| `email` | string | one address, at most 254 bytes; answered in lower case |
| `phone` | string | E.164: `+` and 2 to 15 digits, the first not 0 |
| `url` | string | an absolute `http` or `https` URL with a host, at most 2048 bytes |
| `domain` | string | a host name of at least two labels, at most 253 bytes, the last not all digits |
| `text` | string | any long text, at most 1,048,576 characters unless `maxLength` says less; no index: filtered by equality only, never sorted |
| `date` | string | a calendar day `YYYY-MM-DD`, years 0001 to 9999; a time or an offset in it is refused |
| `decimal` | string | an exact number as text, such as `"12.50"`: at most the field's precision in digits and its scale after the point, answered with exactly that scale; never a JSON number |
| `ip` | string | an IPv4 or IPv6 address with no zone, answered in its canonical form; a prefix such as `10.0.0.1/8` is refused |
| `cidr` | string | an IP network such as `10.0.0.0/8`, with no host bits set |
| `file` | object | a file id, shown as its metadata; controls `download_<field>`, `open_<field>` |
| `json` | any value | numbers exact; object members answered sorted |
| `strings` | array | texts for a route's answer only, no resource has one |
| `ref` | string | the id of a live record of another resource (an edge): a UUID in lower case; a record that is not there or is deleted answers 400 `unknown_reference` |

In a query string a value is its JSON form as text, as above.

## 6. Controls

`_controls` maps a name to a control. A control has `method`, `href`, `type` (the body's media type), `headers` (§2.3), `fields` (what a search or an action takes), `description` (what an action will do, or, not in a list, how a read is asked) and:

- `high_impact`: `true` where a client asks its person first
- `idempotent`: `false` on a write that takes no `Idempotency-Key`: sent twice, it is done twice
- `writable` on `patch`: [policy-reference.md](policy-reference.md#the-fields-a-read-shows)
- `sets` on an action: the field it changes

The names:

| Name | Method | On | Does | Body | Answer |
|---|---|---|---|---|---|
| `create` | POST | collection | makes a record | the fields; `required` ones needed | 201, the record, `Location` |
| `update` | PUT | live record | replaces it: what is left out gets its `default` or is removed | the fields | 200, the record |
| `patch` | PATCH | live record | changes the fields named; `null` removes one (not a `required` one) | any of the fields | 200, the record |
| `delete` | DELETE | live record | hides it, so it can be restored | none | 200, the deleted record |
| `restore` | POST | deleted record | brings it back | none | 200, the record |
| `erase` | POST | deleted record | removes it for good; its files are released and its history keeps the field names, who and when | none | 204 |
| `search` | GET | collection | lists records | none; the values are the query string | 200, a collection |
| `batch` | POST | the entry | makes up to 100 changes to any resources in one transaction (§6.2) | `{"operations": [...]}` | 200, `{"results": [...]}` |

A write control is left out when the table would deny it now; one that fails or asks for a step-up leaves it in. An offered control may still be refused. `high_impact` changes no permission.

`_approvable`, on one record read alone, lists writes others can approve ([policy.md](policy.md#approvals)): `name`, `operation` and `fields`. A read that cites
the request (`Approval-Request: <id>`) has the control once the votes allow it, with that header.

`_refused` lists [the steps that somebody else takes](policy-reference.md#the-steps-that-somebody-else-takes): `name`, `sets`, `decision`, `row`, and `row_title` where the row has a title.

`headers` of a control on a record holds `If-Match` with the entity-tag of that record, so a write on a record
that changed is refused with 412: the client reads it again and runs the control it finds. A write (`PUT`, `PATCH`, `DELETE`, restore) sent without `If-Match`, or with `*`, is refused with 428
(`precondition_required`) and writes nothing. `Idempotency-Key` is not in `headers`: a write sent again with the same key and `If-Match` within a day gets the first answer and writes nothing.

### 6.1 Search

`search` has `fields`, one for each query parameter:

- `sort`: its `options` are the sort keys and the same with `-` in front.
- `limit`: `minimum` 1, `maximum` 200, `default` 50.
- `include_deleted`: `default` false.
- `expand`, for a resource with an edge: `options` are its edges, `list` true, `minItems` 1, `maxItems` 4: a comma list, §3.4.
- **a filter for each filterable field**, with the type and `options` of its field, `name_ne`, and `name_null` (a `bool`, Optional fields only).
  - An `int`, `time`, `date` or `decimal`, and `created_at` and `updated_at`, have ranges: `_gt`, `_gte`, `_lt`, `_lte`.
  - A Ref or an Enum filter also has `name_in` (and every resource `id_in`), a field with `list` true, `minItems` 1 and `maxItems` 200: a comma list.
  - `Search()` adds `name_contains`: the field holds the text, case and accents aside (at most 256 bytes). Absent for an actor whose rows hide the field.

The `options` of a Ref filter (`customer_id`, `customer_id_in`) are `{"href", "value", "search"}`: the target's list, the member to send, and the `_contains` parameter of its `title` field (none: page the list).
Absent where the person cannot list the target; `search`, where the title shows on no record.

The client builds the query string from its values as `application/x-www-form-urlencoded`, omits a field with none, and sends no name twice. The `cursor` is only in `next`.

### 6.2 Batch

The entry's `batch` takes plain JSON `{"operations": [...]}` with 1 to 100 operations. Each names a plural `resource` (`orders`) and
an `op` (`create`, `update`, `patch`, `delete`, `restore` or `erase`). The first three take a `body`. All except `create` require `id` and
`if_match` (version). A create may supply its `id` (§4). The batch accepts an `Idempotency-Key` (§2.3).

Operations run in order like their individual controls. References to earlier creates work. Forward references give `unknown_reference`.
On protected databases keep rules, flows, versions, tasks and their requests and votes separate from business writes.
Mixed batches fail before execution with 400 `invalid_batch`, even in a dry run.

**All operations succeed or none.** `{"results": [{"op", "status", "record"}]}` gives each operation's own status.
Failure returns one problem with the first failure's status and each failure's `index` in `errors`.

## 7. Errors

A refused request is a problem (RFC 9457) with `status`, `title`, `code`, `detail` and, when it can, `errors`:

```json
{ "status": 400, "title": "Bad Request", "code": "invalid_record", "detail": "2 fields are invalid; see errors",
  "errors": [ { "field": "/title", "code": "too_short", "detail": "field \"title\" must have at least 3 characters" },
              { "field": "/priority", "code": "too_large", "detail": "field \"priority\" must be at most 5" } ] }
```

`code` is stable, and a client branches on it; `detail` is for a person. An item of `errors` has `code` and `detail`, a `field` (a JSON Pointer, RFC 6901) when a field is at fault, and `index` and `status` when it is about one operation of a batch.

**The codes of a field:**

- `required`, `wrong_type` (also a value not of its type's form), `unknown_field`, `too_short`, `too_long`, `not_in_enum`, `too_small`, `too_large`, `too_deep` (a JSON value), `file_unavailable`, `action_refused`;
- `forbidden_character`: a control character other than TAB, LF and CR, or a bidirectional override or isolate;
- `invalid_id`: a create's `id` is not a lower-case UUID version 4;
- `unknown_reference`: a `ref` that names no live record;
- `immutable`: a change to an `Immutable` field; `generated`: a `Generated` field changed;
- approvals: `unknown_operation`, `no_target`, `no_input`, `in_past`, `request_closed`, `one_vote`; a trial: `not_read`, `unknown_fact`.

A taken Unique value is `unique_conflict`.

**The codes of a request:**

- 400: `invalid_query` (an unknown or repeated query parameter, a value no record can have, or a `cursor` that `next` did not give; no `errors`), `invalid_header`, `invalid_body`, `invalid_record`, `invalid_batch`, `invalid_operation`
- 401: `unauthorized` (only with `WithAuth`, [auth.md](auth.md); it carries `WWW-Authenticate`), `insufficient_user_authentication` (a login too weak or old, RFC 9470)
- 403: `forbidden` (refused by a policy, or none in force, [policy.md](policy.md); `approvable: true` where others can approve it), `insufficient_scope` (a scope is missing; [auth.md](auth.md)),
  `invalid_host` (a Host that is not an IP address, `localhost` or a name the deployment lists), `invalid_origin` (a browser write from another origin), `undetermined` (or 422)
- 404: `no_such_path`, `not_found`; 405: `method_not_allowed`; 406: `not_acceptable`; 413: `body_too_large`; 415: `unsupported_media`
- 409: `unique_conflict`, `contention`, `approval_refused`, `last_owner` (`z0.ErrLastOwner`), `action_refused` and `stale` ([outbox.md](outbox.md)),
  `referenced` (a live record still names the one deleted, or, for an `erase`, any record does), `in_use` (a flow run still works on the record to erase)
- 412: `precondition_failed`; 428: `precondition_required`
- 422: `not_shown` and `list_not_shown` (a [trial](policy-reference.md#trying-a-table-evaluate)), `too_many_parameters`, `chain_too_deep`, `key_reused`, `hook_refused`, `database_refused` (a trigger or CHECK refused the write)
- 500: `internal_error`; 503: `outcome_unknown` (the write may have happened; [lifecycle.md](lifecycle.md)), `timeout` (a read or write ran past its limit; `Retry-After`)

A body is I-JSON (RFC 7493): valid UTF-8, no lone surrogate escape, no member name twice in one object. A body that breaks
a rule is `invalid_body` (400), and its `detail` names the rule and, as a JSON Pointer, where; no `errors`.

## 8. Security

The document comes from the server the client asked. A client MUST NOT
follow a link to another origin with credentials. A control absent for lack of rights is not an authorization: the
server checks every request. A client learns that a service needs a token from the `WWW-Authenticate` of a 401.

## 9. Versioning

Members and control names MAY be added. Nothing is removed and no meaning changes within `application/vnd.z0+json`, except what
docs/stability.md marks Experimental (today nothing); a break is a new media type. A new
member MUST NOT be needed to run a control.

## 10. Taken from

Fielding's rules for a hypermedia API (2008); `_links` and relations from HAL and RFC 8288; controls with a method,
a target and fields from Siren and HAL-FORMS; problems from RFC 9457.
