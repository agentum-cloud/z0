# Authentication: `WithAuth`

z0 is an OAuth 2.0 resource server (RFC 6750, 9728, 8707). It checks a bearer token on every request and has no login, no user store and
no token issuing: an authorization server (an IdP) issues the tokens, and your `Verifier` says who holds one.

```go
z0.Run(schema.All, z0.WithAuth("https://api.example.com", verify, "https://idp.example.com"))
```

`resource` is the public address of the service in canonical form, as an IdP writes it in an audience: lower-case `https://host` (http only on `localhost`,
`127.0.0.1` or `::1`), no `:443`, no trailing slash. `issuers` are the authorization servers that issue the tokens (at least one, in the same form). `New` and `Run` (exit 2) refuse anything else, a nil verifier included.

## The pipeline

It runs inside the `Host` and `Origin` check and the 30 second deadline, before every `WithMiddleware` function of the API (which sees the
`Principal`; one that calls `WithActor` again replaces the actor, which is its own choice).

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

`z0.WithResourceScopes("orders:read", "orders:pay")` (Experimental) says which scopes a client needs for this resource: every 401
challenge then carries `scope="orders:read orders:pay"` and both metadata documents list them in `scopes_supported`, so an MCP
client knows what to ask for. They are the names of your authorization server, which z0 cannot know; without the option neither
says anything about scopes. `offline_access` and `openid` are refused at start (neither is a requirement of a resource), as are a
scope named twice and more than 32 scopes.

## Three deployments

1. Stdio or development: `Z0_TOKEN` of the agent's host, or no `WithAuth` at all.
2. A small team: static tokens, as `ExampleWithAuth` does (compare with `crypto/subtle.ConstantTimeCompare`).
3. An organisation: the verifier checks the JWT of its IdP: `contrib/identity/oidc` (next section).

## With an OpenID Connect provider

`contrib/identity/oidc` (`github.com/agentum-cloud/z0/contrib/identity/oidc`, on the standard library; it replaces the deprecated `contrib/oidc`) is the `Verifier` for the JWT access tokens of
Keycloak, Auth0, Entra, ZITADEL or any provider with a discovery document:

```go
issuer := "https://idp.example.com/realms/acme" // what the tokens hold in iss, to the last character
verify, err := oidc.New(ctx, issuer)
if err != nil { log.Fatal(err) }
z0.Run(schema.All, z0.WithAuth("https://api.example.com", verify, issuer))
```

It checks the signature (RS256, ES256 and EdDSA; never `none` or HS256) against the key set of the provider, `iss` exactly, `exp` and `nbf` (30 s of skew) and
a `sub`, which becomes the actor (text without control characters or only white space). It refuses the tokens of other kinds that it can tell: a `typ` of `logout+jwt`,
`secevent+jwt`, `refresh+jwt`, `dpop+jwt` or `id_token+jwt` in the header, and a token with a `nonce`, `at_hash` or `c_hash` and no scope, which is an ID token; a provider that issues
`at+jwt` (RFC 9068) can have it required with `WithRequireTokenType`. `aud` is carried as `Principal.Audience` and z0 checks it; `scope` or `scp` become `Scopes`; `Claims` holds every claim, so a rule
reads `groups` or `org_id` with `PrincipalFrom`. A bad token is `ErrInvalidToken` (401); a key set that does not answer, or holds no key to verify with, is not (503). The key set is asked for again at
most once per 10 s. An opaque access token is refused: it needs introspection, which is not done. The options, the claim names of each provider and two issuers at once:
`contrib/identity/oidc/README.md`. `examples/oidc-keycloak` runs it against a real Keycloak (docker compose and a realm with scopes, audiences and a tenant claim) and checks every path of this document with `e2e.sh`.

## Users, passwords and API keys

`contrib/identity` is the other `Verifier`: an application that has no identity provider gets sign-up, login, refresh, API keys (for a script, and for an AI agent on `/mcp`) and a forgotten
password from it, with opaque tokens it issues itself. [identity.md](identity.md) is its document and `examples/identity` runs it end to end.

## Who is calling: the kind

Every `Principal` has a `Kind`, and a Rule reads it as `req.Kind` (and `req.Via`, the agent behind the write). There are five:

- `z0.KindPerson`: a person who signed in with their own login.
- `z0.KindAgent`: an AI that acts for a person, with a key that person made.
- `z0.KindService`: a machine: a script, a job, or a handler of z0 that acts later for someone.
- `z0.KindUnknown`, the zero value (`""`): z0 cannot tell. A `Verifier` that sets no kind, a request with no sign-in at all (no `WithAuth`, a visitor, `Z0_ACTOR`) and a key made before the kind existed are unknown. Unknown is never a person, and it never approves in z0's own checks.
- `z0.KindSystem` (`"system"`): z0's own work, with no actor: a handler's write-back through its `api` without `WithPrincipal` or `WithActor`, and the `mcp` command over stdio with neither `Z0_ACTOR` nor `WithAuth`. A token never has it: a `Verifier` that returns it gets `KindUnknown`, and `z0.ParseKind` never returns it. A rule that allows the system admits both of these, the handler and stdio without `Z0_ACTOR`, as it cannot tell them apart: set `Z0_ACTOR` for `mcp`, or give the handler `WithActor` or `WithPrincipal`. It is never a person and never approves. A rule tells it from a visitor (`req.Anonymous`) and from a request that has no user (unknown) by `req.Kind`.

[who-is-who.md](who-is-who.md) puts the actor, the kind, a key and the chain of an agent and a person in one page.

**Who sets it.** The issuer of the token, never the caller. The identity module makes a login a person and gives a key the kind its minter chose (`agent` or `service`, never `person`; [identity.md](identity.md)). `contrib/oidc` reads it from a claim the app names, `WithKindClaim`: the claim's value must be exactly `person`, `agent` or `service`, anything else (`system` too) is unknown, by `z0.ParseKind`, the one reading of a kind from text that the identity module uses for a stored key as well; an app whose provider says it in other words maps it with `WithClaims` first. A verifier of your own sets `Principal.Kind`.

**z0 only lowers a kind, never raises one.** A value other than `person`, `agent` or `service` (`system` too) is unknown: z0 reads it as `""` wherever a principal enters, so a Verifier that returns `"Person"` or `"admin"` gets an unknown kind. The actor of `z0 mcp` over stdio (`Z0_TOKEN`) is at most an agent, even when the token is a person's: a person who approves uses HTTP with a token. The request that a handler of `WithHandler` sends through its `api` runs as `WithPrincipal(ctx, p)` and is at most a service: a flow that acts later is not the person who started it; without `WithPrincipal` or `WithActor` it runs as the system (`z0.KindSystem`, no actor). `WithPrincipal` is read only by the handler's `api`; the public `ServeHTTP` ignores it.

**What the kind is not.** z0 knows the kind the token declares. It cannot know whether a person, or an AI that holds that person's token, pressed the button: an AI client (claude.ai, ChatGPT) that calls `/mcp` with the user's own token is the user's kind, a person. So the kind alone does not stop an AI from acting for its user. The guard for that is the high-impact mark (`HighImpact()`, `high_impact: true` on a control and the MCP instructions that tell an agent to ask the person first, [schema.md](schema.md) "The catalogue") and the confirmation of the AI host, which asks the user before it calls a tool. What the kind does is the opposite and certain case: a key that a person made for an agent or a service is never a person, so a Rule can keep an agent or a service from a step that only a person's own login should take.

A Rule that needs a person checks it itself (`TestKindClaimReachesTheRule` runs it):

```go
func (Verdict) Policy() z0.Rule {
	return func(_ context.Context, _ z0.Reader, req z0.Request) (z0.Decision, error) {
		if req.Op == z0.OpCreate && req.Kind != z0.KindPerson {
			return z0.Deny(), nil // an agent, a service and unknown never create a verdict
		}
		return z0.Allow(), nil
	}
}
```

`req.Kind != z0.KindPerson` is the form to write: it refuses unknown too, as `== KindAgent || == KindService` would not.

## Routes a script of another origin may call

`z0.WithCrossOrigin("/token")` takes exact paths, by the rules of `WithPublic`, and leaves a browser request of another origin to what serves them: the `Host` check stays, a cross-origin write is not refused with 403 `invalid_origin`, and with `WithAuth` a preflight (`OPTIONS` with `Access-Control-Request-Method`) reaches the `WithMiddleware` functions with no token. z0 sends no CORS header itself. A path listed here must never take a cookie, or anything else a browser sends by itself, as the proof of who asks.

## Public routes of a module

`z0.WithPublic(h, "/auth/login", "/auth/token")` serves `h` at those exact paths with no token: a module's login and token endpoints are
called before the client has one. The paths are exact (`/auth/token/`, `//auth/token`, a prefix and another case are paths like any other,
so 401 with `WithAuth`, 404 without). The request runs inside the Host and Origin check (a foreign Host is 403, so is a cross-site browser
write) and the 30 second deadline, outside `WithAuth` and inside every `WithMiddleware` (the first given is the outermost, as for the
other paths): a rate limiter, an access log or a request id covers the login too. A middleware sees the request with no `Authorization`
header and no actor from z0, so one that needs a `Principal` must let a public path through (below); one that adds an `Authorization`
header or sets an actor with `WithActor` is not heard, z0 removes both before `h`, which gets no actor or principal either, as `/healthz`
does, and checks what it needs itself. The one exception: `z0.WithPublicAuthorization("/auth/token")` gives `h` at those public paths, and
only `h`, the `Authorization` header as the client sent it, for a route that checks credentials of its own (an OAuth token endpoint with
`client_secret_basic`). z0 makes no principal and no actor from it, and the API still takes `Bearer` only. A browser can send Basic
credentials by itself, so `h` never takes them as the proof of which person asks. A path that is not public is refused. A middleware that answers early (a 429, a 503) is honoured: `h` is not reached. The same
function serves the API and the public routes, so a constructor runs once. Without `WithAuth` it is a mounted route. `New` and
`Run` (exit 2) refuse a path without a leading `/`, `/`, a path that begins with a resource's plural or a name of z0 (`openapi.json`,
`catalogue.json`, `mcp`, `batch`, `healthz`, `_explorer`), `/.well-known` itself and the paths z0 serves under it for RFC 9728 (`/.well-known/oauth-protected-resource` and anything after it; another exact path there, such as `/.well-known/jwks.json` or `/.well-known/oauth-authorization-server`, is allowed), a path given twice, and a nil handler. z0 puts no limit on the size of the body of a public request (only the 30 second deadline bounds the read), so `h` should wrap it in
`http.MaxBytesReader`. A route that needs the token goes in a `WithMiddleware`, which sees `PrincipalFrom`.
A middleware that requires a principal lets the public paths through, as it lets `/healthz` through:

```go
if _, ok := z0.PrincipalFrom(r.Context()); !ok && !slices.Contains([]string{"/healthz", "/_explorer", "/auth/login", "/auth/token"}, r.URL.Path) { /* refuse */ }
```

`z0.WithDocs(fragment)` puts those routes in `/openapi.json`, so a client generated from the document and an AI agent see them. The fragment is
OpenAPI 3.1 JSON, `{"paths": {...}, "components": {"schemas": {...}}, "tags": [...]}`, every member optional, and z0 merges it into the document;
without one the document does not change. Every path must be one given to `WithPublic` (a module describes its public routes, never a resource or
a protected route). An operation says `security: []`, so it does not inherit the bearer requirement of the document: z0 adds it when absent and refuses
any other requirement. A `$ref` may point only at `#/components/schemas/<name>`, of the fragment or of a schema z0 generates (such as `problem`).
`New`, `Run` and the mcp command (exit 2) refuse bad JSON, another member, a path that is not public, a path or schema name of z0's or given
twice, and a `$ref` to a schema that is nowhere or that is not a string, a schema name outside letters, digits, `.`, `-` and `_`, a path item member that is no lower case method, `summary`, `description`, `parameters`, `servers` or `x-` member; the text names each offender and does not depend on the order of the options. The entry document
and `/mcp` do not change: agents follow the links of the resources, and a login belongs to the client.

## Anonymous reads: the visitor

A public blog or catalog has readers with no token. `z0.WithAnonymous()` lets a request **with no `Authorization` header** read what a
resource has made public, and nothing else. A request gets there only when both keys say yes:

1. The app's key: `z0.WithAnonymous()`. It needs `WithAuth`.
2. The resource's key: a method `Public() []z0.Op` that names `z0.OpGet`, `z0.OpList` or both, and a `Policy()`.

`New` and `Run` (exit 2) refuse `WithAnonymous` without `WithAuth`, an app with `WithAnonymous` and no resource that declares `Public()`, and a
`Public()` that is empty, names any operation but `OpGet` and `OpList`, or sits on a resource with no `Policy()`.

The visitor is a marker a rule can see: `Request.Anonymous` is true, `Request.Actor` is `""` and there is no `Principal`. The empty actor alone
cannot tell a visitor from an app that has no middleware, so a rule reads `Anonymous`. The rule decides which records a visitor sees, as for any
actor ([policy.md](policy.md) "The visitor in a rule"). The gate comes **before** the rule: a rule that returns `z0.Allow()` for everyone does not open a
resource that has no `Public()`.

What a visitor gets, by status:

| The request | The answer |
|---|---|
| a get or a list of a resource that names it in `Public()`, in the scope of the rule | 200 |
| a get of a record outside the scope | 404, the answer of an absent id: no oracle |
| a write, `/batch`, `/mcp`, `/openapi.json`, a resource with no `Public()`, an operation not in `Public()`, a method but GET and HEAD, a path that no resource has | 401 with `WWW-Authenticate: Bearer resource_metadata="..."` |
| a rule that denies, or returns an error | 401 with the challenge, never 403: the visitor is asked for a token and is told nothing of the rule |
| `include_deleted` | 400 `invalid_query` |
| an `Idempotency-Key` header | 400 `invalid_header` |

The rest of the closed list follows from the rule and the schema, not from a flag: a `Secret()` field is never in an answer and cannot be
filtered, sorted or searched, and a hit and a miss answer alike; a record carries only the controls its rule allows, and a visitor's rule
allows reads only, so a hypermedia document has no write control for it; `/healthz`, the explorer page and the metadata documents stay open as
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

## Scopes: a rule asks, the client steps up

z0 carries `Principal.Scopes` and, unless the verifier sets `Principal.CheckScopes` on a token (see [policy.md](policy.md) "Scopes"), checks nothing: a rule reads them (the identity module's tokens are unchecked by default; [identity.md](identity.md) "Scopes" shows the one-line wrapper that turns the check on, and what `WithScopes` must then list). When z0 checks, a scope admits an operation only by its exact name `<plural>:<op>` (`orders:read` for a get and a list, `orders:create`, `orders:pay`): no scope implies another, so a token that pays and reads holds both, and a create answers 201 with its record but reading it again needs `orders:read`. The check grants nothing; it only refuses. A rule that finds the token short of a scope returns
`z0.InsufficientScope(scopes...)` as its error:

```go
func (Ledger) Policy() z0.Rule {
	return func(ctx context.Context, _ z0.Reader, req z0.Request) (z0.Decision, error) {
		p, ok := z0.PrincipalFrom(ctx)
		if !ok { // stdio has no principal: deny, never allow because no scope was found to check
			return z0.Deny(), nil
		}
		if req.Op != z0.OpGet && req.Op != z0.OpList && !slices.Contains(p.Scopes, "ledgers:write") {
			return z0.Decision{}, z0.InsufficientScope("ledgers:write")
		}
		return z0.Allow(), nil
	}
}
```

(`Ledger` is tested as it stands: `auth_scope_test.go`.) A rule MUST deny when there is no principal: the `mcp` command on stdio has none (and a visitor has none: a rule with a `Public()` reads `Request.Anonymous` first).

It refuses exactly like `z0.Deny()` everywhere: nothing is written and nothing changes. Only the shape of the 403 differs, for a
record the actor can get, a create, a get and a list: the code `insufficient_scope`, a `scope` member (the scopes, separated by
spaces) and, with `WithAuth`, `WWW-Authenticate: Bearer error="insufficient_scope", scope="ledgers:write",
resource_metadata="<the metadata document of the path>"` and `Cache-Control: no-store`, so that an MCP client can ask the
authorization server for the scope and try again. Name every scope the operation needs: one challenge carries them all, with
the built-in scopes the token lacks ([policy.md](policy.md) "Scopes"). Without
`WithAuth` the body only: there is no token to step up.

- A write to a record the actor cannot get answers the 404 of an absent id, whatever the rule answered: the reason is shown only
  after that. So a token that lacks the read scope too (the rule asks for scopes on a get as well) sees the challenge only on a
  create; an update, a patch, a delete and a restore answer 404 until it has the read scope.
- A get and a list ask the rule before any row is read: a get rule that asks for scopes answers the 403 for every id, absent
  ones included, never a 404.
- `/batch`: an item refused for scopes rolls everything back, and the answer is that item's 403 with its problem and its header.
  An idempotent replay asks the get rule: a replay refused for scopes is the same 403. An answer that shows no record is
  replayed without asking the rule ([policy.md](policy.md)): the plain-JSON 204 of a delete still asks the token's scope for
  the delete (403 `insufficient_scope`), a delete inside a batch asks nothing.
- `/mcp`: the tool call answers HTTP 403 with the challenge of `/mcp`, and a JSON-RPC error that holds the problem (`code`,
  `scope`) ([mcp.md](mcp.md)).
- A `Hook` may ask for scopes too: it returns `z0.InsufficientScope` (wrapped or not) and is refused as a rule is: the 403 with the `scope` member and the challenge for a record the actor can get and on a create, the 404 of an absent id for a record the actor cannot get (the log line is the rule's). Any other error of a hook is its 422 `hook_refused`.
- The header never appears on a hook's 422, a 400, a refused reference or an expand: a target whose rule asks for scopes is left
  out of the answer.
- `InsufficientScope()` with no scope, with `offline_access` or `openid` (never in a challenge), or with one that is empty or holds a space, a quote, a backslash, a control character or a
  non-ASCII byte, or with more than 32 scopes (as is a challenge of more than 32 once the built-in ones are added; a scope named twice counts once, the first stays), is not a scope refusal: it refuses as an error of the rule does (403 `forbidden`, logged). The rule may wrap
  the error with `%w`. Like every refusal that a rule's error causes it is logged at error level; the client sees only the scopes,
  which are the rule author's constants.

A resource with no rule is closed, so a signed-in user never reaches an open resource ([policy.md](policy.md) "Closed by default"). Without `WithAuth`, `serve` asks the rules whether a request with no user gets in (next section).

## A rule that lets a request with no user in

Before `serve` binds a port it asks the rule of every resource, once, in one read-only transaction, whether a request with no user (`Request{Actor: ""}`, not a visitor) may do anything: each operation and each move. The app is open when some rule says yes, and the start decides:

- open and the address is not loopback (`localhost`, `127.0.0.0/8`, `::1`; no name is looked up): exit 2 and nothing is bound;
- open on loopback: one warning;
- closed: nothing is said, on any address.

An app under `WithAuth` is not asked: the verifier must name an actor (an empty one is a 500) and a request with no token is a 401, so no request with no user reaches a rule. `New` and the stdio `mcp` command do not ask either. The question costs 0.26 ms on the memory store and 0.38 ms on PostgreSQL for 200 resources whose rules read nothing; a rule that reads costs one query for each distinct read, not for each call (the probe remembers what it read), so it adds nothing you can feel to a start.

The probe asks with no record: `New`, `Old` and `IncludeDeleted` are empty. A rule whose answer for a request with no user depends on the record is not seen, and a rule that refuses such a request before it looks at anything else, `if req.Actor == "" { return z0.Deny(), nil }`, is the only one reliably closed. Only a `Deny` (or no rule) counts as closed: a rule that fails or panics for the probe counts as open and the message adds "the rule could not be shown to deny a request with no user". An error of the database is not a rule: the start exits 1 with it.

```
z0: invoices let a request with no user in (rule of invoice: get, list, create), and z0 would listen on 0.0.0.0:8080.
  fix: add a login (WithAuth, docs/auth.md; contrib/identity) and make the rule refuse a request with no user (docs/policy.md)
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

- `/openapi.json` (which needs the token itself) declares `components.securitySchemes.bearer` (`type: http`, `scheme: bearer`), one top-level
  `security` that covers every operation, the response `401` of each operation (a shared `components.responses.Unauthorized`: a problem with
  the `WWW-Authenticate` header) and `unauthorized` in the code enum (`forbidden`, `insufficient_scope` and the `scope` member of the problem, and the 403 of each write, are listed with any policy or any hook, WithAuth or not; the `WWW-Authenticate` header of each 403 only with WithAuth). The 400 `invalid_header` and the 503 are the `default` answer. There is no
  `openIdConnect` or `oauth2` scheme: z0 does not know the IdP; the 401 challenge names the metadata document, and that names the issuers.
- The 401 carries `WWW-Authenticate: Bearer resource_metadata="<address of the RFC 9728 document>"`; the document lists `resource` and `issuers`.
- The explorer page stays public; the server adds `<meta name="z0-auth" content="bearer">` to it, which shows a token field (a password input).
  The token is kept in a variable of the page, never in the URL, a cookie or a storage, so a reload forgets it; the page sends it as
  `Authorization: Bearer` on every request, to its own origin only; a 401 shows the problem as text and focuses the field; "Sign out" drops the token.
