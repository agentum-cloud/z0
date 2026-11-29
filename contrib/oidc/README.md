# contrib/oidc: a z0 Verifier for the tokens of an OpenID Connect provider

```go
verify, err := oidc.New(ctx, "https://idp.example.com/realms/acme") // discovery of <issuer>/.well-known/openid-configuration
if err != nil { log.Fatal(err) }
z0.Run(schema.All, z0.WithAuth("https://api.example.com", verify, "https://idp.example.com/realms/acme"))
```

`New` returns a `z0.Verifier`: the JWT access token of your IdP (Keycloak, Auth0, Entra, ZITADEL, Dex, ...) becomes a `z0.Principal`.
It is a module of its own (`github.com/agentum-cloud/z0/contrib/oidc`), so z0 itself depends on no JOSE library.

## What it checks

- The signature, against the key set of the provider (`jwks_uri` of the discovery document, or `WithJWKS(url)` for a provider
  without one), with the algorithms `RS256`, `ES256` and `EdDSA`; `WithAlgorithms` changes the list. Only asymmetric algorithms
  exist here: `none` and `HS256` are refused, and `New` refuses a list that names them (a token signed with the public key as an HMAC secret is
  refused for the same reason). The algorithm is checked before any key is looked at.
- `iss` equal to `issuer` to the last character (a trailing slash too), and the discovery document must say the same `issuer`.
- `exp` (required) and `nbf`, with a clock skew of 30 s (`WithClockSkew`, at most 5 minutes).
- `sub`: a non-empty string of at most 255 bytes.
- It does **not** check `aud`: z0 does, against the audience of the path (`resource`, or `resource/mcp`). `WithAudience(x)` asks for one more.
- A token over 16 KiB, one that is not a compact JWT (an opaque access token, a JWE) and one with a payload that is not a JSON object are refused.

The key set is cached and asked for again when a token has a key the cache does not hold (a rotation), **at most once per 10 s**
(`WithKeyRefresh`): a client that sends random `kid`s makes one request per interval, not one per request. The price is that a key that
rotates in is found at the first token after the interval. The discovery document and the key set are read up to 1 MiB, never through a redirect (a redirect is an outage), with a client
that has a timeout of 10 s (`WithHTTPClient` gives another; its `Transport` is wrapped, never changed). `issuer` and the key set are `https`,
or `http` on `localhost`, `127.0.0.1` or `::1`.

## Errors

A token it refuses (bad signature, wrong algorithm or issuer, expired, not yet valid, not a JWT) is an error that wraps `z0.ErrInvalidToken`:
z0 answers 401. A key set that cannot be had (the provider is down, a timeout, a response over 1 MiB, the request's own deadline) is an error that
does not: z0 answers 503, never 401 and never anonymous. During an outage the keys already cached still verify. No error text holds the token or a claim.

## The Principal

| Field | From |
|---|---|
| `Actor` | `sub`, with `WithActorPrefix(p)` before it |
| `Scopes` | `scope` (a string of words, RFC 9068; Auth0 and Keycloak), else `scp` (a string or an array; Entra) |
| `Audience` | `aud`, a string or an array, as it is |
| `Claims` | every claim, so a rule reads `groups`, `roles` or `org_id` through `z0.PrincipalFrom(ctx)` |

What is specific to a provider is one function, `WithClaims(func(claims map[string]any, p z0.Principal) (z0.Principal, error))`: it gets the
`Principal` made above and returns the one to use; an error refuses the token. `Example` in `example_test.go` builds the scopes from
Keycloak's `realm_access.roles`.

- Keycloak: the default client scope `roles` has mappers that add the realm roles and the client roles to the token ([Server Administration Guide](https://www.keycloak.org/docs/latest/server_admin/index.html)); in a default realm they are `realm_access.roles` and `resource_access.<client>.roles`, but the claim names are the mappers' own: check yours (and see the `Example`).
- Entra ID: `scp` is a space separated string of delegated scopes and `roles` an array of application permissions, and in a v2.0 token `aud` is always the client ID of the API, not an address ([access token claims reference](https://learn.microsoft.com/en-us/entra/identity-platform/access-token-claims-reference)): map `Audience` as for Google. A token is v2.0 only when the app manifest sets `requestedAccessTokenVersion` to 2 (null and 1 give v1.0 tokens, whose `iss` is `https://sts.windows.net/<tenant id>/`; [access tokens](https://learn.microsoft.com/en-us/entra/identity-platform/access-tokens)). The `common` discovery document says the issuer `https://login.microsoftonline.com/{tenantid}/v2.0`, a template: `New` refuses it, because its `issuer` is not the address asked for; use the tenant's own address.
- Auth0: `scope` is a string, the `permissions` claim comes with the `access_token_authz` dialect ([token profiles](https://auth0.com/docs/secure/tokens/access-tokens/access-token-profiles)), and a custom claim is added with a namespaced key in an Action ([custom claims](https://auth0.com/docs/secure/tokens/json-web-tokens/create-custom-claims)).
- Google: only its ID tokens can be verified, their `aud` is the client ID of the app, and their `iss` is `https://accounts.google.com` **or** `accounts.google.com` ([OpenID Connect](https://developers.google.com/identity/openid-connect/openid-connect)): the exact check of `iss` refuses the second form, so use the issuer `https://accounts.google.com` and accept that. Its access tokens are not documented as JWTs: check the page before you rely on them. For the audience, `WithAudience(clientID)` and a `WithClaims` that sets `Audience` to your `resource` (tested: `TestAnIDTokenWithTheClientIDAsAudience`). An ID token is not an access token for your API; use one only when that is what your clients send.

## Two issuers

`New` is one issuer. For two, make two verifiers and give `z0.WithAuth` a function of your own that tries the first and, on an error that wraps
`z0.ErrInvalidToken`, the second (any other error is an outage: return it). Give every issuer but the first `WithActorPrefix("google:")`, so
that the `sub` of two providers never meets in `created_by`; the first issuer keeps the bare `sub`. Pass every issuer to `WithAuth`, which
lists them in its metadata document.

## What it does not do

No login and no redirect, no session, no token issuing, no introspection: an opaque access token (RFC 7662) is refused as not a JWT, and
checking one with the introspection endpoint of the provider is for later. It does not read `typ` or `azp`, and it does not revoke.

Third-party modules: `github.com/coreos/go-oidc/v3` v3.21.0 (Apache-2.0), `github.com/go-jose/go-jose/v4` v4.1.9 (Apache-2.0), and
`golang.org/x/oauth2` (BSD-3-Clause), besides those of z0 (see `THIRD_PARTY.md` at the root).
