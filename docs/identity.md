# Users, login and API keys: `contrib/identity`

`contrib/identity` is a module of its own (`github.com/agentum-cloud/z0/contrib/identity`, Experimental, so z0 depends on no password library). It gives an
application sign-up with an email and a password, a code by mail that proves the address, login, refresh and revoke, API keys for scripts and AI agents,
a forgotten password, a change of password and of address, and a throttle that stops guessing. It issues its own opaque bearer tokens, which
`z0.WithAuth` verifies: [auth.md](auth.md) says what z0 does with them. `examples/identity` is the whole thing in one app and `e2e_test.go` beside it walks every
flow against a real PostgreSQL and a real `/mcp`. The module's [README](../contrib/identity/README.md) holds the details that decide a design: hash parameters, the
rules of the email key, the tables, the throttle's queries.

**Not in it** (each is later, none is promised): invitations, roles and groups, just-in-time creation of users from an identity provider, a user interface (the
explorer is the only page), login by a code with no password, a list of sessions, cookies, an OAuth authorization server (no `/authorize`, no metadata
document, no dynamic client registration), multi-factor authentication, internationalized addresses, mail rendering and delivery.

## Install

1. Declare the resources: your own `User` that embeds `identity.User` (or take `id.Resources()`), and `identity.APIKey{}`. Hold `z0.Schema` in your type as well, or `z0 generate` skips it.
2. Make the migrations: `migrate diff` writes `users` and `api_keys`; copy the files of `identity.Migrations()` in after it, under names that sort later, and run `migrate hash`. Apply them with your tool, in the order of their names.
3. Wire it (the `Sender` is yours, see below):

```go
pool, _ := pgxpool.New(ctx, os.Getenv("DATABASE_URL")) // the primary, not a replica
id, err := identity.New(ctx, pool, identity.Config{
	Prefix:     "/auth",                   // /auth/login, /auth/signup, ...
	Resource:   "https://api.example.com", // as given to WithAuth: the audience of the tokens
	SignupOpen: true,                      // off (the default): POST /signup is a 404
	Sender:     send,
}, identity.WithScopes("notes:read", "notes:write"))
if err != nil { log.Fatal(err) }
defer id.Close()
z0.Run([]z0.Interface{User{}, Note{}, identity.APIKey{}}, append(id.Options(),
	z0.WithPool(pool),
	z0.WithAuth("https://api.example.com", id.Verify, id.Issuer()),
)...)
```

`New` refuses to start when a table is missing. It cannot run before the migrations exist, so an app whose `main` calls it must hand `migrate` and `ddl` to
`z0.Run(schemas)` first, as `examples/identity/main.go` does. Next to an identity provider, dispatch on the token's prefix (`identity.Owns`): see the README of the module.

## The flows

Paths are under `Config.Prefix`. The JSON routes answer a fault of the request with the status and the code core gives the same fault: 413 `body_too_large` (a body
over 16 KiB), 400 `invalid_body` (not one JSON object, or data after it), 400 `invalid_record` (a member the route does not take, one of the wrong type, or a value it refuses),
404 `no_such_path` (`/signup` while `SignupOpen` is off), 500 `internal_error` (a token that could not be issued). A write that kept clashing until the next pause no longer fits before the retry budget (2 s) or the request's deadline is 409 `contention` (a deadline that falls inside the BEGIN or inside a pause that fitted gives the context's own error), one whose COMMIT was lost is 503 `outcome_unknown` with no `Retry-After` (it may have been written: look before you send it again), as in core; any other failure of the database is 503 `unavailable`. A request that needs a hash (sign-up, login, a password or address change with the current password, a reset) is also 503 `unavailable`, with `Retry-After: 1`, when all 8 hash slots stay busy for a second: no code was judged and none of its 3 guesses is spent; the throttle counted the request, as it counts any attempt. Send it again. A JSON `null` body is `invalid_body`, as in core. `/token` and `/revoke` keep the OAuth shape of RFC 6749 on purpose
(`{"error": "invalid_request"}` and the like, form bodies, 400 and 503 `temporarily_unavailable`), as the clients of that protocol expect. The throttled routes answer 429 `too_many_attempts` with
`Retry-After`, and 503 when a decision cannot be made (the module fails closed).

| Route | Takes | Answers |
|---|---|---|
| `POST /signup` | `{email, password}` (8 to 1024 bytes) | 202 `{challenge, expires_in}`, the same for a new address and a taken one; 404 when `SignupOpen` is off. A new user is unverified and gets a verify code; the owner of a taken address gets a mail with no code |
| `POST /otp` | `{email, purpose: verify or reset}` | 202 `{challenge, expires_in}` for every address; only a user who can use the code gets the mail |
| `POST /otp/verify` | `{challenge, email, purpose, code}`, and `password` for a reset | `verify` and `reset` answer 200 with a login; `change` answers 204. 401 `invalid_code` for every refusal (wrong, used, expired, other address or purpose); 409 `email_taken` for a change |
| `POST /login` | `{email, password}` | 200 `{access_token, token_type, expires_in, refresh_token, scope}`; 401 `invalid_credentials`, the same for a wrong password, an unknown email, a disabled user and an unverified one |
| `POST /token` | form `grant_type=refresh_token&refresh_token=...` | 200 a new pair (the old refresh token is used up); 400 `{"error":"invalid_grant"}` or `invalid_target` |
| `POST /revoke` | form `token=...` | 200 `{}` for any token, known or not; the family of an access or refresh token, or the key, is dead |
| `POST /keys` | Bearer access token with the scope `identity:keys`, a login of the last 10 minutes; `{name, kind, scopes, audience, expires_at?}`, `kind` required: `agent` or `service` | 201 with the key and its `kind`, **shown once**; 403 `login_required` for an older login, 403 for a scope or audience the caller lacks; 409 at 100 keys; 400 `invalid_record` (the detail names `/kind`) for a missing `kind`, `person` or any other word; 403 for a token that is not a person's login (an agent's or a service's key makes no key); 400 `invalid_record` for a scope the module does not have, a past `expires_at` or one later than `WithMaxKeyTTL`. `Location` is a reference to resolve against the request URL, one `../` per segment of `Prefix` and then `api_keys/{id}` (`../api_keys/{id}` for `/auth`), so it is right behind a proxy that removes a base path |
| `POST /password` | Bearer access token; `{current?, new}` | 204, and the user's other sessions end. 403 `login_required` (with a `WWW-Authenticate` step-up challenge) when there is no `current` and the login is older than 10 minutes; 403 `invalid_credentials` for a wrong `current`, even with a fresh login; 403 for a key; 401 `unauthorized` for a dead token |
| `POST /email` | Bearer access token; `{email, current?}` | 202 `{challenge, expires_in}`, the same for a free and a taken address; the code goes to the new address and `POST /otp/verify` with purpose `change` finishes it (204). Refused as `/password` is: `login_required`, `invalid_credentials`, 401 |
| `GET /sessions` | Bearer access token of a login | 200 `{sessions: [{id, created_at, last_used_at, auth_time, amr, expires_at, current}]}`: the caller's own live sessions, newest first, at most 100 (no paging); `current` is true for the session of the token that asks. 403 for a key; 401 for a dead token |
| `DELETE /sessions/{id}` | Bearer access token of a login | 204: the session (its refresh token and its access tokens) ends, the current one included (a logout of this device). 404 `not_found` for another user's id, an unknown one, an ended one and a malformed one, all the same answer; 403 for a key; 401 for a dead token |

A **session** is the family of tokens one login made; a refresh stays in it. It is live while any of its tokens, access or refresh, is neither revoked nor expired; the list and `DELETE` use that one rule. It is read from the token table, and nothing about the client is kept: no address and no user agent, so there is no personal data to list, and a label for a device (what the person would
recognise a lost laptop by) is a later addition. `DELETE /sessions/{id}` is `POST /revoke` on that family, for the caller's own only. Keys are not sessions and `DELETE` does not touch them.

With the rows of `z0/keys` in force (docs/policy.md), `GET /api_keys`, `GET /api_keys/{id}`,
and `PATCH` of `name` and `DELETE` with the scope `identity:keys`, are your own keys; the API makes no key. The user's own record is closed under the policy engine: a shipped row would have to compare the record's `id` with the actor, which a row cannot do yet (`z0/owner-only` matches `created_by`, and the module writes `users` with its own SQL and no `created_by`), so an app that needs `GET /users/{me}` says it with its own `WithRules`, as `examples/identity` does, and `users` cannot be listed, created, changed or deleted through the API. With no policy these resources are closed: the module has no rule of its own. The public routes are described in `/openapi.json` (with a token, like every path under `WithAuth`); `/keys`,
`/password`, `/email` and the session routes need a token and are not.

A login needs a verified email (set by `/otp/verify`), unless `Config.AllowUnverifiedLogin`. A user your code makes with `id.CreateUser` has no password until one of the flows sets it.

## The Sender

The module renders and sends no mail. It calls `Config.Sender`, `func(ctx, identity.Message) error`, with `To`, `Purpose`, `Code`, `ExpiresIn` and `Locale` (the `Accept-Language` of the request).

- `verify` and `reset` carry an 8-digit `Code`, valid 10 minutes. The text **must say what the code is for and end with "if you did not ask for this, ignore this message"**: anyone can make the module send a code to any address, and that line is what stops the owner from reading it out to a stranger.
- `account_exists` (someone signed up with your address), `password_changed` and `email_changed` (sent to the old address) carry no code.
- It runs in a goroutine after the commit that made the code, with a one-minute limit, at most 64 at once (a message past that is dropped and logged). The answer to the client never waits for it. An error or a panic is logged without the code or the address. A crash loses one mail and the user asks again; queue inside your `Sender` if you need more. Never log or store `Code`.
- With no `Sender`, no code is sent and no one can verify.
- A `Sender` over `net/smtp` that sends to a local Mailpit (a web inbox, no account anywhere) is in `examples/identity`.

## Throttle

Every attempt of a password route is counted before the password is checked, a good one too: a pair (email, address) 5 per 15 minutes, an address 50 per 15 minutes, an
account 100 per hour (charged only for an attempt that passed the first two). Sends of a code are limited per pair (5 per hour), per email (20 per hour) and per address (50
per 15 minutes), and a guess at a code per pair (5). The address is `RemoteAddr`; behind a proxy set `Config.TrustedProxies`, or every client shares one. A refused attempt costs no
hash, but still writes rows, so put an ordinary rate limiter in front of the routes.

## Tokens and keys

A token is `z0at_` (access, 1 hour), `z0rt_` (refresh, 30 days unused and 90 from the login; the lifetimes are the defaults of the settings `identity.token.access_ttl`, `idle_ttl`, `absolute_ttl` and `reuse_grace`, which `contrib/settings` lets an administrator change live) or `z0k_` (key), then 32 random bytes; only the SHA-256 of it is stored. `id.Verify` reads
one row by digest on every request (no cache: a revoke is at once) and refuses a token whose user is disabled or deleted. A refresh token used twice inside 10 seconds is only refused;
after that the whole family is revoked. A reset revokes every token and key of the user; a change of password revokes the other sessions and keeps the keys; a revoke of a family
does not touch a key made from it: delete the key.

The token's audience is `Resource` and `Resource/mcp`, so a login token works on the API and on `/mcp`. A key says its own audience: leave `/mcp` out and it is refused there. This is the whole
path of an agent: a user logs in, `POST /keys` with the scopes the agent needs, `"kind": "agent"` and `/mcp` in the audience, the agent sends the key as `Authorization: Bearer`.

**The kind of a token.** An access token has the kind its row stores in `principal_kind` (and the `Via` of the column `via`): a login writes `person` and no `via`, and every token that existed before the column is a person's, since a login made it. A row that stores any other word than `person`, `agent` or `service` is refused (401) and logged: a kind this release does not know is nobody's. A refresh keeps the kind, `via`, `client_id` and `grant_id` of the token it replaces. The columns `client_id` and `grant_id`, and the kinds of row `code` and `browser`, are made ready for later releases: nothing writes them yet. A key has the kind its minter wrote in `kind`, `agent` or `service`, never `person`, and a key cannot be made without one: the person decides, nothing is guessed. Only a person's login mints a key, so an agent or a service cannot make another. A key of kind `agent` also sets `Principal.Via` to the key's id, so its writes record the person as the actor and the key as `via`. A key made before this release has no kind and reads as `z0.KindUnknown` (see "Upgrading from v0.3.0"). A Rule reads it as `req.Kind`; what the kind does and does not tell is in [auth.md](auth.md) "Who is calling": it is the kind the token declares, and z0 cannot know whether a person or an AI that holds a person's login pressed a button.

## The provider keys, the JWKS and the first user

Set `Config.Issuer` (an https address, a path allowed, no query, fragment or trailing slash; http only for localhost) and give `WithKeyEncryptionKey` 32 random bytes kept outside the database (an environment variable, a file, a secret manager): the module refuses to start with an Issuer and no key, and has no default. The module's `Resources()` then includes `SigningKey{}` (a schema list that names the resources by hand adds `identity.SigningKey{}`): run `migrate diff`, then copy `20261203000003_identity_signing_keys.sql` and `20261203000004_identity_signing_keys_index.sql` in after it (the second is `atlas:txmode none`: it creates its index CONCURRENTLY) and run `migrate hash`. Give `id.Issuer()` to `z0.WithAuth`: the RFC 9728 document then names it, and a client reads its RFC 8414 document at `/.well-known/oauth-authorization-server` (for an issuer with a path, at that name inserted between the host and the path, and at the issuer followed by the name).

- **Keys.** The first start makes one RS256 key (2048 bits; `WithSigningAlgorithms("RS256", "ES256")` adds an ES256 one). Replicas that start together make one: a unique index allows one active and one next key for each algorithm. The private key is sealed with AES-256-GCM, a fresh nonce for each row, the kid and algorithm as additional data (a row moved to another kid does not open); only `public_jwk` is readable through the API, the rows of the policy decide who may read it, and no write comes through the API. The kid is the RFC 7638 thumbprint of the public key. A signature is `Module.Sign(ctx, claimsJSON, typ)`.
- **Rotation.** `AddNextKey(ctx, alg)` makes a key and lists it in the JWKS as next; `Rotate(ctx, alg)` makes it active and the old active key retired in one transaction, and refuses (`ErrKeyNotPublished`) until the next key has been published for the setting `identity.keys.jwks_max_age` (default 10 minutes), the time clients and resource servers had to fetch it. A retired key stays in the JWKS for `identity.keys.retired_window` (default 24 hours: at least the life of the longest token it signed) and then leaves it; its row stays. Both settings are high impact. Changing the key encryption key means sealing every row again: there is no second key yet.
- **The JWKS** is `GET {origin}/.well-known/jwks.json`: the active, next and retired-in-window keys as public JWKs, never a private member.
- **The RFC 8414 document** names only what a client can use now: the issuer, `jwks_uri` and the scopes the application declared (not `identity:keys`, which mints API keys). The response and grant types, `S256`, the authentication methods and the endpoints are added by the release that serves them: RFC 8414 requires the endpoints of the grants it lists.
- **The first user.** A closed application has nobody who may sign up: `echo "$PASSWORD" | DATABASE_URL=... go run github.com/agentum-cloud/z0/contrib/identity/cmd/z0identity user add --email you@example.com --password-stdin` makes a user with a verified address and that password (8 to 1,024 bytes; read from standard input, never an argument), refuses an address that is taken, and prints the id and the address. It writes through the database like `policy force-activate`: whoever holds the credentials may run it. `key add-next` and `key rotate` (also `--alg ES256`) need `Z0_IDENTITY_KEK` (64 hex digits) and `Z0_IDENTITY_ISSUER`.

## Upgrading to the token principal

`New` refuses to start until the three new files of `identity.Migrations()` (`20261203000000_identity_token_principal.sql`, `..._token_validate.sql`, `..._token_expires_index.sql`) are applied in order (copy them in under names that sort after the module's other files, run `migrate hash`, apply them). It is additive and never blocks the requests of a running service: the first file adds `principal_kind text NOT NULL DEFAULT 'person'` (a constant default, no rewrite of the table: every token that exists came from a person's login), the nullable `via`, `client_id` and `grant_id` and the kinds `code` and `browser` to the check (`NOT VALID`, in one quick transaction); the second validates the check (it scans the table under a lock that blocks nobody); the third builds the index on `expires_at` with `CREATE INDEX CONCURRENTLY`, so it starts with `-- atlas:txmode none` and must run outside a transaction (a tool that wraps every file in one, as goose does, needs its own no-transaction marker; see docs/schema.md). Live `z0at_` and `z0rt_` tokens verify and rotate as before, as persons; keys are not touched. `Config.Tokens` and `TokenIssuer` are removed (they issued a login's token with no refresh and no kind): `Config.Resource` is now required.

## Upgrading from v0.3.0

The module now keeps the kind of a key, in a column of its own table. This breaks an upgrade in two ways, and `New` refuses to start until the first is done:

1. Apply the new file, `20261202000000_identity_key_kind.sql` of `identity.Migrations()`, to the database (copy it into your migration directory under a name that sorts after the module's other files, run `migrate hash`, apply it with your tool): `ALTER TABLE identity.key_digest ADD COLUMN kind text CHECK (kind IN ('agent', 'service'))`. It is quick and has no default: the keys that exist get a NULL kind.
2. A key with a NULL kind reads as unknown: it still reads and writes as before, but it is never a person, so a Rule that asks for `req.Kind == z0.KindPerson` refuses it, and an approval made with it stops. Make the key again: log in, `POST /keys` with the same scopes and audience and a `kind` (`agent` for an AI, `service` for a machine), give the new key to its client, then delete the old one (`DELETE /api_keys/{id}`). There is nothing else to convert; `TestTheDocumentedUpgradeOfTheKeyKind` runs these steps.

A script that calls `POST /keys` without `kind` now gets a 400.

The same upgrade adds a column `kind` to the table `api_keys` (the kind the key was declared at its mint, copied for the policy rows; NULL for a key made before): run `migrate diff` in your app, as for any change of a declaration (the example in `examples/identity` has the file it writes). Then copy the kind of the keys that exist from their digest rows, so a policy row on the kind of a record sees them: `UPDATE api_keys k SET kind = d.kind FROM identity.key_digest d WHERE d.key_id = k.id` (the example's file has it). `New` refuses to start without the column.

## Under a policy engine

`POST /keys` asks the rows of the policy in force (the table `z0/keys` names `api_key`): a dry run of a create of `api_keys` with the caller's own credentials, so the rows judge the caller's kind, token and agent chain. What the code keeps whatever the rows say: only an access token mints (a key never makes a key), a caller reached through an agent never mints (the chain is not recorded on the key), a caller that is not a person mints only a key of its own kind (never a wider one), the caller needs the scope `identity:keys`, the key's scopes and audience stay within the caller's at the mint, and the body decides the kind (agent or service). After the mint, the members the verifier reads (`actor`, `scopes`, `audience`, `expires_at`, `kind`, `prefix`, `last_used_at`, `minted_by_family`) never change: a Hook of `api_key` refuses a write of one (422 `hook_refused`) at every update and patch, whether or not the rows allow the write, so no row widens a key or gives it to another user; only `name` is the owner's to change. A deleted key stays revoked: a restore of a key is refused (422 `hook_refused`) whatever the rows say, since it would skip the checks of the mint. A Hook of `user` keeps the login identity of an account to the module: no update or patch through the API changes `email`, `email_key`, `email_verified_at` or `disabled_at`, and no restore brings a deleted user back, whatever the rows say; the address changes at `POST /email`, is verified by a code, and an account is disabled by the application's own SQL (the module's own flows write through its pool, which runs no Hook, and work as before). A member an application adds to `User` is open to the rows. An administrator who disables a user through rows is a later decision. `POST /api_keys` is refused for every caller (a key is made at `POST /keys` only).

Two things the engine closes. Once a version is in force, a resource no table names is closed: the mint is a 403 and the owner's keys are unreadable unless the table `z0/keys` (or yours) names `api_key`, and the user's own record is closed too (a user's `id` is a reference and the actor a string, which a row cannot compare yet). With no policy, or a source that rules nothing about the keys, they are closed: the mint is a 403 whose detail names `contrib/policy` and `z0/keys`, and nobody reads a key or a user. The module has no policy of its own: `APIKey.Policy`, `User.Policy` and the person check of earlier releases are removed. Not done yet: a user disabled or deleted, or a key deleted, does not rerun the lock-out check of the policy engine (a person who disables the only administrator's account is not stopped; the operator's `policy force-activate` is the way back), and a key does not mint under the policy even with `agents: true` (an agent is a key here, and every key is refused at the mint), so the `agent-mints` row takes no effect. `Module.Population` lists the live users (persons) and keys (agents and services) for `policy.WithPopulation`; a key made before the kind existed is not counted.

## Scopes in a Rule

The scopes of a token become `Principal.Scopes`; z0 does not check them for the module's own tokens: the Rule decides. An app that wants z0 to check them wraps the verifier: `z0.WithAuth(res, func(ctx context.Context, t string) (z0.Principal, error) { p, err := m.Verify(ctx, t); p.CheckScopes = err == nil; return p, err }, m.Issuer())`. Then every name must be one z0 derives (`notes:read`, `notes:create`, `notes:update`, `notes:delete`...), so `WithScopes` must list those, not names like `notes:write` (a token holding only such a name is refused every operation), and it must also list `api_keys:read`, `api_keys:update` and `api_keys:delete`, or a user cannot list, rename or delete their keys (`identity:keys` is not a derived name). A login has every scope of the module (`identity:keys` and the ones of `WithScopes`), a key a subset of its maker's: it copies only the scopes its maker holds exactly (a maker that holds `notes:write` does not hold `notes:read` by name, so it cannot make a key with it).
The rule decides, and answers `z0.InsufficientScope(need)` for a 403 that names the scope:

```go
p, ok := z0.PrincipalFrom(ctx)
if !ok || !slices.Contains(p.Scopes, "notes:read") { return z0.Decision{}, z0.InsufficientScope("notes:read") }
return z0.Allow(z0.Eq("created_by", req.Actor)), nil // and only the actor's own rows
```

The actor is the user's id. A key's `Principal` has no `auth_time` and `Claims["token_kind"]` is `"key"`: a rule that wants a recent login refuses both.

## Security notes

- **The pre-hijack.** Whoever signs up with someone else's address and a password of their own must not keep that account when the owner proves the address. The proof of an address that was not verified deletes
  the password set before it and revokes every token and key; only the code the sign-up answered keeps the password. This is why a login needs a verified address. `AllowUnverifiedLogin` removes the protection: turn it on only when no one can sign up with an address they do not own.
- **Enumeration.** Sign-up, `/otp` and `/email` answer the same 202 in the same time for an address that exists and one that does not; a login refusal is one 401 for four causes. The owner of a taken address is told by mail.
- **Key freshness.** A key is made only from a login of the last 10 minutes. A refresh never makes a session fresh, so a stolen refresh token cannot mint a key that outlives it. `POST /password` and `POST /email` have the same rule.
- **Codes** are 8 digits, 3 judged guesses per challenge, bound to the challenge, the address and the purpose; the table keeps digests only.
- Passwords are argon2id at the OWASP floor, 8 to 1024 bytes, no composition rule. Internationalized addresses are refused.

## What the module does not do

- It writes `users` and `api_keys` with its own SQL, not through z0's write path. Such a write leaves **no outbox event**, runs **no Hook** of the app, and leaves
  `created_by` and `updated_by` of a user as they were (a user the module makes has them empty; a later z0 write sets them).
- It knows the columns of its own `User`. An app that adds a **required** field to its embedded `User` (a column that is NOT NULL and has no default) makes every
  sign-up and every `CreateUser` fail, as a 503, until the field has a default: give the column a `DEFAULT` in the migration, or make the field optional. `TestARequiredFieldOfTheAppBreaksSignupUntilItHasADefault` measures it.
- Routing the module through the write path, so that these writes emit events, run Hooks and are seen by later rules on a write, is planned.

## Operations

- **Pool.** `New` takes a `*pgxpool.Pool` on the primary: the throttle counts its own commits, which a replica would not show yet. `z0.WithPool` shares it with z0.
- **Role.** (The grants are not run in any test; the rest of the sentence is what the module's queries need.) One role serves z0 and the module: it needs the usual rights on the tables of `public` and `USAGE` on the schema `identity` with `SELECT, INSERT, UPDATE, DELETE` on its tables. z0 warns at start when the role has no `statement_timeout`, `idle_in_transaction_session_timeout` and `lock_timeout`: set them (`ALTER ROLE ... IN DATABASE ... SET statement_timeout = '30s'`).
- **Prune.** Call `id.Prune(ctx)` from a timer (every hour is plenty): it deletes, 1000 rows at a time with a short pause after a full batch, the tokens that have expired (found by the index on `expires_at`: an old rotation of a live family goes once it has expired, a used refresh token stays until then so its reuse is still seen, a revoked token until it expires) and the expired keys; it never deletes a live token. Old throttle rows are deleted by the module itself.
- **Migrations.** The module's tables are in the schema `identity`, which z0's `migrate diff` and `check` do not compare, and the outbox is untouched. A later version adds a file; copy it in under a later name and run `migrate hash` (there are seven files now: the module's tables and the later changes to them; the newest is `20261203000002_identity_token_expires_index.sql`).
- **Close.** `id.Close()` stops the module's goroutines and cancels the `Sender` calls still running.
