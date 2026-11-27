# z0 Hypermedia

**Status: draft 0.** Media type `application/vnd.z0+json`, not yet registered. Nothing in this file is built; every
section is a proposal for review, and the open questions are at the end.

z0 Hypermedia is the representation in which a z0 API drives its own clients. A client that knows the entry URL and
this document can find every resource, read a record, see which actions that record allows now and what each takes,
and do them. It does not build URLs, and it does not know the rules of a resource out of band.

It follows the hypermedia constraint of REST (Fielding, 2000 and 2008) and borrows from HAL (links), Siren and HAL-FORMS
(actions with fields). It is not any of them and a client of them cannot be assumed to read it; where it differs, §10
says why.

## 1. Principles

1. **One entry URL.** Everything else is reached from it by a link.
2. **The server names the transitions.** A client follows a link or runs a control; it never composes a path.
3. **The representation says what it is.** The media type, a `profile` and a link to the schema tell a client how to
   read it, so no path or resource name has to be known beforehand.
4. **State decides what is offered.** A control that is absent is not allowed now, for the state of the record or for the
   rights of the caller. The document does not say why.
5. **Plain JSON stays.** The same address answers `application/json` as before; this representation is chosen by `Accept`.

## 2. Media type and negotiation

`application/vnd.z0+json`. The suffix `+json` says the body is JSON (RFC 6839). A client asks with
`Accept: application/vnd.z0+json` on a `GET`, and on a write to be answered in it; the server answers with the same
`Content-Type`. Without that `Accept` the answers are those of the plain API. Request bodies are `application/json`
(`application/merge-patch+json` for a patch), as a control says. Errors are `application/problem+json` (RFC 9457).

The parameter `profile` MAY carry the URI of the schema of a resource:
`application/vnd.z0+json; profile="/schemas/order"`.

## 3. Documents

Every document is a JSON object. A member whose name starts with `_` is reserved to z0 Hypermedia; no field of a
resource can start with one, so a field never collides with it.

### 3.1 Entry (`GET /`)

```json
{ "_links": { "self": { "href": "/" },
              "collection": [ { "name": "order", "href": "/orders", "title": "Orders" },
                              { "name": "product", "href": "/products", "title": "Products" } ] } }
```

### 3.2 Resource (a record)

```json
{ "id": "9f1c…", "number": "A-1", "total": 5, "price": { "amount": 1050, "currency": "EUR" },
  "_version": "\"3\"",
  "_links": { "self": { "href": "/orders/9f1c…" },
              "collection": { "href": "/orders" },
              "describedby": { "href": "/schemas/order" } },
  "_controls": {
    "update": { "title": "Replace", "method": "PUT", "href": "/orders/9f1c…", "type": "application/json",
                "headers": { "If-Match": "\"3\"" }, "fields": [ … ] },
    "patch":  { "title": "Change", "method": "PATCH", "href": "/orders/9f1c…", "type": "application/merge-patch+json",
                "headers": { "If-Match": "\"3\"" }, "fields": [ … ] },
    "delete": { "title": "Delete", "method": "DELETE", "href": "/orders/9f1c…", "headers": { "If-Match": "\"3\"" } } } }
```
The fields of the record are members as in the plain JSON, with the system fields. `_version` is the ETag of the answer,
so a client that has only the body still knows it. A deleted record has no `get`; its document holds the control
`restore` and no others.

### 3.3 Collection (`GET /orders`)

```json
{ "_links": { "self": { "href": "/orders?price_gte=5&sort=-created_at" },
              "first": { "href": "…" }, "next": { "href": "…" }, "prev": { "href": "…" } },
  "_items": [ { …a resource document… }, … ],
  "_controls": { "create": { … }, "search": { "method": "GET", "href": "/orders", "fields": [ … ] },
                 "batch":  { … } } }
```
`next`, `prev` and `first` keep the filters and the sort of the request. `_items` holds resource documents, each with
its own `_links.self`. `search` is a `GET` control: its fields are the declared filters and the client builds the query
string from them.

### 3.4 Batch result

`{ "results": [ { "op": "create", "status": 201, "record": { …a resource document… } }, … ] }` as the plain API
answers, with each record in its resource form.

## 4. Links

`_links` maps a relation type to a link object or an array of them. A relation type is a registered one (RFC 8288: `self`,
`collection`, `item`, `first`, `next`, `prev`, `describedby`, `search`) or a URI. A relation keeps the same shape (one
link or an array) for as long as it exists. A link object has `href` (a URI, or a URI Template when `templated` is true),
and MAY have `templated`, `type` (the media type to expect), `title`, `name`, `profile` and `deprecation` (a URL that
says when and why it goes).

## 5. Controls

`_controls` maps the name of an operation (the `Name` of the operations table: `update`, `patch`, `delete`, `restore`,
`create`, `search`, `batch`) to a control. A control tells a client how to perform one transition:

| Member | Meaning |
|---|---|
| `title` | what to show a person |
| `method` | the HTTP method |
| `href` | where to send it |
| `type` | the media type of the body to send; absent when there is no body |
| `headers` | headers to send with the values the server knows (`If-Match` with the version of the record) |
| `accepts` | names of headers the client MAY add (`Idempotency-Key`) |
| `fields` | what the body or the query holds, §6 |

A control is offered when the operation can be done: the operations table says which state of a record each needs (`update`,
`patch`, `delete` a live one, `restore` a deleted one), and a caller without the right to it does not see it.
To perform one a client sends the method to the `href` with the headers, `accepts` ones if it wants them, and a body of
the shape `fields` describes (a flat object of values, nested where a field has `fields`); for a `GET` control the values
are the query string. The answer is a document of this type, or a problem.

## 6. Fields

A field is an object:

| Member | Meaning |
|---|---|
| `name` | the member of the body |
| `type` | the z0 type: `string`, `int`, `bool`, `time`, `email`, `phone`, `url`, `domain`, `money`, `currency` |
| `input` | a hint for a widget, the HTML input types (`text`, `number`, `checkbox`, `email`, `tel`, `url`, `select`, `datetime-local`, …); absent means `text` |
| `title` | the label |
| `required` | true when the body must hold it (false in every field of a `patch` control) |
| `readOnly` | true when it is shown and not sent |
| `value` | the current value, **typed** (a number is a number), for a control on a record |
| `pattern` | a regular expression, as the HTML `pattern` attribute |
| `minLength`, `maxLength`, `min`, `max` | limits, where the declaration has them |
| `options` | the allowed values: an array of `value` or of `{ "value", "title" }`, or `{ "href" }` for a list to fetch |
| `fields` | the parts of a value that has parts; `money` has `amount` (`int`, in the minor units of the currency) and `currency` |
| `description` | longer help |

System fields are not offered. `type` is the semantic type, so a client can render and check it, and `input` is only how
to draw it.

## 7. Writing safely

`If-Match` comes in `headers` of a control with the version at the time of the document, so a write made on a stale
record is refused with 412 and the client reads again. `Idempotency-Key` is named in `accepts`: a client that wants a
write to be made once however often it is sent adds a key of its own.

## 8. Errors

A refused request is an `application/problem+json` (RFC 9457). A problem MAY carry `errors`, a list of
`{ "field" | "index", "status", "detail" }` naming each field or each operation of a batch at fault; a field is named as a
client would send it (`price.currency`).

## 9. Versioning and extension

New members, new relation types and new field members MAY be added; a client MUST ignore what it does not know. Nothing
is removed or changed in meaning within `application/vnd.z0+json`; a breaking change is a new media type
(`application/vnd.z0.v2+json`).

## 10. What it takes from, and where it differs

| Source | Taken | Differs |
|---|---|---|
| Fielding (REST) | the rules: one entry, server-named transitions, self-descriptive messages | |
| HAL | `_links`, relation types, URI Templates in links, a self link | no `_embedded`: a collection holds `_items` that are whole documents |
| Siren | actions with fields and a method | named `controls`; a control has `headers` and `accepts` |
| HAL-FORMS | templates with method, target, content type, properties; field attributes | a control is not `default`-keyed, many are offered; a value is typed and may have parts; `headers`; state and rights decide what is offered |
| RFC 8288 | relation types | |
| RFC 9457 | problems | `errors` |

## 11. Open questions

1. **Names.** `_controls`, `_items`, `fields`, `title` are proposals; HAL-FORMS says `_templates`, `properties`, `prompt`.
2. **The entry for several resources.** An array of `collection` links with a `name`, or one relation type per resource
   (a URI such as `https://…/rels/order`)? The second is what RFC 8288 asks for an extension; it needs a domain z0 owns.
3. **`_version`.** Kept in the body and in `headers`, so a client with only one of them works. Is that one too many?
4. **Time.** A `time` field is `input: text` with a `pattern` that asks for the zone until there is a zone of the tenant;
   then `datetime-local` with a `zone` member.
5. **Options by link.** `{ "href" }` returns what, in which shape?
6. **The schema link.** `describedby` points to a JSON Schema per resource and per operation, which z0 does not serve yet.
7. **Rights.** A control is absent for a caller without the right. A client cannot tell that from a state; is a reason
   wanted for people (a `disabled` control with a `reason`)?
