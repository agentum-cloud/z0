# contrib/identity/oidc: a z0 Verifier for the tokens of an OpenID Connect provider

```go
verify, err := oidc.New(ctx, "https://idp.example.com/realms/acme", // discovery of <issuer>/.well-known/openid-configuration
	oidc.WithKindClaim("principal_kind")) // the claim in which your provider writes person, agent or service
if err != nil { log.Fatal(err) }
z0.Run(schema.All, z0.WithAuth("https://api.example.com", verify, "https://idp.example.com/realms/acme"))
```

Give each client that claim at the provider, `person` for the one people sign in with. Without it every caller is `unknown`, and an AI passes for its owner, on `/mcp` too: it puts a rule in force with
nobody's yes (docs/policy-reference.md, "A person confirms what an AI puts in force").

`New` returns a `z0.Verifier`: the JWT access token of your IdP (Keycloak, Auth0, Entra, ZITADEL, Dex, ...) becomes a `z0.Principal`.
It is the package `github.com/agentum-cloud/z0/contrib/identity/oidc`, written on the standard library: no third-party JOSE or OpenID
library. It replaces `contrib/oidc`; the API is the same, so only the import path changes.

## Scopes: checked by default, except the login client

Every token of the issuer is held to its scopes (`Principal.CheckScopes`): it passes an operation only when it holds that operation's own name
(`notes:read`, `notes:delete`; docs/policy.md "Scopes"), so a client the person allowed only `notes:read` cannot ask the IdP for `openid` alone and
act with the person's whole authority. The setup the specifications prefer needs nothing more: give every client of the API, the app's own login
client included, the API's scopes at the IdP.

`WithLoginClient(id)` names the one exception, the app's own login client at this issuer: a token issued to it is the person's own login, judged by the rows alone.

**How the client is read.** From the signed claims, before any `WithClaims` mapper: `azp`, else `client_id` (RFC 9068 2.2), and the claim the IdP names its client with when it has its own, declared from the IdP's documentation:
`WithLoginClient(id, "cid")` (Okta) or `WithLoginClient(id, "appid")` (Entra v1).

- **Each of those that is present must be a string naming `id`, and one must be.** With none present, only an ID token under `WithIDTokens` whose one `aud` is `id` and which carries no `appid` or `cid`.
- **Checked** is a token with a claim that is not a string (`null` too), two that disagree, or none.
- `aud` membership (Keycloak's audience resolve puts the login client into third-party tokens), the kind claim and the scope names never exempt, and a vendor claim that was not declared is never read.

**`New` refuses** `WithIDTokens()` without `WithLoginClient`, and in it:

- an empty id, an empty or second claim, or the `WithKindClaim` name as the claim;
- a registered or protocol claim: `aud`, `sub`, `iss`, `exp`, `nbf`, `iat`, `jti`, `azp`, `client_id`, `scope`, `scp`, `nonce`, `at_hash`, `c_hash`.

**Harden the login client at the IdP.** The exemption assumes every token naming it came from a person's interactive login: make it a confidential
client, or a web client with https redirects only; give it no `client_credentials` grant (a service account), no device grant, no password grant
(ROPC), no token exchange into it and no `webOrigins` wildcard; never make it a CLI or an MCP client, and keep one per surface. A native app asks its
IdP for the API's scopes instead: a custom-scheme redirect proves nothing (RFC 8252 8.6). An exempt ID token used as a bearer is also the
`id_token_hint` of a logout, which travels in URLs: prefer an `at+jwt` access token where the IdP gives one.

**Roles are not scopes.** The `Scopes` of a token come from `scope` (or `scp`) only. A mapper that turns roles into names puts them under a prefix
outside the catalogue (`role:admin`, as the `Example` does) or into `Claims`, never as a name an operation has.

## What it checks

- **The signature**, against the key set of the provider: `jwks_uri` of the discovery document, or `WithJWKS(url)` for a provider without one.
  - **The algorithms** are `RS256`, `ES256` and `EdDSA`; `WithAlgorithms` changes the list. Only asymmetric algorithms exist here: `none` and `HS256` are refused, and `New` refuses a list that names them (a token signed with the public key as an HMAC secret is refused for the same reason).
    The algorithm is checked before any key is looked at.
  - **A key of the set that names an `alg`** verifies that algorithm only (`contrib/oidc` ignored it).
    An RSA key that names none verifies every `RS*` and `PS*` algorithm of the list, a written deviation from RFC 8725 section 3.1 (one algorithm per key), since `alg` is optional in a JWK; the default list has one, `RS256`.
  - A PSS signature has a salt as long as its hash (RFC 7518).
  - **A key is never taken from the token** (`jwk`, `jku`, `x5u`, `x5c`), and a `crit` header or a nested token (`cty` `JWT`) is refused.
- `iss` equal to `issuer` to the last character (a trailing slash too), and the discovery document must say the same `issuer`.
- `exp` (required) and `nbf`, with a clock skew of 30 s (`WithClockSkew`, at most 5 minutes).
- `sub`: a string of at most 255 bytes, not only white space, with no control character and no U+FFFD (what the JSON decoder makes of bytes that are not
  UTF-8); anything else (a number, an array, null) is an invalid token, not an actor.
- The kind of token, so that a token that is not an access token is not taken for one (see the next section).
- It does **not** check `aud`: z0 does, against the audience of the path (`resource`, or `resource/mcp`). `WithAudience(x)` asks for one more.
- A token over 16 KiB, one that is not a compact JWT (an opaque access token, a JWE) and one with a payload that is not a JSON object are refused.

## Access token or not

RFC 9068 says an access token has `typ` `at+jwt` in its JWS header, and that a resource server must reject any other value. Most providers do not send it:
Entra says its `typ` is always `JWT` ([header claims](https://learn.microsoft.com/en-us/entra/identity-platform/access-token-claims-reference)); Auth0 sends
`JWT` and `at+jwt` only with the RFC 9068 profile ([access token profiles](https://auth0.com/docs/secure/tokens/access-tokens/access-token-profiles));
Keycloak sends `JWT` unless the client has "Use at+jwt as access token header type", off by default ([release notes](https://www.keycloak.org/docs/latest/release_notes/index.html));
authentik leaves PyJWT's `JWT` ([source](https://github.com/goauthentik/authentik/blob/main/authentik/providers/oauth2/models.py)). The documentation of ZITADEL, Okta and Google does not say (I found nothing): check a token of yours. A default that required `at+jwt` would refuse the real tokens of most providers, so:

- **By default** a `typ` that is absent, `JWT`, `at+jwt` or `application/at+jwt` (any case) passes, and a `typ` of `logout+jwt`, `secevent+jwt`, `refresh+jwt`, `dpop+jwt` or `id_token+jwt` is refused, before any key is fetched.
  - **Where the header does not tell, the claims do.** A token with a `nonce`, `at_hash` or `c_hash` and **no** `scope` or `scp` is taken for an ID token and refused as an invalid token.
    An access token has a scope; some providers have put a `nonce` in access tokens, which is why the scope matters.
  - **Any other `typ` passes too** (`foo+jwt`, `JOSE`, `application/jwt`, one with a trailing space): the deny list catches only the exact forms a provider signs, and only the provider signs them.
- `WithRequireTokenType("at+jwt")` is the strict form of RFC 9068: only that `typ` passes, an absent one too is refused. Use it when your provider sends it.
- **What it cannot catch**: an ID token that the provider issues for exactly this audience, with a `JWT` header and none of those claims, is accepted. Only `WithRequireTokenType`
  closes that, and only where the provider issues `at+jwt`. An ID token is not an access token for your API, whatever this check says.
- `WithIDTokens()` turns the two checks above off. **With it an ID token can authenticate a caller.** Use it only for an IdP that gives no JWT access token for the API, and whose ID tokens are told so.
  They are told by the `typ` `id_token+jwt`, or a `nonce`, `at_hash` or `c_hash`: Google, Apple, Microsoft. OpenID Connect and RFC 9700 advise against an ID token as a bearer token.
  - **Set the audience (`WithAudience`) and the login client (`WithLoginClient`): `New` refuses `WithIDTokens()` without either.**
    An ID token's `aud` is the client ID of an app; without the check the ID token of any client of the provider would pass. It runs before a `WithClaims` mapper, so a mapper that sets `Audience` never widens it.
  - Such an ID token with no `azp`, `client_id`, declared claim, `appid` or `cid`, whose one `aud` is the login client, is taken as issued to the login client.
    So turn the option on only for a provider that signs no access token of that shape.
- Keycloak's `Refresh` and `Logout` tokens have `typ` in the payload, not the header. They are not JWTs a client sends to an API, and `WithClaims` can refuse them if you want.

**The key set is cached.** It is asked for again when a token has a key the cache does not hold (a rotation), **at most once per 10 s** (`WithKeyRefresh`): a client that sends random `kid`s makes one request per interval, not one per request.
The price is that a key that rotates in is found at the first token after the interval.

**A key the provider removed.** A cache hit alone would accept it until a token with an unknown `kid` came.
So a key set read longer ago than the max age (`WithKeyMaxAge`, default 1 hour, zero or less refused) is read again by the next token, under the same interval and single flight, and then the token is verified with what is known.

**A request that fails** leaves the old set in use (an outage of the provider does not refuse tokens) and is tried again at the interval.
So the window in which a removed key still verifies is the max age, plus the outage if the provider is down then. `Cache-Control` of the answer is not read.

**How they are read.** The discovery document and the key set are read up to 1 MiB, never through a redirect (a redirect is an outage), with a client that has a timeout of 10 s (`WithHTTPClient` gives another; it is copied, never changed).
`issuer` and the key set are `https`, or `http` on `localhost`, `127.0.0.1` or `::1`.

## Errors

| The fault | The error | z0 answers |
|---|---|---|
| a token it refuses: bad signature, wrong algorithm or issuer, expired, not yet valid, not a JWT | wraps `z0.ErrInvalidToken` | 401 |
| a key set that cannot be had | does not | 503, never 401 and never anonymous |

A key set cannot be had when:

- the provider is down, there is a timeout, or the request's own deadline has passed;
- the response is over 1 MiB, or the answer is not a key set;
- it has no key for signatures of the allowed algorithms and curves, `{"keys":[]}` included. An RSA key of fewer than 2048 bits is skipped like any key that is not usable.

During an outage the keys already cached still verify. No error text holds the token or a claim; that of a 503 holds at most 200 bytes of the answer.

## The Principal

| Field | From |
|---|---|
| `Actor` | `sub`, as it is: it names no account until identity's `Linked` maps the pair (`iss`, `sub`) to the user a link holds |
| `Scopes` | `scope` (a string of words, RFC 9068; Auth0 and Keycloak), else `scp` (a string or an array; Entra) |
| `Audience` | `aud`, a string or an array, as it is |
| `Claims` | every claim but the names of `OwnClaims`: `token_kind`, `token_id`, `sid` and a flow run's `run_id`, `key`, `node` and `trigger_key` (z0's own facts, never taken from an issuer; `WithClaims` may set them), so a rule reads `groups`, `roles` or `org_id` through `z0.PrincipalFrom(ctx)` |
| `Kind` | `z0.KindUnknown`, unless `WithKindClaim(name)` is given: then the string value of that claim when it is exactly `person`, `agent` or `service` |
| `CheckScopes` | true, except for a token issued to the client of `WithLoginClient` ("Scopes: checked by default, except the login client") |

**The kind.** An access token says nothing of whether a person, an AI or a machine holds it. So by default every principal of this verifier is `z0.KindUnknown`, and a Rule that needs a person (`req.Kind != z0.KindPerson`) refuses all of them until you say which claim carries the kind.

- `WithKindClaim("z0_kind")` reads a claim of that name and takes its value only when it is the word `person`, `agent` or `service`. A missing claim, a number or any other word stays unknown, never an error.
  In Keycloak it is a hardcoded or user-attribute mapper on the client scope; in Auth0 a namespaced claim added by an Action.
- A provider that says it in other words (`"human"`, `"user"`) is mapped by `WithClaims`, which runs after and may set `p.Kind`.
- z0 knows only the kind the token declares: see docs/auth.md "Who is calling".

What is specific to a provider is one function, `WithClaims(func(claims map[string]any, p z0.Principal) (z0.Principal, error))`: it gets the
`Principal` made above and returns the one to use; an error refuses the token. `Example` in `example_test.go` builds the scopes from
Keycloak's `realm_access.roles`.

**The direct row.** The documented direct row of core's `docs/policy-reference.md` is `not ($actor.via intersects $actor.via)` and `$request.token in [session, access, key, oauth]`.
It is for a high-impact setting confirmed by the person who is logged in, or a consent a person gives for themselves. It is true only when the principal's `token_kind` is a login kind and no agent or flow acts for them.

**A person who logs in through an outside provider never passes it** with no more than this, and such a row never matches (it fails closed): the verifier strips every issuer's `token_kind` (above) and sets none.

To use one, have `WithClaims` set `p.Claims["token_kind"] = "access"` when `!p.CheckScopes`: the token of the login client (`WithLoginClient`, the one reading of `azp` and `client_id`), never the token of a client acting for the person.
It never matches through identity's `Linked`, which strips `token_kind` on purpose: the token would otherwise open the module's own account routes (docs/identity.md).

- **Keycloak**
  - The default client scope `roles` has mappers that add the realm roles and the client roles to the token ([Server Administration Guide](https://www.keycloak.org/docs/latest/server_admin/index.html)).
    In a default realm they are `realm_access.roles` and `resource_access.<client>.roles`, but the claim names are the mappers' own: check yours (and see the `Example`).
  - A realm import that lists its own `clientScopes` gets none of the built-in ones, `basic` included, so the tokens carry no `sub` and are refused (401).
    Keep a `basic` scope with the `oidc-sub-mapper` (see `examples/oidc-keycloak/realm.json`).
- **Entra ID**
  - `scp` is a space separated string of delegated scopes and `roles` an array of application permissions.
  - In a v2.0 token `aud` is always the client ID of the API, not an address ([access token claims reference](https://learn.microsoft.com/en-us/entra/identity-platform/access-token-claims-reference)): map `Audience` as for Google.
  - A token is v2.0 only when the app manifest sets `requestedAccessTokenVersion` to 2. Null and 1 give v1.0 tokens, whose `iss` is `https://sts.windows.net/<tenant id>/` ([access tokens](https://learn.microsoft.com/en-us/entra/identity-platform/access-tokens)).
  - **Use the tenant's own address.** The `common` discovery document says the issuer `https://login.microsoftonline.com/{tenantid}/v2.0`, a template: `New` refuses it, because its `issuer` is not the address asked for.
- **Auth0**: `scope` is a string, and the `permissions` claim comes with the `access_token_authz` dialect ([token profiles](https://auth0.com/docs/secure/tokens/access-tokens/access-token-profiles)).
  A custom claim is added with a namespaced key in an Action ([custom claims](https://auth0.com/docs/secure/tokens/json-web-tokens/create-custom-claims)).
- **Google**
  - Only its ID tokens can be verified, and their `aud` is the client ID of the app. Its access tokens are not documented as JWTs: check the page before you rely on them.
  - Their `iss` is `https://accounts.google.com` **or** `accounts.google.com` ([OpenID Connect](https://developers.google.com/identity/openid-connect/openid-connect)).
    The exact check of `iss` refuses the second form, so use the issuer `https://accounts.google.com` and accept that.
  - For the audience give `WithAudience(clientID)` and `WithLoginClient(clientID)` (both required with `WithIDTokens()`) and a `WithClaims` that sets `Audience` to your `resource`.
    Tested: `TestAnIDTokenWithTheClientIDAsAudience`, and `TestIDTokensNeedTheAudienceOfTheClient` for the refusal.
  - Once its pair is linked (`docs/identity.md`, "Sign-in through another provider"), such an ID token also authenticates as a bearer, as the account the link names.
  - An ID token is not an access token for your API. Use one only when that is what your clients send, and then with `WithIDTokens()`, since a Google ID token may carry a `nonce` or `at_hash`.

## Two issuers

`New` is one issuer. For two, make two verifiers and give `z0.WithAuth` a function of your own that tries the first and, on an error that wraps `z0.ErrInvalidToken`, the second. Any other error is an outage: return it. Pass every issuer to `WithAuth`, which lists them in its metadata document.

**The `sub` of two providers is not told apart by itself.** Wrap each verifier with identity's `Linked` (`id.Linked(idp)`), which looks the pair (`iss`, `sub`) up in the links of the accounts and acts as the account's id.
So two providers never meet in `created_by`, and a pair with no link is `z0.ErrInvalidToken`.

The module keeps every verifier given to `Linked` for the proofs of a link ("Sign-in through another provider" in `docs/identity.md`) and accepts a proof when one of them verifies it, so a person can link a pair of each provider.

## What it does not do

No token issuing, no session, no revocation, and none of these:

- A login client (code flow, `nonce`, `at_hash`): the OAuth client of your app does that.
- Introspection (RFC 7662): an opaque access token is refused as not a JWT.
- JWE (encrypted tokens), the JSON serialization of a JWS and nested JWTs (`cty: JWT`).
- RFC 8414 discovery when there is no OpenID Connect discovery document: give the key set with `WithJWKS`.
- Validation of an `x5c` certificate chain: only the key members of a JWK are read.
- The RFC 9864 algorithm name `Ed25519`: only `EdDSA`.
- The Google issuer without a scheme (`accounts.google.com`): `iss` is exact.
