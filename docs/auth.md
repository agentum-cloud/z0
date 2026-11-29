# Authentication: `WithAuth`

z0 is an OAuth 2.0 resource server (RFC 6750, 9728, 8707). It checks a bearer token on every request and has no login, no user store and
no token issuing: an authorization server (an IdP) issues the tokens, and your `Verifier` says who holds one.

```go
z0.Run(schema.All, z0.WithAuth("https://api.example.com", verify, "https://idp.example.com"))
```

`resource` is the public address of the service in canonical form, as an IdP writes it in an audience: lower-case `https://host` (http only on `localhost`,
`127.0.0.1` or `::1`), no `:443`, no trailing slash. `issuers` are the authorization servers that issue the tokens (at least one, in the same form). `New` and `Run` (exit 2) refuse anything else, a nil verifier included.

## The pipeline

It runs inside the `Host` and `Origin` check and the 30 second deadline, before every `WithMiddleware` function (which sees the
`Principal`; one that calls `WithActor` again replaces the actor, which is its own choice).

- Public, with no verifier call and no `Authorization` header passed on (a token sent there is ignored): the paths `/healthz`,
  `/_explorer` (the page only: what it fetches, `/openapi.json` and the API, needs the token) and the metadata documents
  `/.well-known/oauth-protected-resource` and `.../mcp`, followed by the path of `resource` when it has one (RFC 9728 §3.1: for
  `https://h.example/api` they are `/.well-known/oauth-protected-resource/api` and `.../api/mcp`, which is what the 401 advertises). They are compared
  to the path exactly: `//healthz`, `/healthz/` or `/HEALTHZ` are not public. The proxy that strips `/api` must also pass those host-root URLs to z0, unchanged.
- The token is read from one `Authorization: Bearer <token>` header only, never from the URL or a cookie. No header, or another scheme:
  401 with `WWW-Authenticate: Bearer resource_metadata="..."`. Not one well-formed token (two headers, a space or comma inside, over 8192
  bytes): 400. The verifier refuses (`ErrInvalidToken`, wrapped or not) or the audience is wrong: 401 `invalid_token`. The verifier fails, or
  is not done at the deadline: 503, never anonymous. It panics, or accepts a token with an empty actor: 500, the log has `[token]` for the token.
- The audience is `resource` for every path and `resource/mcp` for `/mcp` exactly: a token for one is refused on the other.
- Then the handler sees `WithActor(principal.Actor)`, the `Principal` in the context and no `Authorization` header. The tools of `/mcp` reach the API
  in process and carry both.

The `mcp` command (stdio) reads `Z0_TOKEN` once at start and verifies it for `resource/mcp`; a missing or refused token, or a set `Z0_ACTOR`, is exit 2.
Without `WithAuth`, `Z0_TOKEN` is not read.

## Three deployments

1. Stdio or development: `Z0_TOKEN` of the agent's host, or no `WithAuth` at all.
2. A small team: static tokens, as `ExampleWithAuth` does (compare with `crypto/subtle.ConstantTimeCompare`).
3. An organisation: the verifier checks the JWT of its IdP (`contrib/oidc` is to come).

## Scopes are the rule's

z0 carries `Principal.Scopes` and checks nothing: a rule reads them, and must deny when the scope is missing.

```go
func (Order) Policy() z0.Rule {
	return func(ctx context.Context, _ z0.Reader, req z0.Request) (z0.Decision, error) {
		p, ok := z0.PrincipalFrom(ctx)
		if !ok || !slices.Contains(p.Scopes, "orders:write") && req.Op != z0.OpGet && req.Op != z0.OpList {
			return z0.Deny(), nil
		}
		return z0.Allow(), nil
	}
}
```

With no policy at all, every holder of a token can read and delete every record: z0 warns at start. Not here yet: `InsufficientScope`.

## What the API tells a client

Only with `WithAuth`; a service without it says nothing of this and its documents are what they were.

- `/openapi.json` (which needs the token itself) declares `components.securitySchemes.bearer` (`type: http`, `scheme: bearer`), one top-level
  `security` that covers every operation, the response `401` of each operation (a shared `components.responses.Unauthorized`: a problem with
  the `WWW-Authenticate` header) and `unauthorized` in the code enum. The 400 `invalid_header` and the 503 are the `default` answer. There is no
  `openIdConnect` or `oauth2` scheme: z0 does not know the IdP; the 401 challenge names the metadata document, and that names the issuers.
- The 401 carries `WWW-Authenticate: Bearer resource_metadata="<address of the RFC 9728 document>"`; the document lists `resource` and `issuers`.
- The explorer page stays public; the server adds `<meta name="z0-auth" content="bearer">` to it, which shows a token field (a password input).
  The token is kept in a variable of the page, never in the URL, a cookie or a storage, so a reload forgets it; the page sends it as
  `Authorization: Bearer` on every request, to its own origin only; a 401 shows the problem as text and focuses the field; "Sign out" drops the token.
