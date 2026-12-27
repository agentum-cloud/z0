# contrib/identity: users, passwords and a login throttle for a z0 application

A module of its own (`github.com/agentum-cloud/z0/contrib/identity`): z0 itself depends on no password library. It gives an application the table of its users, `POST /signup` and `POST /login` with an email and a password, and a throttle that stops guessing.
It issues its own opaque tokens and API keys (below), or hands the login to a `TokenIssuer` of yours.

[docs/identity.md](../../docs/identity.md) is the guide (install, the flows and their answers, security, operations) and `examples/identity` runs it end to end; this file holds the details.

Tagged with each minor release of z0, and by itself for a fix. A name may change in any minor release, with a line in the CHANGELOG, and no clock runs for it until v1.0.0 ([stability](../../docs/stability.md)).

```go
id, err := identity.New(ctx, nil, identity.Config{ // nil: the pool of the application
    Prefix:     "/auth",       // routes /auth/signup and /auth/login
    Resource:   "https://api.example.com", // as given to z0.WithAuth: the audience of the tokens
    SignupOpen: true,          // off (the default): POST /signup answers 404; refused with Issuer: a client's mode decides (docs/identity.md "Sign-up modes of a client")
})
if err != nil { log.Fatal(err) }
send, err := mail.SMTP(os.Getenv("SMTP_URL"), os.Getenv("MAIL_FROM"), id.MailText("web")) // the module's words through your SMTP server (see Codes by mail)
if err != nil { log.Fatal(err) }
_, mailPlugin := mail.New(send) // contrib/mail: nobody can prove an address, so nobody can log in, without it
z0.Run(schema.All, id.Plugin(), mailPlugin, // the plugin brings the module's types; declare your own User, below, to add fields
    z0.WithSeed(seed), z0.WithKeyEncryptionKey(kek), // seed: the rules of your own resources; the module brings those of its own (docs/identity.md, "The first tables")
    z0.WithAuth("https://api.example.com", id.Verify, id.Issuer()))
```

The module works on the application's pool, which must be on the **primary**: the throttle counts its own commits, which a replica would not show yet. Where the application's is not, give `New`
a `*pgxpool.Pool` that is, in place of `nil`.

## Install the tables

The module's tables are Private resources of core (docs/schema.md, "Private resources"), in the schema `public`, named as the laws name them; its
plugin (`id.Plugin()`) declares them, so `migrate diff` writes them with the app's tables, and its one SQL file (`identity.SQL`, the functions in the
schema `identity` and the triggers that hold its state rules) after them. `examples/identity/z0/migrations` is a directory made that way. Every digest is
the lowercase hex SHA-256 of what it digests (`z0.DigestOf`), held to that form by a CHECK; a list is a String of names separated by spaces.

```
token        a token row: digest (unique), kind, family, actor_id → users, session_id → sessions, scopes, audience, auth_time, amr, expires_at, used_at,
             principal_kind, via, client_id, (provider) grant_id → oauth_grants and oauth_client_id → oauth_clients; its end is its soft delete
otp          a code mailed to an address: id_digest (unique), code_digest, user_id → users, email, purpose, attempts, expires_at, used_at, ...
mfa          the second factor: user_id → users (unique), secret (a Secret: sealed by core, through Tx.Seal and Tx.Open), last_step, failures, ...
recovery     the recovery codes of a person with a second factor on: user_id → users, digest (unique with the user), used_at
password     user_id → users (unique), hash (argon2id), changed_at
attempt      the throttle: key, at
proof_used   the used proofs of a door: digest (unique), expires_at
auth_request, registration, signing_horizon   the provider's
```

Each edge to a parent is `Cascade()`: the delete of a user, a session record, a grant or a client ends what names it, in its own statement. The start of
the app compares the database with the declarations and with the module's SQL file, and refuses to start on a difference, naming it.

## Users

The resource `users` is declared by the module, in `public`:

| Field | What it is |
|---|---|
| `email` | core's `z0.Email`, kept in lower case, unique, `Filter`: what a login matches |
| `email_verified_at`, `disabled_at`, `mfa_confirmed_at` | the module's, read-only; the last is set when a second factor is confirmed |
| `recovery_codes_left`, `authenticator_confirm_until`, `authenticator_locked_until` | the state of the second factor, Generated fields kept by a trigger. The last two are instants: one that has passed means not pending, not locked |

`email`, `email_verified_at`, `mfa_confirmed_at` and `credentials_changed_at` are `Immutable`: the API never sets them. The password hash is **not** a column of any resource.

**Who reads and writes.** The module's first table lets a person `GET` their own record and the owners all, and an owner in person end or open an account. The API never creates, changes or deletes users, in REST, batch or MCP.

**`id.CreateUser(ctx, email, true)`** (the last argument: the address is verified) makes a user the way the API would have (UUID v4, version 1, timestamps), so the API reads it like any other row.

- It needs the context of a request of the app: a handler's, a public path's or `App.Context`; not a Hook's, for a `Do` inside a Hook is refused.
- It makes the user as the module's handler, so the row `identity-writes-user` judges it.
  Its proofs and its factor are its own confirmed facts, `Handler.Confirms`: no row ([docs/identity.md](../../docs/identity.md), "The rows the module needs").

The module writes the table through its own pool. Each write by its handler leaves its outbox event ([docs/identity.md](../../docs/identity.md), "Events of the user").
An app that declares its own `Hook` on its `User` calls `identity.User{}.Hook()` in it.

**Add fields** by embedding: `type User struct { z0.Schema; identity.User }` with your own `Fields`. A
struct that embeds only `identity.User` has no `z0.Schema` in it, and `z0 generate` skips it without a word: always hold both.

### The address

A login matches `email`, which is the address in ASCII lower case (`identity.EmailKey` gives it, for a row or a query of your own). An address is refused unless it is printable ASCII: one `@`, a
dot-atom local part of at most 64 characters, a domain of letters, digits and hyphens with at least two labels, at most 254 bytes.
So bidirectional controls, zero-width and default-ignorable characters, fullwidth forms and lookalike letters cannot make two
spellings of one person, or one spelling of two. **Known limit: internationalized addresses (non-ASCII local part or domain) are
refused.** Accepting them needs NFC and a decision on punycode; it is left until an application asks.

## Passwords

argon2id, the OWASP floor `m=19456 t=2 p=1`, 16 bytes of salt, 32 of key, as a PHC string in `password.hash`. The parameters are constants, not options.

- **A new password** has at least `identity.password.min_length` (8) **characters**, at most 1024 bytes, no composition rule, and is not one of the 3000 most common ones.
- **A stored hash** is read with the parameters it carries, but only inside ceilings (memory 1 GiB, time 10, threads 16, salt and key sizes bounded): a hostile string is refused without being computed.
  A good login with a hash made with other parameters writes a new one (compare-and-swap, in a transaction of its own).
- **When it is made.** Before any transaction (a retried transaction would repeat it), at most 8 at a time; a request that finds no free slot in a second answers 503.
- **An unknown email**, a user with no password and a disabled user verify a dummy hash: same answer, same time class.

## Tokens and keys

Three kinds, told apart by the prefix, each followed by 32 random bytes in base64url. Only `sha256` of the whole token is stored.

| Prefix | What it is |
|---|---|
| `z0at_` | access (1 hour) |
| `z0rt_` | refresh (30 days unused, 90 days from the login) |
| `z0k_` | a key: a token a user makes for a script or an MCP client |

`POST /login` answers `{"access_token","token_type":"Bearer","expires_in","refresh_token","scope"}`.

- **The audience** names `Config.Resource` and `Config.Resource/mcp`.
- **The scopes** are every scope of the application, taken when it opens, or the ones of `WithScopes(...)` (with `WithScopes()` of no name a login has no scope to give, so no key can be made).
  A login's row keeps the list, and a key made with it takes from there. The login itself carries no names: the rows alone judge it, a new action of a later release too
  ("A new release and who is signed in" in [docs/identity.md](../../docs/identity.md#a-new-release-and-who-is-signed-in)).
- **The login.** The row keeps `auth_time` and `amr`, how it was proven: `["pwd"]`, `["email"]`, `["pwd","otp","mfa"]`, `["email","otp"]`. They are in `Claims["auth_time"]` (Unix seconds) and `Claims["amr"]`.

**The lifetimes** (`WithAccessTTL`, `WithRefreshTTL`, `WithReuseGrace`) are the defaults of the settings `identity.token.access_ttl`, `identity.token.idle_ttl`, `identity.token.absolute_ttl` and `identity.token.reuse_grace` (whole milliseconds), which `Plugin()` declares.
With `contrib/settings` wired, a stored value changes them live and wins over the option; without it the options are the values.

A refresh token is judged against the idle and absolute limits in force when it is used. So a lowered limit refuses the families past it at their next refresh and does not end them (docs/identity.md, "A limit is judged at the use of a refresh token").

**The account settings** are declared the same way (defaults and bounds: docs/identity.md, "Account settings"):

- `identity.signup.open` (without the provider only), `identity.login.allow_unverified`, `identity.password.min_length`;
- `identity.otp.ttl`, `identity.otp.attempts`, `identity.otp.digits`, `identity.otp.send_rate`;
- `identity.mfa.login_ttl`, `identity.mfa.login_max_failures`, `identity.mfa.confirm_ttl`;
- `identity.invitation.ttl`, `identity.proof.max_age` (with the provider only) and `identity.api_key.max_ttl`.

**Verify** (`id.Verify`, a `z0.Verifier`) takes an access token or a key. A refresh token and a token with another prefix are refused before
any query; otherwise one indexed `SELECT` by the digest, in the autocommit of the pool: no cache (a revoke stops a token at once), no wait for
an open write transaction, and a pool or context error is returned as it is (z0 answers 503, never anonymous). A token is valid while its row
is not revoked or expired and its user is not disabled or deleted (one statement: disabling a user stops all their tokens and keys).

`Claims["token_kind"]` is `"access"` or `"key"` (`"session"` at the pages of the application, `Identity.Session`), `Claims["token_id"]` the id of the row. `Principal.Kind` and `Principal.Via` are the ones the row stores (`principal_kind`, `via`), and a row with any other word is refused:

| Token | Kind | `Via` |
|---|---|---|
| a login's | `z0.KindPerson` | none |
| a key | the key's own `agent` or `service` | of an agent key, the key's id |
| a key made before the kind existed (a NULL `kind`) | `z0.KindUnknown`: it must be made again, see "Upgrading from v0.3.0" in docs/identity.md | none |

A key's `last_used_at` is written at most once a minute, never waiting for a lock, so a hot key is not a hot row.

**WithAuth's issuer**: `id.Issuer()` is `Resource + Prefix`; the module
serves no RFC 8414 metadata there, so a client that tries to discover an authorization server finds none until a module for that exists.
Next to an identity provider (the package [`oidc`](oidc/README.md)), dispatch on the prefix and never fall through, so an outage of one side is not a 503 of the other. The provider's token acts as the account a link names, never as a string of its own: wrap its verifier with `id.Linked`:

```go
linked := id.Linked(idp) // idp is oidc.New(...); a token whose (iss, sub) has no live link is z0.ErrInvalidToken
verify := func(ctx context.Context, t string) (z0.Principal, error) {
    if identity.Owns(t) { return id.Verify(ctx, t) }
    return linked(ctx, t) // Principal.Actor is the account's id, the same string id.Verify gives
}
```

A person makes the link themselves (`POST /users/{id}/begin_link`, then `POST /users/{id}/link`): "Sign-in through another provider" in [docs/identity.md](../../docs/identity.md). Call `Linked` before the app runs: until then both routes answer 404.

The token and the revocation have one address each, which the discovery document names.
Without an `Issuer` they are `POST {Prefix}/revoke` and `POST {Prefix}/token`. With one they are `POST /revoke` and `POST /token`, and there is nothing under the `Prefix`: a 401, as for every path that is none.

The token endpoint takes the form body `grant_type=refresh_token&refresh_token=...[&resource=...]`: 200 as the login, `Cache-Control: no-store`.
A refusal is 400 `{"error":"invalid_grant"}`, for an access token or a key at `/token` too. Two others leave the refresh token unused:

- `invalid_target`: a `resource` that is not an audience of the token.
- `invalid_scope`: at a login's refresh, a `scope` that is not the token's own list (leave `scope` out); at a client's, one it was not granted.

- **The new pair** is in the same family with the parent's audiences, never more, and the scopes the application has today (a client's: what was consented to, never more), and **copies `auth_time` and `amr`** (a refresh is not a login).
- **One transaction, one conditional `UPDATE`**: of eight clients that refresh one token at once, one wins.
- **A token presented again after it was used**: inside the grace (`WithReuseGrace`, 10 s, at most 60) it is only refused and the family lives; after it, the whole family is revoked (the signal of a stolen token).
  Only an authenticated confidential client has that grace: a public client's family and a login's end at once.
- **The grace never returns the pair of an answer that was lost.** It is for two refreshes that race, so a client refreshes one at a time (single flight) and logs in again when it lost an answer.

**Send no `Authorization` header to `/token` or `/revoke`**: the token goes in the form, and a header there is a client's `Basic` or it is 401 `invalid_client`.
A public client names itself by `client_id` in the form or by `Basic` with an empty password (not one of a metadata document, which sends no header), and a secret from it is 401 (without `Config.Issuer`, the revocation ignores it).

The revocation takes the form body `token=...`: 200 `{}` for a token that is none or unknown (RFC 7009), 400 `invalid_request` for a missing or empty token. A client authenticates
as at `/token` (`client_id`, and its secret) and revokes only the tokens it was issued (a token issued to another party is 400 `unauthorized_client` and untouched); a request that names no client revokes a login's token or key. A refresh
token ends its family, an access token of a client that token only, one of a login its family; a key is deleted. It answers 503 when the write failed. With

**With the provider on**, core's `GET /oauth_grants?expand=oauth_client` and `DELETE /oauth_grants/{id}` list and end the person's consents, and `GET /account` is the page for the same (docs/identity.md).

- A person ends their other logins with `POST /users/{id}/end_other_sessions`. The app's `user` table needs the row `identity-own-user`, which admits `change_password` and `request_email_change` too.
- The page ends a session as the handler `identity` for the person: its row is one of `session` (`$request.handler` `identity`, kind `person`), and `$request.auth_age` is not set there.

The revoke route is public (no `Authorization`), described in `/openapi.json` (with a token, like every path under `WithAuth`),
and its body is a declared form (the members of RFC 7009 §2.1, each bounded; an unnamed member is ignored, an over-long one is 400 `invalid_request`) of at most 16 KiB; the query string is never read.

A key is made by core's create, `POST /api_keys` `{"name","kind":"agent"|"service","scopes":"a b","audience":"x y","expires_at"?}` (`scopes` and `audience` are strings, the names separated by spaces), and a pending one is activated by `POST /api_keys/{id}/activate`.
The answer is 201 `{"id","digest","prefix","kind","status",...}`; **the key is in the member `digest` of this answer only**.

- **`kind` is required** (a missing one is a 422 naming `/kind`, `person` or another word a 400): the person who mints says whether the key is for an AI agent or a machine service.
- **The Hook of `APIKey` wants an access token of a person's own login.** A key of any kind, a connector's token, a refresh token, an IdP token or a `z0.Do` of a module cannot make one: 403, after the rows.
  An agent or a service with an access token of its own makes a key of its own kind alone, `pending` until a person activates it.
- **The login must be of the last 10 minutes** whatever the table says (a row `login-required` below, on `$request.auth_age`, may only tighten it).
  An older session, **a refreshed one included** (a refresh copies `auth_time` and never renews it), gets the 401 step-up `insufficient_user_authentication`, held until the rows allow. So a stolen session cannot mint a key that outlives it.
- **The key's user is the caller's** (the Hook sets the edge `actor_id`): a body that names it is a 422 `hook_refused` (`generated`).

**Within the caller's token.** The trigger `api_keys_minter_check` refuses scopes and audiences beyond it in the write's transaction (422), and a minter whose token is gone. It reads the caller's token inside that transaction, so a revoke or a reset that committed first stops it.

**The life.** `WithMaxKeyTTL(d)` caps it: the default of the live setting `identity.api_key.max_ttl`, 90 days; `0` is no cap, and then a key may never expire.
A key with no `expires_at` gets `now + d` (and the rows judge it with that end), one that asks for later is a 422.

The claims `token_kind` and `token_id` are trusted only because the row they name has the actor of the
Principal (the trigger): a Principal of another verifier (an identity provider copies every claim of its JWT) that carries them gets no key. How many live keys a user may hold is the row `key-limit`. The create and the activate are
core's routes, so `/openapi.json` lists them with the scopes `api_keys:create` and `api_keys:activate`. The row records `minted_by_session`, the session (the family of tokens) that made it: **informational**; revoking that session (a
logout, a reuse alarm) does **not** revoke the key. Delete the key to stop it.

The keys are the resource `APIKey` (`/api_keys`, the explorer is its UI). Under the usual rows of `api_key` a user reads and lists their **own**, and renames (`name`) and deletes them.

- That takes a token that holds `api_keys:patch` or `api_keys:delete`: a key with only `notes:read` cannot change its owner's keys (403, core's check). With no policy the resource is closed.
- The API changes nothing else of a key and restores none, so a deleted key stays deleted.
- `scopes` and `audience` are lists separated by spaces. The key itself is in no column of it (the column `digest` is its hex SHA-256).

**The first tables** come with the module, in force from the first start; `tables.go` has each row with its reason, and [docs/identity.md](../../docs/identity.md#the-first-tables) what they let through. An entry of
the application's seed marked `extend` adds rows to one, and a table of its own takes the place of one.
The rows judge; the code keeps the limits above (the kind, the scopes and audiences within the caller's, the end).

**The app's hourly prune** (the `Prune` of the module's plugin: nothing to call, no cron) never deletes a live token. It:

- ends the tokens that have expired, one statement for each table;
- deletes, as a z0 delete does (a new version and the row kept), the expired keys, and any key, link or grant at or below its owner's cut. That is a backstop: every cut deletes them in its own transaction;
- deletes the unused registered clients, by the engine as the module (a provider's prune needs a row for it, which the module's table has);
- erases at once the client metadata documents nothing stands on;
- ends the session records whose family has lapsed;
- runs the scheduled rotation of the signing keys (`identity.signing_key.rotate_every`).

A client's delete ends its secret and every live grant of it (cascades, whatever their number). A user's delete ends their sessions, links, keys and grants, each judged by its own rows (docs/identity.md, "Deleting a user").

**For flows that ask for a recent login** (a password change, a mail change): a key's Principal has no `auth_time` and no `amr`, so treat a missing `auth_time` as stale and refuse `Claims["token_kind"] == "key"`.

**Not here**: cookies, JWTs, a cache, dynamic client registration, key lineage, Basic authentication. A password reset
(`revokeAllOf`: access, refresh and keys) and a change (`revokeOthers`: every session but the caller's, keeps keys) are written and tested
here and wired by the password reset and change flows.

## Provider keys, JWKS and the first user

`Config.Issuer` (with the app's `z0.WithKeyEncryptionKey`, under which core seals the private keys), `WithSigningAlgorithms`, `WithJWKSMaxAge` and `WithRetiredKeyWindow` turn on the signing keys, `/.well-known/jwks.json`, the RFC 8414 document and `Identity.Sign`.
The guide is [docs/identity.md](../../docs/identity.md#the-provider-keys-the-jwks-and-the-first-user).

- **The keys** are the resource `SigningKey`, table `signing_keys`, migrations `20261203000003` and `20261203000004`.
- **Through the API**: `POST /signing_keys` and the actions `rotate` and `retire` (only as the step of a rotate).
  The trigger of `signing_keys` and the horizon `signing_horizon` hold them (migrations `20261212000000` to `20261214000000` and `20261216000000`).
- **The settings**: `identity.signing_key.jwks_max_age`, `identity.signing_key.retired_window` and `identity.signing_key.rotate_every`, which makes the hourly prune rotate on a schedule; 0 is off.
- **The JOSE code** (RS256 and ES256 on the standard library, a verifier whose algorithm the caller pins and the key decides) is `internal/jose`.

**There is no operator and no command** (`identity.AddUser` and `cmd/z0identity` are gone).
The first person of a closed app is the owner the deploy declares by address (`Z0_OWNER`, `init --owner`), made by the start, unverified, through the engine.
The rest is an admin's rows (`admin-writes-clients`, and the admin's actions: [docs/identity.md](../../docs/identity.md), "There is no operator").

## The authorization server

With `Config.Issuer`, `id.Session()` is the session of the pages of your application. This puts the module's sign-in in front of z0 UI (docs/identity.md, "The pages of your application"):

```go
ui.New(schema.All, ui.WithSession(id.Session()), ui.WithLogout("/end_session"), ui.WithAccount("/account"))
```

The module serves the pages for a forgotten password (`/forgot`), an account to make where the client is open (`/signup`), the link of an invitation (`/invitation?token=&client_id=`) and a person's own account (`/account`, `/account/password`) too.

With `Config.Issuer` the module also serves `GET /authorize`, `/login`, `/consent` (pages, replaceable with `WithPageHandler`) and `POST /token` at the host root, for the clients of the resources `OAuthClient` (`oauth_clients`) and `OAuthGrant` (`oauth_grants`).
The whole description, with what is not supported, is [docs/identity.md](../../docs/identity.md) "The authorization server".

**The kinds of client:**

- **Declared by the deploy**, as a seed record (`{"name", "resource": "oauth_client", "record"}` of `z0.WithSeed`): the module makes it once, at the first install. A client made through the API is public in the shipped rows.
  `trusted`, `pkce_required` false and a `person` ceiling are judged by the rows of the app.
- **Confidential.** Its secret is the row of the Digest resource `OAuthClientSecret` (`oauth_client_secrets`), which the app lists beside the others. z0 draws and shows it once.
  A person's `regenerate` replaces it and keeps the old one for `identity.client.secret_overlap`, 1 hour by default.
- **A machine** is a confidential client with an `actor`, made through the API: it gets tokens by `client_credentials` ([docs/identity.md](../../docs/identity.md) "Machines").
- **A resource server** is a confidential client with a `resource` (an https address): tokens may be issued for it, and it asks about them at `POST /introspect` (RFC 7662; docs/identity.md).
- **One that makes itself known**, by two settings-gated ways, both off by default: `POST /register` (RFC 7591: `identity.registration.*`),
  and a `client_id` that is an https address read as a Client ID Metadata Document (`identity.client_metadata.*`, the migration `20261205000000`). See "Clients that make themselves known" in [docs/identity.md](../../docs/identity.md).

**A multi-factor login** is asked with `acr_values` (RFC 9470): the `acr` claim, `acr_values_supported`, the error `unmet_authentication_requirements`,
and `amr`, `auth_time` and `acr` at `/introspect` for a token of a login; migration `20261215000000`.

**The end of a browser session**: `POST /logout`, and `GET` and `POST /end_session` (OpenID Connect RP-Initiated Logout 1.0: [docs/identity.md](../../docs/identity.md) "Logout").

**The settings**: `identity.provider.code_ttl`, `identity.provider.request_ttl`, `identity.browser.idle_ttl`, `identity.browser.absolute_ttl`, `identity.throttle.attempts`, `identity.throttle.window`, `identity.provider.authorize_rate`,
and the caps of a public client's tokens `identity.token.public_access_ttl`, `public_idle_ttl`, `public_absolute_ttl`.

**The migrations** are `20261204000000`, `20261204000001` and `20261204000002` (the last two `atlas:txmode none`). `20261212000000` and `20261213000000` keep a key row from ever being deleted and its `published_until` from changing.

**Keep two constraints.** The resources declare them, and `migrate check` finds them by what they enforce:

- `signing_keys_one_live`, a deferred exclusion constraint: one active and one next key for each algorithm, checked at commit so that a rotate can retire and activate in one transaction.
  It is written by hand, migration `20261213000000`. A second next key is answered 409 `unique_conflict`.
- the unique index of `oauth_grants` on a person, a client and a resource: one live grant for each, for a consent is for one resource.
  The migrations `20261219000000` to `20261219000002` revoke a live grant of several resources, who consents again, build it and drop the index of the pair, `oauth_grants_one_live`.

## Login and signup

`POST /login` `{"email","password"}`: 200 `{"access_token","token_type":"Bearer","expires_in","refresh_token","scope"}` or 401 `invalid_credentials` with the **same**
body for a wrong password, an unknown email, a disabled user and an unverified one; 429 `too_many_attempts` with `Retry-After`; 503
when a decision cannot be made (a database error: the module fails closed, it never admits what it could not count).

A write that kept clashing for the whole retry budget (2 s, or the request's deadline) answers 409 `contention`; one whose COMMIT was lost answers 503 `outcome_unknown` with no `Retry-After`
(it may have been written: look before you send it again): both as core does. `/token` and `/revoke` keep the OAuth `temporarily_unavailable`.

**A login needs a verified email** (`email_verified_at` set) unless `Config.AllowUnverifiedLogin`. Without that, whoever signs up
first with someone else's address and a password of their own would own the account the owner meets later. `CreateUser(ctx, email, true)` is for an address your
application already knows belongs to the user. `AllowUnverifiedLogin` removes that protection: turn it on only when no one can sign up with an address they do not own. A user your application makes with
`CreateUser` has **no password**: it cannot log in with one (the answer is the same 401) until a later flow sets one.

`POST /signup` answers 202 `{"challenge","expires_in"}` for a new address **and** for a taken one, with the same statements and the same time, no second user and no change to the first.

- **When it is there**: only with `SignupOpen` or, with the provider, through a client whose mode is `open`, named by the `client_id` of the body. Otherwise it is 404 `no_such_path`.
- The body carries a password or another provider's `proof`, exactly one.
- The new user is unverified, and gets a verify code through the mail plugin (see below). The owner of a taken address gets a message with no code (`account_exists`).

## Codes by mail

The module writes each message as a record of the resource `mail` (the plugin [contrib/mail](../mail/README.md), listed in your app, with the two rows of
docs/identity.md "The rows the module needs"), and the plugin's handler hands a `mail.Message{ID, To, Purpose, RecordID, Code, Locale, ExpiresIn}` to the `Transport` you gave `mail.New`:
`mail.SMTP`, or a function of your own over the API of a provider. `id.MailText(client)` gives the words, in English, of every purpose; `client` is the `client_id` of the link in an
invitation, which leads to the page of `Config.Issuer`. Words of your own, for one purpose or by `m.Locale`, are a function that calls it for the rest
([docs/identity.md](../../docs/identity.md#mail)).

**A text of your own for a verify, a reset or a change must, as the module's does, say what the code is for and end with "if you did not ask for this, ignore this message".**
Anyone can make the module send a code to any address, and that line is what stops the owner of the address from reading it out to a stranger who asks for it (the one social path left).

The module's handler writes the record in a goroutine **after** the commit that made the challenge, with a time limit of a minute.

- The answer to the client never waits for it and never depends on it.
- A failed write and a panic are logged: the purpose and the error text, never the code or the address. A crash between the commit and the write loses one mail and the user asks again.
- From the write on, the plugin delivers with retries and wipes the code (`code` is a Secret: it is in no answer, event, audit row or outbox row).
- With no mail plugin no code is sent. **Never log or store `m.Code`.**

A code is 8 digits (`identity.otp.digits`) from `crypto/rand`, valid 10 minutes (`identity.otp.ttl`), bound to a 256-bit **challenge** that the client holds. The table keeps two
digests (SHA-256 of the challenge, SHA-256 of the challenge and the code): a dump of it is of no use. Sends are throttled before
anything is made: a pair (email, address) 5 per hour, an email 20 per hour, an address 50 per 15 minutes, shared by `/signup`, `/otp`
and `/email`, and the same for an address that has no user. A later send never cancels an earlier code.

- `POST /otp` `{"email","purpose":"verify"|"reset"}`: 202 `{"challenge","expires_in"}` for **every** address. Only a user who can use
  the code gets the mail (`verify`: an unverified user; `reset`: any live user); for any other address the same row is made with no
  user, so no code can complete it. A verify code can never log in a user who is verified.
- `POST /otp/verify` `{"challenge","email","purpose","code"}` and, for a reset, `"password"` (a new one: see Passwords).
  - **The guess.** ONE statement counts and judges it: at most 3 judged per challenge, one success, bound to the challenge, the address and exactly the purpose.
    Every refusal (wrong, used, expired, another address or purpose, no user) is the same 401 `invalid_code`; 429 after 5 guesses of a pair.
  - **`verify`** marks the address verified and answers a login: 200 with a pair of tokens, method `email`; 401 `mfa_required` for a user with a second factor.
  - **`reset`** sets the password, verifies the address, revokes **every** token and key, ends every other open code and answers a login, or 401 `mfa_required` for a user with a second factor: an authenticator, the passkeys and the recovery codes stay.
  - **`change`** swaps the address of the user who asked for it (stored in lower case, as core's Email keeps it; 204, no session) and tells the **old** address.
    If another user has the address by then it is a 409 `email_taken`, after the proof, and the code is spent.
- `POST /users/{id}/change_password` `{"current"?,"new"}` answers 204. It is an override of the action `change_password`, judged by the row `identity-own-user`.
  - Bearer, an access token of the module: a key, a token issued to a client or a refresh token is refused. `{id}` is the caller's own, any other is 404.
  - It needs the current password OR a login within the last 10 minutes (`auth_time`, which a refresh copies and never renews; a token with none is stale).
    Else it is 401 `insufficient_user_authentication`, the step-up of RFC 9470 with `max_age="600"`. A user with no password sets one this way when the login is fresh.
  - It sets `credentials_changed_at` as a reset does (Lean `credReset`), so the user's API keys, OAuth grants and links to other providers' sign-ins made before it end.
  - It revokes the user's **other** sessions (the caller's family stays), ends the user's open codes and tells the address (`password_changed`). The authenticator, the passkeys and the recovery codes stay, as at a reset.
- `POST /users/{id}/request_email_change` (Bearer, access token; the override of `request_email_change`, the same row and the same id rule) `{"email","current"?}`, the same freshness rule: 202 `{"challenge","expires_in"}` whether the new
  address is free or taken (for a taken one the row has no user and no mail is sent). The code goes to the NEW address; `POST /otp/verify`
  with purpose `change` completes it, but only while the session that asked for it is alive.
- `POST /users/{id}/begin_link` and `POST /users/{id}/link` are the overrides of the actions `begin_link` and `link`, judged by the rows; 404 until `Linked` was called.
  - Bearer, an access token of the person's own login, as `change_password`. Both want the current password or a login within the last 10 minutes.
  - `begin_link` `{"current"?}` answers 202 `{"challenge","expires_in"}`, the nonce once.
  - `link` `{"proof","current"?}` verifies the provider's token (`proof`; any provider given to `Linked`) and answers 201 `{"login_identity_id"}` of the new `login_identity`, then mails the address (`login_linked`).
  - A refused proof is 401 `invalid_proof`, a pair that is linked already 409 `unique_conflict`. The person needs no row that lets them get their own user: the module writes the link as its handler for them.

**The pre-hijack.** Whoever signs up with someone else's address and a password of their own must not keep an account the owner then
proves. So the proof of an address that was not verified, by any code except the one the sign-up answered and except a change of address (the one who asks for it is logged in and proves the NEW address, so a change clears nothing and ends only the other open codes), deletes the password set before
it, revokes every token and key and ends the open codes. The sign-up's own challenge (held only by whoever signed up, who set the
password) keeps the password: that is the honest path. A reset replaces the password anyway.

**Invitations:** `Invitation{}` (in `Resources()`) and the mail plugin (docs/identity.md, "Invitations").

- The inviter creates a record, the module mails the token, and the seed flow `identity_invitation` expires an unanswered invitation.
- `POST {Prefix}/invitations/accept {token}` makes the verified user (204, no session, no role).
- The module's first table has the row by which it mails and the rows by which an owner creates, reads and revokes one. Whoever else may is a row of yours.

**Not built:** login by code, roles, just-in-time user creation, rate limiting in front of the module.

## The second factor

TOTP, passkeys and one set of recovery codes for the person, asked on every path that ends in a login.

A person manages their factor with four overrides of the user, `POST /users/{id}/enrol_authenticator`, `confirm_authenticator`, `remove_authenticator` and `regenerate_recovery_codes`, and reads its state on the user.
Only a person's own login may; `confirm_authenticator`, `regenerate_recovery_codes` and `add_passkey` answer `recovery_codes`.

The routes, the answers, `amr`, the written deviations and the admin's reset of a factor (`reset_factors`) are in [docs/identity.md](../../docs/identity.md#the-second-factor).

There is no command: the end of a person's sessions is the admin's action `end_sessions` (with `reset_factors`, `disable` and `enable`: `POST /users/{id}/{action}`, judged by the admin's rows), and the rewrap after a change
of the app's key encryption key is core's `rewrap` command (the second factors and the signing keys are both core's Secrets); both, the lockout, the security events and the cryptographic inventory are in [docs/identity.md](../../docs/identity.md).

## The throttle

Each attempt writes one row per key to `attempt` in a statement of its own (a blind insert, committed before anything else of the attempt), and then a read-only transaction
counts the rows of each key in the window (`at >= now() - window`, closed); the attempt is admitted iff the count is at most the limit, so
under any interleaving at most the limit are judged.

| Key | Limit |
|---|---|
| (email, address) | 5 per 15 minutes |
| address (an IPv4 address as is, an IPv6 cut to its /64) | 50 per 15 minutes |
| account | 100 per hour, charged only for an attempt that passed the first two, so a stranger already refused cannot use up the owner's budget |

- **A success is not counted.** A good login is counted like a bad one while it is judged (the row is written before the password is known). Once its password is verified the success deletes the rows it wrote, by their ids (one statement at `READ COMMITTED`).
  A failure never takes a row back. A refused attempt costs no hash.
- **The two reads of a login** (the count and the account) are `REPEATABLE READ READ ONLY`: one snapshot, taken after the insert committed, and they wait for nothing.
  A `DEFERRABLE` read would wait for every open serializable write of the whole server, and a `SERIALIZABLE` one would fill PostgreSQL's SSI conflict pool under a flood.

The module chooses the isolation of each transaction for its case, and each choice names the anomaly it rules out and has a test.

| Transaction | Isolation |
|---|---|
| a write that decides by reading across rows: an issue of tokens, a redemption or rotation, a revoke, a sign-up, a credential change. They read the table of session, the family, the grant, the user | `SERIALIZABLE`, retried after a serialization failure or a deadlock and once after a unique or exclusion violation |
| a page or a count that writes nothing: this count, `GET /account`, and `GET /jwks` when the max-age it announces is the one last seen | `REPEATABLE READ READ ONLY` |
| a write that reads nothing it decides by: the logout, the touch of a browser session, the store of an authorization request | `READ COMMITTED`, begun by name and run again after a deadlock |
| the writes of the table of this throttle | `READ COMMITTED`, one statement each |

- **The logout** is one end of the session's token by its digest, and the store of an authorization request a blind insert of a fresh digest.
  **The touch of a browser session** is one conditional update that re-checks the session on the row's latest version, after the table of `session` was asked in a read of its own.
- **A token, a code or a key that is no row at all** (a guess) begins no transaction: one point read says so, and the miss is counted.
- **The writes of this table** are the insert, the delete that takes a success's rows back and the prune, with `synchronous_commit` on for the insert. The insert reads nothing, so there is no read-then-write anomaly for `SERIALIZABLE` to rule out.
  Run at `SERIALIZABLE` a flood of them made PostgreSQL abort other users' writes as pivots (40001) while a long transaction was open. Nothing reads the table at `SERIALIZABLE` (a test keeps it so, as for `z0_outbox`).
- Rows older than two hours are deleted by a goroutine every minute; `Close` stops it.

The address is `RemoteAddr`. Behind a reverse proxy set `Config.TrustedProxies`: for a request that arrives from one of them the address is
the first hop of `X-Forwarded-For`, from the right, that is not a proxy. Without it a header is never read.

Known limits: a refused attempt still writes two rows (fsynced), so put an ordinary rate limiter in front of the two routes; a holder of a whole IPv6 /48
can rotate its /64s past the address key (the pair and account keys still hold).

## What the module does not do

- It writes `users` and `api_keys` with its own SQL, not through z0's write path. Such a write leaves **no outbox event**, runs **no Hook** of the app, and leaves
  `created_by` and `updated_by` of a user as they were (a user the module makes has them empty; a later z0 write sets them).
- It knows the columns of its own `User`. An app that adds a **required** field to its embedded `User` (a column that is NOT NULL and has no default) makes every
  sign-up and every `CreateUser` fail, as a 503, until the field has a default: give the column a `DEFAULT` in the migration, or make the field optional. `TestARequiredFieldOfTheAppBreaksSignupUntilItHasADefault` measures it.
- Routing the module through the write path, so that these writes emit events, run Hooks and are seen by later tables on a write, is planned.

## Tests

`go test ./...` needs PostgreSQL 18 (`Z0_TEST_PG`, default `postgres://z0:z0@127.0.0.1:5464/postgres`); each test makes a database of its own and the
tests fail when none answers.
