# Authentication: `WithAuth`

Protect writes to credentials, sessions, verified addresses and membership lists as carefully as sign-in.
A writer can set `email_verified_at` or act as an owner. Environment and program changes can replace `Z0_OWNER`.
A `Do` as a principal records the code that supplied it in the trail. Only a verifier can attest a login.

z0 is an OAuth 2.0 resource server (RFC 6750, 9728, 8707). It checks a bearer token on every request and has no login, no user store and
no token issuing: an authorization server (an IdP) issues the tokens, and your `Verifier` says who holds one.

```go
z0.Run(schema.All, z0.WithAuth("https://api.example.com", verify, "https://idp.example.com"))
```

`resource` is the public address of the service in canonical form, as an IdP writes it in an audience: lower-case `https://host` (http only on `localhost`,
`127.0.0.1` or `::1`), no `:443`, no trailing slash. `issuers` are the authorization servers that issue the tokens (at least one, in the same form). `New` and `Run` (exit 2) refuse anything else, a nil verifier included.

## The pipeline

It runs inside the `Host` and `Origin` check and the 30 second deadline, before every `WithMiddleware` function of the API (which sees the
`Principal`; one that calls `WithActor` again replaces the actor, and the token goes with it, which is its own choice).

- Public, with no verifier call and no `Authorization` header passed on (a token sent there is ignored): the paths `/healthz`,
  `/_explorer` (the page only: what it fetches, `/openapi.json` and the API, needs the token) and the metadata documents
  `/.well-known/oauth-protected-resource` and `.../mcp`, followed by the path of `resource` when it has one (RFC 9728 §3.1: for
  `https://h.example/api` they are `/.well-known/oauth-protected-resource/api` and `.../api/mcp`, which is what the 401 advertises). They are compared
  to the path exactly: `//healthz`, `/healthz/` or `/HEALTHZ` are not public. The proxy that strips `/api` must also pass those host-root URLs to z0, unchanged.
- The token is read from one `Authorization: Bearer <token>` header only, never from the URL or a cookie. No header (but see "Anonymous reads"), or another scheme:
  401 with `WWW-Authenticate: Bearer resource_metadata="..."`. Not one well-formed token (two headers, a space or comma inside, over 8192
  bytes): 400. The verifier refuses (`ErrInvalidToken`, wrapped or not) or the audience is wrong: 401 `invalid_token`. The verifier fails, or
  is not done at the deadline: 503, never anonymous. It panics, or accepts a token with an empty actor: 500, the log has `[token]` for the token.
- The audience is `resource` for every path and `resource/mcp` for `/mcp` exactly: a token for one is refused on the other.
- Then the handler sees `WithActor(principal.Actor)`, the `Principal` in the context and no `Authorization` header. The tools of `/mcp` reach the API
  in process and carry both.

The `mcp` command (stdio) reads `Z0_TOKEN` once at start and verifies it for `resource/mcp`; a missing or refused token, or a set `Z0_ACTOR`, is exit 2.
Without `WithAuth`, `Z0_TOKEN` is not read. The actor of `mcp` is at most an agent ("Who is calling").

`z0.WithResourceScopes("orders:read", "orders:pay")` says which scopes a client needs for this resource: every 401
challenge then carries `scope="orders:read orders:pay"` and both metadata documents list them in `scopes_supported`, so an MCP
client knows what to ask for. They are the names of your authorization server, which z0 cannot know; without the option neither
says anything about scopes. `offline_access` and `openid` are refused at start (neither is a requirement of a resource), as are a
scope named twice and more than 32 scopes.

## Three deployments

1. Stdio or development: `Z0_TOKEN` of the agent's host, or no `WithAuth` at all.
2. A small team: static tokens, as `ExampleWithAuth` does (compare with `crypto/subtle.ConstantTimeCompare`).
3. An organisation: the verifier checks the JWT of its IdP: `contrib/identity/oidc` (next section).

## With an OpenID Connect provider

`contrib/identity/oidc` (`github.com/agentum-cloud/z0/contrib/identity/oidc`, on the standard library) is the `Verifier` for the JWT access tokens of
Keycloak, Auth0, Entra, ZITADEL or any provider with a discovery document:

```go
issuer := "https://idp.example.com/realms/acme" // what the tokens hold in iss, to the last character
verify, err := oidc.New(ctx, issuer, oidc.WithKindClaim("principal_kind")) // the claim in which your provider writes person, agent or service
if err != nil { log.Fatal(err) }
z0.Run(schema.All, z0.WithAuth("https://api.example.com", verify, issuer))
```

**Name the kind.** Give each client a fixed claim at the provider: `person` for the application people sign in with, `agent` for an AI's. Without it every caller is `unknown`, a row about persons does not
do what it says, and an AI passes for its owner, on `/mcp` too: it puts a rule in force with nobody's yes ([policy-reference.md](policy-reference.md#a-person-confirms-what-an-ai-puts-in-force)).

**What it checks**: the signature (RS256, ES256 and EdDSA; never `none` or HS256) against the key set of the provider, `iss` exactly, `exp` and `nbf` (30 s of skew) and a `sub`, which becomes the actor (text without control characters or only white space).

**What it refuses**: the tokens of other kinds that it can tell.

- A `typ` of `logout+jwt`, `secevent+jwt`, `refresh+jwt`, `dpop+jwt` or `id_token+jwt` in the header.
- A token with a `nonce`, `at_hash` or `c_hash` and no scope, which is an ID token. A provider that issues `at+jwt` (RFC 9068) can have it required with `WithRequireTokenType`.
- An opaque access token: it needs introspection, which is not done.

**What it carries**: `aud` as `Principal.Audience`, and z0 checks it; `scope` or `scp` become `Scopes`; `Claims` holds every claim, so a hook reads `groups` or `org_id` with `PrincipalFrom`.

A bad token is `ErrInvalidToken` (401); a key set that does not answer, or holds no key to verify with, is not (503). The key set is asked for again at most once per 10 s.

The options, the claim names of each provider and two issuers at once: `contrib/identity/oidc/README.md`.
`examples/oidc-keycloak` runs it against a real Keycloak (docker compose and a realm with scopes, audiences and a tenant claim) and checks every path of this document with `e2e.sh`.

## Users, passwords and API keys

`contrib/identity` is the other `Verifier`: an application that has no identity provider gets sign-up, login, refresh, API keys (for a script, and for an AI agent on `/mcp`) and a forgotten
password from it, with opaque tokens it issues itself. [identity.md](identity.md) is its document and `examples/identity` runs it end to end.

## Who is calling: the kind

Every `Principal` has a `Kind`, and a row reads it as `$request.kind` (and `$actor.via`, the agents behind the write). There are four:

- `z0.KindPerson`: a person who signed in with their own login.
- `z0.KindAgent`: an AI that acts for a person, with a key that person made.
- `z0.KindService`: a machine: a script, a job, or a handler of z0 that acts later for someone.
  A handler's own write (its `api`, or `z0.Do` with `z0.AsHandler`) is no service: it has no actor and the kind `unknown`, and a row tells it by `$request.handler` ([policy-reference.md](policy-reference.md#a-modules-rows)). For example:

  ```json
  {"key": "invoice-mailer", "when": {"all": [
    {"field": "$request.handler", "eq": "send_invoice"}, {"field": "$request.action", "eq": "patch"}]},
   "then": {"effect": "allow"}}
  ```

- `z0.KindUnknown`, the zero value (`""`): z0 cannot tell. **Unknown is never a person, and it never approves in z0's own checks.** Unknown are:
  - a `Verifier` that sets no kind;
  - a request with no sign-in at all: no `WithAuth`, a visitor, the `mcp` command over stdio with neither `Z0_ACTOR` nor `WithAuth`;
  - a key made before the kind existed.

No request is z0 itself: there is no `system` kind, and a row that names one (`$request.kind` `eq` `"system"`) is refused when its table is saved.

[who-is-who.md](who-is-who.md) puts the actor, the kind, a key and the chain of an agent and a person in one page.

**Who sets it.** The issuer of the token, never the caller.

- **The identity module** makes a login a person and gives a key the kind its minter chose (`agent` or `service`, never `person`; [identity.md](identity.md)).
- **`contrib/identity/oidc`** reads it from a claim the app names, `WithKindClaim`. The claim's value must be exactly `person`, `agent` or `service`; anything else (`system` too) is unknown.
  It is read by `z0.ParseKind`, the one reading of a kind from text, which the identity module uses for a stored key as well. An app whose provider says it in other words maps it with `WithClaims` first.
- **A verifier of your own** sets `Principal.Kind`.

**z0 only lowers a kind, never raises one.** A value other than `person`, `agent` or `service` (`system` too) is unknown: z0 reads it as `""` wherever a principal enters, so a Verifier that returns `"Person"` or `"admin"` gets an unknown kind.

- **On `/mcp`** every token is lowered to at most an agent. An AI client (claude.ai, ChatGPT) that calls `/mcp` with the user's own login is an agent there; the same token sent to the API is the user's kind, a person.
- **The actor of `z0 mcp` over stdio** (`Z0_TOKEN`) is at most an agent, even when the token is a person's: a person who approves uses HTTP with a token.
  Without `WithAuth` the actor is `Z0_ACTOR`, and an agent.
- **The request that a handler of `WithPlugin` sends through its `api`** runs as the authority of `WithAuthority(ctx, a)` with no narrowing. `z0.As(p)` is `p` with its own kind.
  A flow run is a service principal already: a flow that acts later is not the person who started it. With none it is the handler's own write, with no actor and the kind unknown.
  `WithAuthority` is read only by the handler's `api`; the public `ServeHTTP` ignores it.

**What the kind is not.** z0 knows the kind the token declares. It cannot know whether a person, or an AI that holds that person's token, pressed the button. **So the kind alone does not stop an AI from acting for its user.** Two guards do:

- the high-impact mark: `HighImpact()`, `high_impact: true` on a control, and the MCP instructions that tell an agent to ask the person first ([schema.md](schema.md) "The catalogue");
- the confirmation of the AI host, which asks the user before it calls a tool.

What the kind does is the opposite and certain case. A key that a person made for an agent or a service is never a person, so a row can keep an agent or a service from a step that only a person's own login should take.

A row that needs a person says so itself:

```json
{"key": "persons-create", "when": {"all": [{"field": "$request.action", "eq": "create"}, {"field": "$request.kind", "ne": "person"}]}, "then": {"effect": "deny"}}
```

`ne "person"` is the form to write: it refuses unknown too, as `in ["agent", "service"]` would not.

## Routes a script of another origin may call

`CrossOrigin: true` on a public `z0.Route` (for its method and exact path, by the rules of a public route) leaves a browser request of another origin to its handler. The `Host` check stays, and a cross-origin write is not refused with 403 `invalid_origin`.

**A route marked so must never take a cookie, or anything else a browser sends by itself, as the proof of who asks.**

z0 answers its preflight itself (`OPTIONS` with `Access-Control-Request-Method`), before the token, the `WithMiddleware` functions and the handler, none of which sees it. The answer is 204, with:

- `Access-Control-Allow-Origin: *`, and never credentials;
- the method asked;
- the request headers z0 reads, never what the preflight asks for: `Authorization`, `Content-Type`, `If-Match`, `Idempotency-Key`, `MCP-Protocol-Version` and the others of [stability.md](stability.md).

The handler of the request sends the CORS headers of its answer.

## Pages: a session cookie under one prefix

`Plugin{Pages: pages, PagesPrefix: "/app", Session: z0.Session{Cookie: "__Host-sid", Verify: verify, Login: "/login"}}` serves the pages of a user interface at `/app` as the people of `WithAuth`.

It adds one way to carry an identity, and only under the prefix. A request with no `Authorization` header is read by its session cookie, which `Verify` turns into a `Principal` through the admission of a bearer (the audience, the kind lowered to a person at most).

- **`Verify` must accept only a token made for a browser session**, never an access token or an API key.
- **The API, `/mcp` and every path outside the prefix** take a bearer token only and never read the cookie; the handler there sees none.
  The one exception is a public `Route`, which no credential reaches and which gets the request as the browser sent it: a login and a logout need the cookie.
- The preflight of a `CrossOrigin` route reaches the `WithMiddleware` functions without the session cookie too.

- The cookie is read only for a request from the same origin (`Sec-Fetch-Site` is `same-origin` or `none`) or a top-level navigating `GET` or
  `HEAD` (`Sec-Fetch-Mode: navigate` and exactly one `Sec-Fetch-Dest: document`: a request for an `iframe`, `frame`, `embed` or `object` is
  `navigate` too, and carries no session); `Z0_TRUSTED_ORIGINS` does not widen it. Two cookies of the name, or a value that is no token, are no
  credential. A browser that sends no `Sec-Fetch-*` (an old one, or a page not served over a secure origin) never gets the session, so it cannot use the pages.
- That check stops only the first framed request: once a frame shows a page, the clicks inside it are requests of the same origin. So z0 adds to
  every answer under the prefix `Content-Security-Policy: frame-ancestors 'none'` as one more header (the page's own policy stays beside it,
  the browser applies both) and `X-Frame-Options: DENY`. A page cannot loosen it (a policy the page sets itself only narrows further), and a page of another path that takes the session
  (a login, a consent page) sends the same two headers itself.
- An `Authorization` header of any scheme under the prefix is the API's: a 401 or a 400, never a fall back to the cookie.
- There is no visitor under the prefix, with `WithAnonymous` too: no credential is `303` to `Login?return=<path>` for a navigating `GET` or
  `HEAD`, else 401. Under a prefix (`WithBasePath`, or `http.StripPrefix` around the app) both the login and the path are given under it, for a sign-in of your own; that of `contrib/identity` needs a host of its own ([identity.md](identity.md)). A path that is not clean (`/app/../orders`) is 404.
- `pages(api)` is called once; `api` serves a request made in this process, as the page's principal, never as a
  handler. It refuses `/mcp`, and every call that is not a read when the page was reached by `GET` or `HEAD`, so a link from another site
  never makes a page write. The page runs inside the `WithMiddleware` chain, and every answer under the prefix is `Cache-Control: no-store` with
  `Vary: Cookie, Authorization`.
- `New` and `Run` refuse (exit 2) a prefix that is equal to, under or over a resource, a name of z0 or the path of a `Route`,
  a cookie that does not start with `__Host-`, and a `Login` that is not a public `Route`'s path.

## Public routes of a module

A `z0.Route{Method: "POST", Path: "/auth/login", ID: "login", Public: true, Handler: h}` of `Plugin.Routes` serves `h` at that exact path and method with no token: a module's login and token endpoints are called before the client has one.
The paths are exact: `/auth/token/`, `//auth/token`, a prefix and another case are paths like any other, so 401 with `WithAuth`, 404 without.

**`h` gets no actor and no principal**, as `/healthz` does, and checks what it needs itself.

- **Where it runs.** Inside the Host and Origin check (a foreign Host is 403, so is a cross-site browser write) and the 30 second deadline, outside `WithAuth`, and inside every `WithMiddleware` (the first given is the outermost, as for the other paths).
  So a rate limiter, an access log or a request id covers the login too.
- **A middleware** sees the request with no `Authorization` header and no actor from z0, so one that needs a `Principal` must let a public path through (below).
  One that adds an `Authorization` header or sets an actor with `WithActor` is not heard: z0 removes both before `h`.
- **The one exception: `Authorization: true`** on a public route gives its handler, and only it, the `Authorization` header as the client sent it.
  It is for a route that checks credentials of its own (an OAuth token endpoint with `client_secret_basic`). z0 makes no principal and no actor from it, and the API still takes `Bearer` only. `Authorization` on a route that is not public is refused.
- **A browser can send Basic credentials by itself**, so `h` never takes them as the proof of which person asks.

A middleware that answers early (a 429, a 503) is honoured: `h` is not reached. The same function serves the API and the public routes, so a constructor runs once. Without `WithAuth` it is a mounted route.

**z0 puts no limit on the size of the body of a public request**, so the handler should wrap it in `http.MaxBytesReader`: only the 30 second deadline bounds the read.
A route that needs the token goes in a `WithMiddleware`, which sees `PrincipalFrom`.

`New` and `Run` (exit 2) refuse a nil handler, a path given twice, and a path that:

- has no leading `/`, or is `/`;
- begins with a resource's plural or a name of z0: `openapi.json`, `catalogue.json`, `mcp`, `batch`, `healthz`, `_explorer`;
- is `/.well-known` itself, or a path z0 serves under it for RFC 9728: `/.well-known/oauth-protected-resource` and anything after it.
  Another exact path there, such as `/.well-known/jwks.json` or `/.well-known/oauth-authorization-server`, is allowed.

A middleware that requires a principal lets the public paths through, as it lets `/healthz` through:

```go
if _, ok := z0.PrincipalFrom(r.Context()); !ok && !slices.Contains([]string{"/healthz", "/_explorer", "/auth/login", "/auth/token"}, r.URL.Path) { /* refuse */ }
```

Each `Route` puts its own entry in `/openapi.json` (its `ID` as operationId, `Summary`, `Body`, `Answer`, `Status`), and a public one states `security: []`. So a client generated from the document and an AI agent see it.
The entry document and `/mcp` do not change: agents follow the links of the resources, and a login belongs to the client.

## Anonymous reads: the visitor

A public blog or catalog has readers with no token. `z0.WithAnonymous()` lets a request **with no `Authorization` header** read what a
resource's table has made public, and nothing else. A request gets there only when both keys say yes:

1. The app's key: `z0.WithAnonymous()`. It needs `WithAuth`.
2. The resource's key: an allow row of its table with `"anonymous": true`, whose condition says which records a visitor reads
   (a resource with no table is closed to a visitor, as to everyone, and so is one with no marked allow row).

`New` and `Run` (exit 2) refuse `WithAnonymous` without `WithAuth`, and a schema that declares `Public()` ([policy-reference.md](policy-reference.md#the-table)).

The visitor is a marker a row can see: `$request.anonymous` is true, `$actor.present` is false and there is no `Principal`. The empty actor alone
cannot tell a visitor from an app that has no middleware, so a row reads `$request.anonymous`. The table decides which records a visitor sees, as for any
actor ([policy-reference.md](policy-reference.md) "The visitor"). The gate comes **before** the table: an allow row written for everyone, not marked `"anonymous": true`
(a row that only reads `$request.anonymous` is not marked), does not open a resource to a visitor.

What a visitor gets, by status:

| The request | The answer |
|---|---|
| a get or a list of a resource whose table has an allow row marked `"anonymous": true` that allows it, in what the row allows | 200 |
| a get of a record outside what the row allows | 404, the answer of an absent id: no oracle |
| a write, `/batch`, `/mcp`, `/openapi.json`, a resource no such row allows, a method but GET and HEAD, a path that no resource has | 401 with `WWW-Authenticate: Bearer resource_metadata="..."` |
| a table that denies, or fails | 401 with the challenge, never 403: the visitor is asked for a token and is told nothing of the table |
| `include_deleted` | 400 `invalid_query` |
| an `Idempotency-Key` header | 400 `invalid_header` |
| `include_deleted` | 400 `invalid_query` |
| an `Idempotency-Key` header | 400 `invalid_header` |

The rest of the closed list follows from the table and the schema, not from a flag: a `Secret()` field is never in an answer and cannot be
filtered, sorted or searched, and a hit and a miss answer alike; a record carries only the controls its table allows, and a visitor's rows
allow reads only, so a hypermedia document has no write control for it; `/healthz`, the explorer page and the metadata documents stay open as
before, with no verifier call. A visitor who wants more signs in. A sign-up that creates an account is a write: it is a route of your module
([Public routes of a module](#public-routes-of-a-module)), not a visitor's.

**A request with an `Authorization` header is never a visitor.** The visitor is decided by the absence of the header and by nothing else. An
empty `Authorization:`, `Basic ...` or any other scheme is 401, two headers are 400, a token the verifier refuses is 401 and a verifier that
cannot judge is 503. None falls back to the visitor.

**The cache.** The answer to one reader must never be served to another.

- Every answer of a path that takes a token carries `Vary: Authorization`.
- The answer to a request with an `Authorization` header is `Cache-Control: private, no-cache`, set after every `WithMiddleware` function, so a
  middleware that says `public, max-age=300` for a list of posts cannot make a shared cache keep a subscriber's private posts for a visitor
  (`no-store` stays as it is). Every error answer is `no-store`.
- The answer to a visitor keeps the `Cache-Control` that z0 gave it: `private, no-cache`. z0 never says `public`; a middleware of yours may, for
  the answers to visitors, when you want a shared cache to keep the public posts.
- The `ETag` is the version of the record whatever the actor, and z0 answers no 304: `If-None-Match` is ignored. A future 304 needs an `ETag`
  that differs per `Authorization` value.
- A CDN or proxy that caches everything regardless of `Cache-Control` and `Vary` is outside this guarantee.

`examples/policy/blog_test.go` runs a blog end to end.

## Scopes: a hook asks, the client steps up

**A scope admits an operation only by its exact name** `<plural>:<op>` (`orders:pay`; the names are listed in [policy-reference.md](policy-reference.md) "Scopes"). No scope implies another: a token that pays and reads holds both, and a create answers 201 with its record but reading it again needs `orders:read`.

**When z0 checks them.** z0 carries `Principal.Scopes` and, unless the verifier sets `Principal.CheckScopes` on a token (see [policy-reference.md](policy-reference.md) "Scopes"), checks nothing: a row reads them (`$request.scopes`) and a hook with `PrincipalFrom`.

- The identity module sets it on every token it issues but a person's own login ([identity.md](identity.md) "Scopes").
- `contrib/identity/oidc` sets it on every token of an outside IdP but one issued to the app's login client (`oidc.WithLoginClient`, [its README](../contrib/identity/oidc/README.md)).
- The check grants nothing; it only refuses. It is made once, for the request of the client.
  A write an action makes inside (a hook's `Writer`, a flow step, a cascade) is judged by the rows alone, under the scope of the action the client asked.

A hook that finds the token short of a scope returns `z0.InsufficientScope(scopes...)` as its error:

```go
func (Ledger) Hook() z0.Hook {
	return func(ctx context.Context, _ z0.Request, _ map[string]any) error {
		if p, ok := z0.PrincipalFrom(ctx); ok && !slices.Contains(p.Scopes, "ledgers:write") {
			return z0.InsufficientScope("ledgers:write")
		}
		return nil
	}
}
```

(`Ledger` is tested as it stands: `scopes_test.go`.) Such a Hook is for clients and keys: a person's own login of `contrib/identity` holds no scope name, so it is refused here and no refresh changes that. A hook runs on a write only: a read needs a row on `$request.scopes`, or the check of z0.

**A request with no principal** (the `mcp` command on stdio has none) asks nothing of this hook, so the table must refuse it, never allow it because no scope was found to check.

It refuses like any refusal: nothing is written and nothing changes. Only the shape of the 403 differs, for a record the actor can get and a create, so that an MCP client can ask the authorization server for the scope and try again:

- the code `insufficient_scope`, and a `scope` member (the scopes, separated by spaces);
- with `WithAuth`, `Cache-Control: no-store` and `WWW-Authenticate: Bearer error="insufficient_scope", scope="ledgers:write", resource_metadata="<the metadata document of the path>"`. Without it the body only: there is no token to step up.

**Name every scope the operation needs**: one challenge carries them all, with the built-in scopes the token lacks ([policy-reference.md](policy-reference.md) "Scopes").

- A write to a record the rows hide from the actor answers the 404 of an absent id, whatever the hook answered: the reason is shown
  only after that. Whether the actor can get the record is the rows' to say: the read a write makes to find its record is covered
  by the scope of the write, so a token that lacks the scope of an update, a patch, a delete or a restore is told which one when
  the rows let it get the record, whether or not it holds the read scope.
- `/batch`: an item refused for scopes rolls everything back, and the answer is that item's 403 with its problem and its header.
  An idempotent replay asks the get table: a replay refused for scopes is the same 403. An answer that shows no record is
  replayed without asking the table ([policy-reference.md](policy-reference.md#what-a-policy-does-not-do)): the plain-JSON 204 of a delete still asks the token's scope for
  the delete (403 `insufficient_scope`), a delete inside a batch asks nothing.
- `/mcp`: the tool call answers HTTP 403 with the challenge of `/mcp`, and a JSON-RPC error that holds the problem (`code`,
  `scope`) ([mcp.md](mcp.md)).
- The header never appears on a hook's 422, a 400 or a refused reference.
- `InsufficientScope()` with no scope, with `offline_access` or `openid` (never in a challenge), or with one that is empty or holds a space, a quote, a backslash, a control character or a
  non-ASCII byte, or with more than 32 scopes (as is a challenge of more than 32 once the built-in ones are added; a scope named twice counts once, the first stays), is not a scope refusal: it refuses as any other refusal does (403 `forbidden`, logged). The hook may wrap
  the error with `%w`. It is logged at error level; the client sees only the scopes, which are the hook author's constants.

A resource with no table is closed, so a signed-in user never reaches an open resource ([policy.md](policy.md) "Closed by default"). Without `WithAuth`, `serve` asks the tables whether a request with no user gets in (next section).

## A table that lets a request with no user in

Before `serve` binds a port it asks the table of every resource, once, in one read-only transaction, whether a request with no user (`Request{Actor: ""}`, not a visitor) may do anything: each operation and each action. The app is open when some table says yes, and the start decides:

- open and the address is not loopback (`localhost`, `127.0.0.0/8`, `::1`; no name is looked up): exit 2 and nothing is bound;
- open on loopback: one warning;
- closed: nothing is said, on any address.

**Not asked.** An app under `WithAuth`: the verifier must name an actor (an empty one is a 500) and a request with no token is a 401, so no request with no user reaches a table. `New` and the stdio `mcp` command do not ask either.

**What counts as closed.** The probe asks with no record, so a row on a field of the record is the scope it makes. Only a refusal is closed: no table in force, a deny, a table that fails.

- An allow row counts as open even when its condition on the record narrows to nothing at run time.
- A row on `$actor.id` or `$actor.present` is judged with no actor, so a table whose allow rows all read the actor is closed.
- An error of the database is not a table, and neither is a panic of the judge: the start exits 1 with it.
- **The check is made at the start only.** A table activated later, or a row on `$request.at` that opens at a later time, is not asked again.

**What it costs.** 0.38 ms on PostgreSQL for 200 resources whose tables read nothing. A table that reads costs one query for each distinct read, not for each call (the probe remembers what it read), so it adds nothing you can feel to a start.

```
z0: invoices let a request with no user in (rule of invoice: get, list, create), and z0 would listen on 0.0.0.0:8080.
  fix: add a login (WithAuth, docs/auth.md; contrib/identity) and make a table refuse a request with no user (docs/policy.md)
  for a trial only: Z0_ALLOW_NO_SIGN_IN=1
```

On loopback the same finding is a warning:

```
z0: warning: invoices let a request with no user in (rule of invoice: get, list, create); fine on this machine, refused outside it
```

`Z0_ALLOW_NO_SIGN_IN=1` (exactly `1`; any other value is exit 2) lets an open app listen outside loopback, as a container trial does, and warns at every start. It is an environment variable because it is a deployment's decision, not the code's:

```
z0: warning: Z0_ALLOW_NO_SIGN_IN=1: invoices are open to anyone who reaches 0.0.0.0:8080
```

## What the API tells a client

Only with `WithAuth`; a service without it says nothing of this and its documents are what they were.

- `/openapi.json` (which needs the token itself) declares:
  - `components.securitySchemes.bearer` (`type: http`, `scheme: bearer`), and one top-level `security` that covers every operation. There is no `openIdConnect` or `oauth2` scheme: z0 does not know the IdP. The 401 challenge names the metadata document, and that names the issuers;
  - the response `401` of each operation: a shared `components.responses.Unauthorized`, a problem with the `WWW-Authenticate` header;
  - `unauthorized` in the code enum. `forbidden`, `insufficient_scope` and the `scope` member of the problem, and the 403 of each write, are listed with any policy or any hook, WithAuth or not; the `WWW-Authenticate` header of each 403 only with WithAuth;
  - the 400 `invalid_header` and the 503 as the `default` answer.
- The 401 carries `WWW-Authenticate: Bearer resource_metadata="<address of the RFC 9728 document>"`; the document lists `resource` and `issuers`.
- The explorer page stays public; the server adds `<meta name="z0-auth" content="bearer">` to it, which shows a token field (a password input).
  The token is kept in a variable of the page, never in the URL, a cookie or a storage, so a reload forgets it; the page sends it as
  `Authorization: Bearer` on every request, to its own origin only; a 401 shows the problem as text and focuses the field; "Sign out" drops the token.
