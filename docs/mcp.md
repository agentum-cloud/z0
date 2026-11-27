# z0 MCP server

**Status: draft 0, not built.** A program that lets an AI agent use a z0 service through the Model Context Protocol
(MCP). It reads z0 Hypermedia ([hypermedia.md](hypermedia.md)) and knows no resource: what an agent can do is what the
service's documents offer now.

## 1. Where it is

`cmd/z0-mcp`, a program of this repository with a module of its own (`github.com/agentum-cloud/z0/cmd/z0-mcp`), so the
library's `go.mod` gets no new dependency. It uses the official Go SDK, `github.com/modelcontextprotocol/go-sdk` (v1.8.0
on 2026-11-27). It does not import z0: it is a client of the media type, over HTTP, as any other client is.

It runs on stdio, started by the agent's host. Setting: `Z0_URL`, the entry URL of the service (for example
`http://localhost:8080/` or `https://shop.example/api/`), and `Z0_TIMEOUT` (seconds, default 20).

## 2. Two tools

The server's `instructions` say: "Start with `open` and no arguments; it shows what the service has. Do what the
documents offer, with `run`."

### `open`

| Input | |
|---|---|
| `href` | an `href` a document gave; default: the entry |
| `query` | optional, text values by name: the query string of a `search` control or the parameters of a collection |

Reads the address and returns the document: `status`, `etag`, `url` and the document, as compact JSON. It asks for
`application/vnd.z0+json`. A collection is cut to 25 items, with `truncated: true`; the agent narrows with `query`
(`limit`, a filter) or follows `next`. Read-only.

### `run`

| Input | |
|---|---|
| `href` | the document that holds the control (what `open` returned with `url`) |
| `control` | the name of the control: `create`, `update`, `patch`, `delete`, `restore`, `search`, or one a later version adds |
| `input` | the values: a body for `create`, `update` and `patch`; the query for `search`; none otherwise |
| `version` | the entity-tag the agent saw in `open` (`1.z0`), for a control that has `If-Match` |
| `idempotency_key` | optional, for a `create` or a `patch` or any control whose method is POST or PATCH |

It opens `href` again, finds the control, and sends it as hypermedia.md §2 says: the method to the `href`, the `type`,
and **every header the control gives**, except that `If-Match` is the agent's `version` and never the one it has just
read, which would defeat the check. It refuses, without sending, when the control is not in the document now ("not
offered now"), when the control has `If-Match` and no `version` was given, and when `href` is not of the service.
Answers are the document, or a problem with `isError`. Marked destructive: it changes data.

## 3. How an agent recovers

The answer of a refusal carries the problem's `code`, and the tool text says what to do:

| `code` | Do |
|---|---|
| `precondition_failed` (412) | the record changed: `open` it again, look at what changed, `run` again with the new `version` |
| `contention` (409) | the same request, with the same `idempotency_key` |
| `key_reused` (422) | a new `idempotency_key` |
| `unique_conflict` (409) | change the value of the `field` the error names |
| `invalid_record` (400) | `errors` lists every field at fault, with `field`, `code`, `detail` |
| `not_acceptable`, `no_such_path` | an `href` was not taken from a document |

## 4. Size

A record with its controls is about 1,500 tokens; a page of 25 without `fields` in the items, about 12,000. The cap and
`truncated` keep a page from filling the agent's context; a result is cut at 60,000 characters with a note.

## 5. Safety

Only the origin of `Z0_URL` is reached; an `href` that resolves elsewhere is refused. The program holds no credentials
(the service has none yet). It never builds a path: every address comes from a document or from the entry.

## 6. What it leaves out

`describe` and `explain` (the documents say what is there and what is allowed), the batch (plain JSON only), a tool for
each resource or operation, and resources and prompts of MCP. `explain` returns when there are rights to explain.

## 7. Tests

An agent's session is run in the tests over the SDK's in-memory transport against a z0 handler in the same process:
the full cycle (entry, create, search, patch, a stale patch, delete, restore) through `open` and `run` alone; each
refusal of §2; the cut of a page; the origin check. A mutation of each rule must fail one.
