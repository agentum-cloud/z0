# Users, login and API keys: `contrib/identity`

`contrib/identity` gives an application its users: they sign up with an email and a password, prove the address by a code in a mail, log in, and mint API keys for scripts and AI agents.
It has refresh and revoke, a forgotten password, a change of password and of address, and a throttle that stops guessing.

It is a module of its own (`github.com/agentum-cloud/z0/contrib/identity`, Experimental), so z0 depends on no password library.
It issues its own opaque bearer tokens, which `z0.WithAuth` verifies: [auth.md](auth.md) says what z0 does with them.

- `examples/identity` is the whole thing in one app, and `e2e_test.go` beside it walks every flow against a real PostgreSQL and a real `/mcp`.
- The module's [README](../contrib/identity/README.md) holds the details that decide a design: hash parameters, the rules of the email key, the tables, the throttle's queries.

**Not in it** (each is later, none is promised): roles and groups, just-in-time creation of users from an identity provider, login by a code with no password, internationalized addresses,
and mails in HTML or in another language than English (see "Mail" for words of your own).

**Not in it, and use something beside it:** SAML and SCIM (your identity provider through OpenID Connect, [roadmap.md](roadmap.md)), codes by SMS,
and a button on the login page for another provider, such as "Sign in with Google" (an account is linked instead: [Sign-in through another provider](#sign-in-through-another-provider)).
The sign-in pages are in English. Invitations and codes need a mail server of yours ([Mail](#mail)). No third party has audited it ([threat-model.md](threat-model.md#what-z0-does-not-do)).

**On this page:**

| To | Read |
|---|---|
| add the sign-in and let the first people in | [Install](#install), [The first tables](#the-first-tables), [Mail](#mail) |
| call the API | [The flows](#the-flows), [The second factor](#the-second-factor), [Tokens and keys](#tokens-and-keys) |
| say who may sign up | [Sign-up modes of a client](#sign-up-modes-of-a-client), [Invitations](#invitations), [Sign-in through another provider](#sign-in-through-another-provider) |
| let other programs sign people in | [The authorization server](#the-authorization-server) |
| write rows of your own | [Under a policy engine](#under-a-policy-engine), [The rows the module needs](#the-rows-the-module-needs), [Scopes in a row](#scopes-in-a-row) |
| run it | [Security notes](#security-notes), [Security events](#security-events), [Retention of identity data](#retention-of-identity-data), [Operations](#operations) |

The client list can include clients with other return addresses. The account page shows a setup command only when every address is supported and the command's callback matches.

## Install

Two lines of your `main.go` add the sign-in and the mail, and one says who decides who somebody is:

```go
address := "https://api.example.com" // where clients reach the app: the audience of its tokens
id, err := identity.New(ctx, nil, identity.Config{
	Prefix:     "/auth", // /auth/signup, /auth/login, /auth/otp ...
	Resource:   address,
	SignupOpen: true, // off (the default): nobody signs up. With an Issuer, a client's mode says it: "Sign-up modes of a client", and invitations are mailed
})
if err != nil { log.Fatal(err) }
send, err := mail.SMTP(os.Getenv("SMTP_URL"), os.Getenv("MAIL_FROM"), id.MailText("")) // any SMTP server, in the module's words; with an Issuer, the client_id an invitation is accepted through: see "Mail"
if err != nil { log.Fatal(err) }
_, mailPlugin := mail.New(send)
kek, err := hex.DecodeString(os.Getenv("APP_KEK")) // 64 hex digits, kept out of git: the codes and the signing keys are sealed in the database under it
if err != nil { log.Fatal(err) }
z0.Run(schema.All,
	id.Plugin(),
	mailPlugin,
	z0.WithAuth(address, id.Verify, id.Issuer()),
	z0.WithKeyEncryptionKey(kek),
)
```

`go run . migrate diff sign-in` writes the tables of both modules and their SQL into your next migration; apply it with your tool. For an empty [protected database](deploy.md) install the platform first and apply files as migrator.
Only on one login with `Z0_PROTECTED` unset does `go run . ddl` give the whole database.

- **The rules of the accounts, the keys, the logins and the mail come with the modules:** ["The first tables"](#the-first-tables). You copy none of them.
  An owner changes one as any other rule.
- **Who may use your own resources** is no part of the program: they are closed until an owner has chosen a rule for each ([policy.md](policy.md#the-first-policy)).
- **An application that runs already** adds the lines too: the first start with them puts their tables in force ([plugins.md](plugins.md#the-first-tables-of-a-plugin)). `Z0_OWNER`
  is an address of mail from then on. With an `Issuer` there is one step more: "The pages, added to an application that runs already", below.
- **A field of your own** on the user: `type User struct { z0.Schema; identity.User }` in your schemas takes the place of the module's. Hold `z0.Schema` as well,
  or `z0 generate` skips the type.
- **The pages** of a sign-in, an account, an invitation and an authorization server for other programs come with `Issuer: address` in the `Config`: "The authorization server".
  [z0 UI](ui.md) stands behind them.
- **The pool and the scopes** are the application's: the module is given both when the application opens. Give `New` a pool in place of `nil` only when the application's own is
  not the primary, and `identity.WithScopes` only to keep a scope out of every key and client ("Scopes in a row").
- Next to an identity provider you have, dispatch on the token's prefix (`identity.Owns`): see the [README](../contrib/identity/README.md) of the module.

`examples/identity` is the whole of it in one file, with z0 UI.

**The pages, added to an application that runs already.** Give `identity.New` the option `identity.WithOwnClient("web")` and give `id.MailText` the same id.
The provider makes the client on start. When the module is new to this installation, the start puts `identity_invitation` in force.
Without it invitations are mailed and accepted, and one that nobody answers is never marked `expired`.

An owner who wants a separate client for another program signs in with `POST /auth/login` and sends `POST /oauth_clients`.
Here anyone may sign up through Notes. Choose `closed` to admit nobody new. The answer gives its `client_id`.

```json
{"name": "Notes", "redirect_uris": ["https://app.example.com/cb"], "allowed_scopes": "openid", "signup_mode": "open"}
```

**The first people.** No command makes a user, and nothing should write the module's tables by SQL.

1. Start the app with `Z0_OWNER=you@example.com` and mail that works. While you try the app, a Mailpit will do, an SMTP server with a web inbox and no account
   anywhere: `examples/identity/compose.yaml` has one, at `SMTP_URL=smtp://127.0.0.1:1025`.
2. The owner has an account now, and no password. With the pages (`Config.Issuer`): "Forgot your password?" on the sign-in page. Without them:
   `POST /auth/otp` with `{"email": "you@example.com", "purpose": "reset"}`, then `POST /auth/otp/verify` with the `challenge` of the answer, the `code` of the mail,
   the same `email` and `purpose`, and a `password`. Until the owner has done it, every start logs a warning.
3. The others come by an invitation of the owner, or sign up where that is open: "Create an account" on the sign-in page, or `POST /auth/signup`, then `POST /auth/otp/verify` with the purpose `verify`.

### Inviting more people

The owner opens **Invitations**, chooses **New invitation**, gives an address and presses **Send the invitation**.
Repeat for each person. Each follows the link in the mail and chooses a password.
Once a person accepts, they have an id that a team or role can name.

## The flows

Paths are under `Config.Prefix`. A JSON route reads its body through its declared `z0.Body`, which is also the route's OpenAPI schema, before anything is counted or judged.

### What a refused request gets

A fault gets the status and the code core gives the same fault, as a problem with `Cache-Control: no-store` and the faults in `errors[]`.

| Answer | When |
|---|---|
| 400 `invalid_body` | not one JSON object, or data after it; a JSON `null` too, as in core |
| 400 `invalid_record` | a member the route does not take, one of the wrong type, or a value it refuses: too long, too short, not the shape of a code |
| 404 `no_such_path` | `/signup` while `SignupOpen` is off, or, with the provider, through a client whose mode is not `open` |
| 409 `contention` | a write kept clashing until the next pause no longer fitted before the retry budget (2 s) or the request's deadline |
| 413 `body_too_large` | a body over the size its members bound; for `/login`, `/signup` and `/invitations/accept` over 16 KiB, wherever the excess lies, trailing white space included |
| 415 `unsupported_media` | a `Content-Type` that is not `application/json` |
| 429 `too_many_attempts` | a throttled route, past its limit; with `Retry-After` |
| 500 `internal_error` | a token that could not be issued |
| 503 `outcome_unknown` | the COMMIT was lost; with no `Retry-After`: it may have been written, so look before you send it again |
| 503 `timeout` | a write whose first try alone spent the budget; with `Retry-After: 30` |
| 503 `unavailable` | any other failure of the database, and a throttle decision that cannot be made: the module fails closed |
| 503 `unavailable`, with `Retry-After: 1` | all 8 hash slots stayed busy for a second; send the request again |

- None of the four refusals of a body (415, 413 and the two 400) counts against a throttle.
- **A request that needs a hash** is a sign-up, a login, a password or address change with the current password, or a reset. When no slot is free, no code was judged and none of its 3 guesses is spent.
  The throttle counted the request, as it counts any attempt.
- The rules of `contention`, `timeout` and `outcome_unknown` are core's own and not a copy: the module's writes run by core's internal transaction runner.
  A deadline that falls inside the BEGIN, or inside a pause that fitted, gives the context's own error.

**The actor of a write.** On the routes that need a token, a write carries the actor of the request as the setting `z0.actor`.
A trigger or a row-level security policy of the app reads it with `NULLIF(current_setting('z0.actor', true), '')`.
On the public routes (sign-up, login, reset) there is none: nobody is authenticated yet.

**`/token` and `/revoke` speak OAuth.** They keep the shape of RFC 6749 on purpose, as the clients of that protocol expect: form bodies, `{"error": "invalid_request"}` and the like, 400, and 503 `temporarily_unavailable`.

One deviation: these two answer a throttle (429) and a database that cannot answer (503) with `temporarily_unavailable`, the authorization endpoint's code (RFC 6749 §4.1.2.1), and `Retry-After`.
None of the error codes that §5.2 lists for the token endpoint fits those two. The status and the header are what a client acts on.

### The routes

The token and the revocation have one address each, which the discovery document names.
Without an `Issuer` they are `POST {Prefix}/revoke` and `POST {Prefix}/token`. With one they are `POST /revoke` and `POST /token`, and there is nothing under the `Prefix`: a 401, as for every path that is none.

| Route | Takes | Answers |
|---|---|---|
| `POST /signup` | `{email, password}` (a new password: see "Passwords") or `{email, proof}` (another provider's token: see "Sign-up modes of a client"), exactly one of the two; with the provider also `client_id` | 202 `{challenge, expires_in}`, the same for a new address and a taken one. The refusals: "A sign-up", below |
| `POST /otp` | `{email, purpose: verify or reset}` | 202 `{challenge, expires_in}` for every address; only a user who can use the code gets the mail |
| `POST /otp/verify` | `{challenge, email, purpose, code}`, and `password` for a reset | `verify` and `reset`: 200 with a login; `change`: 204. The refusals: "A code", below |
| `POST /login` | `{email, password}` | 200 `{access_token, token_type, expires_in, refresh_token, scope}`. The refusals: "A login", below |
| `POST /token` | form `grant_type=refresh_token&refresh_token=...` | 200 a new pair (the old refresh token is used up), with an `id_token` for a family that holds `openid`; 400 `{"error":"invalid_grant"}`, `invalid_target`, or `invalid_scope` for a `scope` the token does not take ("[A new release](#a-new-release-and-who-is-signed-in)") |
| `POST /revoke` | form `token=...`, and for a client `client_id` (and its secret) as at `/token` | 200 `{}`, also for a token that is none or unknown (RFC 7009); 400 `invalid_request` without a token; 400 `unauthorized_client` for a token issued to another party: see "Revocation"; 401 `invalid_client` for a client that does not authenticate; 429 past `identity.revoke.rate` |
| `POST /api_keys` (core's create, not under `Prefix`), `POST /api_keys/{id}/activate` | Bearer access token of a person's login; `{name, kind, scopes, audience, expires_at?}` | 201 with the record and the key, **shown once**: "Making a key", below |
| `POST /users/{id}/change_password` | Bearer access token of a login; `{current?, new}` | 204: "A change of the password", below |
| `POST /users/{id}/request_email_change` | Bearer access token of a login; `{email, current?}` | 202 `{challenge, expires_in}`, the same for a free and a taken address; the code goes to the new address, and `POST /otp/verify` with purpose `change` finishes it (204). Refused as `change_password` is |
| `POST /users/{id}/begin_link` | Bearer access token of a person's login; `{current?}` | 202 `{challenge, expires_in}`, the nonce the other provider's token must carry, **shown once** (`Cache-Control: no-store`); it lives `identity.otp.ttl` and is bound to the caller's login. Refused as `change_password` is; 404 until `id.Linked` was called. See "Sign-in through another provider" |
| `POST /users/{id}/link` | Bearer access token of a person's login; `{proof, current?}` | 201 `{login_identity_id}` of the new `login_identity` (`id` is reserved in an answer), and a mail `login_linked` to the person's address. 401 `invalid_proof` for every refusal of the proof (see that section), 409 `unique_conflict` for a pair that is linked already, and the refusals of `begin_link`, its 404 too |
| `GET /sessions`, `GET /sessions/{id}` | Bearer token | the record of each login of the caller: "The sessions", below |
| `DELETE /sessions/{id}` | Bearer token, `If-Match` | 204, and the whole family of tokens ends: "The sessions", below |
| `POST /users/{id}/end_other_sessions` | Bearer access token of a login | 200 `{ended: n}`: every live session of the caller but their own current one ends: "The sessions", below |

**A sign-up.** A new user is unverified and gets a verify code. The owner of a taken address gets a mail with no code.

- 404 when `SignupOpen` is off; with the provider, when the client is not `open` (an unknown, registered or metadata-document client included).
- 401 `invalid_proof` for a proof that is refused.
- 400 for both or neither of `password` and `proof`.

**A code.** `verify` and `reset` answer with a login, issued in the transaction that spends the code (see "Security notes"). Their refusals:

- 401 `invalid_code` for every refusal of the code: wrong, used, expired, other address or purpose.
- 401 `mfa_required` for a user with a second factor.
- 403 `password_login_required` when the rows of `session` want a second factor and a code of a mail cannot make one (see "The second factor").
- 409 `email_taken` for a change.

**A login.** Its refusals:

- 401 `invalid_credentials`, the same for a wrong password, an unknown email, a disabled user and an unverified one.
- 401 `mfa_required` for a user with a second factor, only after a right password.
- 401 `mfa_enrolment_required` for a user with none whom the rows of `session` let in only with one (see "The second factor").
  In its place 503 `mfa_unavailable` when that needs a key encryption key the app has not,
  and 403 `verified_email_required` when that user's address is not verified (`AllowUnverifiedLogin`: a factor is enrolled only on a verified address).

### The routes under `/users/{id}`

`change_password`, `request_email_change`, `begin_link`, `link` and `end_other_sessions` are actions of `user`, and the module's routes take the place of core's (a declared [Route](plugins.md)).
The operation ID is the action and `_user`: `change_password_user`, `end_other_sessions_user`.

- **`{id}` is the caller's own id.** Any other is a 404.
- **Your rows judge them.** Each is a write of the handler `identity` for the person, with the actor, judged by the app's table of `user`.
  The row `identity-own-user`, in the module's first table, admits it.
  Its conditions: `$request.handler` is `identity`, `id` equals `$actor.id`, and `$request.action` is one of these five or of
  `enrol_authenticator`, `regenerate_recovery_codes`, `begin_passkey` and `add_passkey`.
- **A deny row, or a table with no such row,** answers 403 and nothing changes.
- 403 for a key or a token issued to a client; 401 `unauthorized` for a dead token.

### A change of the password

`POST /users/{id}/change_password` takes `{current?, new}`. `new` has 8 to 1024 bytes; the setting `identity.password.min_length` can raise the floor.

What ends with it: the user's other sessions, and the keys, the OAuth grants and the links to other providers' sign-ins made before the change.
It stamps `credentials_changed_at` as a reset does: see "Tokens and keys".

- 401 `insufficient_user_authentication` when there is no `current` and the login is older than 10 minutes: the step-up challenge of RFC 9470, `max_age="600"`.
- 403 `invalid_credentials` for a wrong `current`, even with a fresh login.
- 403 from the rows: the hash, the sessions, the outbox and the challenges stay as they were.
- 400 for a body that is not `{current?, new}`.
- 400 `invalid_header` for an `Idempotency-Key`: an override is never replayed.

The password is in no event, audit, outbox row, error, log line or table.
argon2id runs once for a request, before the transaction, whatever the retries of SERIALIZABLE.

### Making a key

In z0 UI, choose **API keys** and **Create API key**. Check the kind, scopes, audience and expiry before confirming.
The web form starts with an editable expiry one day from opening. The API keeps its own defaults. Signing out leaves issued keys active.
Activation requires visible terms. An explicit empty expiry means the key has no expiry. If the expiry is hidden, activation is unavailable.
For a pending key, open its record and choose **Activate pending key**. If your application requires a separate approval, supply the approved request ID for that operation.
An approval does not sign you in. The server checks the person, record version on activation, permissions and limits again.

The built-in provider asks for your current password and, when required, an authenticator or recovery code. The dialog cannot confirm a passkey-only account.
A browser cookie alone cannot issue a key. The server checks the browser account and session against the page you opened. Reload after signing in again, even as the same person.
Confirmation uses a fresh direct login for this one operation. It has no refresh token and lasts at most one minute. The server attempts to end it immediately after the operation.

The page never receives that login token. Close the dialog to discard the displayed secret. If you lose the response, inspect your keys and revoke an unwanted key before replacing it.
Retrying the same request with the same idempotency key cannot recover the secret. OAuth assistant connections do not require a personal key.

API callers continue to use the access token of a direct sign-in from the last 10 minutes.

`POST /api_keys` takes `{name, kind, scopes, audience, expires_at?}`.

- `kind` is required: `agent` or `service`.
- `scopes` and `audience` are strings, the names separated by one space (`"notes:read notes:list"`).
- With no `expires_at` a key gets the longest life, `identity.api_key.max_ttl` (90 days by default).

The answer is 201 with the record, its `prefix`, its `kind` and its `status`. For an active key it includes the key in `digest`, **shown once** (`Cache-Control: no-store`). `Location` is core's.

When no row of `api_key` lets the person `activate` the key it is `pending`: the answer has no `digest`, and the key cannot authenticate until the person activates it (see "The key and its activate").

The refusals are core's, in this order:

1. **400** for a body that is not the resource's: a `kind` that is neither word, a member the Hook sets, a malformed list.
2. **422** from the Hook: a missing `kind` (naming `/kind`), more than 32 scopes or 8 addresses, an `expires_at` that is past or later than `identity.api_key.max_ttl`.
   So is a scope or an address that the caller's own login has not: `errors` names which, at `/scopes` or `/audience`, and what that login has. It says nothing of whether there is such a scope.
3. **403** from the rows of `api_key`, `key-limit` among them.
4. **403** for a token that is not a person's own login: a key, a connector's token, a token that acts through an agent,
   a minter that is not a person making a key of another kind, or a `z0.Do` of a module.
5. **401** `insufficient_user_authentication` (`max_age="600"`) for a person's login older than 10 minutes, a refresh included.
   The rows come first, so a deny row is the 403 of the row, never the step-up.
6. **422** `database_refused` from the trigger `api_keys_minter_check`, in the write's transaction, which holds the bound of 2 whatever the Hook said:
   `identity:keys` (it exists no more), and a minter that is gone meanwhile.

A minter that is not a person (an agent making an agent key, a service a service key) has no login to be fresh and is asked for none. Where the rows allow it, its key is 201, `pending`, with no `digest`.

### The sessions

A **session** is the family of tokens one login made; a refresh stays in it. It is live while any of its tokens, access or refresh, is neither revoked nor expired; the list and `DELETE` use that one rule.

Nothing about the client is kept, no address and no user agent, so there is no personal data to list. A label for a device, by which a person would recognise a lost laptop, is a later addition.

**Reading them.** `GET /sessions` and `GET /sessions/{id}` are core's list and get of the resource `session`; the Prefix is not in the path. The row `read-own` of the first table shows a person their own.

| Field | What it says |
|---|---|
| `id` | the family of the login's tokens; the access token's claim `sid` names it, so a client tells its own session |
| `kind` | `login` for an API login, `browser` for a browser session of the pages |
| `user_id` | the edge to the user |
| `auth_time`, `amr` | when the person signed in, and the methods, separated by spaces |
| `last_used_at` | of a browser session its last use; of a login when it was made, for a use does not move it |
| `expires_at` | when the tokens of the family end |
| `client_ids` | of a browser session: the OAuth clients given an ID token of it, separated by spaces (Back-Channel Logout) |

Each login makes a record, in the transaction that issues its tokens. A client's tokens make none, and none exists for a login made before the record did.

**Ending one.** `DELETE /sessions/{id}` is core's delete, for the caller's own only. The record ends, and its cascade (the edge `token.session`, one statement) ends the whole family in the same transaction:
its refresh token and its access tokens, or its cookie. It is what `POST /revoke` does to a family. The current one may be named too: that is a logout of this device. The refusals, in this order:

1. 404 for a record the caller cannot get: another user's id, an unknown, a malformed one, all the same answer.
2. 403 from the rows of `session`.
3. 401 `insufficient_user_authentication` with `max_age=600` for any family but the caller's own current one, when the caller is not a person's login of the last 10 minutes (ASVS V7.5.2).
   A key or a connector's token is never fresh.

A session is immutable: no patch, no put, no restore, and no create from the API (the Hook refuses any maker but the module).

**Ending all the others.** `POST /users/{id}/end_other_sessions` ends every live session of the caller but the one the claim `sid` names, in the ONE transaction of the action. `n` is how many; 0 when there is none.

- The caller's half-done logins (`mfa`, `code`) and codes go with them. The keys and the consents stay, and so does everyone else's.
- It needs a login of the last 10 minutes, as ending one other session does: else the 401 step-up `insufficient_user_authentication` (ASVS V7.5.2), and nothing ends.
- It asks no row of `session`: a deny row on `session` delete does not stop it.

**When the tokens end first.** A record follows its tokens. When a write revokes the last live one, the database ends the record in that transaction:
`deleted_at` and `updated_at` set, `expires_at` lowered to the instant, a new `version`.
Such a write is a logout, a refresh token used twice, a reset, a mark, or a new login of the same browser.

That end is the database's, so it has no `deleted_by` and leaves no outbox row of `session` for an app's handler: the event is its cause's.
It writes the module's own rows of Back-Channel Logout, whoever ends the record.

A session that times out with no write stays listed, refused by every verifier, until the hourly prune deletes it as the module.

**What ends no session, and what ends more:**

- Keys are not sessions, and `DELETE` does not touch them.
- **Every session of one person** (each login, each browser session and the tokens applications hold for them; keys and consents stay) ends by the action `end_sessions` of `user`, `POST /users/{id}/end_sessions`.
  An admin's rows allow it; with no such row nothing does it (the command `z0identity session end` and `identity.EndSessions` are gone).
- **The sessions of all users** at once (ASVS V7.4.5) have no route and no command.
  Whoever holds the database runs `UPDATE token SET deleted_at = now() WHERE deleted_at IS NULL` in a `SERIALIZABLE` transaction, again after a serialization failure.
  It ends every login, every session of a browser and what connected applications hold, and the database ends the records of the sessions with them. Keys and consents stay.

### Your own keys and your own record

**Your own keys.** `GET /api_keys`, `GET /api_keys/{id}`, and `PATCH` of `name` and `DELETE` are for your own keys, where rows of `api_key` in force give a person theirs ([policy.md](policy.md), "The first policy").
Core holds a key to the scope `api_keys:patch` or `api_keys:delete`. `POST /api_keys` makes one: core's create, by the rows `person-mints` and `person-activates` below.

**Your own record.** An app says `GET /users/{me}` with a row on `id`, as the module's first table does. With no row, `users` cannot be listed, created, changed or deleted through the API. Two rows look alike and are not:

- A row on `id`, `{"field": "id", "eq": {"ref": "$actor.id"}}`, covers every user's own record, whoever made it.
- **An owner row on `users`**, `{"field": "created_by", "eq": {"ref": "$actor.id"}}`, **covers a signed-up user's own record**, because a sign-up stamps `created_by` with the new user's own id.
  It covers any action the row names: get, a patch of the fields an app added, a delete.
  A user made by `CreateUser` has the `created_by` of the principal that made it, so the row covers the maker and not the user.
  The owner the deploy declares (`Z0_OWNER`) is made by the module as its own handler, so there the row covers nobody.

A Hook keeps the login identity out of reach whatever the rows say (see "Under a policy engine").
Limit the rest with the row's `fields` output, the fields a patch may change, and leave `delete` out of its actions. Here `display_name` stands for a field of your `User`:

```json
{"key": "own-user", "when": {"all": [
  {"field": "$request.action", "in": ["get", "patch"]}, {"field": "created_by", "eq": {"ref": "$actor.id"}}]},
 "then": {"effect": "allow", "fields": ["display_name"]}}
```

**In `/openapi.json`** the public routes are described, and like every path under `WithAuth` it wants a token. Not described are `/api_keys`, the session routes and
`/users/{id}/change_password`, `/users/{id}/request_email_change`, `/users/{id}/begin_link` and `/users/{id}/link`, which need a token.

### The rows of the keys and the consents

The module's first tables hold them; write them again only in a table of your own that takes the place of one.

- A mint at `POST /api_keys` is a create of `api_key`, judged by its table.
- A consent (the consent page, a trusted client) is a write of `oauth_grant`, judged by its table:
  a create or, when the person already holds a live grant of the client and the resource, the action `widen`.
  The handler `identity` writes it for the session's user, with the session's kind lowered to the client's ceiling. The create and the widen are the handler's alone (`Only`).
- The review covers the browser session, the request, the client and the existing grant. Disconnecting or changing that grant requires a fresh review.
  Approval consumes the request and issues its code in the same transaction as the grant write. Denial consumes the request without changing an existing grant.
  When two tabs answer the same request, only one decision can commit.
- The list and the delete of a consent are the person's.

**A limit of keys for each holder.** The input counts the live keys of the new key's own actor in the write's own transaction, so two mints at once never pass the limit together. Without such a row there is no limit.

```json
{"name": "keys", "value": {"count": {"resource": "api_key", "where": {"field": "actor_id", "eq": {"ref": "$record.actor_id"}}}}}
{"key": "key-limit", "when": {"all": [
  {"field": "$request.action", "eq": "create"}, {"field": "$input.keys", "gte": 100}]},
 "then": {"effect": "deny"}}
```

**A person activates their own key.** Core holds a token that names its scopes to `api_keys:activate`, one scope for one operation.

```json
{"key": "person-activates", "when": {"all": [
  {"field": "$request.action", "eq": "activate"}, {"field": "$request.kind", "eq": "person"},
  {"not": {"field": "$actor.via", "intersects": {"ref": "$actor.via"}}}, {"field": "$request.token", "eq": "access"},
  {"field": "actor_id", "eq": {"ref": "$actor.id"}}]},
 "then": {"effect": "allow"}}
```

- A person's mint is a create and an `activate` in one write, and the table is asked both. Without a row that allows the `activate`, every key stays `pending` and shows no key.
- The module asks the same of the activate in code (below, "The key and its activate"), so a row that asks for less does not widen it.

**A fresh login for a key.** A key is made only from a login of the last **10 minutes** (`auth_time`), whatever the table says: the module answers an older login with the 401 step-up.
A refreshed session is no younger, because a refresh copies `auth_time`. A row can tighten that check:

```json
{"key": "login-required", "when": {"all": [
  {"field": "$request.action", "in": ["create", "activate"]}, {"field": "$request.auth_age", "gt": 600}]},
 "then": {"effect": "deny"}}
```

- 600 seconds is the same as the module's; write 300 for five minutes, or ask for an `amr` with `mfa`.
- Name both actions: a table that names only `create` leaves the activate of a pending key to the other rows.
- A token with no `auth_time` is refused by the row: a NULL fires a deny row.

**A person gives a consent.** With no row of `oauth_grant` the provider gives no consent.

```json
{"key": "identity-writes-grant", "when": {"all": [
  {"field": "$request.handler", "eq": "identity"}, {"field": "$request.action", "in": ["create", "widen"]},
  {"field": "$request.kind", "eq": "person"}, {"field": "actor_id", "eq": {"ref": "$actor.id"}}]},
 "then": {"effect": "allow"}}
```

This example lets a person consent at the kind person. The module's table has a second row, `identity-writes-agent-grant`, for the kind `agent`: to a client that the deploy added, or a person themselves through the API, `$input.added`.
To let a person consent to one that registered itself, that an agent or a key made, to a document, or at the kind `service`, add a row.

**A person reads and ends their consents.** The last row is for the end in the browser, `POST /account/revoke`:

```json
{"key": "own-grants", "when": {"all": [
  {"field": "$request.action", "in": ["get", "list"]}, {"field": "actor_id", "eq": {"ref": "$actor.id"}}]},
 "then": {"effect": "allow"}}
{"key": "own-grants-end", "when": {"all": [
  {"field": "$request.action", "eq": "delete"}, {"not": {"field": "$actor.via", "intersects": {"ref": "$actor.via"}}},
  {"field": "$request.token", "in": ["session", "access", "key", "oauth"]}, {"field": "actor_id", "eq": {"ref": "$actor.id"}}]},
 "then": {"effect": "allow"}}
{"key": "own-grants-end-by-identity", "when": {"all": [
  {"field": "$request.handler", "eq": "identity"}, {"field": "$request.action", "eq": "delete"},
  {"field": "$request.kind", "eq": "person"}, {"field": "actor_id", "eq": {"ref": "$actor.id"}}]},
 "then": {"effect": "allow"}}
```

- In `own-grants-end` the two conditions after `delete` are [the direct row](policy-reference.md#the-direct-row).
  A token issued to a client is never direct, so it never ends a consent, whatever scopes the app lets it hold.
- `POST /account/revoke` is a delete of the handler `identity` for the person, so it carries the mark `identity` and the kind `person`.
  The module's own revocation has the mark too, and a kind that is not `person`. A row tells the two apart by `$request.kind`, never by `$request.handler ne identity`.

### When someone leaves

An admin ends a person's API keys and consents with the delete the API already has: `DELETE /api_keys/{id}` and `DELETE /oauth_grants/{id}`, judged by the rows like any other write, never by code.

**Who may is a row of yours**, in the tables of `api_key` and `oauth_grant`. Let it name who, for example by an input that counts the admin's own membership resource.
Let it name a direct actor too ([the direct row](policy-reference.md#the-direct-row)), on every row that lets a delete of a credential through.
Then a token issued to an OAuth client for the admin ends nothing of another person's.

- **A deleted key** gets 401 on its next request to the API or MCP. You cannot restore it. A key deleted while pending was never usable.
  The record keeps its activation status alongside `deleted_at`. Deletion leaves other keys, saved drafts and approval requests in place.
- **A deleted grant** ends its tokens by its cascade (the edge `token.grant`, one statement), in the transaction of the delete.
  Its access tokens are 401 at the API and inactive at `/introspect`, its refresh token is `invalid_grant`, and a code in flight is refused.
  The application is no longer listed at `GET /oauth_grants` or on the account page. A refresh that races the delete conflicts and runs again.
- **Nothing restores either**: both are `NoRestore`, with no restore route, scope or row. The consent page makes a new grant.
- **The outbox** hears `api_key.delete` and `oauth_grant.delete`.
- Every other write of `oauth_grant` through the API stays refused, whoever the rows let: a grant is made by the consent page.

In the module's tables a person's own end of a key and of a consent hold to the direct row. No scope should let a client end the consent that made its own token, nor a key rename or end one.

### The four actions on a user

`end_sessions`, `reset_factors`, `disable` and `enable` are `POST /users/{id}/{action}`.

| Action | What it writes | What ends | What stays |
|---|---|---|---|
| `end_sessions` | `sessions_valid_after` | the logins | the keys and the consents |
| `disable` | `disabled_at` and `sessions_valid_after` | the logins, for good | the keys and the consents are refused until `enable` |
| `enable` | clears `disabled_at` and nothing else | nothing | brings back the keys, the consents, the factor and the password; it revives no login |
| `reset_factors` | `factors_reset_at`, and clears `mfa_confirmed_at` | the second factors, the passkeys too, and the recovery codes, the logins, keys, links and consents | a consent after it is a new grant with its own scopes |

**Send `If-Match` with the version of the record.** None is 428, and another version 412. So a second press after an answer that was lost does not remove the factor the person has set up since.

**Who may.** The rows of the table of `user` judge all four for the administrator as themselves:

- their kind, and whether they act for themselves ([the direct row](policy-reference.md#the-direct-row));
- the age and the methods of their login (`$request.auth_age`, `$request.amr`);
- for a key, the scope `users:<action>`.

The module adds no gate of its own: with no row for an action it is closed. The rows of the module's first table bound all four to an owner in person, logged in within five minutes.
An agent acts by a key that holds the scope, under a row that names its kind.

**`enable` has a row of its own**, with `{"field": "$old.disabled_at", "ne": null}` beside the same conditions. The control asks the rows, so an account that is not disabled does not offer it.
Write it in your own rows too, and with `$old`: a write is judged on the record after the Hook has cleared the field, so `disabled_at` alone offers the button and refuses the press.

**High impact.** `disable`, `end_sessions` and `reset_factors` are high impact, so a client asks its person first. So is `revoke` of an invitation, which cannot be taken back. That refuses nobody, nor an agent with a row.

**When it takes effect.** An action writes its marks in its own transaction, so it takes effect at the commit. Its outbox row carries the administrator (`action`, `request_id`).

A `reset_factors` event means `mfa_confirmed_at` is null, though the record in the event and its outbox row may still show the old value.
The stored mark may also be above the instant the event shows, since the trigger raised it.

#### What a mark ends

Every verifier reads the marks in the statement that admits.

| Mark | Dead |
|---|---|
| `sessions_valid_after`, `factors_reset_at` | a token, a browser session, a half-done login, a code, a mailed code and a pending enrolment made at or before it |
| `credentials_changed_at`, `factors_reset_at` | a key and a consent made at or before it |
| `disabled_at`, while it is set | every key and consent is refused, and an issue for the user writes nothing |

- **No body names a mark.** The four actions take no value, and a mark in the body of an action, a `PATCH` or a create is 400.
- **A mark only rises.** The trigger `identity.mark_floor` writes `greatest(old, instant of the request, the latest row issued for the user + 1 microsecond)`.
  A mark that would not rise above the stored one is raised one microsecond above it, by the module and by the trigger alike.
- **A login right after an action works.** Every stamp that is compared (a mark, an issue, a consent) is the instant of the request, not the database's clock.
- The module's handler then deletes the open codes under the marks (`collect`, at least once, idempotent).
  It reads the marks as they are, so a late or repeated delivery never removes a newer code.

**Keep the servers' clocks in NTP sync.** Replicas whose clocks differ by a few milliseconds still agree.
What is left: a login on a server whose clock leads another's can pass a mark that the other server stamped, within their clock skew.
Both sides use the instant of the request, and the law allows the replica's clock lag.

#### A factor reset is one transaction

Three of the four are core's route (200). `reset_factors` is the module's override (`reset_factors_user`, `Only` of the handler, 204), which asks the same rows with `z0.Allowed` for the administrator before it writes.

It runs one `z0.Do` of the handler acting for the administrator (`AsHandlerFor`, so the event and `updated_by` name them):

1. It asks the rows of the action as the administrator, with their login's claims.
   A stale login is the 401 step-up with `max_age`; a refusal is 403, or 404 when the rows do not let the administrator get the user either.
2. It writes the action, the user row first, and deletes the authenticator.
3. It deletes the user's keys, grants, links and passkeys, as "The cut deletes what it ends" says. The recovery codes end with the last factor.

A refusal of any of these deletes fails it whole, the mark included. The person is told after the commit (`PurposeFactorReset`).

**The row `identity-resets-factors`**, which the module ships, admits the handler's write of `reset_factors` for whoever it acts for. It is a `Need`, and the administrator's own row is what decides:
an app that ships only the handler's row has the action closed to everyone.

**From an agent.** MCP's `run` reaches the override as REST does, with no key: its control says `"idempotent": false`.
It is offered to whom the rows of the action admit (`AsksRows` of its [Route](plugins.md)), as the controls of the other three are.
`/batch` refuses it, as every override of a module.

The person's own routes at the same address (a password, a code, a passkey, a link, the end of the other sessions) are steps of a page or a program and have no control ([plugins.md](plugins.md)).

### The owner does it in person

A row with `$actor.owner` ([policy-reference.md](policy-reference.md#what-a-table-sees-of-the-request)) needs no id, but it says who the actor is, not who asks.
It is true for an agent that acts for the owner and for an API key of the owner's. So the module's first tables have two kinds of row:

- **To read**, `$actor.owner` alone is enough: the users and the invitations (`owners-read-users`, `owner-reads-invitations`).
- **To end or open somebody's way in** it takes a person, with nobody between, who signed in within five minutes (`owners-offboard`, `owners-enable`, `owner-invites`). An older sign-in is the 401 step-up.

A program that holds a forgotten key of the owner's then invites nobody and locks nobody out.

If your AI is to invite people, say so with a row of its own, which names the kind and the agent and nothing more. It goes in the table of `invitation`:

```json
{"key": "assistant-invites", "when": {"all": [
  {"field": "$actor.owner", "eq": true}, {"field": "$request.action", "eq": "create"},
  {"field": "$request.kind", "eq": "agent"}, {"field": "$actor.via", "has": "the id of the agent"}]},
 "then": {"effect": "allow"}}
```

### Deleting a user

`DELETE /users/{id}` is judged by the rows of `user`: an administrator's row, which may ask a fresh login. What belongs to the person goes with the account, by an edge with core's `Cascade()`:
`session.user_id`, `login_identity.user_id`, `api_key.actor_id` and `oauth_grant.actor_id`.

From the commit every verifier refuses the user's tokens (`u.deleted_at IS NULL`), and a Linked sign-in of theirs acts as nobody. A link keeps who made it (`created_by`).

**Each kind needs a row that lets the deleter end it.** Each live session record, link, key and grant is deleted by its own delete, as the same actor, in the same transaction.
The rows of its own resource judge it, and it has its own Hook, audit row and outbox row. The actor is the deleter, never the handler.

- **`session` and `login_identity`**: the module's first table has the row, the rule `ends-with-user`. Its input `user_live` counts the live users the record names, and the row allows a `delete` when it is 0.
  While the user lives it opens nothing.
- **`api_key`, `oauth_grant` and the delete of the user itself**: no row of the module allows these, and the app adds the rows.
  Whoever may delete a user may delete these too, or use the same input and row.
- No row can say "asked by the delete of a user" (`z0.Request.Outer` is no atom), so the record says it: the user is already deleted when the record is judged.

A refused child is a 409 `referenced`, and the user stays, with everything of theirs.

**A user that a machine client acts as** (`oauth_client.actor_id`, a restrict edge) is a 409 `referenced` while a live client acts as them. Delete the client first.

**Before the start** add the row `identity-reads-users` and, for a provider, a row of `oauth_client_secret` and one of `oauth_grant` that let whoever deletes a client end them.

**How much one delete takes.** The records of a user are core's cascade, a set with no cap on its number (z0-laws `SetWrite`).
A user with thousands of sessions, links, keys and grants is deleted in one transaction.

**The module's own tables** (`token`, `otp`, `mfa`, `recovery`, `password`) are Private children of the user, of a session record, a grant and a client, by `Cascade()` edges.
The delete of the parent ends them in one statement, judged once by their tables; the module's first table allows the delete.

**Session records with no live login** are deleted by the hourly prune, once the family has lapsed. A record lives as long as its login family:
each refresh raises its `expires_at` to the end of the new refresh token, in the refresh's own transaction. So the prune never ends a family that refreshes still.

#### Who needs the `get` of a user

The check of every edge asks the writer's `get` of the target.

- Whoever mints a key needs the `get` of their own user (`own-record`).
- Whoever activates the key of another user (an administrator, for an agent's) needs a row that lets them `get` that user.
  Where the rows allow the activate and not the user, the answer is a 403, never a 400 that calls the live account absent.
- The mint asks no scope of users: the actor of a key is the Hook's edge, part of the create's own operation, which asks the rows alone.
  A Ref the body names and changes asks `<target>:read` too: see "Scopes" in [schema.md](schema.md).
- The handler's own writes ask the row `identity-reads-users` instead.

### Account settings

All are live. The default is the `Config` field, or the number the module always had, and is kept when nothing is stored.

| Setting | Default | Bounds | What it is |
|---|---|---|---|
| `identity.signup.open` | `Config.SignupOpen`: off | | whether anybody may sign up; off, `POST /signup` is 404. Only without the provider: with `Config.Issuer` the setting does not exist and the mode of each client decides |
| `identity.login.allow_unverified` | `Config.AllowUnverifiedLogin` | | whether a user with an unverified address may log in |
| `identity.otp.ttl` | 10 minutes | 1 minute to 1 hour | the life of a mailed code |
| `identity.otp.attempts` | 3 | 1 to 10 | the guesses one code judges |
| `identity.otp.digits` | 8 | 6 to 10 | the length of a code. A code made before a change keeps its length, and `/otp/verify` takes any length from 6 to 10 |
| `identity.otp.send_rate` | 5 | 1 to 100 | the codes one email may be sent from one address in an hour; one email may be sent 4 times that from all addresses |
| `identity.password.min_length` | 8 | 8 to 64 | the fewest characters of a **new** password; a stored shorter one still logs in |
| `identity.mfa.login_ttl` | 5 minutes | 1 minute to 30 minutes | how long a login waits for its second step |
| `identity.mfa.login_max_failures` | 5 | 1 to 10 | the wrong codes one waiting login takes |
| `identity.mfa.confirm_ttl` | 10 minutes | 1 minute to 1 hour | how long a new authenticator waits for its confirming code; a code made before a change is judged by the new value |
| `identity.invitation.ttl` | 7 days | 1 hour to 90 days | the life of an invitation: see "Invitations" |
| `identity.proof.max_age` | 5 minutes | 1 minute to 1 hour | how far from now the `iat` of another provider's token may lie for a sign-up or an accept to take it as a proof: see "An identity proof at a door". Only with the provider |
| `identity.api_key.max_ttl` | `WithMaxKeyTTL`, 90 days | 0 to 3650 days | the longest life of a new key; 0 is no cap, and a stored key keeps its end |

## The second factor

A person may add a TOTP authenticator (RFC 6238: SHA-1, 6 digits, 30 seconds, a secret of 20 random bytes) or a passkey ("Passkeys", below), and gets 10 recovery codes with the first of them
("The recovery codes", below). From then on
**every path that ends in a login** (`/login`, `/otp/verify` for `verify` and `reset`, the login page of the provider) stops after the first factor: no token and
no browser session until the second step. Only a person's own login manages a factor: never a key, an application's token or an agent.

| Route | Takes | Answers |
|---|---|---|
| `GET /users/{id}` | Bearer access token of a login | the state of the factor is on the user: `mfa_confirmed_at` (on), `authenticator_confirm_until`, `authenticator_locked_until` and `recovery_codes_left` (see below) |
| `POST /users/{id}/enrol_authenticator` | Bearer access token of the person's own login (`{id}` is the caller's), a login of the last 10 minutes or `{current}` (the password) | the action `enrol_authenticator` of `user` (the ID `enrol_authenticator_user`), an override judged by the rows (`identity-own-user`): 201 `{secret, uri}` (base32 and `otpauth://`), shown once. The factor is **unconfirmed** and stops nothing; a new call draws a new secret and replaces it. The refusals are below |
| `POST /users/{id}/confirm_authenticator` | the same token, `{code}` | the action `confirm_authenticator` (a fact the module checked: no row judges it): 200 `{recovery_codes}` (a list of 10 strings, shown once; empty for a person who has unused ones), and the factor is on. The factor must be younger than `identity.mfa.confirm_ttl` (10 minutes). 403 `invalid_code` for a wrong code |
| `POST /users/{id}/regenerate_recovery_codes` | a login of the last 10 minutes or `{current}`, made **with** the second factor (`amr` has `mfa`) | the action `regenerate_recovery_codes`, judged by the rows: 200 `{recovery_codes}`, a new set, the old one is gone, and the person is told (`recovery_codes_renewed`); 403 `mfa_login_required`; 409 `factor_not_enabled` with neither a passkey nor an authenticator |
| `POST /users/{id}/remove_authenticator` | a login of the last 10 minutes or `{current}`, and `{code}` or `{recovery_code}` | the action `remove_authenticator` (a fact the module checked): 204, the authenticator is gone, and the recovery codes with it when no passkey is left; 403 `invalid_code`, or `authenticator_locked` while locked; 409 `authenticator_not_enabled` when none is on, a passkey or not, and the code is not spent |
| `POST /login/mfa` | no token; `{challenge, code}` or `{challenge, recovery_code}` | 200 the login (as `/login`); 401 `invalid_code` for every refusal (wrong, used, expired or unknown challenge or code), `authenticator_locked` for a TOTP code of a locked factor; 429 |
| `POST /login/mfa/enrol` | no token; `{challenge}` of a 401 `mfa_enrolment_required` | 201 `{secret, uri}` as `POST /users/{id}/enrol_authenticator` (a new call replaces an unconfirmed secret); 401 `invalid_code` for every refusal of the challenge (one of `/login/mfa` too); 409 `factor_enabled` when a factor (the authenticator or a passkey) came on meanwhile |
| `POST /login/mfa/enrol/confirm` | no token; `{challenge, code}` | 200 the login (as `/login`, with the methods `pwd otp mfa`) and `recovery_codes`, shown once; 401 `invalid_code`; 403 `forbidden` when the rows of `session` refuse the login now (nothing is kept); 429 |

`enrol_authenticator` refuses with:

- 409 `authenticator_enabled` when one is on;
- 403 `verified_email_required` when the caller's address is not verified. Nothing is written: the proof of an address ends whatever was set before it, so a factor is enrolled only after it;
- 404 `no_such_path` without `WithKeyEncryptionKey`.

The four under `/users/{id}` are overrides of a declared [Route](plugins.md), and `{id}` is the caller's own: another person's id is 404, as an unknown one.

### The recovery codes

**A person has one set, whatever their factors are.** A code stands in for a passkey or an authenticator at the second step of a login, once, and nowhere else: after a password it makes a login of two factors, after a code of a mail it does not.

- **The first factor brings the set**, ten codes, in its own transaction. A later factor brings one only when no unused code is left; else its answer is `"recovery_codes": []`.
- **A new set** (`regenerate_recovery_codes`, or "Make new recovery codes" on the account) takes the place of the one before, whoever drew that.
- **Each new set is told** by a mail, with none of the codes in it: `recovery_codes_made` for somebody who had none left, `recovery_codes_renewed` for one that takes the place of another.
- **A code is read as it looks.** Its letters and digits have no `0`, `1` or `8` and no `L`: whoever types one of the three means `O`, `I` or `B`. Small letters, spaces and dashes are as good. Nothing else is guessed.
- **The last factor takes the set along**, however it ends: a removal, `DELETE /passkeys/{id}`, `reset_factors`, the first proof of the address, the delete of the user. The database does this (`identity.mfa_summary`), for every writer.
  A new password, by a change or a reset, ends no factor and so no code.
- **Whoever had only passkeys before the release that brought this** has no code, and none is made for them. They sign in as before, and make a set on their account.

Advise each person to keep the codes away from the phone. Without them, and with every factor lost, only an administrator's `reset_factors` helps.

**The price.** A password and a code can be typed into a false page, and a passkey cannot. A row that must not take them asks `hwk` in `$request.amr`.

**A person who loses the phone** with their one passkey signs in with the password and a code, makes a passkey on the new phone and removes the old one. They need no administrator. Somebody who never had a password gets one first:

1. The reset by mail (`POST {Prefix}/otp`, then `/otp/verify` with a new password) sets it, and answers 401 `mfa_required`.
2. `POST {Prefix}/login` with that password, then `/login/mfa` with a code: `["pwd","otp","mfa"]`, a login that may change credentials.

**With one code left, leave the challenge of the reset alone** and sign in with the new password. The reset's own login is `["email","otp"]`: it changes no credential, and it would have spent the code.
The page of a forgotten password gives no login, so there one code is enough.

### Who manages a factor

**The caller is a person's own login**: an access token of the module whose principal is a person with no `Via`.
A key, an application's token, an agent and a token that acts for someone else get 403, with nothing written and no secret or code answered.

**Where the secret and the codes are.** In no read, event, audit row, outbox row, log or error. Each enrolment draws a new secret, and only the digest of a recovery code is stored.
The bodies are declared, and the password and the codes are `Secret` in them: no 400 and no log shows them.
`confirm_authenticator`, `add_passkey` and `regenerate_recovery_codes` declare their Answer with `z0.Strings("recovery_codes")`, a list of texts.

**The state of the factor is on the user**, in Generated fields that the database keeps: a trigger of `mfa`, `recovery`, `passkeys` and `users`, with no change of the version or of `updated_at`. No request writes them.

| Field | What it says |
|---|---|
| `mfa_confirmed_at` | the newest confirmation of the user's live factors, the authenticator and every passkey; empty when none is on |
| `recovery_codes_left` | the unused recovery codes of a person with a factor on, an authenticator or a passkey; empty when none |
| `authenticator_confirm_until` | when an enrolled and unconfirmed authenticator stops waiting for its code (`identity.mfa.confirm_ttl` from the enrolment); empty when no enrolment is half done |
| `authenticator_locked_until` | when the codes stop being refused after too many wrong ones; empty when never locked |

- **`mfa_confirmed_at` is the one source of "on"**, written again after every write of a factor and every mark, never by hand. So it is in no event:
  the `user` events of `confirm_authenticator` and `remove_authenticator` carry the action, and their Old and New no longer hold it.
- **The last two are instants, not flags. An instant that has passed means "not"**: a client compares the field with its now.
  A trigger cannot fire when time passes, so a stored "pending" or "locked" would be wrong once the window lapses, and nothing rewrites the row then.
  A lock that ended refuses nothing: the next code is judged.

### At the login

- **The challenge.** `401` `mfa_required` is a problem with `challenge` and `expires_in` (300). It gives one login, dies after `identity.mfa.login_max_failures` (5) wrong codes, `identity.mfa.login_ttl` (5 minutes), a reset of the
  password or a disabled user. A new password login makes a new challenge but does not reset the throttle: attempts are counted by the account, before the code is judged.
- **A person who must enrol first** gets another challenge: "A forced enrolment", below.
- **A code works once**: a time step is accepted once and never one before it, and a recovery code (128 bits, stored as its SHA-256) once. The step is taken from
  the clock of the database.
- **Too many wrong codes** lock the authenticator: "The lockout", below.
- **The page.** An enrolled user who gives a right password at `/login` gets the page `mfa` (ids `code`, `submit_button`; one field for a code of 6 digits or a recovery code).
  It posts `request`, `csrf`, `challenge` and `code` to `POST /mfa` at the host root. A `WithPageHandler` renders it too: `Page.Name` is `mfa` and `Page.Challenge` is posted back.
- **What the login says** (`amr`, RFC 8176): a password `["pwd"]`, a code of a mail `["email"]`, with the second factor `["pwd","otp","mfa"]` or `["email","otp"]`. A recovery
  code counts as `otp`. A refresh copies it; a key and a `client_credentials` token have none. A row of the policy reads it, with the age of the login, to ask a
  fresh second factor for an action (`$request.amr`, `$request.auth_age`: [policy-reference.md](policy-reference.md#what-a-table-sees-of-the-request)); the module itself requires no factor of anybody: to require one, write a row on the table of `session`, the login ([policy-reference.md](policy-reference.md), Step-up).
- **Not done by a confirm.** Sessions and refresh families made before the factor was confirmed stay, with the `amr` they had. A confirm, a new set of recovery codes and a
  removal end no other session: the person ends them at `GET /sessions`, `DELETE /sessions/{id}` and `POST /users/{id}/end_other_sessions` (all the others at once). A reset of a verified address or a change of password keeps the factors
  and the recovery codes; a reset still revokes every token and then answers `mfa_required`. A reset of an unverified address is the address's first proof, so it ends the factors and the codes as a verify does ("The pre-hijack"). What both do with a passkey: "Passkeys", below.
- **A lost authenticator**: a recovery code, or the person's own `POST /users/{id}/remove_authenticator`, which keeps the keys and ends no session.
  A lost authenticator is often a lost device: the person then resets the password (`POST {Prefix}/otp` with purpose `reset`: every token, browser session and key of the user is revoked),
  or an admin ends the person's sessions (the action `end_sessions` of `user`; keys and consents stay).
- **Both lost**: an admin resets the factor, the action `reset_factors` of `user` (`POST /users/{id}/reset_factors`) that the admin's rows allow (the command `z0identity mfa reset` is gone).
  It removes every factor, the passkeys too, and the recovery codes, and is a credential change like a password reset: the user's keys, consents and links are deleted in the same transaction, the tokens end,
  and the person is told (`PurposeFactorReset`).
- **The secret is core's Secret.** `mfa.secret` is a Secret field of the Private resource `mfa`, sealed at rest by core under the app's key encryption
  key (`z0.WithKeyEncryptionKey`, required at start): the module seals and opens it internally as its handler, at the address of its
  row, so a value moved to another row opens nowhere, and `App.Rewrap` seals it again after a rotation of the key.

### A forced enrolment

A row of `session` can let a person in only with a second factor (such as `persons-need-mfa`, below). A person who has none is then led to make one:

1. The login answers `401` `mfa_enrolment_required` with `challenge` (`z0en_...`) and `expires_in` (300), and issues nothing.
2. `POST /login/mfa/enrol` with that challenge gives the secret.
3. `POST /login/mfa/enrol/confirm` spends the challenge, turns the factor on, and answers the login with the recovery codes.

**When it is offered.** The rows refuse the password login of a person who has no confirmed factor, and the same question with the methods `pwd otp mfa` at age 0 would be allowed.
A refusal nothing lifts stays `403 forbidden` with no challenge: no row decided, or a row denies the person with a factor too.

**The challenge** is a row of `token` of kind `enrol`, with the life and the tries of the second step (`identity.mfa.login_ttl`, `identity.mfa.login_max_failures`).
It opens the two routes above and nothing else: it is not a Bearer token, `/login/mfa` never reads it, and these two never read a `mfa` challenge.

- With no key encryption key the answer is `503 mfa_unavailable` (logged, no row).
- The login by a code of a mail (`/otp/verify`) is `403 password_login_required`, with no row: a mail never makes `mfa`.
- A reset of the password revokes every challenge of the user. It commits even when the rows then refuse the reset's own login: it answers the refusal and issues nothing.
- A change of the password revokes the open ones in its transaction.

**On the pages.** The login page shows such a person the page `mfa_enrol` and makes no browser session.

- It shows the secret in letters (id `totp_secret`), a link that an authenticator app on the same device opens (`totp_link`, the `otpauth://` address), and a field for the first code (`totp_code`, button `enrol_button`).
- It shows the address as a QR code too (id `totp_qr`), drawn by the module as an SVG in the page itself: no other host sees the secret, and no script draws it.
- It posts `request`, `csrf`, `challenge` and `code` to `POST /mfa/enrol` at the host root, and needs the CSRF token like every form of the provider.
- **A right code** confirms the factor, makes the browser session with the methods `pwd otp mfa` (asked of `session` first, in that transaction) and goes on with the request.
- **A wrong code** shows the page again with the same secret and counts a try on the challenge, as the API does. After `identity.mfa.login_max_failures` of them the page says to sign in again.
- With no key encryption key the page is the error page `503`.

**The recovery codes** are made as at the API's confirm. The answer of the first right code is the page `recovery_codes`: it lists them once (`Page.Codes`, the element `recovery_codes`),
and its form goes on to `/consent?request=...` (button `continue_button`). No later page shows them.

- The same form sent again (the button pressed twice, an answer that was lost) answers 409, with a page that says the factor is on and leads to the account.
  "Make new recovery codes" there gives others.
- A person who loses the codes and the phone needs an admin to reset the factor (the action `reset_factors` of `user`; the command `z0identity mfa reset` is gone).

**An application that replaces the pages** with `WithPageHandler` writes both:

- `mfa_enrol` (`Page.Name`, with `Page.Secret` and `Page.URI`), and draws `Page.URI` as a QR code with a library of its choice.
- `recovery_codes`, or its people never see their codes. It is shown after a first passkey too, which the page of the account makes. `Page.Renewed` says they are new ones made from the account, and that the ones of before are void.

### The lockout

After `identity.mfa.max_failures` wrong codes (setting: 10 by default, 1 to 100, live) no TOTP code is judged (RFC 4226 7.2).
The answer is `authenticator_locked` ("use a recovery code"), and `authenticator_locked_until` is on the user.

**The way back** is a recovery code or an admin's `reset_factors`. A password reset does not unlock.

- **What counts.** Every TOTP code that was compared and refused, a right code of a spent step too, at the second step and at the remove.
  A wrong recovery code and a sealed secret that does not open count nothing.
- **What clears.** A recovery code clears the count at once. A right TOTP code keeps it.
- **What halves.** The count halves for every full hour since the last wrong code (`identity.mfa.failed_at`; no time, or one in the future, is no decay).
  So a locked factor admits about `max_failures`/2 more tries an hour, 5 with the default.
- **What is told.** The refusal that reaches the cap still answers `invalid_code`. It writes a `authenticator_locked` mail, once, and logs `mfa_locked`.
- A lowered cap locks with no notice.

**How hard a guess is**, after the person's password is known and inside `identity.throttle.attempts`:

| `max_failures` | Tries an hour | Expected time to one right code | One chance in a hundred |
|---|---|---|---|
| 10, the default | 5 | about 100,000 hours (11 years) | inside about 1,000 hours (42 days) |
| 100, the old default | 50 | about 10,000 hours (1.1 years) | inside 4 days |

Raise `max_failures` (up to 100) only for an app that accepts that. The method:

- A try is right with chance 2 in 10^6: a six-digit code, and two codes valid at a time, the step and the one before.
- So the expected number of tries to the first right one is 10^6/2 = 500,000. One chance in a hundred needs about 5,000 tries (the n where 1 - (1 - 2/10^6)^n = 0.01).
- A wrong code sets the count to its halved value plus one and restarts the hour. So the best wait is one hour, which gives `max_failures`/2 tries.

### Deviations from the standards

Written deviations:

- `email` in `amr` is not a registered value of RFC 8176 (OpenID Connect Core 2 says SHOULD): `otp` would tell a relying party that an email code is TOTP. A mail is not an
  authenticator (SP 800-63B 5.1.3.1), so it never makes `mfa`.
- The TOTP step before the current one is accepted too (RFC 6238 5.2, network delay), so a code lives up to 60 seconds where ASVS V6.5.5 asks 30.
- The TOTP parameters are constants, not settings (RFC 6238 interop).
- Recovery codes come as a set of 10 with the first factor, a passkey too, each used once, and a new set at `POST /users/{id}/regenerate_recovery_codes`; not a new code after each use (NIST SP 800-63B-4).

### Who writes a credential

One check of the module holds each write of a person's own credential, whatever the rows say, in the write's own transaction.
The writes are a passkey's registration or delete, `enrol_authenticator`, `confirm_authenticator`, `remove_authenticator`, `regenerate_recovery_codes` and `change_password`. It asks:

- the caller is a person's own access token: no application's token, no `Via`, no key, no handler;
- the record is the caller's own;
- the login is of the last 10 minutes, or the current password was given;
- while a factor is on (the authenticator or a passkey), the login used one: `amr` has `mfa`, read from the login's row, never from the request. Else `403 mfa_login_required`.

So a session made before a factor adds, removes or changes no credential until the person signs in again with it. A delete never removes a person's last way to sign in.

### Passkeys

A person may register passkeys (W3C WebAuthn Level 3): each is a way to sign in and a second factor. The module speaks the JSON forms of Level 3
(§5.1), which [SimpleWebAuthn](https://simplewebauthn.dev)'s browser calls take and give unchanged (`startRegistration({optionsJSON})`,
`startAuthentication({optionsJSON})`); its verifier is its own, on Go's standard library (ES256, EdDSA and RS256; attestation `none`, the AAGUID kept).
Every ceremony requires user verification (a PIN or a biometric on the authenticator), so a passkey login is `["hwk","mfa"]`.

| Route | Takes | Answers |
|---|---|---|
| `POST /users/{id}/begin_passkey` | the person's own fresh login (as `enrol_authenticator`) | the action `begin_passkey` (ID `begin_passkey_user`), judged by the rows (`identity-own-user`): 200 `PublicKeyCredentialCreationOptionsJSON`, a discoverable credential, `userVerification: required`, the person's passkeys excluded; the challenge serves this session for 5 minutes |
| `POST /users/{id}/add_passkey` | the same token; `RegistrationResponseJSON`, and `name` (at most 100 characters, default `Passkey`) | the action `add_passkey`, judged by the rows: 201 `{passkey_id, recovery_codes}`, and the person is told (`PurposeFactorAdded`). The codes are ten for a person who had none left, shown once, and else an empty list; 400 `invalid_passkey` for an answer that fails a check of §7.1 or a challenge of another session; 409 `passkey_registered` for a credential id registered before (a deleted passkey's too) |
| `GET /passkeys`, `GET /passkeys/{id}`, `PATCH /passkeys/{id}` (`name` only), `DELETE /passkeys/{id}` | a person's own, by the rows (`own-passkeys`) | `id`, `name`, `aaguid`, `transports`, `backup_state`, `registered_at`, `created_at`, `last_used_at`; never the public key, the counter or the credential id. A delete is the person's own fresh login (with a factor when one is on: a DELETE from a one-factor login then answers 422 `hook_refused`, where the overrides answer 403 `mfa_login_required`; nothing is deleted either way), never the last way to sign in (422 `database_refused`), is never undone, and the person is told (`PurposeFactorRemoved`) |
| `POST {Prefix}/login/passkey/options` | no token; `{}`, or `{challenge}` of a 401 `mfa_required` | 200 `PublicKeyCredentialRequestOptionsJSON`: the same for everybody but its challenge (no `allowCredentials`: a passkey names its user, no account is named or probed); counted per address (ten times `identity.throttle.attempts` within `identity.throttle.window`), 429 `too_many_attempts` beyond |
| `POST {Prefix}/login/passkey` | no token; `AuthenticationResponseJSON`, and `challenge` for a second step | 200 the login (`["hwk","mfa"]`, or after a password `["pwd","hwk","mfa"]`: the passkey must be that user's); 401 `invalid_passkey` for every refusal (§7.2, a counter that does not grow, a flipped backup-eligible flag, no `userHandle`, a deleted or cut passkey, one alone that a password reset or change kept and that has not answered a second step since); 403 `forbidden` from the rows of `session`; 429 |

**A new password keeps the passkeys as second factors**, as it keeps an authenticator, whether the person changes it or resets it by mail.

- The reset of a verified address answers 401 `mfa_required` to a person with a passkey, and the passkey answers that challenge.
- After a change the session it was made from goes on, and the next sign-in asks for a passkey after the new password.
- **Until it has answered such a second step, a passkey signs nobody in alone**; from then on it does again, each by its own use.
- `registered_at` stays; `created_at` of a kept passkey is the instant of the new password.
- Say in the mails of a reset and of a change that the passkeys and the recovery codes stay, and that whoever fears somebody else was in the account deletes the passkeys they do not know (`DELETE /passkeys/{id}`) and makes new recovery codes: a new password ends none.

**Whoever fears that somebody else is in their account** does three things:

1. They reset the password by mail, and do not only change it: a change keeps the session it is made from, a reset ends every one.
2. They delete the passkeys and the authenticator they do not know.
3. They make new recovery codes. A set that somebody else drew stays through a reset for as long as any factor is on, and only a new set ends it.

**When every factor is lost.** The way in is the password and a recovery code. A person with no passkey, authenticator or recovery code left is let in again by an administrator's `reset_factors`
alone; the mail is not enough. The administrator makes sure who asks by something else than the mail (a call, a meeting): after `reset_factors` the
password alone signs in. Advise each person to have a second passkey, or an authenticator beside it. Two cases to know before they come:

- **The only owner, with no administrator beside them,** gets in through a second owner, whom the deploy declares:
  1. Start the application with both addresses, `Z0_OWNER=old@example.com,new@example.com`. The start makes the account of the new one, who stays an
     owner: a set declared before is not put back in force by naming it again. Choose somebody who may. A new set of owners also puts core's own tables
     (the decisions, the flows, the approvals) back to those the release ships: [The first policy](policy-reference.md#the-first-policy).
  2. The new owner asks for a code of a reset (`POST {Prefix}/otp`) and chooses a password with it.
  3. Signed in, the new owner puts a version of the table of `user` in force (`POST /decision_versions`, then `activate` of the decision) that has a row
     for them: `get`, `list` and `reset_factors`, as `owners-offboard` of the module's first table, with the actions you mean.
     A table that has such a row with `$actor.owner`, as `owners-offboard` of `examples/identity`, needs no edit: skip this step.
  4. `POST /users/{id}/reset_factors` with the id of the old owner and the `If-Match` of their record, or the same action on their record in z0 UI.
  5. The old owner signs in with the password, and registers a new passkey and an authenticator at once.
- **Another RP ID** (`WithPasskeys`, or another host of the issuer with no `WithPasskeys`) ends the use of every passkey at once, as a second factor too. A person signs in with the password and a recovery code, and makes a new passkey.
  Whoever has no code left needs a `reset_factors`, so have people with only passkeys look at their codes before it. A move to another address needs no other RP ID: the next section.

**What deletes them.** A factor reset and the first proof of an address (a reset of an unverified one too) delete the person's passkeys with the keys and the links. So does the delete of a user, by an administrator or by the person.

**For password managers** the provider serves `/.well-known/passkey-endpoints`: `enroll` is `/account/passkey`, the page that makes one, and `manage` the account, which lists them.

**An app whose pages run on another origin than its API** sets the RP ID and the origins with `identity.WithPasskeys(rpID, origins...)`. By default the RP ID is the host of the issuer (else of the resource) and that is the one origin.
Where the origins do not hold the issuer's, a passkey made or used at the module's own pages would be refused, so these offer none (`Page.Options` is `""`) and `enroll` is left out.

#### An application that moves to another address

A passkey is of the address it was made at, the RP ID, and a browser shows it at no other site. A shop moves from `lan-shop.example.app` to `lanshop.com`:
its application names both, and people go on with the passkeys they have (WebAuthn Level 3, 5.11). Four steps, in this order:

**1. Name both, while `PUBLIC_URL` is still the old address,** and [release that](deploy.md#every-version-after-it). In `main.go`, beside `identity.WithAppName`:

```go
identity.WithPasskeys("lan-shop.example.app", "https://lanshop.com", "https://lan-shop.example.app")
```

The application answers requests for the names it knows, and for any other name 403 `invalid_host`. One that `z0 init` made knows that of `PUBLIC_URL` alone, by the last line of `deployment` in `deploy.go`. Write there:

```go
return d, os.Setenv("Z0_ALLOWED_HOSTS", "lan-shop.example.app,lanshop.com")
```

Any other sets the variable where it runs: `Z0_ALLOWED_HOSTS=lan-shop.example.app,lanshop.com` ([Operating](operating.md#the-address-and-the-host-names)). The proxy hands both names on.

**2. Look.** The old address has to say this, or every passkey is dead at the new one:

```sh
curl https://lan-shop.example.app/.well-known/webauthn
```

```json
{"origins":["https://lanshop.com"]}
```

**3. Change `PUBLIC_URL`** to the new address, by a release as any other. Everything but the passkeys is of one address:

- **People** sign in once at the new one: a browser sends its cookie to the old address alone. The session itself goes on for whoever brings the cookie along. To end them all: ["The sessions"](#the-sessions).
- **The client `web`** of what `z0 init` makes keeps the old address among its `redirect_uris`, for the client is made once. Step 3 of ["Take over"](operating.md#take-over-a-running-application) has the statement that changes it.
- **API keys** stop at that moment, those of a till or a nightly import too: 401. Make each anew right after the switch, and put it into its program.
- **Connected apps** are connected again.

**4. Then the old address may redirect its pages,** all but `/.well-known/webauthn`. The standard has browsers follow a redirect of that file to another https address; it is not tested here.

What to know of it:

- **The first name is the RP ID,** and stays the old address for as long as those passkeys are to work. The others are every origin whose pages use a passkey, written as a browser does: no path, no capital, no `:443`, no `*`.
  The start refuses anything else, and an origin of another site that is not `https` on a domain somebody can own.
- **`GET /.well-known/webauthn`** has the origins of other sites, those alone, and is a 404 when none is named. A browser reads it at the old address before a page of the new one may use a passkey.
- **At most five other sites,** counted by the name before the public suffix: `lanshop.com` and `lanshop.co.uk` are one.
- **On your own machine** the pages offer no passkey while `WithPasskeys` names no `localhost`.
- **The old domain is needed for ever,** by the passkeys made at the new address too, since these are of the same RP ID. When it is lost, sold, or serves no file, passkeys stop at the new address, and people sign in with the password and a recovery code.
  In a browser that does not know related origins they do so from the start. Passkeys that do without the old domain need the new address as the RP ID, and are made anew.
- **Whoever gets the old domain** signs nobody in, as long as no origin on it is named. They can make passkeys vanish from a person's device, or put one of their own in its place there.

**Name only what is yours.** Whoever can put a page or a script at an origin you name can sign in here as any person who uses a passkey on that page.
They can then do all that person can: add a passkey of their own, which goes on working after the name is taken away, and make new recovery codes.

Unname an origin before you give its domain up. If somebody else had it, each person deletes the passkeys they do not know and makes new recovery codes, or an administrator uses `reset_factors`.

#### On the pages

**The provider's pages run the ceremony.** The login page and the second-step page each carry a form `passkey_form` and one script, allowed by its SHA-256 in their `Content-Security-Policy`.
No other script runs, and `connect-src 'self'` is for its options. Where the browser has WebAuthn the script shows the form. On its submit it:

1. asks `POST {Prefix}/login/passkey/options`, with `{}` at the login page and `{challenge}` at the second step (`Page.Options` is that address);
2. runs `navigator.credentials.get`;
3. posts the `AuthenticationResponseJSON` as the field `credential`, with the page's `request` and `csrf`.

It posts to `POST /login/passkey` for a sign-in by the passkey alone, where no account is named before it, or to `POST /mfa/passkey` (with `challenge`) for the second step of a password, where the passkey is that user's own.
Both are the API's judge, throttle and session question. A success makes the browser session and goes on to the consent; a refusal shows the page again (401).
So a person whose only factor is a passkey signs in to every client of the provider.

**When no passkey was used** the page says what to do next, in the same words for every failure.

- **The login page** says it alike to everybody: try again, or sign in with the password and add a passkey under "Your account". The server does not say who has a passkey, and the page does not know.
- **The second step**, which only a person with the right password sees, names what that person has: a code of the authenticator app, a recovery code, or the device that holds the passkey.

**Where a passkey is looked for:**

- **A browser that can look on the device alone** (`PublicKeyCredential.getClientCapabilities()` has `immediateGet`, as Chrome does since version 149) is asked for that first, with `uiMode: "immediate"` beside `publicKey`.
  It signs in with a passkey of the device, or fails at once and opens no dialog. In a private window it always fails.
- **Then, and only then, a second button** ("Use a phone or a security key") opens the dialog of the browser. It uses the challenge of the first press while that has two minutes left, so the two are one row and one of the few an address may ask for.
- **Any other browser,** and one whose answer to that question is an error, opens its dialog at the first press, and has no second button.

`uiMode` is an explainer of the W3C's WebAuthn group and in no draft yet, so its name may change. A browser that does not read it opens its dialog at the first press.

The browser does not offer passkeys in the field of the address by itself. That asks for options at every load of the page, and each is a row and one of the few an address may ask for: an office behind one address would use them up by opening the sign-in.

**The account makes, renames and removes them.** The check under "Who writes a credential" and your rows are the same as at the API.

- **Making one.** `/account/passkey` shows a form, and begins nothing until its button is pressed. Its script (`account.js`, the one other script of the module, allowed by its hash) then posts the form to `/account/passkey/options`,
  runs `navigator.credentials.create`, and posts the `RegistrationResponseJSON` with the name.
  These are `begin_passkey` and `add_passkey` for the browser session, and the challenge is bound to that session. A browser with no WebAuthn, or with no script, sees no button.
- **Removing one** asks the rows of `passkey` for a `delete` by the person, with the login of the session (`$request.token` is `session`) and no handler, and makes the same check.
  The module's handler then writes it for the person, which its row `module-ends-passkeys` lets it. The mail is a row of the same transaction.
- **A new name** is a `patch` by the person, and a write of a module's code carries no login.
  So where a row of `patch` that reads the login (`$request.token`, `$request.amr`, `$request.auth_age`) could decide it, to allow or to deny, the page refuses the name whatever the login is.
  The shipped rows read none, and the route renames as before.
- **For the password manager**, a login that may change credentials is also given the ids of the person's own credentials, on the page of the account and when the rows show all the passkeys. The browser tells the password manager which passkeys still work.

### Who may get a login: the resource `session`

Every path that issues a login asks the permission table of the resource `session` first, in the transaction that issues, at its `now()`.
The paths are `POST /login` and `/otp/verify`, the second step (`/login/mfa` and the page's `POST /mfa`), and the login page.

**The question** is a create, asked as the person:

| Source | At a login |
|---|---|
| `$new` | `{user_id, client_id}`; `client_id` is empty at a login of the user's own |
| `$request.kind` | `person` |
| `$request.amr` | the methods of this login, the joined ones after a second step: `pwd`, `email`, `otp`, `hwk` and `mfa` |
| `$request.auth_age` | 0 |

The module declares those five methods to core (`Plugin.LoginMethods`), so a row that names another is refused at save.

**The first table** is the module's (`m.Plugin()` brings it): every create allowed, and a delete of a session whose `user` is the actor.
`identity.Session` belongs in the resources beside `User`; `m.Resources()` lists it.

**The record of a login** is written by the module as the handler `identity`: a create of `session` with no actor, no kind and no `amr`.

- The start refuses an app whose table has no row for it: `identity-writes-session`, `$request.handler` is `identity` and the action `create`, before any deny row.
- A deny row must be FALSE for that write, as a deny row fires unless its condition is false. Name `$actor.present` true (or the kind `person`) in it.

**Keep `identity-writes-session`**, though a save of this table says that it opens nothing. The row `issue` lets everybody sign in and covers it, and once you narrow `issue` it is what keeps the sign-in.

**To tighten it** an owner writes a new version of that table.
When the module's table changes in a later release, the start saves the new table as a draft of the same decision, for the owners to read and activate.
It never replaces the version in force ([policy-reference.md](policy-reference.md)).

To require MFA of every person, deny `kind eq person` and `amr lacks mfa`:

```json
{"key": "persons-need-mfa", "when": {"all": [{"field": "$request.action", "eq": "create"}, {"field": "$request.kind", "eq": "person"}, {"field": "$request.amr", "lacks": "mfa"}]}, "then": {"effect": "deny"}}
```

- **A user with a confirmed factor** always gets the second step first; the table can only add to it.
- **A password-only login made before the row exists** is cut at its next refresh. Inside its 10-minute fresh window it can still mint an API key, and the key outlives the cut.
  The mint's fresh login stays in Go, so a row that must stop it is a deny row of `api_key` on `$request.amr`.
- **Forced enrolment trusts whoever completes it first.** The first factor is bound to the person who holds the password (or a browser login under 10 minutes old) and enters the first right code, who gets the recovery codes.
  The mail `PurposeFactorAdded` tells the owner.

#### A refusal

A refusal is `403 forbidden` (the error page for the pages) and issues nothing: no token and no browser session. A refused second step leaves the challenge, the code and the recovery code unspent.
With no table in force, or one that decides nothing, nobody logs in.

The question is asked inside the issuing transaction (a `z0.Do` of the module), in its SERIALIZABLE snapshot, and the login's record is made in the same transaction.
So a login is judged by the table in force when its transaction began. A table activated while the login is open does not change its answer.
The next login, or a retry on 40001, which begins a new snapshot, is judged by the new one.

#### A refresh and a code ask again

A refresh is an issue too, and a code redeemed at `/token` is one. Both ask the table again in their own transaction, with the kind, the methods (`amr`) and the `auth_time` the family or the code carries.
Every refresh copies these and never rewrites them: `$request.auth_age` is the age of the login, not 0.

- **A row that requires more** (`persons-need-mfa`, or a row that denies `auth_age` over a limit) reaches a session made before it within one access TTL.
  The next refresh is refused with `invalid_grant`, and the whole family is revoked.
- **A table that decides nothing** about the question refuses the refresh as well, but revokes nothing and spends nothing: the same refresh token works once the table allows.
- **A code the table refuses** at `/token` is spent and issues nothing (`invalid_grant`, RFC 6749 4.1.2).

#### `/authorize` and `client_credentials` ask too

`/authorize` that reuses a live browser session asks with the session's own methods and login time and with `client_id` set, before the consent page and again in the transaction that makes the code.
When the rows refuse:

- **A second step would lift it**: the same question with the methods `pwd otp mfa` at age 0 would be allowed, because the session was a password one and the table did not merely decide nothing.
  The user goes to the second-step page, and the code follows it.
- **The user has no factor, and one would lift it**: the enrolment page (`mfa_enrol`, "A forced enrolment", above), only when that session's login is within the last 10 minutes, as a new password needs.
  The confirm replaces the browser session by one with `mfa`, and the request goes on to its code. An older login is sent to the login page, and the login that follows enrols.
- **Nothing lifts it**: `error=access_denied` at the client's address (RFC 6749 4.1.2.1).
- With `prompt=none` a liftable refusal is `interaction_required`.

`client_credentials` asks as the client's actor with no `user`, the client's kind (`agent` or `service`) and the methods `[]`.
That is a known empty set, never NULL: a row `amr lacks mfa` refuses it. A refusal, or a table that decides nothing, is `400 unauthorized_client`.

**Guard a row on `client_id` or `user_id`.** A login's own question has no `client_id`, and a machine's has no `user_id`.
Begin such a row with `{"field": "client_id", "ne": null}`, or the missing field makes the row undecidable and the question refused.

#### Ending a session is a delete

Who may end a session is the delete row of this table: the account page's `POST /account/end`, and `DELETE /sessions/{id}`. Its `$old` is the record (`user_id`, `kind`, `auth_time`). The first table lets:

- a person end their own: `user_id eq $actor.id`, as their `read-own` and `end-own` rows name it;
- the module end a lapsed record: `module-ends-sessions`, for Prune;
- a record end with its user: `ends-with-user`, see "Deleting a user".

A refusal is a 403 and ends nothing.

**`DELETE /sessions/{id}` is judged with the person's own sign-in**, so a stricter row reads it. This one, before the allow row, ends a session only after a recent login:

```json
{"key": "end-needs-recent-login", "when": {"all": [
  {"field": "$request.action", "eq": "delete"}, {"field": "$request.auth_age", "gt": 300}]},
 "then": {"effect": "deny"}}
```

**The account page's end is a delete of the handler `identity` for the person** (`z0.AsHandlerFor`, as the page's end of a consent is).
It is judged by the kind, the user, the scopes and the handler (`$request.handler` `identity`, `$request.kind` `person`), and not by the claims of the sign-in.

- `$request.auth_age` and `$request.amr` are NULL there. **So a row that denies on `auth_age` must also name `$request.handler`**, or it refuses every end the page makes.
- A row for the handler `identity`, kind `person` admits the page's end, as `own-grants-end-by-identity` does for a consent.

**What no row can lift.** Ending ANOTHER session needs a fresh login (10 minutes, ASVS V7.5.2).
That stays in the module, as the key mint's does: in the page's code, before the delete, and in the Hook of `session` for the API. A table that allows every delete cannot lift it.

It is asked for a record of a LIVE user only. A user's delete is stored before its sessions end, so the Hook asks no fresh login for a record whose user is gone.
Every verifier refuses the tokens of a deleted user already, so it would guard nothing, and a client token, a key or an agent that may delete a user could not.

`identity.login.allow_unverified` stays a setting for a like reason. An unverified account's login answers the same 401 as a wrong password; a row on `session` answers after the password is right, and would tell.

### Users that your code makes

A login needs a verified email (set by `/otp/verify`), unless `Config.AllowUnverifiedLogin`.

A user your code makes with `id.CreateUser(ctx, email, verified)` has no password until one of the flows sets it. `verified` true says that the address is known to be theirs.

**Who made the user** is on the record, so a row on `created_kind` matches a signed-up user.

| Made by | `created_by` | `created_kind` |
|---|---|---|
| a sign-up | the new user's id | `person` |
| `CreateUser`, with a `Principal` in its context (the request of a person, an agent or a service) | that principal's, and `created_via` too | that principal's |
| `CreateUser`, with none | the new user itself, as a sign-up does | `person` |
| the deploy, which declares the owner | no person: the module as its own handler, see "There is no operator" | |

**A user who is no person** is the user a machine client acts as, an agent or a service. `id.CreateNonPerson(ctx, email)` makes one.

- The kind is the member `person` of `User`, set at the create and never changed (`Immutable`: a write that names it is 400 `immutable` by every route, whatever the rows).
- A sign-up, an invitation's accept, the owner a deploy declares and `CreateUser` make persons.
- `oauth_client.actor_id` names a user who is no person: a create that names a person is refused with 400 `person_actor`.
- Who may make one is the rows' to say: the create is judged by the table of `user` with `person` false in the record.

**It never holds a person's login.** One SQL predicate, `identity.can_login(user)` (it can act and is a person), sits in the statement of every path that issues or extends one, in the issuing transaction:

- a password set, change or reset;
- a login by password, code, passkey or second step, `/login/mfa/enrol` and its confirm, a refresh, `/authorize` and the code exchange;
- a passkey or a factor enrolled, `regenerate_recovery_codes`;
- a link and the Linked sign-in, an invitation's accept, and every route of `/users/{id}/...` with a token the user held.

A person's token or browser session it held before (a login's, or a client's through a consent) no longer authenticates and is not extended: `identity.session_live` reads `can_login` for those rows.

A reset to its address answers as one to an address no account has, whatever it held before: the same answer, no user on the challenge, no mail.
Its machine client's `client_credentials` is its own sign-in, which reads `identity.can_act`.

## Sign-in through another provider

One account is one ID. A token of another identity provider (Keycloak, Auth0, Entra, Google: the package [`oidc`](../contrib/identity/oidc/README.md)) acts as the account a **link** names, never as a string of its own.

A link is a record of the resource `login_identity` (`issuer`, `subject`, and the edge `user`): the pair (`iss`, `sub`) of the provider's token, bound to one user.
The pair is unique among the live links, so it names one account on every store.
No path makes a link from an address, so a token that carries an address nobody linked acts as nobody. A person links once, with the two actions under "Making a link".

### The verifier of a linked token

Give `z0.WithAuth` the module's `Verify` for its own tokens and `id.Linked(idp)` for the provider's. `idp` is `oidc.New(...)`; the README shows the dispatch on `identity.Owns`.

**Wrap it.** A token's Principal from `idp` alone has the bare `sub`. `Linked` runs `idp`, reads `iss`, `sub` and `iat` from its claims (a token without one is `z0.ErrInvalidToken`) and then, in one statement, the live link of exactly that pair.
The Principal keeps the Kind, Via, Scopes, Audience, CheckScopes and Claims of `idp`, and its Actor is the account's id, the same string `Verify` gives.

It is `z0.ErrInvalidToken` when:

- no link exists, or the link ended;
- the user is disabled or deleted;
- the token was issued at or before the user's last `sessions_valid_after` or `factors_reset_at`.

A database outage is the error itself (503), never anonymous.

**It is not the module's own login.** The Principal has no `token_kind`, so the module's account routes, which want the module's login, refuse it.
A row that needs `token_kind` sees none (the direct row: [oidc README](../contrib/identity/oidc/README.md), "The Principal").

That holds for any verifier, not only `oidc`. `Linked` copies the Claims and drops the names z0 keeps for itself (`oidc.OwnClaims`):
`token_kind`, `token_id`, `sid`, `key_scopes`, and the names of a flow run's token, `run_id`, `key`, `node` and `trigger_key`.
So a verifier of your own cannot pass a sign-in off as the module's login or a run's token, nor the provider's own session (`sid`) for the module's login family.

**Several providers.** Call `Linked` once for each provider (Google and Microsoft, say). The module keeps every wrapped verifier for the proofs of a link and accepts a proof when one of them verifies it, so a person may link a pair of each.
A database outage of one of them is not hidden unless a later verifier accepts the proof.

**An ID token acts as a bearer once linked.** With `oidc.WithIDTokens()` (a provider whose tokens are ID tokens, Google) the same token that proved the link authenticates a call afterwards.
It acts as the account the link names: the Principal above, which the rows judge and the module's own account routes refuse. **Link only a provider you want to sign in at**, for that is the consequence.

### Making a link

It is two actions of the person on their own record, each refused as `change_password` is. They want a login of the module (no key and no client token), and the current password or a login of the last 10 minutes.
The rows judge them; both are 404 until `Linked` was called.

1. **`POST /users/{id}/begin_link`** draws a nonce, keeps its digest in a challenge of purpose `link` bound to the caller's login family, and answers it once as `{challenge, expires_in}`.
   The challenge is not a mail code: `/otp/verify` never judges it.
2. **The person signs in at the other provider** with that value as `nonce`. Its token must carry this API's address (`Config.Resource`) in `aud`; for an ID token see below.
3. **`POST /users/{id}/link` with `{proof}`** makes the link: 201 `{login_identity_id}`. In the same transaction the module queues a mail to the person's address, the purpose `login_linked` (a new way to sign in is told, ASVS V6.3.7).

**An ID token's audience (Google).** Give `oidc.New` all four: `oidc.WithIDTokens()`, **`oidc.WithAudience(clientID)`**, `oidc.WithLoginClient(clientID)`, and a `WithClaims` that sets `Audience` to `Config.Resource`.

- **`WithAudience` is required with `WithIDTokens()`.** An ID token's `aud` is the client ID of the app it was issued to.
  Without that check the provider's ID token for ANY client would pass, because a mapper that sets `Audience` overwrites what the token says.
- `oidc.New` refuses to start with `WithIDTokens()` and no `WithAudience` or no `WithLoginClient`.
- The check runs before the mapper, so a mapper can never widen `aud` ([oidc README](../contrib/identity/oidc/README.md), "Google").

**What the second route checks.** It verifies the token with the verifiers given to `Linked` first, outside the transaction, because that may call the provider. It checks the token's `nonce` and audience. Then, in ONE SERIALIZABLE transaction as the person:

1. It refuses when the instant of the request is at or below the user's last mark, because a credential change committed first.
   That is 401 `insufficient_user_authentication`, the step-up, with nothing written and the nonce unspent: a link born dead is never answered 201.
2. It spends the nonce: unused, unexpired, of this login's family and this user, made after the user's last mark.
3. It lets the rows judge the action `link`, and makes the `login_identity`.

**Two proofs are needed.** The account proof is a login of the person and the nonce drawn by that login. The identity proof is the provider's own token holding that nonce.

- A token forwarded from another page or another login, a replayed nonce and one drawn for another login all fail with 401 `invalid_proof`, which does not tell them apart.
- A pair that is linked already, a race of two links included (the unique index is the one rule), is 409 `unique_conflict`.

**The person needs no row to get their own user.** The module builds the link's body itself and writes it as the handler for the person (`z0.AsHandlerFor`).
So the engine's check of its reference `user` asks the rows for the handler's `get` of the user, never the person's own. An app that has no `own-record` row links all the same.
The row is `identity-reads-users`, a Need of the module: the start refuses to run without it.

### Ending a link

An unlink is the person's `DELETE /login_identities/{id}`, judged by the rows. A new link is made again with both proofs:

- a link cannot be restored (the Hook of `login_identity` refuses it, whatever a row says) or patched;
- the create is the module's alone (`Only`: no row lets a person or an agent write one).

**A link is a grant of its user.** It ends, at the commit, at a password change or reset, a factor reset, and the proof of an address that had a password. The instant is `credentials_changed_at`, or `factors_reset_at` when later.
It is refused while its user is disabled, and is deleted with the user (the edge is a cascade).

So a person who changes their password because another held it does not leave that one's sign-in at the provider.

- The change deletes the user's links in its own transaction, as it does the keys and the grants (see "The cut deletes what it ends").
- The hourly prune deletes any link at or below the cut that a write path left. Such a link no longer acts, but a live row would hold its pair and answer 409 to any account that links it.
- The owner declared at the deploy counts a live link as a credential, as a password: an unverified address that holds one is refused (see "The owner the deploy declares").

## Events of the user: a flow or a handler after a sign-up

A handler (`z0.WithPlugin`) that selects the resource `user` hears each write of `users` the module makes, like a write of core, and a rolled-back write leaves no row.
Each is a write of the engine: one `z0.Do` as the person it is for or, for a proof, a change and a factor, as the module's own confirmed fact (see below).

The `Type` of the event is `user.<op>`, or `user.<action>` for a write of an action: a flow triggered by the proof of an address names `user.verify_email`, not `user.patch`. By `Op` of the event the writes are:

| When | `Op` | What `Match` sees (`Old` / `New`) |
|---|---|---|
| a sign-up of a new address (a taken address leaves none) and `CreateUser` | `create` | no `Old`; the new record, unverified |
| the address is verified (`/otp/verify`, `verify`; a `reset` verifies too) | `patch` (the action `verify_email`) | `email_verified_at` empty, then set |
| the address is changed (`/otp/verify`, `change`) | `patch` (the action `confirm_email_change`) | `email` differs |
| a second factor is confirmed (`POST /users/{id}/confirm_authenticator`, and the confirm of a forced enrolment) | `patch` (the action `confirm_authenticator`) | `mfa_confirmed_at` empty, then set |
| a second factor is removed (`POST /users/{id}/remove_authenticator`) | `patch` (the action `remove_authenticator`) | `mfa_confirmed_at` set, then empty |
| an enrolment or a new set of recovery codes (`enrol_authenticator`, `regenerate_recovery_codes`) | `patch` (the action) | the record as it was: the secret and the codes are in no row |

```go
_, opt := z0.WithPlugin(z0.Plugin{Name: "welcome", Handler: z0.Handler{Resources: []string{"user"}, Func: welcome, Match: func(r z0.Request) []string {
	if r.Op == z0.OpPatch && r.Old["email_verified_at"] == nil && r.New["email_verified_at"] != nil {
		return []string{"verified"} // after the email is verified: one row for the handler "welcome", tagged "verified"
	}
	return nil
}}})
// z0.Run(schema.All, opt)
```

**`mfa_confirmed_at`** is a field of `User` the module keeps, the one copy of "a second factor is on" (`identity.factor_on`: set above the last factor reset). A row of `session` reads it with `count(user ...)`.
It is set when a factor is confirmed, and cleared when it is removed or reset, or by the proof of an address. A confirm stamped at or below the last reset is refused.
The API cannot write it, as it cannot write `email_verified_at`.

**Who the event names:**

| Write | The actor of the event |
|---|---|
| a sign-up | the new user: it is written as the person, one `z0.Do` as that person, and the rows of the app judge it |
| `CreateUser` | the principal of its context, or the new user when it has none; the rows judge it too |
| a proof (a verify, a reset), a change and a factor | none: they are the handler's own confirmed facts. The outbox row's `internal_by` is `identity` and its `record_id` is the user |
| the owner a deploy declares (`Z0_OWNER`, `init --owner`) | the module's handler, through the engine at the start: unverified, with no password. The create has its event |

- **`CreateUser` needs the context of the app**: a handler's, a public path's or `App.Context`. Else it makes no user and returns the error.
  A Hook's context is none, because a `Do` inside a Hook is refused: make the user in a handler or through the Writer.
- **A `Match` that panics fails the sign-up**: 503, and nothing is stored, the same for a new and a taken address, to the statement.
- Login and refresh are not writes of a resource: they have no event.

## Mail

```go
send, err := mail.SMTP(os.Getenv("SMTP_URL"), os.Getenv("MAIL_FROM"), id.MailText("web"))
_, mailPlugin := mail.New(send)
```

`mail.SMTP` sends through any SMTP server. `SMTP_URL` is `smtps://user:password@smtp.example.com`, or `smtp://` for STARTTLS, and `MAIL_FROM` is the sender, `Notes <noreply@example.com>` ([contrib/mail](../contrib/mail/README.md) says the rest).

`id.MailText` gives the subject and the text, in English, of every message below. The name of the application in them is that of `WithAppName`.

**Its argument is the `client_id` an invitation is accepted through**: the link of the mail leads to the page `/invitation` of `Config.Issuer`.

- **Without an issuer or a client** an invitation has no text, and its mail is `failed` at once. The invitation stays `pending`, and after the repair it is revoked and made again.
- **A client that does not exist**, or whose `signup_mode` is neither `invitation_only` nor `open`, is an error in the log and in the outbox row. The mail is tried again until the client is repaired.

To change one purpose, or the language, give a function of your own that calls the module's for the rest:

```go
module := id.MailText("web")
text := func(ctx context.Context, m mail.Message) (mail.Text, error) {
	if m.Purpose == identity.PurposeVerify && strings.HasPrefix(m.Locale, "vi") {
		return mail.Text{Subject: "Xác nhận địa chỉ", Body: "Mã của bạn: " + m.Code + "\n..."}, nil
	}
	return module(ctx, m)
}
```

### How a message leaves

The module itself sends nothing. It writes each message, as the handler itself, as a record of the resource `mail` (the plugin `contrib/mail`, [its README](../contrib/mail/README.md)).
The plugin's handler gives it to your `mail.Transport`, `func(ctx, mail.Message) error`.

| In the record | In `mail.Message` | What it is |
|---|---|---|
| the record's id | `ID` | the same at a second try |
| `to` | `To` | the address |
| `purpose` | `Purpose` | which message: the list below |
| `code` | `Code` | the code, of a message that has one |
| `expires_in` | `ExpiresIn` | the time left at the delivery: what the writer gave, less the time since the create, rounded up to a second. A code that has run out by a late retry is dropped, never mailed |
| `locale` | `Locale` | the `Accept-Language` of the request parsed as BCP 47 tags, best first, at most 100 bytes. A header that is not a list of tags gives no locale: the app's default |

List the plugin with its two rows (see "The rows the module needs"). With no plugin nothing is sent and no one can verify.
An administrator turns it off with the setting `mail.send.enabled`: a message is then dropped and its code wiped, never held.

### The messages

**With a code:** `verify`, `reset` and `change` (the new address of a change: `/otp/verify` takes it with that purpose). The code has `identity.otp.digits` digits (8) and is valid `identity.otp.ttl` (10 minutes).

**With none** (NIST SP 800-63B-4 4.1.2.1, 4.2):

| Purpose | What happened |
|---|---|
| `account_exists` | someone signed up with your address |
| `password_changed` | the password is another; the text says what a reset's does, below |
| `email_changed` | the address is another; sent to the old address |
| `login_linked` | a person linked another provider's sign-in. If it was not them, they reset their password by mail, which ends the link too |
| `authenticator_locked` | too many wrong codes of the authenticator: use a recovery code or a passkey, and reset the password by mail if it was not you |
| `factor_added`, `factor_removed` | a second factor was turned on, or removed |
| `factor_reset` | an administrator removed every one |
| `recovery_codes_made` | a set of recovery codes was made for you, who had none: with your first factor, most often. If it was not you, make new ones: these then end |
| `recovery_codes_renewed` | the same, in the place of the set you had, which does not work any more |
| `recovery_code_used` | one of your recovery codes was spent, at a login or a removal. A factor removed with a recovery code sends both this and `factor_removed` |

**What a text of your own must say.** `MailText` does all of it.

- **The text of a code must say what the code is for and end with "if you did not ask for this, ignore this message".** Anyone can make the module send a code to any address, and that line is what stops the owner from reading it out to a stranger.
- **A warning, any purpose with no code, must not say "ignore"**: it says what to do.
- **The text of a reset, and of `PurposePasswordChanged`**, also says that the person's passkeys, authenticator and recovery codes stay, and that one of them is asked for after the new password.
  Whoever fears that somebody else was in the account deletes the passkeys they do not know and makes new recovery codes.
- **The text of `PurposeFactorAdded`** also says to make new recovery codes if it was not the person: whoever added the factor may have got some with it.

### When a message can be lost

**A crash, a full queue or a flood of requests for codes never loses a notice of a change the person asked for.** It is a row of `mail` in the transaction of that change
(`password_changed`, `email_changed`, `login_linked`, `factor_added`, `factor_removed`, `recovery_code_used`, `recovery_codes_made`, `recovery_codes_renewed`).
It is queued at the commit and never before it, and it needs no slot. A change that rolls back tells nothing.

- It is a write of the handler `identity` for the person, judged by the row `identity-creates-mail`.
- **An app that lists the plugin and lacks that row** fails the change (403 or 503, logged as an error naming the row) instead of dropping the notice.

**A notice never rolls back a write that tightens security.** The notices of `authenticator_locked` (the wrong-code count and the lock) and of `factor_reset` (the cleanup of the factor) are rows of the same transaction too.
A committed lock or cleanup has its notice, and a crash before the commit leaves neither.
When the notice is refused (a row, its write) the transaction runs once more without it: the lock or the cleanup commits alone, and the refusal is an error in the log.

**An application with words or rows of its own for the mails meets a purpose it does not know** when a release brings one, as `recovery_codes_made`. Nobody is kept from adding a factor by that:

- **Your Transport has no text for it.** The mail goes out after the commit, so the factor and its codes are there. An error is tried again, and one that wraps `mail.ErrPermanent` ends the row `failed`; both are in the log. Call `MailText` for what you do not write yourself.
- **Your table of `mail` lists the purposes it admits.** A factor is added and its codes are drawn all the same, the person is told of the factor (`factor_added`), and the refusal is an error in the log.
  New codes on their own are refused, 403 `forbidden`, with nothing changed: the mail is the only word of them. Add the purpose to the row.

**A code can be lost, and the person asks again.** It is written in a goroutine after the commit that made it, with a one-minute limit.

- The answer to the client never waits for it and never depends on it: it is the same for a known and an unknown address.
- **At most 64 such writes are in flight, and a code that finds no slot free is lost** (logged). A crash between the commit and the write loses one code too.
- The record carries the request's instant, so its `expires_in` counts from the code's issue, not from the write (TestMailExpiresInCountsFromTheCodesIssue).
- A failed write is logged without the code or the address. A refusal of the rows is logged as an error, naming the row the app lacks.

**Once the row is there** a restart loses nothing. The plugin retries: 20 attempts, then `failed`. A recipient that the server says does not exist is `failed` at once.
A crash between the send and the wipe of the code sends twice; a provider that dedups does it by `Message.ID`.

**Never log or store `Code`.**

## Sign-up modes of a client

A first sign-in never makes an account by itself: a token of another provider that no link names acts as nobody (see "Sign-in through another provider"). What may make one, through a provider's client, is the **mode** of that client, the field `signup_mode` of `oauth_clients`:

| Mode | A sign-up (`POST /signup` with `client_id`) | An accept of an invitation (`POST /invitations/accept` with `client_id`) |
|---|---|---|
| `closed` | 404 `no_such_path`, nothing written | 401 `invalid_invitation`, the invitation stays pending |
| `invitation_only` | 404 | 204 |
| `open` | 202 | 204 |

**A client that an admin or the deploy makes without one is `invitation_only`.** Nothing else is guessed: no purpose of a client (a browser app, a machine, a partner) maps to a mode, and `open` is always somebody's word.

- That is of a create, through the API or by the module. **A `PUT` that leaves the member out leaves the client with no mode**, whatever it had, and nobody joins through it any more: use `PATCH` to change something else of a client.
- A machine client has one too: say `closed` in its record.
- Clearing the mode (`null`, "Not given" on the screen) leaves a client that admits nothing, as `closed` does.
- **A registered client** (RFC 7591) has none, whatever its body says (the member is not read), and so has a client known by a metadata document (it has no row). Both doors refuse them.
  An admin's patch to `invitation_only` or `open` is the only way to admit a registered client.

**In an application of `z0 init`** an owner chooses it on the screen: under "People", "OAuth clients", where the client `web` has the name of the application, by "Who may join".
The first table of `oauth_client` lets a signed-in person find public PKCE assistants made by an owner or the deployment. They see the name, public ID, return addresses and available scopes.
Self-registered, trusted and machine clients stay out. Existing installations get this change as a draft. Review who may create clients before adopting it.

It lets an owner read the clients (`owners-read-clients`) and, in person:

- make one (`owners-make-clients`), but none that is `trusted`, has `pkce_required` off, a `person` ceiling, a `resource` or an actor;
- change who may join through any, and its name (`owners-change-clients`);
- change the addresses it returns to and its scopes (`owners-change-addresses`), but not of one of the deploy, nor of a `trusted` one: nobody is asked before that one gets a code.

What goes past that, and a secret, is for a row of yours, in the table. An application that runs already has the new table as a draft.

**A second app, from "New OAuth client" to the first sign-in.** Lan's shop has an app for whoever delivers, made by somebody else:

1. Under "OAuth clients" she presses "New OAuth client", and signs in again if she did so more than five minutes ago.
2. She writes its name, "Delivery". "Invitation only" is chosen.
3. Under "Addresses" she writes what the builder of the app gave her, `["https://delivery.example.com/callback"]`, and presses "Create".
4. The page that opens has the "Client id". She sends it to the builder: it is no secret.
5. The app gives it, with the address of the shop as the issuer, to its OpenID Connect library, which sends people to `/authorize` with PKCE.
6. Lan invites Minh under "Invitations". He opens the link of the mail and chooses a password.
7. He opens the app, comes to the sign-in of the shop, and gives his address and the password.
8. The page says that Delivery asks to sign him in, that whoever runs the shop added it, and what it gets: "know who you are". He presses "Allow".
9. The app has his ID token, and an access token of the kind `agent`: at the API it may do what your rows let an assistant do for him.
10. When Lan gives the app another address later, Minh is asked once more ("When consent is asked again", below).

**At the pages of your application** (z0 UI) a person comes through the client that `identity.WithOwnClient` or `identity.WithPagesClient` names. While it is `open`, the sign-in page has "Create an account" ("The pages of your application", below).
Name the client that `id.MailText` is given. With none named nobody makes an account there, whatever the clients say. In a sign-in for an authorization request it is the client of the request.

**Who may write it** is for the rows of `oauth_client`, as for any other field of a client. **It is the field that widens a client the most: `open` lets anyone make an account.**

- A registrant's rows admit `closed` only, in their conditions on a create. The shipped `register` row has `signup_mode` equal to `closed`, so a person or an agent cannot make a client through which anyone may sign up.
- List `signup_mode` in `fields` only for a person who may change it. The shipped `own-change` row does not.

**When a change is in effect.** For every door that starts after the patch commits. A door reads the mode inside its own transaction (the first statement of the `z0.Do`), so one that began before the commit may still use the old mode.

**A sign-up that waits for its code asks again at the verify.** When the client is no longer `open`:

- No verify is admitted, whether the code is the sign-up's own or one sent again (`POST /otp`, purpose `verify`), which never carries the sign-up's pair.
- The answer is the same 401 `invalid_code`: the code is not spent, nothing is linked, and the address is not verified. The same code verifies once the client is open again.

The client is on the user's row (`users.signup_client_id`): every sign-up through a client writes it in its create, and nothing changes it.

- An account made another way has none, and its verify asks no client: one made by an admin, by the owner, or by a sign-up with no client while the provider was off.
- A password reset of an existing account is not covered: closing a client does not disable the accounts made through it.
- An accept is one transaction, so it has no such wait.

*Examples only, none of them a default:* a staff app of an ERP that people join by invitation is `invitation_only`; a public shop that anyone may join is `open`; a service that only signs in as itself is `closed`.

**Without the provider** there are no clients: the setting `identity.signup.open` decides `POST /signup`, and the invitation's accept needs no client.
With `Config.Issuer`, `Config.SignupOpen` is refused by `New` and the setting is not declared: a global switch would let a sign-up through whatever the client says.

### An identity proof at a door

`POST /signup` takes `{email, proof}` in place of a password, and `POST /invitations/accept` may carry a `proof`: a token of another provider (the verifiers given to `Linked`; a provider only), holding this API's address in `aud`.

The client's mode is read first, so a closed or unknown client costs no hash and no call to the verifier. The proof is verified before the address is read.
Its refusal is the one 401 `invalid_proof` (the accept's one 401 `invalid_invitation`).

It carries no nonce: there is no account yet to draw one. The `aud` binds it to this API, and the code mailed to the address is what proves the address. What a door checks of the proof, and the risk that is left (ASVS 5.0 V10.5.1):

**Fresh.** Its `iat` lies within `identity.proof.max_age` of now: 5 minutes by default, a setting of the provider, 1 minute to 1 hour. A proof with no `iat` is refused. A longer bound leaves a stolen live token usable longer.

**Once.** A second use, at a sign-up or at an accept, is the same refusal and writes nothing. A door that writes nothing spends nothing.

- The digest of a proof that a door used is kept in `proof_used`, in the transaction of the door, until `max(exp, iat + 1 hour) + 5 minutes`.
  1 hour is the upper bound of `identity.proof.max_age`, so raising the setting later reopens nothing. 5 minutes is the most clock skew `oidc` allows past `exp` (`oidc.MaxClockSkew`).
- The digest is of what the verifier vouched for (`iss`, `sub`, `iat`, and `jti` when there is one), not of the token's bytes: an ES256 or ES384 signature `(r, s)` is also valid as `(r, n-s)`, another string of the same proof.
- Two tokens of one person issued in the same second with no `jti` are one proof, and the second is refused.
- `Prune` deletes the digests that have ended.

**What is left.** With no nonce a token is bound to this API by its `aud` only. A thief who holds a victim's live token, an unlinked one, can still use it once inside the bound, at a door whose client is open.
With an address of the thief's own, and the code mailed to it, the thief links the victim's pair to the thief's new account.
The victim's next sign-in through that provider then lands there (login CSRF).

The bound and the single use shrink that window to one use in a few minutes; they do not close it. **An application that cannot take the risk keeps its clients `closed` or `invitation_only`.**
An RP login flow that sends a nonce is not built.

### What a proof links

**At a sign-up** the pair (`iss`, `sub`) is kept with the challenge of a NEW user only, and the user has no password.
The transaction that verifies the address also makes the link (`login_identity`), so a link acts only after both the proof and the address are proved.

- A taken address, an address that a proof's `email` claim names, and a pair that is linked already all answer the same 202 and link nothing.
  A taken address mails its owner, as before; a linked pair makes no user, a challenge no code opens and no mail.
- If the pair is linked to another account between the sign-up and the verify, the verify is 409 `unique_conflict` and writes nothing: the address stays unverified and the code is not spent.

**At an accept** the user the accept MADE is linked to the pair. An address that already had a user is left as it is, with no link, and the answer is the same 204. A pair that is linked already is 409 and nothing is written.

**A code sent again** (`POST /otp`, purpose `verify`) proves the address and keeps no pair: the account it verifies is linked to nobody.
Were a pair kept, whoever signed up with another person's address and his own proof would link his sign-in to the account its owner then verifies (the pre-hijack that a verify ends for a password).
The person who wants the link signs up again with a fresh proof once the address is free, or links from a session (`begin_link`, `link`).

**The row it needs** is `identity-reads-users`, as `identity-reads-clients` is for the consent. The link names its user, and the check of that reference asks the rows for the handler's `get` of the user:
`$request.handler` is `identity`, the action is `get`, on `user`. The verify of a sign-up with a proof and the accept's transaction ask it when they make the link.

- An app with no such row does not start: it is a Need of the handler.
- A row that refuses it later answers 403 `forbidden` (never 503) and writes nothing: the code of a verify stays unspent, and an invitation stays pending.
- **The row must not depend on the user's record** (its address, its verified state). The sign-up asks nothing of the row, so it answers a new and a taken address alike.
  A row that judged the record would tell them apart at the verify.

## Invitations

An invitation asks a person to prove an address: they get a mailed token, and the proof makes them a verified user. The resource comes with the module; list the mail plugin beside it.

The inviter makes `POST /invitations {"email": ...}`, or in z0 UI a record of the list "Invitations": it is in the menu under "People" in what `z0 init` makes, and under "System" where `ui.New` is not told otherwise
([z0 UI](ui.md#how-the-menu-is-made)). Its `status` is `pending`, `accepted`, `expired` or `revoked`, each of the last three final.

- **The life** is `identity.invitation.ttl` (above), taken at the create; `expires_at` cannot be written by the client.
- **To invite again** is to revoke (`POST /invitations/{id}/revoke`, which clears the digest) and create: a new record and a new token. A delete does not revoke, and a record that was deleted is not restored.
- The create is `422` when no mail plugin is listed. Its answer does not depend on whether the address has a user.
- **While nobody can join, nobody is invited**: the create is `422 hook_refused`, with `nobody_may_join` in its `errors`, where the client given to `id.MailText` is `closed`, or has no mode, and it says to choose who may join first ([the modes](#sign-up-modes-of-a-client)).
  An invitation of before stays `pending`. Its link says that nobody can join at the moment and that it is not used up, and it works again, until its end, as soon as the mode admits it.
  Whoever may not invite gets the 403 of your rows, whatever the mode is.

**The mail says who invites**: the name of the one who made the invitation (a field `name` of your `User`), or their address. Whoever is invited is nobody yet, so the module asks your rows for the inviter's record as the invitation itself:
an actor whose id is that of the invitation, of the kind `unknown` and with no token, which no request ever is.

- The row `invited-see-who-invites` of the module's table of `user` says yes. Where your table does not, the mail names nobody.
- The answer is a yes or a no: `fields` of a row are not read here, so a row that is to hide the name or the address refuses.

A name is said only when it is words: one with an address, a digit, a line break or a mark of HTML in it gives way to the address.

**Who invites.** The owners read the invitations, and create and revoke one in person (`owner-reads-invitations`, `owner-invites`). Whoever else may is a row of yours, in the table of `invitation`.

- `send` is judged by rows like any action, and the module's table gives it to the module. **A row of yours that admits every principal on `invitation` admits it too**, so scope your rows to the people they name.
- `accept` is the module's alone, so core's `POST /invitations/{id}/accept` is a 403 whatever the table says.

**The module mails it.** After the commit of the create its handler runs the action `send` as itself (`identity-sends-invitations`). In one commit it draws the token, keeps its SHA-256 and queues the mail:
`purpose` `invite`, `record_id` the invitation's id, `ExpiresIn` the time left at the delivery. However often the event is delivered, one mail goes out.

- There is no row for you to write. **In a table of `invitation` of your own keep that row.** Without it nothing is mailed, the invitation stays `pending` with no `sent_at`, and the log says so.
  Revoke it and create it again once the row is there.
- **The clear token** is the Secret `code` of the mail record and nowhere else: not in an answer, an event, an audit row or a log, and no API or data path reads it. The mail handler wipes it at the delivery.
  Go the app trusts, a `Do` with `Tx.Get` or a Hook's reader, sees the column raw, as it sees any.

**The flow ends it.** The flow `identity_invitation` waits for the status to leave `pending` until `expires_at`, and marks the invitation `expired` at the deadline. It reads and expires an invitation and writes no mail.

**An application of v0.7.0 that upgrades** has a flow that mails, and two drafts wait for its owner. Put them in force in this order:

1. the newer version of the table of `invitation`: from then on the module mails;
2. the newer version of the flow `identity_invitation`, which mails no more. If you changed that flow, take the step `send` out of your own version.

- Before the first, the old flow goes on mailing each invitation once.
- An invitation made between the two is mailed once, and its run of the old flow stops as an incident. A retry does not pass it: terminate the run.
- **In the other order nobody mails the invitations made in between.** Their `sent_at` stays empty: revoke each and make it again.

### The accept

`POST {Prefix}/invitations/accept {"token": ...}` is public, and throttled before anything is read. It answers `204` with no body, no session and no role.
The user of the address is made with the address verified. An existing unverified user is verified as the proof of a code of `otp/verify` does it.

- With the provider the body also names the `client_id` it goes through, whose mode must be `invitation_only` or `open`, else the same 401. It may carry a `proof`: see "Sign-up modes of a client".
- A disabled user's address is refused with nothing written.
- Every refusal, whatever the cause (unknown, malformed, used, revoked, expired, deleted, disabled), is the same `401 invalid_invitation`.

**A password with the accept.** The body may carry a `password` (not beside a `proof`: 400), so that a person is ready in one step.
It is set for the user this accept makes or proves for the first time, and for nobody else. An account that was verified before keeps its password, or its lack of one, and the answer is the same `204`.

An invitation never resets a password, or whoever may invite could take over an account whose mailbox they read once. A person who had an account and forgot its password resets it ("Forgot your password?").

The order of the checks tells nothing of an account:

1. The throttle.
2. What is wrong with the password by itself: 400 for every token, a dead one too. Then its hash, once, before the transaction.
3. In the transaction, the invitation.
4. Whether the password is the name in the invited address: 400, the invitation stays pending, and the same link takes a better password.
5. Only then the user.

### The page of the link

With `Config.Issuer`, send the person to `GET /invitation?token=<the code of the mail>&client_id=<your client>`, the link that `id.MailText("<your client>")` writes.
The page shows the address, asks for a password, and leads to the sign-in, where the address is filled in. Opening it changes nothing, however often a mail scanner does; its button accepts.
An app that writes its own page posts to the route above.

**The token is in that address until somebody accepts or the invitation ends.** z0 logs no query and the page sends no referrer, so see that a proxy in front of the app does not log the query of `/invitation` either.

## Throttle

Past a limit the answer is 429. Every attempt of a password route is counted before the password is checked, a good one too.

| What is counted | Limit |
|---|---|
| a password attempt, for a pair (email, address) | 5 per 15 minutes |
| a password attempt, for an address | 50 per 15 minutes |
| a password attempt, for an account; charged only for an attempt that passed the first two | 100 per hour |
| the sends of a code, for a pair | 5 per hour |
| the sends of a code, for an email | 20 per hour |
| the sends of a code, for an address | 50 per 15 minutes |
| a guess at a code, for a pair | 5 |
| the refused requests of `/token` and `/revoke` that name no client, for an address | `identity.token.ip_rate`, 1000 per `identity.throttle.window` by default (10 to 100000, live) |

The last is one bucket that the two routes share. It counts a refused refresh at `/token`, a `/revoke` that ends nothing, and at `/token` a refresh token or a code of a public client that is no row at all.
A request that refreshes or revokes is never refused.

**Behind a proxy set `Config.TrustedProxies`**, or every client shares one address: the address is `RemoteAddr`.

**Put an ordinary rate limiter in front of the routes.** A refused attempt costs no hash, but still writes rows.

## Tokens and keys

| Token | Its life | What it is |
|---|---|---|
| `z0at_` | 1 hour | access |
| `z0rt_` | 30 days unused, and 90 from the login | refresh |
| `z0k_` | at most 90 days | a key: "The life of a key", below |

After the prefix come 32 random bytes; only the SHA-256 of the token is stored. The lifetimes are the defaults of the settings `identity.token.access_ttl`, `idle_ttl`, `absolute_ttl` and `reuse_grace`, which `contrib/settings` lets an administrator change live.

**The check.** `id.Verify` reads one row by digest on every request (no cache: a revoke is at once) and refuses a token whose user is disabled or deleted.

It is made once, when the request starts. A request verified before the disable runs to its end, so its writes may commit up to 30 seconds after it (the request's deadline).
A key's mint reads the user again in its own transaction: one that reads after the disable committed is refused, and one whose read came before that commit is not.

**The audience.** A token's audience is `Resource` and `Resource/mcp`, so a login token works on the API and on `/mcp`. A key says its own audience: leave `/mcp` out and it is refused there.

**The whole path of an agent.** A user logs in and sends `POST /api_keys` with the scopes the agent needs (a string, the names separated by spaces), `"kind": "agent"` and `/mcp` in the audience.
The agent sends the key as `Authorization: Bearer`.

### A refresh token used twice

**A used token presented again revokes its whole family**, the pair the last refresh gave included, but for the short grace of an authenticated confidential client. A thief and the owner look alike, so a person whose two tabs refresh together signs in again (RFC 9700 4.14.2, ASVS 5.0 V10.4.5).

- For a public client and for a login's family there is no grace at all, because nobody was authenticated. It holds in the same instant too, and when two refreshes race: the one that loses finds the token used and ends the family.
- An authenticated confidential client has a grace of 10 seconds (`reuse_grace`, at most 60): inside it the second use is only refused, and after it the family is revoked.
- The grace never returns the pair of a lost answer. **A client refreshes one at a time** (single flight), and one that lost an answer logs in again.

### What ends the tokens of a user

- **A reset** revokes every token and key of the user.
- **A change of password** revokes the other sessions; the caller's own stays.
- Both end the keys, the OAuth grants and the links to other providers' sign-ins made before them (Lean `credReset`: `credentials_changed_at` is the one instant of both).
- **A revoke of a family** does not touch a key made from it: delete the key.

### The life of a key

A key lives at most `identity.api_key.max_ttl` (default `WithMaxKeyTTL`, **90 days**).

- A `POST /api_keys` without `expires_at` gets that end. One that asks for a later one is a 422 `hook_refused` naming `/expires_at`.
- The Hook of `APIKey` sets and judges it by the database's clock in the mint's transaction, the clock the verifier compares it with. The rows of the policy judge the key with that end, as it is stored.
- **To renew a key**, mint a new one before `expires_at` (which `GET /api_keys` shows) and delete the old one. The end cannot be changed, and z0 sends no warning.
- **An app whose keys must be able to live for ever** says `identity.WithMaxKeyTTL(0)`, or stores `identity.api_key.max_ttl` as 0: no cap, and a key without `expires_at` never expires.

**A key stored before keeps the end it has, or none**: nothing shortens it (the data cannot tell whether its owner meant it to last). To find the ones with no end, then delete them and mint new ones:
`SELECT id, actor_id, name, created_at FROM api_keys WHERE expires_at IS NULL AND deleted_at IS NULL`.

### The kind of a token

| Token | Its kind | `Via` |
|---|---|---|
| of a login | `person` | none |
| made before the column `principal_kind` | `person`, since a login made it | none |
| a key | what its minter wrote in `kind`: `agent` or `service`, never `person` | the key's id, for a key of kind `agent` |
| a key made before the kind existed | `z0.KindUnknown` (see "Upgrading from v0.3.0") | none |

- **An access token** has the kind its row stores in `principal_kind`, and the `Via` of the column `via`. A refresh keeps the kind, `via`, `client_id` and `grant_id` of the token it replaces.
- **A row that stores any other word** than `person`, `agent` or `service` is refused (401) and logged: a kind this release does not know is nobody's.
- **A key cannot be made without a kind**: the person decides, nothing is guessed.
- **Only a person's login mints a key that shows itself at once.** An agent or a service whose rows allow a create gets a `pending` key, with no `digest`: "Making a key", above.
- **The writes of an agent's key** record the person as the actor and the key as `via`.
- The columns `client_id` and `grant_id`, and the kinds of row `code` and `browser`, are written by the provider (see "The authorization server"). A login's tokens have no `client_id` and no `grant_id`.

A Rule reads the kind as `req.Kind`. It is the kind the token declares: z0 cannot know whether a person, or an AI that holds a person's login, pressed a button ([auth.md](auth.md), "Who is calling").

## The provider keys, the JWKS and the first user

Set `Config.Issuer`: an https address, a path allowed, no query, fragment or trailing slash; http only for localhost.
Give the app `z0.WithKeyEncryptionKey`, 32 random bytes kept outside the database (an environment variable, a file, a secret manager).
There is no default, and the app refuses to start without one: the signing keys and the second factors are Secret fields.

- **The tables.** The module then brings the resources of the provider, `SigningKey` among them: run `migrate diff`, which writes it with the Private `signing_horizon` and the provider's part of the module's SQL file.
- **The address.** Give `id.Issuer()` to `z0.WithAuth`: the RFC 9728 document then names it, and a client reads its RFC 8414 document at `/.well-known/oauth-authorization-server`.
  For an issuer with a path it is at that name inserted between the host and the path, and at the issuer followed by the name.

### The signing keys

The start of the application makes one RS256 key (3072 bits, ASVS V11.2.3), and one for each other algorithm that has no active key: `WithSigningAlgorithms("RS256", "ES256")` adds an ES256 one.
A 2048 bit key made before stays good and leaves by the normal rotation. A restart that finds an active key writes nothing.

**Who reads a private key.** `private_enc` is a Secret field: core seals it at rest under the app's key encryption key, bound to its record, so a value moved to another record does not open.
Core opens it for the module's own code alone, the Hook of `signing_key` and a `z0.Do` as the module's handler ([schema.md](schema.md), "Secret").
Another plugin's Hook, Match or Do reads the record without it, and no answer holds it, whatever the rows say.

Only `public_jwk` is readable through the API. The rows of the policy decide who may read it, and no write of it comes through the API. The kid is the RFC 7638 thumbprint of the public key.
A signature is `Identity.Sign(ctx, claimsJSON, typ)`.

**How the start makes them.** It is the module's own start (`Plugin.Start`, in `Identity.Plugin()`); `identity.New` makes none.

- It runs after the app checked the rows the module needs ("The rows the module needs", on every start). So a restart under rows that refuse the handler fails there, naming them.
- It goes through the engine as the handler in two transactions, a create of the next key and then the action `rotate`, each with its outbox row and the Hook of the key.
- Replicas that start together make one. A unique index allows one active and one next key for each algorithm, and the writers of one algorithm queue on an advisory lock; the later ones find the key made.

**An algorithm added later** to an application that already runs (the table `signing_horizon` has its row) cannot sign at once.
The database gives its first key the same wait as any next key, the later of the max-age last seen and the horizon, and `rotate` is refused until then.

- The start ends OK, with that key made and published in the JWKS as `next`, and logs a warning that names the algorithm and the instant it can sign (`can_sign_at`).
- A token that needs that algorithm fails at the issue with `ErrNoSigningKey`, never with another algorithm's key, until `Rotate` makes the key active after that instant. The app's schedule or its own code calls `Rotate`.
- A database with no horizon row (a new one) has no wait for its first keys.

### Rotation

A person makes a key with `POST /signing_keys` (it is listed in the JWKS as next) and makes it active with the action `rotate`, the old active key retired in one transaction.
With the setting `identity.signing_key.rotate_every` the module does both itself, in the hourly prune of the app ("Operations").

**The wait.** A rotate refuses (`ErrKeyNotPublished`; through the API its words in a 422) until the next key has been published for the setting `identity.signing_key.jwks_max_age` (default 10 minutes).
That is the time clients and resource servers had to fetch it.

**A key that leaked** has to go at once, and a rotate is too slow for it: the new key waits for the max-age, and the old one is listed for the retired window more. Stop the application, and in the database:

```sql
TRUNCATE signing_keys, signing_horizon;
```

The start makes a new key and signs with it at once, as in a new application. Another application may hold the old list for the max-age: until it asks again it takes what the old key signed, and refuses what the new one did.

**The way out.** A retired key stays in the JWKS for `identity.signing_key.retired_window` (default 24 hours: at least the life of the longest token it signed) and then leaves it; its row stays.

Both settings are live; an app that wants a person to confirm a change of them adds a row ("Settings a person confirms"). The key encryption key is changed as written under "Changing the key encryption key".

**Lowering the max-age does not shorten a wait already owed.** A client may hold a JWKS answer for the max-age it announced, so the module keeps a horizon (the table `signing_horizon`, migration `20261214000000`).
When it sees the setting change, it raises the horizon to the later of itself and then plus the old value, and a next key signs no earlier than it.

The database counts both, on its own clock and in the transaction of the key row (the trigger of `signing_keys`, migration `20261216000000`), whether the API or the schedule writes:

- a next key gets `not_before` = the later of now plus the max-age last seen and the horizon;
- no rotate makes a key active before the later of its `not_before` and the horizon.

**The rows judge the module's own writes.** They go through the engine as the handler: the rows of `signing_key` for the handler judge them ("The rows the module needs"), and the Hook of the key runs.
A handler of `signing_key` hears an outbox row for the create, the rotate and the retire it queues.

A refusal, of a row removed after the start for example, is an error of the job, logged on stderr with the module's name: a scheduled rotation that is refused fails loudly, never as a skip.
The error is `z0.ErrForbidden` or, when the handler's rows do not let it read the key, `z0.ErrNotFound`.

### The documents and the first user

- **The JWKS** is `GET {origin}/.well-known/jwks.json`: the active, next and retired-in-window keys as public JWKs, never a private member.
- **The RFC 8414 document** names what a client can use now, and no more. It is made for each request, so it follows the settings; a cache may keep a copy for five minutes. It lists:
  - the issuer, `jwks_uri` and the scopes the application declared;
  - `authorization_endpoint` and `token_endpoint` with the response type `code`, and the grant types `authorization_code` and `refresh_token`;
  - `S256` as the only challenge method, the three authentication methods of a client, and `authorization_response_iss_parameter_supported`;
  - `registration_endpoint` only while `identity.registration.enabled` is on, and `client_id_metadata_document_supported: true` only while `identity.client_metadata.enabled` is on.
- **The first user.** A closed application has nobody who may sign up: the deploy declares the owner (`Z0_OWNER`, see "The owner the deploy declares").
  The start makes that user unverified, and the person proves the address with an email code.
- **The module has no command line and no `AddUser`.** A key rotation is the schedule `identity.signing_key.rotate_every` (0 is off), run by the hourly prune, or the API's actions on `signing_key`.
  A new key encryption key is taken into use by `<app> rewrap`.

### Changing the key encryption key

The module has no key of its own. The private signing keys (`signing_keys.private_enc`) and the TOTP secrets (`mfa.secret`) are Secret fields, sealed at rest under the app's key encryption key (`z0.WithKeyEncryptionKey`, [schema.md](schema.md) "Secret"), each bound to its record.

Change the key by the steps of [operating.md](operating.md), "The key encryption key". **No start seals anything again, only `<app> rewrap` does**, so the old key leaves only after a `rewrap` that fails on nothing, or names only values that neither key opens.
With an `Issuer` the start opens the active and next signing keys first: an app given another key refuses to start and writes no key, and the missing key is the only way back.

**A value `rewrap` names** opens under no key given (another key, or a row copied from another place), and is left as it is. Do one of three:

- give the missing key;
- for a factor, have an admin reset it (the action `reset_factors` of `user`);
- for a signing key, leave it when it is retired: a key row is never deleted, so `rewrap` names it still.

**If the old key leaked together with the database, sealing again is not enough**: what it sealed is known. So replace the signing keys at once ("[Rotation](#rotation)") and have the authenticators enrolled anew.

## The authorization server

With `Config.Issuer` set the module is an OAuth 2.1 authorization server for the clients an admin registered. It has the authorization code grant with PKCE (S256 only; `plain` is refused for every client), the refresh grant, and resource indicators (RFC 8707).

The audience of a token is the one resource the request named: one of this server's two, the API and `/mcp`, or the resource of a resource server, see "Introspection".
The scheme and the host of a `resource` compare without case (RFC 3986 6.2.2.1).

It serves, at the host root:

| Route | What it is |
|---|---|
| `GET /authorize` | the authorization request |
| `POST /authorize` | the same, with the parameters as a form of at most 4 KiB, none in its address (OpenID Connect Core 3.1.2.1). It answers `303` to the `GET` with them |
| `GET` and `POST /login` | the sign-in page |
| `GET` and `POST /consent` | the consent page |
| `POST /logout` | ends the browser session |
| `POST /revoke` | "Revocation", below |
| `POST /token` | the one token endpoint, with one form reader and one error writer (RFC 6749 5.2) |

A client may post to `/authorize` from its own site. The `303` lets the session cookie, which is `SameSite=Lax`, go with the `GET`, and every check is the `GET`'s.

### The pages

The login and the consent page are plain HTML, with no external asset, and every value is escaped.
No script runs but one, allowed by its hash (see "Passkeys"): the passkey ceremony of the login and the second-step pages, and the button that shows a password.

The consent page shows, in this order: the client's host and the host of the redirect address, then its name, the scopes in words, the resource, and what the token will be.

**A scope in words** distinguishes “List invoices” from “View invoice”, and “Delete invoice” from “Permanently delete invoice”. The exact scopes stand under “The exact names”, which is closed at first (`Page.Names` in a page of your own).

- Identity takes the singular and plural from the schema. An action can add [a literal explanation](schema.md) with `ScopeDescription`. The resource's `ScopeDescriptions()` describes extra names from `Scopes()` alone. Comments remain API documentation.
- Different app scopes keep their own codes even if the author gives them identical explanations. A saved grant can still show a code after the issuer stops offering it. That code has no description and cannot be requested again.
- **What only reads comes first**, then what tries and what saves a draft, and last what changes something or puts it in force.
- **The rules and the flows have words of their own**, the same for everybody: "read the rules of Shop", "try the rules of Shop", "write drafts of rules for Shop", "change the rules of Shop", "put rules in force, which decides who may do what in Shop", and the same of the flows.
  A rule and its versions are one thing there. What is saved of either counts for nothing before somebody puts it in force.
  The page names what can only be drafted, a rule, a flow or both. For rules it says "It cannot put a rule in force: only you can", and to who is no owner "It cannot put a rule in force" (`Page.Limit`).
- A name with no known explanation, such as `routes:<ID>` of a route, appears as its exact code.
- So does one of a resource that the person may not list, asked of the rules when the page is shown: the page names nothing that your application would not show them.
- "Connected apps" on the page of the account says the same words.
- For business scopes (`Page.Reaches`), the page explains that the rules decide each request. An assistant may reach more or less than you, including work by others.
- On a repeat consent, `Page.Held` lists scopes already granted for this client and address. `Page.Adding` lists new ones. All sessions share the grant. Declining keeps it.

- **Of a client that the deploy or an owner added** it says that the client asks to sign the person in, where the scopes are no more than `openid` and `email`, and else to use their account in your application; and that whoever runs it added the client.
- **Of any other** it says that the client asks to act on the person's behalf, as an assistant when its ceiling is `agent`.

- **`WithPageHandler(h)`** replaces both with the application's own handler. It finds the values with `PageFrom(r)` and posts to `/login` and `/consent` with the same field names (`request`, `csrf`, `username`, `password`, `decision`, `kind`, `mark`).
  On consent, show `Page.Email` and any `Page.Notice`. Return `Page.Mark` unchanged for **both** Allow and Deny, including when the same browser has another tab open.
  The security headers are set before it runs, and the error page stays the module's.
- The pages are never framed, never cached and send no referrer. They answer no `Access-Control-*` header: they are for a browser, not for another origin's script.
- After a POST the answer is `303`, never `307`.

### The browser session

A cookie `__Host-z0_session` (Secure, HttpOnly, SameSite=Lax, no Domain) holds an id whose digest is a row of kind `browser`.

- It is made at the login, a new one every time (fixation), and ends at the idle and absolute limits below.
- The provider's pages read it, and the pages of your application ("The pages of your application: z0 UI"). An API call that carries it is anonymous.
- `POST /logout` (the consent page offers a Sign out button) revokes the session of the cookie and clears it (ASVS V7.4.4).
- A person lists and ends their browser sessions, and their logins, at `GET /sessions`, `DELETE /sessions/{id}` and on the account page (below).

A form carries a CSRF token, and a cross-origin POST is refused: `net/http`'s CrossOriginProtection answers 403 `text/plain`. What a script of another origin may call is in "Browser clients and CORS".

### Clients

A client is a record of the resource `oauth_clients` (`OAuthClient`). Who may register one and change it are rows of the policy (for `oauth_client`, `register` and `admin-writes-clients`).

| Member | What it is |
|---|---|
| `client_id` | random |
| the name | what the consent page shows |
| the redirect addresses | one to ten, exact |
| the allowed scopes | among the scopes the application declares: the operations' scopes, or those of `WithScopes`, and `openid email offline_access`; not `profile`, see `/userinfo` |
| `kind_ceiling` | the most a token of the client may be: `person`, `agent` or `service` |
| the authentication method | `none`, `client_secret_basic` or `client_secret_post` |

**There is no client tool.** The command `z0identity client add|set|secret` and the functions `AddClient`, `SetClient` and `RotateClientSecret` are gone. Beside a client that makes itself known (below), one is made in three ways:

- **by an admin's rows, through the API**: public, never trusted, with PKCE. The shipped row `register` judges `token_endpoint_auth_method` `none`, PKCE, no `resource`, no `actor_id`, not `trusted`, and an `agent` or `service` ceiling.
  What a person makes by it, people may then consent to at the kind `agent`, whoever that person is, and the page says that nobody has checked it. A table of `oauth_grant` of yours can be narrower;
- **by a person, through the API**, when it is a confidential client;
- **by the module**, for the application’s own pages, below.

**Scopes.** The Hook refuses a scope outside that list (`unknown_scope`), and an issued token never carries one.
A client that asks for no scope gets every scope it may have, `offline_access` included, and the consent page lists them all.

**A redirect address** is one of three:

- an https one;
- an http one for `localhost`, `127.0.0.1` or `[::1]`; the port may then differ at the request (RFC 8252 7.3);
- a private-use scheme of a reverse domain name with one slash and no host, `com.example.app:/cb` (RFC 8252 7.1).

It has no fragment, and no response parameter (`code`, `state`, `error`, ...) in its query. Matching is otherwise an exact string comparison.

The private-use scheme departs from the MCP security considerations, by decision. They say every redirect address MUST be `localhost` or https, and point to OAuth 2.1 §1.5, which allows a native app's private-use scheme.
RFC 8252 §7 says an authorization server MUST offer all three kinds.
Any program of the machine can claim the scheme, **so a client on it is never taken for identified and is asked every time**.

**The client of an AI on the person's own machine.** An owner [makes one](mcp.md#an-ai-that-operates-an-application) in the application.
A new application has none. The consent page says what it asks for and gives the exact names too.

- Allow only what you started. Any program on your device could take the reply. Never send anyone the address you come to after Allow.
- Scopes limit what it can ask for. The rows judge each call by who the person is then. Before making someone an owner, have them check **Connected apps**.
- Even `decisions:evaluate` can reveal data, for example a count of invoices. Leave it out unless needed.
- Disconnect, a new password or a reset of the second factor ends the consent.

### The secret of a client

**A secret is never chosen by a registrant** (RFC 6749 2.3.1, 10.10). z0 draws it, and no body can name it: core's 400 `generated` for `secret`, `secret_previous` and `secret_previous_until`.

It is no column of the client. It is the row of a Digest resource, `oauth_client_secrets` (`OAuthClientSecret`), as `api_key` is: one live row for a confidential client (`oauth_client_id` is the edge to its row, unique).
`secret` there is the SHA-256 digest in hex, never read back.

1. A person with a row for `oauth_client_secret`, and with no `Via`, makes it with `POST /oauth_client_secrets`. The answer shows it once.
2. **To rotate it**: `POST /oauth_client_secrets/{id}/regenerate`, which shows the new one once.
   The old value works for `identity.client.secret_overlap` (a Live setting, 1 hour by default, Min 0: 0 means no overlap).

What to know:

- `regenerate` keeps the digest it replaces in `secret_previous` until `secret_previous_until`. `/token`, `/introspect` and `/revoke` accept the current digest, and the previous one while its window is open.
  They answer a value after the window as they answer an unknown client.
- A second regenerate drops the previous digest at once.
- Who may create or regenerate one is for the rows of `oauth_client_secret`. `oauth_client_id` is a filterable field, so an app can scope them to its own clients.
- The create reads the client as the writer would, judged by the rows of `oauth_client`. A person who may not get a client cannot make its secret, and is told what an unknown client is told (422).
- A public, dynamic or CIMD client has no row, so core's purge of a pending row never reaches a client.
- The secret was a column of `oauth_clients` once: `migrate diff` writes the change of the schema, and there is no data migration.
- **The deploy holds no secret.** The first install needs the row of `oauth_client` for the module's own client, and the start needs none for `oauth_client_secret`.

### Four values that widen a client

These widen a client past what any registrant should give it:

| Value | What it does |
|---|---|
| `trusted` | the client skips the consent page, never the consent question: the policy is asked as for a click |
| `pkce_required` false | for a conformance client only: it does not meet ASVS 5.0 V10.4.6 (L2) |
| a `person` ceiling | a token of the client may be a person's |
| a `signup_mode` that is not `closed` | a client through which anyone, or an invited person, may make an account: "Sign-up modes of a client" |

The rows judge them, not the Hook. The shipped `register` row admits a create with `trusted` false, `pkce_required` true, `signup_mode` closed and an `agent` or `service` ceiling, and an admin's row lists the `fields` a patch may change.
An admin's row sets them through the API (the command `z0identity client add|set` is gone).

A public client (no secret) is never stored with PKCE off.

On your account, [connect an assistant](mcp.md#an-ai-that-operates-an-application) with the public id of a visible client.
In **New OAuth client**, **An assistant** proposes a public agent with PKCE, consent and closed signup. Add only the callbacks your desktop tools use.
Codex and OpenCode v2 share the 127.0.0.1 callback. Claude Code uses localhost. An existing matching callback can specify another port.
Use a separate client for a web connector. Keep sign-in addresses separate from logout addresses.

The scope picker combines the issuer’s supported scopes with the compact operation catalogue. The UI supplies the action labels.
For example, `api_keys:list` lists keys and `api_keys:read` reads a single key. The consent page groups related actions and shows the exact scopes.
Check the signup mode and review the registration before saving. An omitted mode at administrative creation defaults to invitations.
An empty mode on a saved record admits nobody new. When this field is hidden, the interface cannot determine the mode.
Use the saved client’s public Client ID and discovery URL for integration. The record URL identifies the record for later edits.

**Where you are signed in** lists this browser first and the most recent other sessions, up to 100 in total. Browser activity is the last use the server recorded.
For an API login the displayed time is the login time. A later API use leaves it unchanged. Expand **Review sign-out** on the intended row to check which session will end.
The server checks ownership and freshness at submission. Closing the review sends nothing.

The account distinguishes an independent key from a consent shared by all installations of one client at one address.
Choose **Review disconnection** to check the client and address, then **Disconnect** to end that grant. **Cancel** closes the review without sending anything.
A missing display name leaves the client ID visible. The account shows up to 100 grants you can see and says when older visible grants remain.
Administrative revocation of the client can reach across addresses.

### Consents are grants

Ending a browser session leaves independent keys and consents. Disabling a person suspends keys. An undeleted key can work again after re-enabling. For permanent departure revoke keys and grants as well as ending sessions.

The resource `oauth_grants` (`OAuthGrant`) holds a user's consent to a client.

| Member | What it is |
|---|---|
| the scopes | what the user consented to |
| `audience` | one address, the `resource` of the request; the API of the server when none was asked |
| `consent_kind` | the kind of token the user consented at: the lower of the client's ceiling and the session's |
| `consent_amr`, `consent_auth_time` | the methods and the time of the login the consent was given with ("What a row may know of the login") |

**A grant is for ONE resource.** A scope consented for one resource never counts for another, and a consent for a second resource is a second grant.
At most one grant of a user for a client and a resource is live: the unique index of `OAuthGrant`, declared with `Unique("actor_id", "client_id", "audience").WhereNull("revoked_at")`.

**Only the consent page writes one.** The API allows a delete, for the rows to allow ("When someone leaves").

- The consent is ONE `z0.Do` of the handler `identity` for the user of the browser session (`AsHandlerFor`), with the kind of that session lowered to the client's ceiling.
- It creates the grant. When a live grant of the resource exists, it makes its action `widen` instead: the live scopes the client may still have and the new ones, and `consent_kind`.
- So the rows of `oauth_grant` (a `create` and a `widen`), the Hook and the outbox row judge and record it. The outbox row has the op `create`, or `patch` with the action `widen`, and the user as the actor.
- The create and the widen are the handler's alone (`Only`). A `POST /oauth_grants` or a `POST /oauth_grants/{id}/widen` of the person through the API is 403 whatever the rows say.
- Every member of a grant is `Immutable`: a `PATCH` or `PUT` that changes one is 400 `immutable`. So a person never widens a grant of their own without the consent page.

**The rows are the consent question.** A row that refuses the create or the widen, or hides the live grant, makes the consent fail: the 403 page, the refusal logged, and nothing written (no grant, no code).

- **A person for themselves:** the module's first table of `oauth_grant` lets them, at the kind `person`.
- **At the kind `agent`**, which a client of that ceiling asks for: the same table lets them where the client was added by the deploy (its `source` is `static`), or through the API by an owner or a person whom your table of `oauth_client` lets, themselves (`identity-writes-agent-grant`).
  A client that registered itself, one that an agent, a key or a program made and one known by a document need a row of yours, which lets the module `create` and `widen` the grant whose `actor_id` is `$actor.id` at the kind `agent`, and so does an application whose table is of before this row.
- **At the kind `service`:** closed until an app writes the row. A client whose ceiling is `service` is asked as a service, and those rows have none for that kind, so it gets no grant and no code.
- **An application with no rule for the grants** asks nobody and so issues nothing, a trusted client included.

**When it is asked.** Inside the transaction that writes the grant, on every run of it, at the instant of the Do (`z0.At`). A run that fails with 40001 is run again and asks again, so a table that refuses by then writes nothing.
The record is the one the statement writes: the kind (`consent_kind`), and the scopes the grant of the resource held before AND the scopes of the request. A row may refuse the union although each part alone is allowed.

**Ending a grant** (`DELETE /oauth_grants/{id}`, the account page) ends that resource's. `RevokeGrant(actor, client)` ends the grants of every resource of the pair. A grant that is revoked stays revoked.

- Revoking it revokes every token family hung on it in one transaction. A trigger on `oauth_grants` is the one place that does, whoever sets `revoked_at` or `deleted_at`: the module, the delete of the API, or SQL.
- **A hard SQL `DELETE` of the row is not supported and revokes nothing**, because the trigger is `BEFORE UPDATE`: end a grant by the soft delete.

**Deleting a client** revokes its grants and every token with its `client_id` in the transaction of the delete: no token outlives its client, and a restore brings none back.
Two triggers of the migration do it, one for the soft delete and one for a hard SQL `DELETE` of the row. There is no foreign key: grants and tokens name the client by its text `client_id` and stay as revoked rows.

A narrowed ceiling or scope list takes effect at the next refresh. A grant is not yet a child row of the grants of the policy engine.

### The kind of a client's token

It is the lower of the client's ceiling now, the session's kind and the grant's `consent_kind`.

- **A ceiling that is lowered** takes effect at once.
- **A ceiling that is RAISED** asks the consent question again, and the page says what the client will be, instead of silently giving the user's consent a larger meaning. A trusted client is asked of the policy again, with no page.
- **When the kind rises** the page lists all the scopes: the higher kind is given to all of them or, when the user refuses, to none (the grant keeps its old kind and scopes).
- **The page carries the kind it was shown at** (a hidden field `kind`, `Page.Kind`). When the kind at the submit is another one, because an admin raised the client's ceiling in between, the page is shown again with the scopes it now has to list, and nothing is written.
  A form without the field is treated the same: an application's own page that does not carry it, or a page from before the field existed.
- **The grant's `consent_kind` bounds a code and a refresh token of before.** When the user consented again at a lower kind, a ceiling raised back does not give an old code or refresh family the higher kind.

### When consent is asked again

A covering grant (the same scopes and the same resource) is reused without a page only for a client whose identity is proven. It authenticates with a secret, or it is a trusted client of the deploy, or its redirect address is an https one.

**When the client changes, everybody is asked again.** A write that gives a client another list of `redirect_uris`, or a scope more in `allowed_scopes`, whoever makes it, raises the client's mark in the same transaction, as [a changed document](#a-changed-document-ends-the-consents) does.
Its codes and tokens end, no consent of before counts, and the next `/authorize` shows the page. The hourly prune ends the old consents.

- The same addresses in another order, a scope less, a name and a sign-up mode ask nobody again.
- An address less asks again too: it may be one that was lost. So change the addresses of an app when it is ready for that: its people sign in there once more.
- **The decision belongs to the page that was shown.** The hidden field `mark` (`Page.Mark`) binds the request, browser session, client mark and existing grant.
  If any changes or the field is missing, the provider asks again. The decision checks the same information in the transaction that consumes the request.
- Of a trusted client nobody is asked, before or after: the rows are.

**A public client on a loopback or a private-use address is asked every time**: it could be any program on the machine (RFC 8252 8.6). A grant for the API does not cover a request for `/mcp`.

### A client's refresh token

It comes with a client's token only when the scope `offline_access` was asked, is one the client may have, and the grant holds it. A login's own token pair always has one. A grant holds the scope in two cases only:

1. **The user approved a consent page that names it** ("stay connected when you are away", with the lifetimes of the refresh token). That is what a web client's offline consent is, so a request with `offline_access` at a grant that lacks it shows the page again.
2. **The client is `trusted`**: the deploy's own application, the "other conditions" under which OpenID Connect Core 11 lets a server skip the consent for offline access. Its grant is written with no page.

In both cases the rows of `oauth_grant` are asked with the scope first and may refuse it (a 403 page, no grant).

- A request with no `scope` gets every scope the client may have, `offline_access` included. It is not an OpenID request (it has no `openid`).
- `prompt=consent` shows the page again for every client, a trusted one's included.
- **A refresh is judged again** by the client and the grant as they are now, and is bound to its client. A lowered ceiling, a lost scope, a deleted client or a revoked grant ends the family.
- **A refresh that presents a spent token revokes its family at once**, except for an authenticated confidential client, whose retry inside the grace (`identity.token.reuse_grace`) is only refused.

**Public clients' tokens live shorter.** Each limit is the shorter of the public one and the setting of every client:

| Of a client with no secret | At most |
|---|---|
| an access token | `identity.token.public_access_ttl` (5 minutes) |
| a refresh token, unused | `identity.token.public_idle_ttl` (7 days) |
| a refresh token, from the login | `identity.token.public_absolute_ttl` (30 days) |

**A limit is judged at the use of a refresh token.** A refresh is refused (`invalid_grant`, nothing written) when its token was last used (or made) longer ago than the idle limit in force, or the login is older than the absolute limit in force.
Each is capped for a public client by the client's current method.

- **Lowering `identity.token.idle_ttl` or `absolute_ttl`** (or the public ones) REFUSES the families past the new limit at their next refresh and does not end them. They stay listed and counted until their stored `expires_at`.
  A limit that is raised again lets them refresh again until then. **Only `end_sessions` or a revoke ends them for good.**
- An access token issued before the change lives to its own expiry (`access_ttl`).
- A refused refresh revokes nothing, and a used token presented again still revokes its family.
- The limits are read with `Setting.Get`, a snapshot up to a second old, so a lowering applies from its commit plus that lag.

### What a client's token may do

**z0 checks its scopes.** `Verify` sets `Principal.CheckScopes` for every token with a `client_id`, so z0 holds a client's token to the scopes the user consented to: the 403 `insufficient_scope`, through the REST routes and through `/mcp`.

- A person's own login carries no scope names and is not checked: the table alone judges it, and a later release changes nothing in that.
- A key (an agent key too), an OAuth access token and a delegation token are checked.
- `openid profile email offline_access` are protocol scopes, outside the catalogue and never "foreign". They alone trigger no check, and beside a name of the catalogue they count for nothing.

**It never touches the account.** The account routes (`/sessions`, `/users/{id}/change_password`, `/users/{id}/request_email_change`, `/users/{id}/begin_link`, `/users/{id}/link`) and the create and activate of `api_keys` take a login's token only.
A token issued to a client is refused there with any audience or scope (the Hook of `APIKey` answers 403). A client's token never mints a key.

**A password change ends it.** Changing the password ends the person's other logins, and deletes their API keys, links and grants (consents) in the change's own transaction (see "The cut deletes what it ends").
The access and refresh tokens issued to the applications end in that transaction too: every live token of the person with a client, revoked at the commit.

- A refresh is `invalid_grant`, so the person consents again, and that makes a new grant. The setting `identity.password_change.revoke_clients` is retired: it had no effect left.
- The reason is the one of a reset: a password changed because another held it must not leave that one's key, consent or sign-in at another provider.
- A reset by mail, which proves the account may be in other hands, ends every token and the codes.
- A consent is ended by its person (below) or by `Identity.RevokeGrant`.

### The settings of the provider

A setting can be raised only within its bounds.

| Setting | What it is |
|---|---|
| `identity.provider.code_ttl`, `identity.provider.request_ttl` | how long a code, and an authorization request, live |
| `identity.browser.idle_ttl`, `identity.browser.absolute_ttl` | the limits of a browser session |
| `identity.throttle.attempts`, `identity.throttle.window` | the login of the pages is throttled as the password route is, and a good login is not counted |
| `identity.revoke.rate` | 100 by default: how many revocations one client may make from one address within `identity.throttle.window` (RFC 7009 5); only a request that ends nothing counts |
| `identity.provider.authorize_rate` | 120 by default: the authorization requests one address may start within `identity.throttle.window`. Each stores a row of at most 4 KiB until `identity.provider.request_ttl`, and the hourly prune deletes the expired ones |
| `identity.provider.id_token_ttl` | 10 minutes, at most one hour: the lifetime of an ID token |

The three public caps are above.

**Sizes.** `/authorize` reads a query of at most 4096 bytes (a page 414 beyond it), and a `state` or `nonce` of at most 512 (`invalid_request`).

| Issued | Characters |
|---|---|
| a `client_id` | 32 |
| an authorization request id | 43 |
| a code, a token | a prefix and 43 |
| a secret | 43 |

The last three are 256 random bits each, base64url.

### The client of the application's own pages

Give `identity.New` the option `identity.WithOwnClient("web")` with an `Issuer`. The id has 1 to 64 letters (ASCII), digits, hyphens or underscores.
It also names the client of the pages, as `WithPagesClient` does. Give just `WithPagesClient` to use an existing client without making one.

On start the provider makes the client once, through the Hook and the rules in force for `identity`.
If the create is refused, the application cannot start. A later start leaves a changed or soft-deleted client alone. If `z0.data.erase_after@oauth_client` erases its row, the next start makes it again, by invitation only.

The provider sets the name of the application and the redirect address `Issuer` followed by the prefix of the pages.
It is public, with PKCE and consent, the scope `openid`, a `person` ceiling and `invitation_only`.
An owner changes who may join in the application. Give other programs their own client through the API.

### The forms of `/token`, `/revoke` and `/introspect`

They are declared routes (`Form: true`, a `z0.Body` each): the members of RFC 6749 §3.2, RFC 7009 §2.1 and RFC 7662 §2.1, every one an optional text with a length bound, the secrets `Secret`.

- A member the form does not name is ignored (`Body.Pick`), as those RFCs say.
- A member over its bound is 400 `invalid_request` in the OAuth shape, never a problem, with `Cache-Control: no-store` and `Pragma: no-cache`.
- A member sent twice keeps the refusal of its own handler.

### Revocation (RFC 7009)

`POST /revoke` takes a form, with the limits of `/token`: at most 16 KiB, no query, and a script of another origin only as at `/token` (see "Browser clients and CORS").

**Who asks.** A request that names no client is the holder of a login's token.
A client authenticates with the code of `/token` and the same counters of failures: a public client by its `client_id`, a confidential one by its secret. A correct secret is accepted whatever the counters say.

401 `invalid_client` is the answer to:

- an unknown client or a wrong secret, with a `Basic` challenge when it used the header;
- a scheme other than `Basic`, a `Bearer` too: an `Authorization` header at `/token` or `/revoke` is client authentication and nothing else (RFC 6749 2.3.2, 5.2);
- a `Basic` that cannot be read, is not form-encoded or names no client;
- a public client that sends a secret, a `client_secret` or a Basic password. An empty secret is no secret (2.3.1), so a public client may name itself by Basic with an empty password;
- a client of a metadata document that sends a header: it sends none.

**What a token gets:**

| The token | The answer |
|---|---|
| none, or unknown (no known prefix, or no row has its digest), or already revoked | 200 `{}` (§2.2) |
| missing or empty in the form | 400 `invalid_request` (§2.1: it is required; an empty parameter counts as omitted, RFC 6749 3.2) |
| **issued to another party than the one that asks** | 400 `unauthorized_client` (§2.1, RFC 6749 5.2), and the token is left as it is |
| a refresh token | ends its family: the refresh tokens of its chain and every access token made from them |
| a login's refresh or access token | ends the whole session, a logout |
| an access token of a client | ends that token only |

**Another party's token** is another client's token, a login's token asked by a client, a client's token asked by a request that names no client, or a key asked by a client.
The answer tells a caller that a token exists, which is harmless: a token is 256 random bits, and only an authenticated client, or the holder of a login's token, can ask.
A confidential client is authenticated before anything is read, so its token asked with its identifier and no secret is 401 `invalid_client`.

**What it does not end.** Another family of the same grant (the same person and client on another device) lives. An access token's revoke does not end the grant, though the spec lets the server do so: the client asked to be rid of a token, not of the person's consent.
The refresh token is the client's to revoke the same way. The person ends the consent in the connected applications.

- `token_type_hint` is read for nothing: the prefix of the token says what it is, so a wrong hint works (§2.1). A hint twice is 400.
- **A revocation that races a refresh** of the same token leaves nothing of the family live: both run in SERIALIZABLE, and the one that commits second sees the other.
- **A token, a code or a key that is no row at all** begins no such transaction. One point read says so, and the answer is the one it always was: 400 `invalid_grant`, or 200 for a revoke (RFC 7009 2.2).
  The throttle counts the miss of a login's family and of a public client, not of a confidential client that proved its secret.

**How many attempts** (RFC 7009 5). Past a limit: 429 `temporarily_unavailable` with `Retry-After`.

- The failures of client authentication are counted by the counters of `/token`.
- The requests of a client that end nothing (an unknown token, a token that is not its own, one already revoked) are counted by the pair (client, address) in `identity.revoke.rate`, a bucket of their own that `/token` does not share.
- A request that names no client and ends nothing is counted by the address in `identity.token.ip_rate`, the bucket it shares with `/token` (see "Throttle").

**A request that revokes a token is never refused for throttling.** A public client's identifier is public, and junk sent in its name cannot stop its real revoke. Nor does a stranger's junk stop a person's logout: a token of 256 bits is no guess, and a miss costs one read.

**An issue is asked in the issuing transaction** with the internal transaction reader, so a writer that takes the allowance away and the issue never both commit.
That is a transaction of the app's own pool, SERIALIZABLE because the answer decides the write, one goroutine. `GET /account` writes nothing and runs at REPEATABLE READ READ ONLY.
Discovery names `revocation_endpoint` and `revocation_endpoint_auth_methods_supported` (`none`, `client_secret_basic`, `client_secret_post`).

### Introspection (RFC 7662) and resource servers

A third-party resource server asks the provider about the tokens it is given.

1. The deploy registers it as a confidential client with its address, the member `resource`: through the API (the command `z0identity client add --resource` is gone). An admin makes its secret.
2. A client of the application asks `/authorize` with `resource=` that address, exactly, byte for byte. The token is for it alone: this server's API refuses it.
3. The resource server sends the token to `POST /introspect`, a form with one `token`.

**The address** is an absolute https one with no fragment, at most 255 bytes, of one live client at a time. A registrant's rows leave it out (the shipped `register` row wants it null).
**Naming this server's own address as a client's resource lets that client ask about every token for it, logins included.** A login's token is only ever of this server.

**The caller** authenticates as at `/token`, with its secret. A public client and a request with no client are 401 `invalid_client`; failures are counted by the counters of `/token`.

**The answer** is `active: true` for a token this server accepts at that moment and whose audience holds the caller's resource, with:

- `scope`, `sub`, `iss`, `token_type`, and `client_id` when the token has one;
- `aud`, the caller's resource only;
- `exp`, absent for a key that does not end;
- for a token of a login (not a key, not a `client_credentials` token): `amr`, `auth_time` (the login's, kept by every refresh), and `acr` when `amr` holds `mfa` (RFC 9470 7).

For every other token, and for every token when the caller has no resource, it is exactly `{"active":false}`: revoked, expired, of a disabled user, a refresh token, another server's, unknown.
A database that cannot answer is 503, never `active: false`.

- Nothing is cached, so cache the answer no longer than you can accept a revoked token.
- `token_type_hint` is not read. Discovery names `introspection_endpoint` and its authentication methods.

### Machines: `client_credentials` (RFC 6749 4.4)

An API key (`z0k_`) is a credential a person mints for a program that carries it.
`client_credentials` is for a program an admin registers, which signs in with its client secret and gets short access tokens (the MCP extension `io.modelcontextprotocol/oauth-client-credentials`).

1. An admin whose row admits an `actor` (the id of a live user) makes the user the machine acts as and its confidential client, through the API.
   The client has an `actor`, a ceiling `agent` (the default) or `service`, never `person`, and its scopes. It has no redirect address and only this grant.
2. The machine sends `POST /token` with `grant_type=client_credentials`, optionally `scope` and one `resource`.
3. The answer has `access_token`, `token_type`, `expires_in` and `scope`: no refresh token and no ID token (`openid` and `offline_access` are never given).

- The token acts as the user, with the client's kind. It makes no key and changes no account.
- It ends at its expiry, at `/revoke`, with the user disabled or deleted, and with the client deleted.
- The actor never changes. A registrant's rows leave it out, and its secret is the deploy's.

**The grants of a client follow its shape** (ASVS V10.4.4), not a list kept per client:

- a confidential client with an `actor` gets `client_credentials`, and no other client does;
- the code grant needs a registered redirect address;
- a refresh token comes only with `offline_access` among the client's scopes;
- a client of a metadata document gets only the grants its document declares (CIMD);
- the implicit and password grants are never offered.

**Give a machine no redirect address**: a client with an actor that also has one may run the code flow as a person's application.

### Connected applications and sessions

**Through the API** a person lists their own consents at core's `GET /oauth_grants?expand=oauth_client` and ends one with `DELETE /oauth_grants/{id}`, by the rows `own-grants` and `own-grants-end`.
The client's name comes through the edge, where the person's get of the client allows it: the row `client-names`. A token issued to a client is never direct, so it ends none.

**On `GET /account`**, the page of the browser session (a person who signed in through an application, or at the pages of yours, has one), each application and each session has a button.
A button is a POST with the form token of the page, refused from another origin, answered by `303` to the page. Ending the session of this browser is a sign-out: the cookie is cleared.

- **The sessions** are the person's live records of `session`, newest first, each with the day it began: not ended, not expired, and a browser session used within `identity.browser.idle_ttl` as it is now.
  A family a revoke ended has its record ended in that transaction. One that timed out with no write stays on `GET /sessions`, refused by every verifier, until the hourly prune.
- **A person whom the rows do not let list their consents** gets the page without the applications, for they still have a password and a second factor to look after. A session of another kind then gets 403.
- The page is the module's own, and `WithPageHandler` does not replace it.

**What a person may do there is a row of the policy**, asked as every action is, by the actor and the kind of the sign-in. The code refuses no kind: an agent's sign-in is asked like a person's, and the rows answer.

- **A grant**: `z0.Allowed` for a list of `oauth_grant`, and for a delete the engine's own judge, in the transaction that ends the grant ("The rows the module needs").
  The rows `own-grants` and `own-grants-end` of the module's first table let a person do this. An agent and a service have none, so their routes answer 403 until a row gives them.
- **A session**: a `delete` of `session`, not a row of `oauth_grant` ("Who may get a login", above).

Ending a grant revokes the grant and every token on it in one transaction. A redemption or a refresh that races it runs again and sees it, and a code in flight is refused at its redemption.

### Written non-supports

- **The request object**: `request` is answered `request_not_supported`. A `request_uri` is never fetched and is answered `request_uri_not_supported` (OpenID Connect Core 6.2).
- **The implicit grant and the password grant** (`unsupported_response_type`, `unsupported_grant_type`), and `plain` PKCE.
- **Client authentication by a signed assertion or a certificate**, `private_key_jwt` included: a secret or none.
- **A `Forwarded` or `X-Forwarded-*` header** as an input of any address: every address is built from `Config.Issuer`.
- **Self-contained access tokens.** The tokens are opaque: a resource server asks about them at `/introspect`.
- **Pairwise subject identifiers.** `subject_types_supported` is `public` alone: `sub` is the user's id, the same for every client.
  So two clients that compare notes can tell that they saw one person (registered and document clients included). A pairwise `sub`, if it comes, will be a stored mapping per client, never a salted derivation.
- **Sender-constrained tokens (DPoP, mutual TLS).** An access token is a bearer token. What bounds a stolen one is its short life and, for a key, its longest life (90 days by default).
  A public client's refresh token is protected by rotation and the reuse revoke, as OAuth 2.1 4.3.1 allows. A resource that checked DPoP proofs would need to remember them, a write for every read.
- **An audience of its own for `/userinfo`.** It takes a token for the API's audience with the scope `openid`; a token for `/mcp` and a login's token are refused (see "OpenID Connect").
- **The device authorization grant** (RFC 8628, answered `unsupported_grant_type`): its code can be phished, by getting a person to enter the code of someone else's device.
  For a machine with no browser, a person logs in elsewhere, mints a key (`POST /api_keys`, kind `agent` or `service`) with the scopes and the audience the machine needs, and gives it the key.

### Where an error of `/authorize` goes

**To the client**, with `error`, `state` and `iss` at the registered address, only when all three hold (OpenID Connect Core 3.1.2.6; RFC 9700 4.11.2: authenticate the user first, redirect automatically only to an address the deploy vouches for):

- the client and `redirect_uri` are known good. The error is then a parameter that is wrong, a scope or a `resource` that is refused, or a `prompt` that is not valid;
- the client is `static` (the deploy's) or `trusted`;
- the user is authenticated.

A signed-in user gets it at once. A visitor who is nobody goes to the login page first: the request is stored with its error, after the throttle of `/authorize` (`identity.provider.authorize_rate`).
Once the visitor signs in, by any route, the request is used and its error is answered, judged again against the client as it is then (a trust withdrawn in between gets the page). Such a request never gets a code.

**To an error page** that names the code, with no `error_description`, in any other case:

- a client made through the API, by registration or by a document, and not trusted. The rows of `oauth_client` may let a person register any https address, so the issuer is never an open redirector for it;
- an unknown client, or an address that is not registered;
- the answers 429 and 503;
- at once: a request with `prompt=none` (under an asked `openid`, in any copy of `prompt`), and one whose `state` is longer than 512 bytes.

`prompt=none` keeps its own rule (signed in, or a static or trusted client: `login_required`, `consent_required`).
The user's own refusal on the consent page (`access_denied`, with `state` and `iss`) goes to the exact registered address.

### The constraints of the provider's tables

**Keep these two.** They are what makes one active and one next key for each algorithm, and one live grant for a person, a client and a resource.

- **A deferred exclusion constraint on `alg` and `status`**, written by hand in the module's migration files (`signing_keys_one_live`, 20261213000000).
  `SigningKey` declares it: `Unique("alg", "status").WhereIn("status", "active", "next").Deferred()`.
- **A partial unique index**, `oauth_grants_actor_client_id_audience_key`, that `z0 migrate diff` writes. `OAuthGrant` declares it.

`migrate check` finds the hand-written constraint by its columns and predicate. So for an app whose first file is older than the declaration it lists nothing for `signing_keys`.
An app whose first `migrate diff` came after the declaration holds the declared constraint `signing_keys_alg_status_key` as well, and the file 20261219000003 drops the hand one there: the rule stays one constraint, and no later diff plans a change.
The start of the module looks for the constraint by what it enforces (the columns, the predicate, checked at the commit), not by a name.

It is checked at commit, because a rotate retires the active key and activates the next in one transaction. So a second create of a next key fails there, is run again, and is answered 409 `unique_conflict`.

The migrations `20261212000000` and `20261213000000` apply the rest in the database: a key row is never deleted, and a `published_until`, once set, never changes.

### OpenID Connect

A request with the scope `openid` is an OpenID Connect request (OpenID Connect Core 1.0, Discovery 1.0). The token answer then holds an ID token, and `/userinfo` answers for its access token.
Each decision here is held by a test of `oidc_test.go` that names the sections of the specifications it checks.

#### The ID token

It is a JWT signed with the active key of an algorithm the module signs with. The header holds `alg`, `kid` and `typ` and nothing else.

**RS256 is supported and is the default**, as every OpenID provider must sign with it. The module refuses to start when `WithSigningAlgorithms` does not list it, and a client with no algorithm gets RS256 even when ES256 is the module's first.

- **A client names its own** with the member `id_token_signed_response_alg` of its registration (or the field `id_token_alg` of `oauth_clients`). An algorithm the module signs with is honoured.
  Any other is refused with `invalid_client_metadata`: `none`, an HMAC such as HS256, an unknown one, ES256 on a module that does not sign with it. A client metadata document may name RS256 only.
- **`none` and HS256 are never produced and never accepted** (RFC 8725 3.1 and 3.2). A provider that signs with a shared secret or with nothing gives a client no proof.
  RFC 7519 8 asks a library to implement both; the module claims RFC 8725 and OpenID Connect, not that sentence.
- **The `typ` is `JWT`**, the one relying parties expect: a library that checks the `typ` of an ID token, such as Nimbus under Spring Security, accepts `JWT` or none.
- **No application token passes for an ID token** (RFC 8725 3.12). `Identity.Sign`, which signs an application's own tokens with the same keys, requires a `typ` of its own (`at+jwt`, for example) and refuses `JWT` and an empty one.
  An `id_token_hint` is read only with the `typ` `JWT` and the claims `at_hash` and `auth_time`, which every ID token the module makes has.

**Its claims:**

| Claim | What it holds |
|---|---|
| `iss` | the issuer, byte for byte the `issuer` of the discovery document |
| `sub` | the user's id: a UUID, stable for the life of the user, never an address and never given to another user |
| `aud` | the `client_id`, one string |
| `iat` | Unix seconds: the clock of the database at the redemption of the code, the clock of `auth_time` too |
| `exp` | `iat` plus `identity.provider.id_token_ttl` |
| `auth_time` | when the user signed in. Always sent: OpenID Core allows it, and a client that sent `max_age` or registered `require_auth_time` needs it |
| `nonce` | the one of the authorization request, unchanged, when it sent one; the token request cannot change it |
| `at_hash` | the left half of the SHA-256 of the access token |
| `amr` | what the login really did, see "The second factor": `pwd`, `email`, `otp`, `hwk`, `mfa`; no free text |
| `sid` | the browser session the user signed in with, for the logout below: one value for every ID token of that session |
| `acr` | `http://schemas.openid.net/pape/policies/2007/06/multi-factor` when the login's `amr` holds `mfa`, and no `acr` otherwise: the module defines no other level (RFC 9470 5) |

- It has **no claim of the user's profile or address**: those are at `/userinfo` (RFC 7519 12). It has no `azp` (one audience).
- The registration members `require_auth_time` (always true here) and `default_max_age` are not read. The second is not supported: the answer of a registration does not echo it.

**When it is made.** At the redemption of the code, and again at each refresh of a family that holds `openid`. The one of a refresh has the same `iss`, `sub`, `aud`, `auth_time` and `amr`, a new `iat`, and no `nonce` (OpenID Core 12.2).
It is signed after the transaction commits: a signing failure ends the family and answers 503, and the client starts again.

**Its `sid`** is the id of the session record of the browser session the code was made from (the record `GET /sessions/{id}` shows).

- The redemption lists the client in that record's `client_ids`. It is refused `invalid_grant` when the session has ended or idled out since the code.
- A refresh's ID token carries `sid` only while that session is live and lists the client.
- After a logout or an idle end the refresh still works (a client's refresh token needs `offline_access`, which a logout keeps), and its ID token has no `sid`.

**A client made before this release has no `openid` in its allowed scopes**, so it gets no ID token and no `/userinfo` until an admin adds it: the field `allowed_scopes` of the client through the clients API.
Until then `openid` is treated like any scope the client may not have:

- it is left out of what is granted and the other scopes go on;
- a request for `openid` alone is refused as `invalid_scope`;
- `prompt`, `max_age` and `id_token_hint` of that request are still obeyed.

#### `/userinfo`

It answers `GET` and `POST` with a Bearer token in the header. The body is not read for a token: OpenID Core 5.3.1 makes the header the one required method.

| Token | Answer |
|---|---|
| one the module issued to a client, for the audience of the API, with the scope `openid` | `sub` (the `sub` of the ID token) and, with the scope `email`, `email` and `email_verified` (false for an address nobody verified) |
| a login's token, or a client's token without `openid` | 403 `insufficient_scope` |
| a token asked for `/mcp`; a revoked, expired or unknown one; one of a user who is disabled or deleted | 401 |

- A claim that is not held is not in the answer.
- **`profile` is no scope of the provider**, because the module keeps no profile claim. Discovery does not list it, and a request that asks it is granted the other scopes: a scope granted would ask its claims here (OpenID Core 5.4).
- It sits behind `WithAuth`, because z0 reads the Authorization header on those routes only, so z0's check comes first.
- **Its audience is the API's, by decision.** z0 checks one audience on every route and a public route never sees the header, so an audience of its own is not possible without a change to the core.
  Two things keep an `openid` token in its place: the account routes take a login's token only, and z0 holds a client's token to the scopes the user consented to.
- A script of another origin reads it only as "Browser clients and CORS" says.

#### Discovery

`/.well-known/openid-configuration` and `/.well-known/oauth-authorization-server` serve the same document. For an issuer with a path, the name is appended to the issuer, as Discovery 4 says, and inserted before the path, as RFC 8414 says. It has:

- `issuer`, `authorization_endpoint`, `token_endpoint`, `userinfo_endpoint`, `jwks_uri`;
- `revocation_endpoint` and `revocation_endpoint_auth_methods_supported` (`none`, `client_secret_basic`, `client_secret_post`);
- `response_types_supported: ["code"]`, `response_modes_supported: ["query"]`, `subject_types_supported: ["public"]`;
- `id_token_signing_alg_values_supported`: RS256, and ES256 when the application added it;
- `scopes_supported`: the declared scopes, `openid` among them, never `identity:keys`. They are those of every module too, some two hundred names in what `z0 init` makes, until `identity.WithScopes` lists yours ("[Scopes in a row](#scopes-in-a-row)");
- `claims_supported`: the claims the module really emits;
- `acr_values_supported`, always, with the one multi-factor URI above: an Issuer cannot start without a key encryption key, so the second factor is always on offer;
- the three defaults that would claim too much, written out as `false`: `claims_parameter_supported`, `request_parameter_supported` and `request_uri_parameter_supported`.

#### The parameters of a request

`max_age` and `acr_values` are read for every request, one without `openid` too: RFC 9470 4 registers both as OAuth parameters, for a client such as an MCP one that asks no ID token.
The other parameters here are read for a request that ASKS the scope `openid`, also when the client's registration does not allow it. The scope is then not granted and no ID token is made,
but `prompt`, `max_age` and `id_token_hint` still decide how the user is asked: a request is never turned quietly into a plain OAuth request that ignores them.

**`nonce`** is stored with the request, bound to the code and echoed in the ID token.

**`prompt`:**

| Value | What happens |
|---|---|
| `none` | never shows a page: `login_required` or `consent_required`, below |
| `login`, `select_account` | the user signs in again: one account for each browser session, so choosing an account is signing in, and the login page is the choice. The consent page cannot be used to skip it |
| `consent` | the consent page is shown again although a grant covers the request, a trusted client's included |
| `none` with another value, or a value the module does not know | a request error (a page) |

- **`login_required`** is for a user who is not signed in, or whose login is not the one the request allows, at any step. A login that ages past `max_age` in the code transaction is `login_required` too, never the login page.
- **`consent_required`** is for one who has not consented.
- They are redirected to the registered address (with `state` and `iss`) **only when the user is signed in, or the client is one the deploy declared (`source` static) or marked `trusted`** (RFC 9700 4.11.2).
  A client made through the API, by dynamic registration or by a client metadata document may register any https address. For a visitor who is nobody and such a client the answer is an error page and never a redirect.
- So the OpenID conformance client must be a static or a trusted client: its Basic plan expects `login_required` at its address when nobody is signed in.

**`max_age`** (whole seconds; `0` is `prompt=login`) asks for a login no older than that, by the clock of the database.
The request keeps the seconds, and the login is judged against them at the login, at the consent page, at the consent button, and again inside the transaction that issues the code.
A user who sits on the consent page past `max_age` is sent to the login page and never gets a code, nor a token whose `auth_time` is older than `max_age` at the moment the code is made.

**`id_token_hint`** must be an ID token this module issued to the client that sends the request:

- a signature of one of its keys, the active, next and retired ones within their window, with an algorithm it signs with;
- `iss`, and `aud` holding the client; its expiry is ignored, as OpenID Core 3.1.2.2 allows;
- `alg` `none`, HS256, a `jku` or any header member but `alg`, `kid` and `typ` is refused.

A hint that is not one is a request error. A request with a hint is answered only for the user it names. Another user's session is not used: the login page, or `login_required` with `prompt=none`.
A user who signs in as someone else gets `login_required`, never a code.

**`response_mode`** other than `query` is a request error.

**`display`, `ui_locales`, `claims_locales`, `login_hint` and the parameter `claims`** are accepted and ignored, and so is any parameter the module does not know (OpenID Core 3.1.2.1, 5.5 and 15.1: none may cause an error, and `claims_parameter_supported` is false).

#### `acr_values`: asking for a second factor

What a request gets (RFC 9470 5, 6.2) depends on `openid`, judged on the scopes the answer would carry: the ones granted, narrowed to what the client may hold now, and at the code to what the code holds.

**Under `openid` it is voluntary** (OpenID Core 3.1.2.1 and 15.1): it never causes an error.

- A password session of a user with a confirmed factor is offered the second step when the request holds the multi-factor URI and is not `prompt=none` (Core 5.5.1.1 lets the server ask).
- Every other session (a user with no factor, a mail code, `prompt=none`) goes on as a request without `acr_values` would, through `max_age`, the rows of `session` and the consent.
  Its code, ID token and introspection say the `acr` reached: none for a single factor.
- Values the module does not know are ignored.
- RFC 9470 §5 says the server SHOULD treat a requested `acr` as necessary and answer `unmet_authentication_requirements` when it cannot meet it. z0 departs from that SHOULD under `openid`, where OpenID Core governs.

**Without `openid` it is necessary** (RFC 9470 §5, which also stops its step-up loop): the multi-factor URI gets a code only for a login whose `amr` holds `mfa`.

- A password session of a user with a factor is shown the second step.
- A user with no factor gets `unmet_authentication_requirements` at the registered address.
- Any other session is treated as above: the login page, or `login_required`.
- A list of values that holds no multi-factor URI can never be met. Once the user is signed in (a visitor sees the login page first) it is `unmet_authentication_requirements`, before the second step and `max_age`.
- A client that asks `openid` but may not hold it has a plain OAuth request here.

### The pages of your application: z0 UI

With the provider on, the sign-in of the module is also the sign-in of [z0 UI](ui.md), or of any plugin that serves pages (`z0.Plugin.Pages`):

```go
u, err := ui.New(schema.All, ui.WithName("Notes"), ui.WithSession(id.Session()), ui.WithLogout("/end_session"), ui.WithAccount("/account"))
```

`examples/identity` is an app wired so. `Config.Issuer` is required: without it there is no `/login`, and the app does not start.

- **The bare address.** A browser that opens `/` is sent to the pages, and a program gets the API's answer there, as before. A page of your own at `/`, served in front of the app or by a middleware that visitors reach (`z0.WithAnonymous`), comes first.
- **The way in.** A person who opens `/app/notes?status=open` with no session is sent to `/login?return=…`, signs in there with a password, a passkey, a second factor or
  the enrolment your rows ask for, and lands on the address they asked. That page always shows its form, to a person who is signed in too.
- **Where a login may return.** To an address under the prefix of the pages, `/app` unless `identity.WithPagesPrefix` says another (give it what you give `ui.WithPrefix`), or to the module's own `/account`. Another site,
  another path, a dot segment, a backslash, a letter that is not ASCII, or more than 4096 bytes: the person lands on `/app`. The address is kept nowhere and is judged
  again at each use, so it does no more than a link to that page would.
- **Who the person is there.** A cookie of the module, `__Host-z0_session`, which z0 reads under the prefix of the pages alone and from the same origin alone. It opens the pages and nothing
  else: no key, access token or refresh token works in it, and it is no bearer token. The request runs as the person, with no scope to check: your tables decide, as after a
  login by the API. The claims are `token_kind` (`session`), `token_id`, `sid`, `auth_time`, `amr`, `email`, and `name` when your `User` has a field `name`.
- **`$request.token` is `session` from a page**, so the [direct row](policy-reference.md#the-direct-row) admits a person who works there as it admits their login by the API.
- **How long.** `identity.browser.idle_ttl` and `identity.browser.absolute_ttl`. A sign-out, an end of the session elsewhere, a disable, a factor reset or the delete of the user ends it at the next
  request. Your table of `session` is asked at the login, and again whenever a session was last used a minute ago or more: a row that begins to ask a second factor stops the sessions without one within
  about a minute. When that question cannot be answered, the page says 503: nobody is let in, and nobody is signed out.
- **A new login replaces the session it came with.** Two tabs of the login both work.
- **When a rule asks more of the sign-in.** A row on `$request.auth_age` or `$request.amr` is answered 401 with what it asks ([Step-up](policy-reference.md)). z0 UI says why, links the login and
  comes back to the same page. Nothing is sent again by itself: the person presses it again. A person with no second factor is told so at the login (`acr_values` in its address), with a button that
  sets one up: it needs a login of the last ten minutes, a verified address and your row for `enrol_authenticator`. Nobody is made to.
- **One's own account from a page.** A new password or address, the second factor, passkeys and ending the other sessions work with this session as with an access token. **A key is still made and activated with an access
  token only**: the row of a browser session holds no scope and no audience to bound the key by.
- **What a person does without anybody's help.** The module serves these pages, and each is a form over a route of the API: the same throttle, the same order and the same answer for everybody, in words for a person.

  | Page | What it does |
  |---|---|
  | `/forgot`, linked from the sign-in | sends the code of `POST /otp` (`reset`), takes it with a new password, and leads back to the sign-in. It says the same of an address that is known, unknown or disabled. It signs nobody in: a second factor, a passkey too, is asked at the sign-in that follows, after the new password, and the pages say so to everybody. The page of the code can be loaded again while the code is good: this browser keeps what it needs in the cookie `__Host-z0_reset` (HttpOnly), and the address says nothing of the person |
  | `/signup`, "Create an account" at the sign-in, where the client the person comes through is `open` ("Sign-up modes of a client"); 404 where it is not | takes an address and a password (`POST {Prefix}/signup`), then the code of the mail (`/otp/verify`), which signs the person in. It says the same of an address that has an account, whose owner gets a mail with no code. Where your rows of `session` refuse a sign-in by a mail, the account is ready and the sign-in follows |
  | `/invitation?token=…&client_id=…`, the link of a mail | accepts an invitation with a password ("Invitations") |
  | `/account`, the line "Your account" of z0 UI with `ui.WithAccount("/account")` | shows how the person signs in, their passkeys, how many recovery codes are left (with any second factor on), the apps they connected and where they are signed in. It disconnects an app, ends a sign-in, sets up a second factor and leads to the pages below. It does not turn a second factor off: a program does, with a code (`POST /users/{id}/remove_authenticator`), or an administrator (`reset_factors`) |
  | `/account/password` | changes the password, always with the one of now; the other browsers, the keys and the connected apps end, this browser stays signed in, and the passkeys, the authenticator and the recovery codes stay. With a second factor on, a session that was signed in without it is told to sign in again. Somebody who has no password, or forgot it, is led to `/forgot` |
  | `/account/passkey`, `/account/passkey/rename?id=…`, `/account/passkey/remove?id=…` | make, rename and remove a passkey ("Passkeys"). Before the first one the page says that the password alone signs in no more, and after it come the recovery codes, shown once; before a removal, what is left. The last way to sign in stays |
  | `/account/codes` | makes 10 new recovery codes for a person with a second factor on, an authenticator or a passkey, shown once; the ones of before are void at that moment. The page of the codes has a button that copies them |

  Making or removing a passkey and making new codes need a sign-in of the last ten minutes, with the second factor when one is on. Any other leads through the sign-in and back to the same page; nothing is done until the person presses there.

  A page of the account that needs a sign-in leads to it and back. After an accept and after a new password the sign-in has the address filled in: this browser keeps it for ten minutes in the cookie `__Host-z0_address` (HttpOnly), and no address of a page has it.

  The second factor is set up from `/account` as from the sign-in: the page shows a QR code, drawn in the page itself so that the key leaves for no other host, and the key in letters beside it.
  The fields carry the names a password manager and a phone look for (`username`, `current-password`, `new-password`, `one-time-code`).
- **The look.** The pages of the module have the colours and the shapes of z0 UI's default theme, light or dark as the device asks, and `identity.WithAppName` gives them the name of your application
  (without it, the host of the issuer). A theme stored in `contrib/ui` does not reach them: only a signed-in person may read it, and nobody is signed in here.
- **Another look.** Write the login, second-step, enrolment, recovery-codes and consent pages yourself with `WithPageHandler`. Your login page then shows `Page.Notice` when it is set (what the person has just done elsewhere, in words),
  links `/forgot?request=` with the value of `Page.Request`, and `Page.SignUp` when it is set. The pages of the table above stay the module's.
- **Under a prefix taken off by a proxy** (`z0.WithBasePath`) this does not work: the sign-in is at the root of the issuer's host. Give the app a host of its own.
- **Safari** keeps no `Secure` cookie from `http://localhost`: use HTTPS, Chrome or Firefox on your own machine.

### Browser clients and CORS

A script in a page of another origin (a single-page application, a browser MCP client) can be a public client of the provider.

CORS only says which script may send and read: it is **not a security boundary**. A program sends any `Origin` it likes or none. What protects a code is PKCE, a client its secret, a token the token itself.
No route a script may read reads a cookie, and none ever answers `Access-Control-Allow-Credentials`.

| Route | Who may read the answer |
|---|---|
| the discovery documents, the JWKS | any origin (`Access-Control-Allow-Origin: *`) |
| `POST /token`, `POST /revoke` | the exact origins of the redirect addresses of the client named by `client_id` in the form; a browser request of another origin without such a client is 400 `invalid_request`, and nothing is spent, revoked, fetched or written, and no failed secret counted |
| `GET`, `POST /userinfo` | the exact origins of the redirect addresses of the client the access token was issued to; any other origin gets no CORS header |
| `/authorize` (RFC 9700 2.6), the pages, `/register`, the `{Prefix}` routes | nobody: no CORS header, and a cross-origin write is refused, except the `POST` of `/authorize` and of `/end_session` (below) |

- **The `POST` of `/authorize` and of `/end_session`** is where a client or a relying party posts its form from its own site, and each answers it with a 303 to its own `GET`.
  Each is a `Route` with `CrossSite`: it lifts the origin check for that one `POST` and nothing else, so core answers no preflight for it and sets no CORS header. A `CrossOrigin` route would, which RFC 9700 2.6 forbids here.
  Neither `POST` handler reads a cookie of such a form, and a later one on these paths must never. That of `/end_session` reads it for a page of the application itself alone ("Logout"). A `GET` of either path, which does read the cookie, gets no CORS header.
- **The preflight** (`OPTIONS`) carries neither a form nor a token, so it names no client.
  Core answers it for every origin: 204, `*`, the method asked, the request headers z0 reads as [stability.md](stability.md) lists them. The discovery documents and the JWKS are `CrossOrigin` routes, answered the same way.
  A preflight only lets the browser send the request, which is then judged by its client. A refusal at the preflight would need a search of every client, and anyone may register an origin.
- **An origin** is the scheme, host and port of a registered `http` or `https` redirect address. The port is exact, a loopback one too (the any-port rule of RFC 8252 is for redirects of native apps, not for pages).
  A private-use scheme (`com.example.app:/cb`) has none, and `Origin: null` matches nothing.
- **A client known by its metadata document** has the origins of the document the server holds (it was fetched at `/authorize`): a script of an origin that document does not name, or of a client whose document is not held, never makes the server fetch it.
- **`/register` is a written non-support** of the CORS that OpenID Connect Discovery 3 says it SHOULD have: anyone may register an origin, and a script must not drive registration.
- **A refusal of core at a `CrossOrigin` route carries `Access-Control-Allow-Origin: *`** (and exposes `WWW-Authenticate` and `Retry-After`).
  The 401 of a missing or invalid token at `/userinfo` and the 403 `insufficient_scope` are written before the client is known, so a script reads why it was refused but is shown no client's origin.
  A refusal of the handler (a client of the token's, a form) carries the client's own origin or none.
- A script sends `client_id` in the form. A secret in a page is no secret: register a browser client as public.
- The module declares the discovery documents, the JWKS, `/token`, `/revoke` and `/userinfo` as `Route`s with `CrossOrigin`; `Plugin()` carries them with the rest of its routes.

**Prefer a backend for frontend.** A script that holds tokens loses them to any script injected into its page, and nothing binds a public client's refresh token to the page: rotation and the reuse revoke only bound the theft.

Where the application has a server, let that server be the client: confidential, the tokens never sent to the browser, an `HttpOnly` cookie between page and server. Keep browser clients for what has no server, with the fewest scopes.

**A single-page application renews its tokens with its refresh token** (`offline_access`; a public client's lifetimes are capped).
The renewal in a hidden iframe (`prompt=none`) needs the provider's session cookie, which is `SameSite=Lax` and which browsers no longer send to a frame of another site, so it cannot reach z0.

### Logout (OpenID Connect RP-Initiated Logout 1.0)

`GET` and `POST /end_session` (`end_session_endpoint` in discovery) is where an application sends a user to sign out. Held by the tests of `logout_test.go`.

- **What ends** is the browser session of the request, and nothing else. The login of the API (`{Prefix}/login`) is not a browser session and is not touched. An access token already issued lives until it expires.
  - No token of any client is revoked. A client holds a refresh token only with the scope `offline_access`, and OpenID Connect Back-Channel Logout 2.7 says a logout keeps those.
    A person ends what a client holds in connected applications or by `POST /revoke`.
  - The applications that got an ID token of the session are told by Back-Channel Logout (below). Front-channel logout is not supported.
- **`id_token_hint`** must be an ID token this module issued (the checks of the hint at `/authorize`; expired is accepted, a key past its retired window is not). `client_id`, when sent with it, must be its audience. `logout_hint` and `ui_locales` are accepted and ignored.
- **The question.** A live session is ended without a question in two cases: the hint names this very session, its user and its `sid`; or a page of the application itself posts the form, as the menu of [z0 UI](ui.md#signing-in-again-and-signing-out) does.
  In every other case with a live session (a link with no hint, another user, an earlier login) a page asks, and `POST /logout` answers it, with a CSRF token. The page is the module's own (`WithPageHandler` does not replace it).
- **`post_logout_redirect_uri`** is followed only with a valid hint, and only when it is, byte for byte, one of the `post_logout_redirect_uris` the client of the hint registered. `state` is added to it. Without a hint it is ignored.
  - **For a client that is neither static nor `trusted`** it is followed only when the user signed in at this browser is the one the hint names. A visitor with no session, or another user who is sent the link, gets the module's own page, at the question's answer too.
    Anyone may register a client and hold an ID token of it, and the issuer is not an open redirector for them.
- **Errors** (a hint that is not ours, a wrong `client_id`, an address not registered, a parameter sent twice, more than 4 KiB) are a page: nothing is ended and nobody is redirected. Signing out twice is not an error.
- **A `POST` of a page of the application itself** ends the session at once. The browser has to say so:
  - `Sec-Fetch-Site` is `same-origin`, or, where it does not send that, there is an `Origin`.
  - An `Origin` that is there has to be the address in `Config.Issuer`, whatever `Host` a proxy sends on. So at another address of the application, the old one after a move for one, the question stays.
  - When the two say different things, or neither is there, it is treated as any other. A proxy that adds `Referrer-Policy: no-referrer` to your pages makes the browser say `Origin: null`, and the question is asked again.
  - Where it redirects to is judged as above, with a hint or none.
- **Any other `POST`,** such as one from a relying party's own site, comes without the `SameSite=Lax` cookie, or from a sibling host with it. It is answered by `303` to the same request as a `GET` and changes nothing itself.
  The `id_token_hint` and `state` are then in the URL, as in any `GET`: in the browser history and in the request logs of the server and its proxies. The hint names the user by `sub`; it holds no address or profile.
- **Registering the addresses:** `post_logout_redirect_uris`, at most 10, judged as `redirect_uris` are: https, a private-use scheme of a native application such as `com.example.app:/out`, or http for a loopback host and only for a confidential client.
  A `web` client has https only, and none has a `state` in its query.
  It is a member of `OAuthClient` (the API), of a dynamic registration, of a client metadata document, and of the record of a static client.
- **Rotating a key during a conformance run.** Nothing bypasses the horizon of the signing keys: the command `z0identity key add-next --jwks-max-age 0s` and its override are gone.
  1. Set `identity.signing_key.jwks_max_age` low, as the conformance app does in its settings. After a lowering, `rotate` refuses (`ErrKeyNotPublished`) until the horizon passes.
  2. Make the next key with `POST /signing_keys` and wait the published time.
  3. Rotate with the action `rotate`. ID tokens signed by the old key verify, as hints too, until the retired window ends.
- **Rotating on a schedule.** With `identity.signing_key.rotate_every` set (0, the default, is off) the hourly prune does it.
  For each algorithm it publishes a next key when the active one is older than the period, and rotates it in once the published time has passed. There `ErrKeyNotPublished` is "not yet" and is no error.

### Back-Channel Logout (OpenID Connect Back-Channel Logout 1.0)

Discovery says `backchannel_logout_supported` and `backchannel_logout_session_supported`. Held by the tests of `backchannel_test.go` (z0-laws `Logout.lean`).

**Who is told.** A browser session's record lists, in its field `client_ids`, every client that redeemed a code of the session with `openid` (its ID token's `sid` is the record).
When the record ends, the database writes, in the transaction of the end, one outbox row for each listed client that has a `backchannel_logout_uri` then. An empty one is none. The row holds the session, the client and the user, nothing else.

- **Whatever ends it:** a logout, `DELETE /sessions/{id}`, `end_sessions`, a disable, a factor reset, a password reset or change, the proof of an address, the user's delete,
  and the hourly prune of a session that idled out or expired, so up to an hour late.
- A session record that has not ended is never removed: the database refuses the statement, SQLSTATE `Z0I04`.
- A client's own refresh family has no record and lists no client: a reuse or a revoke of it tells nobody. A document client is told only while documents are on.

**The logout token** is signed at each try, with the active key of the client's ID token algorithm.

| Part | What it holds |
|---|---|
| the header `typ` | `logout+jwt` |
| `iss`, `aud`, `iat` | the issuer, the client, now |
| `exp` | two minutes after |
| `jti` | a new one |
| `sub`, `sid` | the user, the session |
| `events` | `{"http://schemas.openid.net/event/backchannel-logout": {}}` |

It never has a `nonce`. `Sign` refuses the typ `logout+jwt`, so no application token passes for one, and an ID token has no `events`.

**The delivery** is a `POST` of `logout_token=...` (`application/x-www-form-urlencoded`) to the client's address as it is at the try; with none there is no request.
It goes through the one client of the client metadata documents: https on port 443 only, every address the name resolves to checked and checked again at the connect, no redirect followed, no proxy, 5 s, at most 5 KB of the answer read.

| The answer | What happens |
|---|---|
| 200 or 204 | done |
| 400 | done: the client refused the token (§2.8) |
| 404, 405, 410 | done: the address takes no logout token, and another try gets the same answer |
| any other, a time limit, or a refused address | a failed try, run again by the outbox after about 1 s, 16 s, 81 s and so on, and dead after 10 tries |

The waits are 10 % more or less, so the rows of a client that was down do not come back together (§2.5). The tries are the attempts of the module's handler; a dead row is run again by hand ([outbox.md](outbox.md)).

#### Pacing

The module paces nothing. A provider's handler runs 256 deliveries at once on an instance (`Runners`), shared by every client and the module's notices, and each instance has its own 256.
Core's outbox claims as many due rows as deliveries are free, and posts each in a goroutine of its own that holds no database connection while it waits.

- **A client that answers** is posted to by as many deliveries as claim its rows, once per row.
- **A client that never answers** holds one delivery per row for the 5 s of a try, and its rows come back after the outbox's back-off. No other client and no notice waits for it until 256 posts hang at once.
- **What remains is first in, first out**: rows are claimed by the time they are due. So N rows of hanging clients due ahead of a row delay it by about N × 5 s / 256 (35,000 rows: about 11 minutes).
  A logout is lost only when its row is dead after its 10 tries.

| Client ids that never answer, two rows each | Another client is told, and a notice done, within |
|---|---|
| 16 | 0.2 s |
| 200 (400 rows) | 6.1 s: one round of held posts, 5 s, and a poll |

The operator bounds the number of client ids with the limits of client registration and of client metadata documents. Fair turns between clients would belong to the outbox's claim, a later change of core.

#### Registering the logout address

`backchannel_logout_uri` is an absolute https address on port 443 (none given, or 443) with a host and no user or fragment; a query is kept. `backchannel_logout_session_required` is kept, and every token carries `sid`.
Both are members of `OAuthClient` (the API), of a dynamic registration (answered back) and of a client metadata document.
Any other address is refused `invalid_client_metadata` (at the API, naming `/backchannel_logout_uri`), rather than accepted and never delivered.

### Clients that make themselves known

Two ways let a client the deploy never heard of ask for a consent, both off until an admin turns them on: dynamic registration and client metadata documents.
A stranger's software is then asked about to a person. It never skips the consent question, is never trusted, and never exceeds the kind `agent`.

### Dynamic registration (RFC 7591)

`POST /register` takes a JSON body of at most 8 KB (`Content-Type: application/json`; any other type is 400 `invalid_client_metadata`).
The `201` returns the `client_id` (random, unique), `client_id_issued_at` and every registered value, and `Cache-Control: no-store`.

**Who may register is a row of the policy.** The module's first table has no such row, so until you add one the answer is 403 `access_denied`.
The row is marked `"anonymous": true` and tests the visitor, never an actor name (an outside user may be called `anonymous`):

```json
{"key": "open-registration", "anonymous": true, "when": {"all": [
  {"field": "$request.anonymous", "eq": true}, {"field": "$request.action", "eq": "create"}]},
 "then": {"effect": "allow"}}
```

The module asks `z0.Allowed` for a create of `oauth_client` as a visitor (the zero `z0.Principal`: no actor, the kind `unknown`, `$request.anonymous` true), with the record it would write. So a row of the app can judge the redirect addresses or the name.

**What a registered client is.** Always public: `token_endpoint_auth_method` is `none`, PKCE is required, the ceiling is `agent`, `trusted` is false and the source is `dynamic`. None of those can be said in the body: they are not read.

- **Refused `invalid_client_metadata`:** a request for a secret method, a `client_secret`, or a `jwks` with both `jwks_uri`;
  and `grant_types` and `response_types` that do not agree with each other and with `authorization_code` and `refresh_token` / `code`.
- **Refused `invalid_redirect_uri`:** `redirect_uris` (one to ten) that are not https, loopback http or a private-use scheme, as for any client.
- A member this server does not know is ignored: not stored, not echoed.

**Its limits.**

- A registration is counted per address (`identity.registration.rate` within `identity.throttle.window`: 429 with `Retry-After`).
- The table is capped (`identity.registration.max_clients`: 503 with `Retry-After`).
- The hourly prune deletes a registered client nobody consented to after `identity.registration.unused_ttl`.
- `/register` sits behind the same cross-origin protection as `/token` and sends no CORS header: a script of another origin cannot register.

### Client ID Metadata Documents

A `client_id` that is an `https` address with a path is a client whose document the server fetches, at `/authorize` and at `/token`, never inside a transaction.

**The address** has at most 255 characters and no user, query or fragment. Refused are an IP address, a host that is not ASCII (the owner writes its `xn--` form), a port other than 443, and an address of this server.

**The document** is a JSON object whose `client_id` equals the address it was fetched from, byte for byte. Its members have the rules of a registration, with one difference: a type this server does not support is dropped and the rest is kept, and the document is refused only when nothing is left.

A secret, a secret method or private key material in it is refused.

#### The fetch

This and the post of a logout token to the `backchannel_logout_uri` of a client that made itself known are the two requests the provider makes to an address a stranger chose. So both have their own rules:

- **https on port 443.** No redirect is followed. No proxy from the environment, no cookie, no credential, no `Referer`, and a `User-Agent` that names no operator.
- **Every address the name resolves to is checked**, the connection is made to a checked address, and it is checked again at the moment of connecting: a name cannot change its answer in between. A name with several answers is refused if any one is forbidden.
- **Never an address of the IANA special-purpose registries** for IPv4 and IPv6 (RFC 6890 and its successors): loopback, private, link-local, CGNAT, documentation, multicast, reserved, unspecified, and the globally reachable AS112 and AMT ones too.
- **Never an IPv6 address outside `2000::/3`**, or one that carries an IPv4 address (v4-mapped, NAT64, 6to4, Teredo).
- **Sizes:** a header of at most 8 KiB, a body of at most 5 KiB, 5 seconds in all.

#### How long a document is kept

The cache is the resource `client_metadata`, the table `client_metadata` (see "The cache is a resource").

- It keeps what was read for the time of `Cache-Control: max-age`, within `identity.client_metadata.min_ttl` and `max_ttl`. A document with no cache header, `no-store`, `no-cache` and `max-age=0` is kept for the minimum.
- An error or a document that is not valid is never cached.
- **Past its lifetime, until `max_ttl` after it was read, the cached document stands in** when its server cannot be reached (the network, 5 seconds, a 5xx) **and when a limit of this server forbids the fetch** (the throttle, the slots).
  Serving what was valid grants nothing new. An error for every client whose document needs a refresh would let a stranger who holds the slots deny them all.
  CIMD 6.1 asks that a transient failure does not discard what was valid, and 6.2 bounds only the time a document is trusted without a fetch.
- **Never served:** a document that was dropped (not valid, another `client_id`) or is past `max_ttl`, and a `no-store` one past its lifetime.

#### What a stranger can make the server do

What they can make it fetch is bounded:

| Setting | What it bounds |
|---|---|
| `identity.client_metadata.fetch_rate` | the fetches that miss the cache, per address within `identity.throttle.window`; eight run at once |
| `identity.client_metadata.max_per_ip` | the documents one address (an IPv4 address, an IPv6 /64) may have in the cache |
| `identity.client_metadata.max_documents` | the rows that can be used |

- **At a limit** the document fetched longest ago that no live grant and no live token stands on is dropped to make room: a cache entry, which its client fetches again at its next request. So a stranger who fills the table does not keep a new client out.
- **A document a consent stands on is never dropped.** Only when every row has one is a new document refused (503).
- The rows past their use that no consent stands on are deleted at the limit too, so the table holds at most `max_documents` plus the ones a consent stands on. The hourly prune deletes them as well.
- The per-address limit bounds one address. An owner of a whole /48 has 65,536 of them, and for that the drop of the oldest row is the defence.
- The registered clients are capped by `identity.registration.max_clients` alone: 10,000 rows, a registration per address throttled, kept `unused_ttl`. A farm of them is pruned after a week, and a policy row can close registration.

#### A changed document ends the consents

This is for a fetch that returns other redirect addresses or scopes than the ones the consents were given to, and for a document whose `client_id` is not its address.

1. The transaction that stores the new document raises the client's mark (`identity.client_marks`, read by `identity.client_mark`) and revokes every code and token of the client.
2. From its commit every grant of the client last consented to at or before the mark is refused by every reader. `/authorize` asks the consent again, no code or refresh is issued on it, and the account page does not list it.
3. The grants are then ended a chunk at a time, each chunk its own transaction.
4. A consent over such a grant ends it, when the rows let the person end it (see `module-ends-grants` below), and makes a new one with the scopes it asks alone.

**A client does not keep its consents by going away first.** A document that went bad and returns changed is compared with the last one accepted: the cache keeps that row while a consent stands.

**The mark** is the greatest of the database's `now()` and the latest consent to the client plus a microsecond, so a consent stamped by an instance whose clock leads the database's is below it too.
The cost is that every consent to the client is then refused until the clocks pass the mark, at most the clock skew.

**When the mark goes.** The hourly prune deletes a mark once it is two hours past, when no page of the consent from before it can be open any more, and no grant of the client that has not ended stands at or below it.
Such a mark judges nothing, so a stranger who cycles documents leaves no marks behind.

- Once it is gone, a consent stamped at or below it by an instance whose clock lags is accepted instead of refused.
- A raise that began before the delete and commits after it may write a mark below the deleted one, which accepts such a consent too.
- Either changes only when a consent to the new document is taken, never what it grants.

### The cache is a resource

`identity.ClientMetadata` shows what the provider read from each document: `url`, `name`, `redirect_uris`, `post_logout_redirect_uris`, `scopes` and the instants of the fetch.
Its routes are `GET /client_metadata`, `GET /client_metadata/{id}` and `DELETE /client_metadata/{id}`. `url` is Immutable, and unique among the rows that are not deleted.

**Who reads and who evicts** is for the rows of the app: nobody, in the first table. For an administrator's agent to evict too, add this row; the agent's token still needs the names `client_metadata:read`, `:list` and `:delete`.

```json
{"key": "admin-agent-evicts-documents", "when": {"all": [
  {"field": "$request.action", "in": ["get", "list", "delete"]}, {"field": "$actor.via", "intersects": {"ref": "$actor.via"}},
  {"field": "$actor.id", "eq": "<the administrator's id>"}]},
 "then": {"effect": "allow"}}
```

**The module writes it through core**, as its handler (`z0.Do(AsHandler)`). A fetch is a create, a refresh an update (in the transaction that ends the consents when the document changed), a failure or a document gone bad a patch.
Each is judged by the rows and leaves an outbox row: a Handler on `client_metadata` hears it, with no actor.

**The delete, an eviction, is the API's only write.** The module's handler claims every other (`Only`): the create, the update, the patch and the erase are 403 to everyone else, whatever the rows say, and no row comes back (`NoRestore`: no restore route).
So no row lets another principal write `redirect_uris`, `post_logout_redirect_uris`, `scopes` or `backchannel_logout_uri`, bring an evicted row back, or erase the record of the last accepted redirects.

**The module's two rows** are in its first table:

- `identity-writes-documents`: `$request.handler` is `identity`, the action `create`, `update` or `patch`. A `Need`, so the start of a provider refuses to run without it.
- `identity-erases-documents`: the handler's `erase` while the input `consents`, the count of the live grants whose `client_id` is the row's `url`, is 0.

**Write no row that admits `$request.handler` = `identity` for a write of `client_metadata` beyond those two.** The handler is the module's code and core's retention alone.
An `erase` with no `consents` hold lets the retention remove the record a consent stands on, and then a document that returns changed would no longer end that consent.

**After an eviction** the next `/authorize` or `/token` of the client fetches the document again and stores it as a new row.
The evicted row stays deleted, as the record of the last accepted redirect addresses and scopes. The returning document is compared with the newest row of the address, deleted or not, in the transaction that creates its row.
So one that returns with other ones ends the consents as at any refetch.

**What leaves the table, and when.**

- **An entry nothing stands on is erased at once, not kept for retention.** The hourly prune and a full cache remove a row past its use, or the oldest row, that no live grant and no live token stands on.
  It is a `DELETE` of the module's own, the erase its handler claims: no row judges it and no outbox row is written.
  The bounds count the rows that are not deleted, and a soft-deleted row left for 8 days would let a stranger who cycles fetches grow the table without bound.
- **An evicted row stays until core's retention erases it.** Set `z0.data.erase_after@client_metadata` (the pass waits at least 8 days).
  The pass acts as the module, so the second row decides, and a row a consent stands on is kept.
- The evicted rows of one address are bounded by the evictions: only a principal the rows let delete makes one, never a stranger's fetch.
  Each is erased by the retention once no live grant of the client holds it (a changed document that returns ends those grants).

**The requester** is a Digest the module sets: the SHA-256 of the key of the address that caused the fetch (an IPv4 address, an IPv6 /64). No answer, event or audit row holds it.
It pseudonymises the address and no more: the digest is not keyed, so a reader of the table or of a dump finds the address by trying every candidate.

The registrations (`registration`, who made a dynamic client) stay private, as an address is. The dynamic clients are `GET /oauth_clients?source=dynamic`.

### What the consent page says of such a client

It shows, before anything the client says about itself, the host of a document client (its address) and the host of the redirect address.
A host with letters beyond ASCII is in its `xn--` form, so that a look-alike does not pass for another host.

- **It says that the client made itself known** when it did: it registered itself, is a document, or was created through the API by anybody but an owner in person.
  Of one of the deploy or of an owner it says that whoever runs the application added it.
- **It says that another program on the device could pose as the application** when every redirect address of a client is a loopback or a private-use one (MCP security considerations, "Localhost Redirect URI Risks").
  It says so of one that the deploy or an owner added too: whoever added it, the address is any program's. And it says never to send anybody the address one comes to after Allow, for the code is in it.
- **A consent is reused without a page only when the identity of the client is proven** (see above): a client with an https redirect address counts, loopback and private-use ones do not.

**The `source` of a client.** The module writes `api` for one made through the API, whatever the request says. Only a client the deploy declared is `static` and presented as the deploy's.
An `api` client is not counted by the registration caps and not pruned when unused. Its owner is an authenticated user and the rows say who may create one, so a limit on how many clients a person owns is a policy matter.

**Its name** is only a name, escaped like every value. A name is refused in a registration (`invalid_client_metadata`) and in a document (the client is invalid) when it holds a character that can reorder or hide what the page shows:

- of the Unicode categories Cc (control), Zl or Zp;
- of Cf (format): the bidirectional controls U+202A to U+202E and U+2066 to U+2069, the zero-width space U+200B, the word joiner, the byte-order mark, and also U+200C ZERO WIDTH NON-JOINER and U+200D ZERO WIDTH JOINER.

Letters of other scripts and other invisible letters such as U+3164 pass. The page shows the host first and says the client made itself known, so a name cannot stand in for the host.

**This refuses a name that a language needs the joiners for** (Persian and some Indic scripts, emoji sequences); for now such a client names itself without them. RFC 7591 3.2.1 lets a server reject metadata it does not accept.
The two joiners are not bidirectional controls and could be allowed by name. But then a name of invisible characters alone would have to be refused by a second rule, which is not written.

### The settings of these clients

All are live, one default each:

| Key | Default | Meaning |
|---|---|---|
| `identity.registration.enabled` | off | `POST /register` answers; off is a 404 |
| `identity.registration.rate` | 10 | registrations one address may make within `identity.throttle.window` |
| `identity.registration.max_clients` | 10,000 | registered clients kept; at the limit the oldest one with no consent is deleted for a new one, and a registration is refused only when every one has a consent |
| `identity.registration.max_per_ip` | 100 | registered clients one IP address (an IPv4 address, an IPv6 /64) may have; past it its own oldest one with no consent is deleted |
| `identity.registration.unused_ttl` | 7 days | how long a registered client with no consent is kept |
| `identity.client_metadata.enabled` | off | a `client_id` that is an https address is fetched |
| `identity.client_metadata.fetch_rate` | 30 | fetches that miss the cache per address within the window |
| `identity.client_metadata.max_documents` | 10,000 | documents kept that can be used; at the limit the oldest without a consent is dropped |
| `identity.client_metadata.max_per_ip` | 100 | documents one IP address may have in the cache |
| `identity.client_metadata.reserved_slots` | 2 | of the 8 fetch slots, the ones only the refresh of an already cached document may use; a new document uses the other 6 |
| `identity.client_metadata.stale_ttl` | 1 hour | how long past its expiry a cached document is still served when a limit of ours forbids the refresh |
| `identity.client_metadata.min_ttl` | 5 minutes | the shortest time a document is kept |
| `identity.client_metadata.max_ttl` | 24 hours | the longest time, and how long a cached one stands in when its server is down |

**Serving a stale document, and what it costs.** The refresh of a cached document whose last fetch succeeded has its own fetch budget per address and its own reserved slots.
So strangers who fetch documents of their own, however many and however slow, cannot keep a cached client from being refreshed.

- **A document whose last fetch failed** (its server timed out or answered 5xx) is not fetched again before `min_ttl`; the cached one stands in. Then it uses the ordinary slots and budget, like a new document.
  A stranger who caches documents of his own while his host is fast, and then makes it slow, so holds a reserved slot for one timeout per document, not continuously.
  The failure is stored in the column `failed_at`, and a successful fetch clears it. A client whose document server is really down is refreshed later than it would have been, up to `min_ttl`.
- **Only when that budget or every slot (the reserved ones too) is used up** does the server serve the cached document as the last resort. This fails open on our own limits, but it grants nothing new.
  It is what was valid, and a fetch that does not happen cannot be an SSRF. It is bounded by `stale_until` and by `identity.client_metadata.stale_ttl` past the expiry.
- **Each such answer is logged at WARN** ("served stale because a limit forbids fetching it", with the client and the limit). **An operator who sees them in numbers is being attacked.**
- **Past the bound the answer is 503 for that client**: the price of closing the window is that a client whose document cannot be refreshed for that long is refused until it can.

### Not supported for these clients

- **RFC 7592**, reading, changing or deleting a registered client by a registration access token. There is no route, and the `201` has no `registration_access_token` or `registration_client_uri`.
  An admin changes a client by the API and its rows (the command `z0identity client set` is gone).
- **An initial access token** (RFC 7591 1.2: optional). z0 removes the `Authorization` header from a public route, and `/register` never reads it.
  Open registration without one is what RFC 7591 3 asks a server to allow, so the policy row is the only gate.
- **`software_statement`, `software_id` and `software_version`**, which RFC 7591 2 and 3.1.1 let a server ignore. A registration is judged by its other members, and a duplicate `software_id` is no signal here because none is read.
- **`logo_uri`, `client_uri`, `tos_uri`, `policy_uri` and `jwks_uri`** are never shown and never fetched. The consent page shows hosts, not a logo, so RFC 7591 5 asks nothing about their host.
- **Client authentication** by `private_key_jwt` or `client_secret_jwt`, and a secret for a registered or document client.
- A document or registration cannot be a `person` client or trusted.

### The provider's tables

An app with an `Issuer` declares the provider's resources. The module's `Resources()` lists them: `OAuthClient`, `OAuthClientSecret`, `OAuthGrant`, `ClientMetadata`, `SigningKey`, and the Private `auth_request`, `registration`, `signing_horizon`.
`migrate diff` writes them with the rest, and the provider's part of the module's SQL file (the life of a signing key, `oauth_grants_revoked`) with it.

## The key and its activate

The key is a `Digest` field of `api_keys` ([schema.md](schema.md#digest)): z0 draws it (`z0k_` and 43 characters of base64url, 256 random bits), answers it once and keeps only `api_keys.digest`, the lowercase hex of the SHA-256 of the whole key.
The verifier looks a presented key up by it, one indexed `SELECT`.

- `prefix`, its first ten characters, is the hint z0 makes with it. No Hook, read, list, event or log holds the key.
- A body that names `digest`, `prefix` or `created_at` is a 400 `generated`.
- `status` is `pending` or `active`, and moves by the core action `activate` alone: an update or a patch that moves it is a 422 `hook_refused`.
- Only an `active` key authenticates, and a deleted key never does. A restore of a key is refused, so a revoked key stays revoked.

### How a person gets the key

A person's login makes it at `POST /api_keys`. The create is also judged as the `activate`:

- **The table allows both:** the key is stored `active` with its digest, and the answer has the key, once, in the member `digest`.
- **The table allows the create and not the `activate`** (no row `person-activates`, or a row such as `login-required` denies it): the key is stored `pending` with no digest, and the answer has no `digest`.
  The person runs `POST /api_keys/{id}/activate` (`If-Match` of the key, body `{}`), judged by the table as the action `activate`. The member `digest` of that answer is the key, once.

A `pending` answer names the key at its `Location` (`../api_keys/{id}`): the activate is `POST` at that address plus `/activate`. A second activate is refused and gives no second key.
**A `pending` key not activated within 24 hours is deleted** by the service's hourly sweep.

### Who may make and activate one

**No agent or service is shown a key.** z0 answers a key only to a person who acts for no one, and an MCP token acts as an agent at most. A pending key is one a table did not let its person activate, or one an agent or a service made.

| Who asks at `POST /api_keys` | The answer |
|---|---|
| a person's own login | a key, `active` or `pending` as above |
| an agent or a service, by its own token, for a key of its own kind, where the rows allow | `pending`, with no value |
| any other token: a key, an OAuth client's token, one that acts through an agent, a flow's Writer, a `z0.Do` of a module | 403, whichever way in it comes (the route, MCP): the Hook of `APIKey` leaves it to the rows and then refuses |

An activate is a person's alone: an agent's or a service's is a 403, and a person's is 401 when that person's login is older than 10 minutes.

**A key a person made is shown to that person only.** Such a key (`created_kind` `person`) acts as that person, so whoever is shown its secret can act as them.
The Hook of `APIKey` refuses (403) the activate of it by any person but its `actor`, whatever the rows say, and no row can open it.
An app that wants four eyes on a person's key uses core's approval ([policy.md](policy.md#approvals)): an approver approves, and the person activates.

**A key an agent or a service made** has its minter as its `actor`: a key an agent made names the agent. Which person may activate it is the rows' on `api_keys:activate`, closed by default.
An app adds a row for the owner of the agent or for an administrator.

### The gate of the activate is the gate of the mint, in code

Whatever the rows of `api_key` say (a table that allows every `activate` included), the Hook of `APIKey` lets the activate of a pending key through only when all of these hold:

- the caller has a person's access token of a login: not a client's token, no `Via`, not an agent's or a service's. Which person is the rows', except that a key a person made is its own actor's alone;
- the token is still live, and its login is within the last 10 minutes. Older is the 401 step-up, as the mint answers, held until the rows allow;
- a token that names its scopes has `api_keys:activate`: core's 403 `insufficient_scope` with its challenge.

The key's scopes and audience were held within the minter's token at the mint. That is the one ceiling, set once: an activate does not bound the key by the activator's scopes, and the key acts as its actor with the scopes it was made with.

- A person's create that ends `active` is judged by the same gate, and is `pending` where it fails.
- The activate is core's route (`POST /api_keys/{id}/activate`); the Hook refuses it from a handler's `z0.Do`.
- A person the rows do not let activate gets the answer of a record it cannot get (404 or 403 by the rows), and the key stays `pending`, with no value.
- The write of the activate finds the activator's token live again inside its own transaction (a second trigger, `api_keys_activator_check`, as the mint has).
  A token revoked between the module's read and that write gets the activate refused, and the key stays `pending`.

The trigger of the mint (`api_keys_minter_check`) runs again, as `api_keys_activator_check`, on the update that makes a pending key active, so the
activator's token is found live in the write of the activate too. The tables of your own `api_key` need a row that lets a person `activate`
(above), or no new key shows its value.

## Under a policy engine

Two things the engine closes. A resource with no table in force is closed. And a table of your own takes the place of the module's whole: leave out `person-mints` and the mint is a 403, leave out `own-record` and nobody reads their own account.
The rules are the tables in force and no code: the module's first ones, or yours.

### What the code keeps of a key

`POST /api_keys` is core's create, judged by the table of `api_key` with the caller's own credentials, so the rows judge the caller's kind, token and agent chain. Whatever the rows say:

- Only an access token of a login mints: a key never makes a key.
- A caller reached through an agent never mints: the chain is not recorded on the key.
- A caller that is not a person mints only a key of its own kind (never a wider one), and it ends pending.
- The key's scopes and audience stay within the minter's token. With a `WithScopes()` of no name there is none to give: no key. `identity:keys` is in none.
- The body decides the kind (agent or service).

The Hook of `APIKey` and two triggers hold these. `api_keys_minter_check` holds the bound at the mint.
`api_keys_activator_check` asks at the activate only that the activator's token is live: the key keeps the scopes it was made with, whatever the activator's login holds.

**After the mint only `name` is the owner's to change.** No row widens a key or gives it to another user.

| Member | Who changes it |
|---|---|
| `actor`, `scopes`, `audience`, `expires_at`, `kind`, `minted_by_session` | nobody: they are `Immutable`, so an update or a patch that changes one is 400 `immutable`, whether or not the rows allow the write |
| `digest`, `status`, and the hint `prefix` | z0, once, at the activate: a pending key has no digest and no hint, an active one has both |
| `last_used_at` | the verifier, at most once a minute |

**`last_used_at` is usage tracking, not content**: a `Generated` field.

- A client that sets it to another value is refused with the 400 `generated`.
- A use of a key changes neither its `version` nor its `ETag`: the `If-Match` a client read before the key was used still holds, for a PATCH. So a `GET` with `If-None-Match` can answer 304 with an older value.
- **A PUT leaves `last_used_at` out.** One that sends back the body read before a use carries the old value and is refused with the same 400: a replace may repeat only what the record holds now, core's rule for every `Generated` field.

A deleted key stays revoked: `APIKey` is `NoRestore` (no restore route, scope or row), since a restore would skip the checks of the mint.

### What the code keeps of an account

The login identity of an account is the module's. No create, update or patch through the API sets one of these members, whatever the rows say: the person's, an agent's acting for them, a flow step's, or a `z0.Do` of the app's own code.

- `email`, `person`, `email_verified_at` and `credentials_changed_at` are `Immutable` members of `User`.
- `disabled_at`, `sessions_valid_after` and `factors_reset_at` are `HookSet`. The database keeps `mfa_confirmed_at`.

**How each changes instead:**

| What | How |
|---|---|
| the address | `POST /users/{id}/request_email_change`, verified by a code |
| a factor | `POST /users/{id}/confirm_authenticator` |
| a disabled account | the administrator's action `disable` |

The handler writes them only by its own actions `create`, `verify_email`, `confirm_email_change`, `confirm_authenticator` and `remove_authenticator`, claimed with `Only` where the handler alone may (see "The rows the module needs").
The marks of `disable`, `end_sessions` and `reset_factors` are written at their commit.

`User` is `NoRestore`: no restore brings a deleted user back. A Hook of `user` keeps the rest:

- `email` is an address `EmailKey` accepts, as it gives it.
- A create sets no `mfa_confirmed_at` or `credentials_changed_at`.
- A create that sets `email_verified_at` is admitted: `CreateUser(verified)` makes a user with a verified address. The owner a deploy declares is made unverified.

**An app extends `User` by embedding `identity.User`**, which keeps the Hook and the members above. A member an application adds to `User` is open to the rows.

- **The module’s Hook runs first.** If it refuses a write, the application’s Hook never sees it. No other type of the module can be replaced.
- There is no start probe of the Hook: the `Immutable` members and `Only` keep the handler's writes whatever a Hook of the app does.

### The last live owner

A `disable` or a delete of a user is refused with 409 `last_owner`, whatever the rows say, when the user is in the owner set in force and no other member of it is a live, enabled person.
An erase and a parent's cascade go through the delete. An `enable` is never refused.

**To retire the last owner**, declare another (`Z0_OWNER`) and restart. After the hand-over, the old owner may be disabled and deleted.

- **The set** is the ids the declaration resolved (`z0_owner.ids`, beside the addresses), never its addresses read again.
  An owner who changes address keeps the set, and an account that takes the old address joins nothing.
- **A member that names no user** never counts as live: a key kept as given, for an outside verifier's actor, a typo, or a deleted id.
- **It holds on every route and for every writer.** The rule is the trigger `users_last_owner` of the module's SQL file (its SQLSTATE `Z0O01` is core's, `z0.ErrLastOwner`).
  So REST, `/batch`, MCP, a flow step, a Hook's inner write, a `z0.Do`, a cascade and an app whose own `User` Hook does not call `identity.User{}.Hook()` all meet it.
- **Two at once.** The trigger reads the set and the owners' rows in the write's own transaction, at SERIALIZABLE.
  Two disables of the two last owners, or a disable racing a hand-over that names a new owner, cannot both commit: one aborts and runs again, then sees the other.
- **After the rows.** It fires in the write's statement. Where the rows refuse the write, their refusal is the answer (a 404 for a user the caller cannot get).
  Where they allow it, the 409, also to a caller who may disable or delete a user but not read it.

## The first tables

The module brings the first permission table of each of its resources, and the mail plugin that of `mail`. A new application has them in force from its first start, and so has one that
adds the module later ([plugins.md](plugins.md#the-first-tables-of-a-plugin)). `contrib/identity/tables.go` has every row with its reason. What they let through:

| Resource | A person | An owner (`Z0_OWNER`) | The module itself |
|---|---|---|---|
| `user` | reads their own record; changes their password, address, factors and passkeys through the module | reads all, by a program of theirs too; in person ends sessions, resets factors, disables and enables | makes and reads one |
| `api_key` | in person makes (at most 100, within ten minutes of a sign-in), renames and ends their own; a program reads those of its person | no more than a person | ends one |
| `session`, `login_identity`, `passkey` | reads and ends their own, and names a passkey | no more | makes and ends one |
| `invitation` | nothing | reads all, by a program too; in person invites and takes back | mails one; its flow marks one expired |
| `oauth_grant` | consents as a person, to an assistant that the deploy or a person themselves added too, reads and withdraws their own | no more | ends one |
| `oauth_client` | nothing | reads all, by a program too; in person makes one that asks people for their consent, says who may join and its name, and the addresses and the scopes of one that is neither the deploy's nor trusted | keeps them |
| `oauth_client_secret`, `signing_key`, `client_metadata` | nothing | nothing | keeps them |
| `mail` | nothing | nothing | any module of the program writes one; no flow |

An invitation sees who made it, for its mail ([Invitations](#invitations)). Nobody deletes a user, registers a client from outside or gives one a secret, and no agent consents for its person, until an owner chooses.
An owner changes a table in the running application. A version holds the whole table, including the rows the module needs.

## The rows the module needs

This is for a table of your own. The module's first tables have every row below.

The module registers itself as the handler `identity` (`z0.WithPlugin` with no Func), so a row of the policy can name it with `$request.handler`.
The writes it makes as itself, with no end user acting, each need a row, and **the start of the app refuses to run without it, naming the row**.

Every row here has `$request.handler` `identity`, but where it says another. These are for every app of the module, provider or not:

| Row | On | Action | The start asks for it |
|---|---|---|---|
| `module-ends-keys` | `api_key` | `delete` | yes |
| `identity-writes-user` | `user` | `create` | yes |
| `identity-reads-users` | `user` | `get` | yes |
| `identity-resets-factors` | `user` | `reset_factors` | yes |
| `identity-own-user` | `user` | the person's own actions | no |
| `identity-writes-link`, `module-ends-links` | `login_identity` | `create`; `delete` | yes |
| `identity-writes-session` | `session` | `create`: the record of each login ("Who may get a login") | yes |
| `module-ends-sessions` | `session` | `delete`, with the kind `unknown` and no actor | yes |
| `module-ends-passkeys` | `passkey` | `delete`: the passkeys a factor reset or the proof of an address ends, and one removed on the account page | yes |
| `identity-creates-mail` | `mail` | `create` | with the mail plugin |
| `mail-ends-mail`, whose `$request.handler` is `mail` | `mail` | `patch`, `update` | the plugin's own start does |

And in an application with clients, two rows for people:

| Row | On | Action | Who |
|---|---|---|---|
| `admin-writes-clients` | `oauth_client` | `create`, `patch`, `get`, `list` | an admin: the rows `owners-…` of the module's table are an owner's |
| `client-names` | `oauth_client` | `get` | the kind `person` |

A provider needs `identity-reads-clients` too, the module's `get` of `oauth_client`, and those under "The rows of a provider", below.

**`module-ends-keys`.** The revoke of a key (`POST /revoke`), a password reset, the proof of an address that was not verified (the logout of everything) and the hourly prune of the keys that expired or that a credential change left delete keys as the handler (`AsHandler`).
Each key has the Hook, the row, a soft delete and an outbox row (op `delete`, no actor).

With a deny row for the handler, or one that hides the key from it, a revoke fails loudly and the hourly prune logs the error. A reset and a proof fail whole, their stamp included ("The cut deletes what it ends").

**`identity-writes-user`.** The module is the only creator of a user: a sign-up, `CreateUser` from your code, and the owner the deploy declares. Each is written as the module's handler for the person.
A row that refuses one fails the sign-up loudly (503, nothing changes, the same answer for a taken and a new address), and `CreateUser` returns `z0.ErrForbidden`.

`POST /users` and a PATCH or PUT of a user are refused for EVERY caller for `email`, `email_verified_at`, `mfa_confirmed_at` and `credentials_changed_at` ("What the code keeps of an account").
A member an application adds to `User` is open to the rows of the app as any member is: a person patches it through a row of the app (an `own-user` row above), and `identity-writes-user` is not for it.

**A user's own facts need no row.** The module declares four actions on `user` that its handler confirmed itself, a code it checked or a TOTP it checked (`z0.Handler.Confirms`):

| Action | What it writes |
|---|---|
| `verify_email` | `email_verified_at`, `credentials_changed_at` |
| `confirm_email_change` | `email`, `email_verified_at` |
| `confirm_authenticator`, `remove_authenticator` | `mfa_confirmed_at`, set or cleared |

- **The handler's own write of them** (`z0.AsHandler`, no person, no actor) is admitted before any row.
  So a table of `user` that denies everything but the create still lets a verify, a reset, an address change and a factor confirmed or removed commit, and a deny row for them refuses nothing of the handler's.
- **Nobody else can run them.** The module claims `create` and these four with `Only` on its own handler, so no other principal (a person, an agent, a flow step, a `z0.Do` of the app) can, whatever the rows say, and a person sees no control for them.
  Nothing else is admitted before the rows ([policy-reference.md](policy-reference.md), "A fact a module checked itself").
- The outbox row of such a write has no actor: the record is the user.
- **No row serves the proofs.** A password reset and a logout of everything set `users.credentials_changed_at` in the same `verify_email` (with `email_verified_at` when it was not set), with an outbox row whose op is `patch` and which has no actor.
  The column is a field of `User` that the API cannot write. `migrate diff` writes it, and the start refuses a database without it, naming the column.

**`identity-reads-users`.** Every write of the module that names a user (the record of a login, a link, a consent, a machine client) has its reference checked by the engine, which asks the rows for the module's `get` of the target (a `Need` of `OpGet`: see [policy.md](policy.md)).
**The row must not depend on the user's record** (see "Sign-up modes of a client").
The person's own `get` of their user is asked only for what the person writes through the API: a key's mint needs `own-record` or another row of theirs.

**`identity-resets-factors`.** The module's write of an administrator's factor reset, made after the administrator's own rows allowed the action (`z0.Allowed` in the override's `Do`).
It names no administrator: **never let it stand for the administrator's row**.

**`identity-own-user`.** `$request.action` is `end_other_sessions`, `change_password`, `request_email_change`, `enrol_authenticator`, `regenerate_recovery_codes`, `begin_link`, `link`, `begin_passkey` or `add_passkey`, and `id` equals `$actor.id`.
It is judged for the person: the write carries them as the actor.

- An app that wants no password change by API, or only with a person's second factor, writes a deny row. With no such row these routes answer 403 and write nothing.
- `confirm_authenticator` and `remove_authenticator` are facts the module checked: no row judges them.

**The table of `login_identity`** is the module's (`id.Plugin()` puts it in the first version, as the table of `session`). `identity-writes-link` is the link `link` makes, and `module-ends-links` the links a credential change ends.
A third row, `own-links`, is a person's `get`, `list` and `delete` of the links whose `user_id` is `$actor.id`: they read and unlink their own.
The create is the module's alone (`Only`), so no row lets a person or an agent make one. An app that writes its own table keeps the first two.

**`module-ends-sessions`.** The hourly prune ends the session records whose family has lapsed as the module. An app that replaces the table of `session` keeps the row, or the start of that version is refused.

**The rows of `mail`.** The plugin's own table has both, the first for every module (`module-creates-mail`). A failed create is logged and changes no answer.
`mail` is closed to every other read and write unless a row says so, and its `code` is a Secret: no answer, event, audit row or expression shows it.

**`admin-writes-clients`.** The get is needed: who cannot read a client can neither see the `client_id` it was given nor make its secret.
It names the admin by data (the id of a person; in an app, the owner or a group or role read from rows), never by an actor name: no row grants rights to a name such as `cli`.
The module makes its own client as itself, so the table must let it create an `oauth_client`.

**`identity-reads-clients`.** The module reads a client's row for the consent (the check of the grant's edge `oauth_client_id`) and the account page: a `Need` of `OpGet`, so the start of a provider refuses to run without it.

**`client-names`** is a row of yours on `oauth_client`: a person may `get` one, and sees its `name`, `client_id` and `source` (the row's `fields`).
It lets `GET /oauth_grants?expand=oauth_client` and the account page show the name of the client a person consented to.
The module's first table does not have it, so the list shows the client id only.

### There is no operator

Nothing writes outside the engine. The command `z0identity`, the principal `cli` and the functions `AddUser`, `AddClient`, `SetClient`, `RotateClientSecret`, `ResetSecondFactor` and `EndSessions` are gone. What replaces them:

| For | Use |
|---|---|
| the first user | the owner the deploy declares (below) |
| a client | an admin's rows through the API, or `WithOwnClient` for the application’s own pages |
| a lost second factor, the end of a person's sessions, a disable and an enable | the four actions `reset_factors`, `end_sessions`, `disable` and `enable` of `user`: see "The four actions on a user" above. An app with no row has them closed |
| an invitation | the resource `invitation` (see "Invitations") |

**What a disable ends is what z0 itself issued.** A JWT that another relying party holds lives until it expires, so a short token life is the bound there.
Back-Channel Logout tells each client that got an ID token of a browser session the disable ended; there is no Shared Signals.

### The owner the deploy declares

`Z0_OWNER` (or `init --owner`, the same declaration) names owners by address. A set never declared is resolved in the start's transaction:

- **An address no user has** makes the user, unverified, with no password, through the engine as the module's handler (the row `identity-writes-user` admits it).
  The person proves the address with an email code (`/otp`, purpose `verify`).
- **An id no user has** is kept as given.

**The start is refused, and writes nothing**, when a member:

- is disabled;
- is no person (`CreateNonPerson`: an owner signs in);
- is unverified while it holds a credential: a password, a confirmed factor, a live token or key, or a live link to another provider's sign-in.
  A stranger who signed up with the address first would keep it once the person verifies.

**The set** is keyed by the addresses as `EmailKey` gives them, never by the ids they resolve to, so a recreated account does not make an old set new.
The ids the keys resolved to are kept with it (`z0_owner.ids`): they are the set the last-owner check reads (see "The last live owner").

**Every start logs a warning:**

- when the set in force names no live person (its keys were all kept as given): no owner can sign in here, and nothing stops the last one being disabled;
- while an owner of the set has not proved their address, with the way in and with no address: most often the mail does not arrive.

### An actor id is whatever the application's verifier produces

`contrib/identity/oidc` does not map a subject to a user row. An outside provider's token acts as the account a link names, through `id.Linked` ("Sign-in through another provider"); the rest of the verifiers are the application's job.

**The `sub` of a token is never an actor on its own, and no row may grant rights to an actor name.** So a name an outside provider chose (a `sub`, a username) opens nothing.

The Hooks refuse to every other principal, whatever the rows say, every protected member of a user and the values only the module gives:
`trusted`, no PKCE, a `person` ceiling, a secret, a resource, an actor, a replaced secret, the method of authentication.

### The cut deletes what it ends

**A key made before the last change of its owner's credentials does not authenticate.** The verifier of a key reads `credentials_changed_at` in its one lookup and refuses a key whose `created_at` is not later.
So at the commit of a reset or a logout of everything every older key stops, whatever their number. A key made after the reset (with the new session) authenticates.

The stamp is read in the reset's own transaction. It is after the instant of the `Do` and after the creation instant of every live key of the user, a key made by a replica whose clock is ahead included.
A key minted while the reset runs either is read by it or makes one of the two abort and run again.

**A cut is one of three**: a password reset, a password change, and the proof of an address that had a password (z0-laws `Offboard.cut_inv`, `cut_is_set_delete`, `cut_all_or_nothing`).
Each deletes, in its own transaction and after the stamp, every key of the user (a pending one too), every link and every grant, whatever their number.
The proof of an address deletes every passkey too; a new password keeps them ("Passkeys").

- It is core's set delete (`tx.DeleteWhere`) as the handler: each row is judged by the rows for `$request.handler = identity` (`module-ends-keys`, `module-ends-links`, the handler's delete of `oauth_grant`), with its Hook and its outbox row.
- By the floor of the stamp the user's rows and the rows at or below the cut are one set. So from the commit `GET /api_keys`, `GET /oauth_grants`, the links and the account page show none of before.
- **A cut never half happens.** A delete the rows, a Hook or a record that names the row refuses fails the change WHOLE, its stamp included. That is a setup fault: the handler's Needs give it these deletes, and z0 logs it as an error.
- `disable`, `enable` and `end_sessions` move no cut and delete nothing.

**An administrator's factor reset is the same cut**, in the module's override, acting for the administrator, who does not own the user's grants. The row `module-ends-cut-grants` deletes them:
the handler's delete of a grant whose user's `credentials_changed_at` or `factors_reset_at` is set and not below the grant's `updated_at` (the input `user_cut`, read in the transaction after the mark).
It ends only a grant the cut already ended, never a live one of another person.

**What races a cut.** A consent (a create or a widen of a grant), a link and a key's mint or activate stamped at or below the user's cut are refused in their own transaction, which reads the cut from the user row.
Of a consent and a cut that race, one aborts. A consent after a cut makes a new grant.

The hourly prune keeps the predicates of the cut as a backstop: it finds nothing unless a write path missed the refusal.

### The rows of a provider

In a provider's app (the module with an issuer) there are these as well. Each has `$request.handler` `identity`:

| Row | On | Action | The start asks for it |
|---|---|---|---|
| `module-signs` | `signing_key` | `create`, `rotate`, `retire` | yes, for each, on every start |
| `identity-writes-documents` | `client_metadata` | `create`, `update`, `patch` | yes, for each |
| `identity-erases-documents` | `client_metadata` | `erase`, with the input `consents` | no: with none, a deleted row is never erased |
| `module-ends-grants` | `oauth_grant` | `delete`, with `$request.kind` `unknown`, `$actor.present` false and `$request.anonymous` false | yes |
| `module-ends-cut-grants` | `oauth_grant` | `delete`, with the input `user_cut` 1 | no |
| `module-deletes-clients` | `oauth_client` | `delete` | yes |

One row may list the three actions of a resource.

**`module-signs`.** The scheduled rotation (a create of the next key, then the action `rotate`) and the retire of the active key that the Hook of a rotate queues run on it.
Each is one `z0.Do` as the handler (`AsHandler`), with an outbox row (no actor) for each write. The first key of the application's start is a create and a rotate of the same kind.

- The module's read of its private keys asks no row: it is a raw read of a `z0.Do` as the handler, and core opens `private_enc` for the plugin that declares `signing_key` alone.
- The rows need not read the key. A refused rotate answers `z0.ErrNotFound` with no row that reads it, and `z0.ErrForbidden` with one that reads it and refuses. Either is an error and is logged.

**`identity-writes-documents`.** The fetch (a returning document too), the refresh and the failure of the client metadata documents run on it, as the handler, one outbox row each.
The prune and a full cache erase the garbage by the handler's own `DELETE`, which no row judges. `identity-erases-documents` lets core's retention erase a deleted row that no live grant stands on. See "The cache is a resource".

**`module-ends-grants`.** `Identity.RevokeGrant` runs on it: the host's code ends a grant, no person acting, as the handler (`AsHandler`, which has no actor and the kind `unknown`), one `z0.Do` that deletes each live grant.

- **The `kind` condition keeps the row off the person's own end of a consent in the browser**, which carries the mark `identity` too but the kind `person`. `own-grants-end-by-identity` alone decides that delete, so an app can cut it.
- **The two other conditions say "the handler itself, no actor and no visitor".** `AsHandlerFor(identity, p)` with a `p` of no known kind, or the zero Principal, carries the mark and the kind `unknown` too, and does not end a grant by this row.
- **It also ends the consents of a client whose metadata document changed** (or whose `client_id` does not match).
  The engine deletes each grant as the handler, with an outbox row (op `delete`, no actor), a chunk of at most 200 at a time, each chunk its own transaction.
  That is after the transaction that stores the new document, raises the client's mark and revokes the client's tokens.
- **A deny row for the handler**, or one that hides a grant from it, stops the pass at that chunk and is logged with the client.
  The grants left stay refused by every reader (they are at or below the mark), and the hourly prune resumes the pass.
- **A person's consent over such a grant** ends it as the handler for the person (`own-grants-end-by-identity`), so a row that refuses that delete refuses the consent until the pass has ended the grant.
  At the kind `agent` `identity-writes-agent-grant` ends it, for a client that the row admits. For a document client no shipped row does: an app that lets people consent to one adds the `delete` to its row.

A module that is no provider needs no such row. The module's other writes that move onto the engine, one kind at a time, add their rows here as they appear.

**`module-ends-cut-grants`.** The input `user_cut` of the table counts the grant's user whose `credentials_changed_at` or `factors_reset_at` is set and at or above the grant's `updated_at`.
The module ends a grant a cut has already ended, acting for an administrator who owns none of them (a factor reset). A live grant of another person stays refused.
**Never widen `module-ends-grants` for it**: that row is the module's own end with no actor.

**Write the handler's rows per resource and per action, never on `$request.handler` alone**: the writes a Hook asks for inside the handler's `Do` are judged as the handler too ([policy-reference.md](policy-reference.md), "A module's rows").

**`RevokeGrant` answers an error, never "not found, nothing done", when the rows refuse.** A row that denies the module's delete, or one that hides the grant from the module, ends nothing and leaves the grant and every token live.
It is logged, and the error (it matches `z0.ErrForbidden` or `z0.ErrNotFound`) says they are still live. A person's rows play no part in it.
Known: a deny row for the module on `delete` answers `z0.ErrNotFound`, not `z0.ErrForbidden`, when no other row of the module can read the grant, because the engine hides a record whose delete is refused.

### A registration and a delete of a client

**The clients are the engine's writes too.** A client registered at `POST /register` is created by ONE `z0.Do` as the visitor (no actor). The rows of `oauth_client` judge it as they judge any create, and the Hook of the resource completes it.
The outbox row (op `create`, no actor) is left in the same transaction. A refusal of the rows answers 403 `access_denied` before anything is deleted.

The limits of registered clients are counted after the create, in that transaction. A registration over a limit is undone, and the module deletes, as itself, the oldest registered client nobody holds a consent for, then tries again.
The limit of one address deletes only the requester's own.

**`module-deletes-clients`** is what that eviction and the hourly prune run on, each as the handler (`AsHandler`).
It is a soft delete as any delete of the engine (`deleted_at` set, a new `version`; the row stays as the record of who the client was), with an outbox row (op `delete`) for each, and the tokens the client still had revoked by the database.
With a deny row for the handler, or one that hides the client from it:

- the eviction fails loudly: the registration that wanted room is undone and answered 503, and the refusal is logged;
- the hourly prune logs the error and deletes nothing it was refused.

**A client's delete ends its secret and every live grant of it.** The edges `oauth_client` of `oauth_client_secret` and of `oauth_grant` are cascades (core's `Cascade()`).
The delete of the client deletes each live record that names it, as an inner write in the transaction of the delete.

- Each is judged by the rows of its own resource for the actor of the delete (the person, or the module) and leaves its outbox row. A grant has its tokens revoked by the database.
- A row that refuses one of them fails the delete of the client with a 409 `referenced`: the client, the secret, every grant and every token stay as they were.
- A restore of the client brings nothing back.

**A person who deletes a client therefore needs a row of `oauth_client_secret` and of `oauth_grant` that lets them end every record of it, other persons' included.** A row of yours for a named administrator does that.
With only `own-grants-end` a person's delete of a client that another person has a consent for is refused.
A row cannot say "asked by the delete of a client" (`z0.Request.Outer` is no atom), and the client is already deleted when they end, so no row can ask whose client it was.

**How many.** The grants of a client are the set of its cascade, with no cap on their number: a client with thousands of grants goes with its one delete. Every other ending of grants of the module is the same set delete (`tx.DeleteWhere`):
a person's grants for a client (`Identity.RevokeGrant`), every grant of a client whose metadata document changed, and every grant of a user at a cut.

A hard `DELETE` of the row in SQL revokes the tokens of the client and leaves its grants live. The consent page refuses a client that is gone, so none is used.

### The end of a consent

What a person does with their own consents is the engine's too, and the module asks nobody before it: the rows are the one judge. `DELETE /oauth_grants/{id}` is core's delete.
`POST /account/revoke` is one `z0.Do` as the person, a `delete` of `oauth_grant` for each live grant they name, judged by the rows of `oauth_grant` in force, run by the Hook and written to the outbox in the transaction that revokes the tokens.

| The rows | The answer |
|---|---|
| allow a `delete` of `oauth_grant` to the person for their own grants (`own-grants-end` of the module's first table) | the grant ends |
| have no row that allows it | nothing is ended |
| refuse it by a row that does not read the record (a deny on `$request.action` `delete`, say) | 403: nothing is ended, every token stays live, and it is logged |
| refuse it by **a row that reads the record** (a deny on `client_id`, say) | 404, the same as for an unknown id or another person's grant: a caller who may not read a record is not told it exists. Nothing is ended, and it is logged |

A handler of `oauth_grant` hears one outbox row for each grant ended: `delete`, by the person, or by the module, with no actor, for `RevokeGrant`. It is at the version the delete made, which is the stored row with the revoke the database made.

### The rows of a consent

The consent itself (the consent page and a trusted client) is ONE `z0.Do` of the handler `identity` for the person (`AsHandlerFor`) that creates the grant, or makes the action `widen` (the scopes and `consent_kind`) of the live grant of the client and the resource.
The create and the widen are the handler's alone (`Only`), so the row that admits them for the person is the consent question. The start does not probe it: with none the provider gives no consent.

- **The rows** allow the handler's `create` and `widen` of `oauth_grant` for the person's own grants and for the kind the consent is given at (the session's kind lowered to the client's ceiling).
  That is `identity-writes-grant` for a person, a row of yours for an agent, or one row with no `$request.kind` condition for every kind. The widen does not need a row that reads the grant.
- **A missing or a deny row** for either one fails the consent loudly: the 403 page, a log line naming `oauth_grant` and the op, no grant written or widened, no code, no outbox row. A consent is never skipped silently.
- **No other write makes or changes a grant.** `POST /oauth_grants` and `POST /oauth_grants/{id}/widen` by anyone but the handler are 403 (`Only`), whatever the rows say.
  Every member of a grant is `Immutable`, so a `PATCH` or `PUT` that changes one is 400 `immutable`. A restore is refused by the Hook.
- A handler of `oauth_grant` hears one outbox row for each consent: op `create`, or op `patch` with the action `widen`, the person the actor.

#### What a row may know of the login

A consent row reads no claim of the session. The consent is a write of the handler for the person, and `AsHandlerFor` drops `token_kind`, `auth_time` and `amr` (only a verifier sets them).
So [the direct row](policy-reference.md#the-direct-row) fails on it and a consent row does not ask for it. The freshness of a login is the session table's ("Who may get a login").

What the consent was given with is written into the record by the module, from the verified browser session, on the create and on every widen. Both members are `Immutable` and the handler's alone, so a row reads them:

| Member | What it holds |
|---|---|
| `$new.consent_amr` | the methods of the login, sorted, separated by spaces: `pwd`, `mfa otp pwd` |
| `$new.consent_auth_time` | when the person signed in |

`consent_amr` is a string because a row's `has` reads a set slot only, never a record field: a row reads it with `eq` and `in` on the sorted string.
Two deny rows, for a consent given with a password alone and for a login older than ten minutes:

```json
{"key": "consent-needs-a-second-factor", "when": {"all": [
  {"field": "$request.action", "in": ["create", "widen"]}, {"field": "$new.consent_amr", "eq": "pwd"}]},
 "then": {"effect": "deny"}}
{"key": "consent-needs-a-recent-login", "when": {"all": [
  {"field": "$request.action", "in": ["create", "widen"]}, {"field": "$new.consent_auth_time", "lt": {"now": "-10m"}}]},
 "then": {"effect": "deny"}}
```

**Such a row names `create` and `widen`.** A deny row on `$new.consent_*` that names no action sees NULL on the delete too, and denies the module's own revocation, so the app does not start.

**Held by tests** in `contrib/identity`:

- a refused end of a grant: `TestADenyRowRefusesTheRevokeOfAGrantAndItIsLogged`, `TestADenyRowThatReadsTheGrantAnswers404AndIsLogged` and `TestAccountRevokeLeavesTheOutboxRowOfTheDeleteAndEndsTheTokensTogether`;
- the module's row: `contrib/identity/revoke_module_z0_test.go`; the consent: `consent_engine_test.go` and `consent_api_z0_test.go`; the keys a reset ends and the stamp: `credentials_z0_test.go`.

## Settings a person confirms

None of the module's settings is marked for approval in Go: which keys need a second person is a row of the app's decision table ([settings.md](settings.md), "A change that needs approval").

**The row** is a deny row on `setting` that refuses a write of these keys that cites no approved request, so a client asks for approval and a person votes.
The row `needs-approval` of [settings.md](settings.md#a-change-that-needs-approval), with its input `votes`, is one, for a new version of the table of `setting`. Put the keys in the `in` of its `base` atom.

**The keys an app would protect** open the door wider or weaken a limit when changed:

| Keys | The change to hold |
|---|---|
| `identity.signup.open` | opening it |
| `identity.login.allow_unverified` | turning it on |
| `identity.otp.ttl`, `identity.mfa.login_ttl`, `identity.mfa.confirm_ttl` | longer |
| `identity.otp.attempts`, `identity.otp.send_rate`, `identity.mfa.login_max_failures` | more |
| `identity.otp.digits` | fewer |
| `identity.password.min_length` | lower |
| `identity.api_key.max_ttl` | longer, or 0 |
| `identity.mfa.max_failures`, `identity.throttle.attempts`, `identity.throttle.window`, `identity.revoke.rate`, `identity.token.ip_rate`, `identity.provider.authorize_rate` | any |
| `identity.provider.code_ttl`, `identity.provider.request_ttl`, `identity.provider.id_token_ttl`, `identity.browser.idle_ttl`, `identity.browser.absolute_ttl` | any |
| `identity.signing_key.jwks_max_age`, `identity.signing_key.retired_window` | any |
| the registration switches and limits, `identity.registration.*` and `identity.client_metadata.*` | any |

## Scopes in a row

The scopes of a token become `Principal.Scopes`. A token the module issues is always held to them, so z0 lets it through an operation only when it holds that operation's own name ("Scopes" in [policy.md](policy.md#scopes); one name for each operation, such as `notes:read`).
`Verify` sets `CheckScopes` for a key, a client's token (a client-credentials one included) and a delegation token. A person's own login carries no names, and the table alone judges it.

**The list** is that of the whole application, taken when the module opens: one name for each operation of each resource, the modules' among them, and one for each route behind the token.

- **A name outside it**, like `notes:write`, grants nothing. A token that holds only such a name is refused every operation.
  So is a client token that holds only `openid`, `email`, `profile` or `offline_access`; `/userinfo`, which is no resource operation, still answers it.
- **`identity.WithScopes(names...)`** puts a list of yours in its place, to keep some names out of every key and client.
  With no name it leaves nothing to give: no key, and a client may hold only `openid`, `email` and `offline_access`.
- **A user's own keys** go by `api_keys:read`, `api_keys:create` and the others: read, list, rename, end and make one. There is no scope `identity:keys`.

**A key copies only the scopes its maker holds exactly.** A login has every scope of the module, a key a subset of its maker's. A maker that holds `notes:read` does not hold `notes:list`, so it cannot make a key with it.

**When a new release brings a resource or an action**, who is signed in may use it at once and no program gains it: "[A new release](#a-new-release-and-who-is-signed-in)", below.
A token that was issued before one scope became two (`notes:update` and `notes:read` for what is now `notes:patch` and `notes:list` too) keeps its names: a PUT and a get pass, and a PATCH and a list are refused, naming the scope they need.

**A client that asks no scope holds every declared one.** A dynamically registered client (`POST /register`) or a Client ID Metadata Document with no `scope` member may hold every name the module has,
those of its own resources included: `api_keys:create`, `users:delete`, `signing_keys:*`, `passkeys:*` and the rest.

- **To narrow it**, use `WithScopes`, or a deny row on one of three: the create of `oauth_client` (the registration, judged with the scopes it writes), the create of `client_metadata` (the cache write of a document),
  or the create and widen of `oauth_grant` (the consent, asked with its scopes).
- Its tokens still carry only what a person consented to, the consent page names each scope, and a registered client's ceiling is `agent` or `service`, never `person`.
- The reason: a document is published once for every server and cannot name this one's scopes, and an MCP client learns them from the 401 or the metadata of the resource.
  A default of the OpenID scopes alone would refuse every such client the scopes of the API. RFC 6749 3.3 lets the server pick one, and RFC 7591 2 lets it register one.

**The verifier of an outside identity provider** (`contrib/identity/oidc`) checks by default too: every token of the issuer is held to its scopes but one issued to the app's own login client, `oidc.WithLoginClient(id)`.
That client is read from the token's signed `azp` or `client_id` (or the claim the IdP names its client with, declared there), and the rows alone judge its tokens, as the person's login ([oidc README](../contrib/identity/oidc/README.md), "Scopes").
`Linked` keeps that `CheckScopes`.
So that a client learns what to ask for before its first token, give `z0.WithResourceScopes` the names a client needs here (at most 32), taken from `z0.Scopes(schemas)`; never `openid` or `offline_access`.

A row asks for a scope by reading `$request.scopes` (`has` of one scope), and a token short of it is refused with the plain 403; a Hook that returns `z0.InsufficientScope(need)` gets the 403 that names the scope ([auth.md](auth.md), "Scopes: a hook asks, the client steps up"):

```json
{"key": "notes-read", "when": {"all": [{"field": "$request.scopes", "has": "notes:read"}, {"field": "created_by", "eq": {"ref": "$actor.id"}}]}, "then": {"effect": "allow"}}
```

The actor is the user's id. A key's `Principal` has no `auth_time` and `Claims["token_kind"]` is `"key"`: a row that wants a recent login refuses both.

### A new release and who is signed in

Lan signs in this morning, in an application whose people sell orders. At noon a release adds the action `refund`, and the rules let Lan refund.

- **Lan refunds at once**, with the token of this morning, and so does her browser. The rules alone judge a person's own login, whatever release answers; where they refuse her, she gets the plain 403 of the rules.
- **The AI that Lan connected last week does not.** It holds the scopes she consented to, before the release and after every refresh. It asks her again for `orders:refund`, and she says yes or no.
- **Her keys and the machine clients do not** either: each holds the list it was given.
- **A key for `refund`** she makes after the next refresh of her login, so within the life of an access token (an hour). Until then it is a 422: a key takes its scopes from the list stored with the login that makes it, the one of this morning.

**A login is never less than whole.** A refresh of a login with a `scope` that is not the list its refresh token has, in any order, is 400 `invalid_scope`, and the refresh token still works. Leave `scope` out.
A program that is to do less than its person has a key of its own, or is a client the person consents to: a client's refresh may ask for fewer scopes (RFC 6749 6).

**A plugin's own route** (one that overrides no action, `routes:<ID>`) has no rules behind it, so it is for keys and connected applications, and a person's login is refused there with 403 `insufficient_scope`.
What people do is an action of a resource, which the route serves ([plugins.md](plugins.md#routes)). A login holds no name for a row on `$request.scopes` to find, nor for a Hook that asks for a scope ([auth.md](auth.md#scopes-a-hook-asks-the-client-steps-up)): both are for clients and keys, as such a route is.

A login that a release up to v0.8.0 issued is held to the list of that release until its next refresh, within an hour of the upgrade. Nobody is signed out.

### The references of a write

A judged `Ref` whose target is hidden, deleted or absent answers the same 400 `unknown_reference` at the field.

| The `Ref` | What is asked |
|---|---|
| the client's body names it and the write changes it | the token for `<target plural>:read`, and the rows of the target's `get` |
| the body names it unchanged, or a Hook or a PUT's `Default` sets it | the rows alone (a PUT's body is the client's members, taken before the Defaults go in) |
| an update or a patch keeps it, left out of the body and unchanged | nothing: its target stays live while the record names it |
| any, at a create and a restore | the rows |

So nobody needs `users:read` to make a key: the key's `actor_id` is the Hook's, judged by the rows of `user`. The activate of a pending key reads nothing of its user.

A session is never a `Ref` target: the module ends one by its own SQL once its last token ends, whoever names it, so the start refuses (New,
Run) an app whose schema declares an edge to `session`, naming the field.

## Security notes

### Prove and issue in one transaction

A write that a credential or a session licenses reads that credential or session in its own transaction, so a change, a reset or a logout that commits in between always wins (z0-laws `CredTx`).

- **A password login.** The check (the hash, outside any transaction) keeps the stored hash it compared. The issue's transaction reads it again first, before the second step and the enrolment: the user's live password row holds that hash, or a rehash replaced it.
  Otherwise the answer is the same 401 `invalid_credentials` (the login page's 401 at the provider), and nothing is made: no token, no browser session, no pending step.
  So a login that checked the old password while a change, a reset or the proof of the address committed issues nothing after it.
- **A rehash.** It replaces the hash compare-and-swap and keeps `rehashed_from`, the SHA-256 in hex of the hash it replaced, never that hash (its weaker parameters would stay in the table). A login of the same password that checked the replaced hash still issues.
  Every set of the password clears it, and the proof of an address deletes the row.
  Only a second rehash within one login's flight (the parameters changed twice) refuses that login; the next one succeeds.
- **A code of a mail.** A verify and a reset issue their login in the transaction that spends the code, after the proof's writes.
  A cut that commits first deletes the code: the transaction runs again and finds it used, 401 `invalid_code`. One that commits after ends the session.
  A refusal of the rows of `session` keeps the proof and issues nothing (403). Any other failure of the issue rolls the whole transaction back, the code included.
- **A consent.** It reads the browser session in its transaction first. A session that ended since the page read it (a logout, a cut, a timeout) writes no grant: the 403 page.
  The user, `consent_amr` and `consent_auth_time` the record holds are that row's, and the kind and the scopes are judged by the client read in the same transaction.
  The principal the rows judge is fixed before it, so a ceiling moved in between refuses the consent rather than store another kind than the one judged.
- **A step-up.** It reads the session the same way: one that ended makes no pending step and sends the person to the login page (`login_required` for `prompt=none`).

### The pre-hijack

Whoever signs up with someone else's address and a password of their own must not keep that account when the owner proves the address.
So the proof of an address that was not verified deletes what was set before it, whatever the user holds: the password, the second factors (on or pending) and the recovery codes. It revokes every token and key.
Only the code the sign-up answered keeps the password. The owner then sets a password and logs in with no second step.

- A verify, a reset and an invitation accepted all do it, and only for an address not verified yet: a verified user's factor survives each of them.
- A second factor is enrolled only on a verified address (403 `verified_email_required` at `enrol_authenticator` and at a login that would have to enrol one). So this clear only ever ends what someone who never proved the address set.
- **This is why a login needs a verified address. `AllowUnverifiedLogin` removes the protection**: turn it on only when no one can sign up with an address they do not own.

### Who has an account is not told

Sign-up, `/otp` and `/users/{id}/request_email_change` answer the same 202 in the same time for an address that exists and one that does not. A login refusal is one 401 for four causes. The owner of a taken address is told by mail.

The sign-up of a taken address does the same work as a new one by construction. It calls `tx.CreateIfAbsentOn` ([outbox.md](outbox.md)), which inserts the user or finds the live one that holds the address in one statement.
It runs the same `Match` of each handler on the record to make, whatever they read, and issues the statement of the rows with none for a taken one.
TestSignupPadHasTheShapeOfTheRealRow compares the keys and the kinds of the values of a new and a taken address.

- **What stays different** is the `INSERT` of the user, the code and the outbox rows themselves. An `INSERT` costs a little more than a read: tens of microseconds, below network jitter. The `Match` is cheap by contract ([outbox.md](outbox.md)).
- The equality is checked by statements (TestSignupMatchPanicSameAnswer, TestSignupMatchReadsSameStatements), not by clock.
- **A module served outside an app's context** (`Public()` called by hand, not through `z0.Run`) makes both calls fail the same way.
  The sign-up answers 503 for a new and a taken address alike, a wiring fault that shows at the first sign-up.

### Behind a proxy

**The link from the proxy to z0 carries tokens, codes and passwords in clear, and protecting it is the deploy's** (RFC 6750 5.2, OAuth 2.1 7.14, RFC 9700 4.13). z0 serves plain HTTP: TLS ends before it, and the issuer is an `https` address, checked at start.
The proxy and z0 run on the same host or talk over loopback, over a private network only the deploy reaches, or over TLS to z0 (a TLS listener in front of the app's handler). z0 cannot see which, and checks nothing of it.

**The proxy must replace, not pass on, the headers it adds** (`X-Forwarded-For` and the like). Set `Config.TrustedProxies` for the address of the throttle.
No other header is read, and no address in an answer of the provider is built from the `Host` or a forwarded header.

### Passwords

Passwords are argon2id at the OWASP floor, with no composition rule. A new one (sign-up, change, reset) must have:

- at least 8 characters, not bytes (ASVS V6.2.1), and at most 1024 bytes;
- no match with the 3000 most common ones, compared without case (V6.2.4; the list is `passwords.txt`, from SecLists, MIT);
- no match with a word of its context, compared after case folding (V6.1.2, V6.2.11).
  The words are the local part of the user's address (before the last `@`) and the host of the module's address (the host of `Config.Issuer`, or of `Config.Resource` without the provider), and nothing else.
  Digits do not count: `bob12345` is `bob`. The list is fixed, not a setting. A password that holds one of them among other characters is accepted.

A stored password is not judged again at login. A breached-password set is not checked. Internationalized addresses are refused.

### Lifetimes

The defaults are settings, and each can be changed live within its bounds (ASVS V7.1.1):

| What | Unused | After the login |
|---|---|---|
| a browser session (`identity.browser.idle_ttl`, `absolute_ttl`) | 2 hours | 8 hours |
| an access token | | 1 hour after its issue; 5 minutes for a public client |
| a refresh token family | 30 days; 7 for a public client | 90 days; 30 for a public client |

**No default is claimed to meet an assurance level of NIST SP 800-63B.** Against its reauthentication times: the browser's 2 hours unused is longer than AAL2's 1 hour, its 8 hours are inside AAL2's 24, and a refresh family of 90 days is longer than AAL1's 30.
These lifetimes are chosen for applications and agents that work for days. The controls that offset them:

- a credential change needs a login of the last 10 minutes or the current password;
- a client asks a fresh login with `max_age` or `prompt=login`, and a second factor with `acr_values`;
- a refresh token rotates at each use, and a reuse ends its family;
- a person ends any session or consent at once ("How many sessions", "Connected applications and sessions").

**An application that wants AAL2** sets `identity.browser.idle_ttl` to 1 hour and `identity.token.absolute_ttl` to 24 hours at most, and requires a second factor in the rows of `session`.

### Other notes

- **Key freshness.** A key is made only from a login of the last 10 minutes whatever the rows say (the module's code; a row `login-required` may only tighten it).
  A refresh never makes a session fresh, so a stolen refresh token cannot mint a key that outlives it.
  `POST /users/{id}/change_password` and `/request_email_change` without the current password need such a login too (ASVS 6.2.3).
- **How many sessions** (ASVS V7.1.2). An account may hold any number of sessions at once (logins of the API and browser sessions): there is no count limit, and a new login ends none of the others.
  A person sees them at `GET /sessions` (and on the account page) and ends them: one at `DELETE /sessions/{id}`, every other one at once with `POST /users/{id}/end_other_sessions`. Each ends at its own idle and absolute limits.
- **Codes** are 8 digits (`identity.otp.digits`), 3 judged guesses per challenge (`identity.otp.attempts`), bound to the challenge, the address and the purpose; the table keeps digests only.
- **A client's secret** is 256 random bits the module makes (never the registrant) and shows once, kept as a sha256 digest and compared in constant time (an unknown client costs the same comparison).
  - The secret is verified FIRST and a correct one is always accepted. Only a FAILURE is counted, by the address and by the pair (client, address) with the limits of the login (`identity.throttle.*`), and never by the client alone.
    So a stranger cannot lock a client out.
  - A failed attempt writes only its two throttle rows. A counted-out address gets 429 with `Retry-After` instead of 401, and a correct secret from it still passes: the throttle bounds the noise of failures, the 256 bits bound a guess.
- **`redirect_uri` at `/token`** (OAuth 2.1 10.2). `/token` requires it to equal the code's, as RFC 6749 4.1.3 says: a different one is `invalid_grant` and a missing one is `invalid_request`.
  So a client written for OAuth 2.1 alone, which omits it, is refused. This stays strict: every code is of a request that named its address, and a client sends it back at no cost. PKCE binds the code to the client as well.
- **Media types** (ASVS V4.1.1). Every answer with a body names its type, and `TestEveryAnswerNamesItsMediaType_Spec_ASVS_4_1_1` checks each kind, the app's 404 and 405 included:

  | Answer | Type |
  |---|---|
  | a page | `text/html; charset=utf-8` |
  | an answer of the protocols | `application/json` (RFC 8259 registers no `charset` parameter; JSON is UTF-8) |
  | an error of the API | `application/problem+json` |
  | the JWKS | `application/jwk-set+json` |
  | an answer of net/http itself, such as the cross-origin 403 | `text/plain; charset=utf-8` |

## Security events

Each is one `slog` record with the attribute `event`, to the application's default logger; none holds a password, a code or a token. The request records have `outcome` (`ok` at level INFO, any other at WARN) and `address`.

| `event` | When | Also |
|---|---|---|
| `login` | a login by a password or a passkey was judged or throttled (`ok`, `refused`, `throttled`), or issued nothing after a good first factor: the rows want a second factor the user has not enrolled (`enrol_required`), or they, or an address not verified, refuse it (`denied`) | `user` (empty when the address has none), `amr` (`pwd` for a password, `hwk` for a passkey, `email` for the login a code of a mail answers) |
| `invitation` | an invitation's accept (`ok`, `refused`: the client admits no accept, the proof of a sign-in, the token) | `user` (on `ok`) |
| `passkey` | the registration of a passkey (`ok`, `refused`) | `user`, `passkey` (the id of the new passkey, on `ok`) |
| `passkey_removed` | a person removed a passkey on the page of the account (`ok`). A `DELETE /passkeys/{id}` is core's write and writes no such record; both leave the event of the outbox | `user`, `passkey` (its id) |
| `second_factor` | a second-factor code, at the second step or the remove (`ok`, `refused`, `throttled`, `locked`) | `user`, `factor` (`totp`, `recovery`) |
| `otp` | a code of a mail was judged (`ok`, `refused`) | `user` (empty when refused), `purpose` |
| `token` | `/token` issued (`ok`) or refused (any 4xx: client authentication, grant, PKCE, throttle) | `path`, `status`, `client_id` as sent, cut at 100 |
| `revoke`, `introspect` | `/revoke` or `/introspect` refused (client authentication, the request, the throttle) | the same |
| `reauth` | the current password given for a change was judged (`ok`, `refused`) | `user`, `kind` (what was asked) |
| `enrol` | the first code of a new authenticator was judged, at `/login/mfa/enrol/confirm`, the page's `POST /mfa/enrol` and `POST /users/{id}/confirm_authenticator` (`ok`, `refused`, `denied`) | `user` |
| `link` | `POST /users/{id}/begin_link` drew a nonce (`started`), `POST /users/{id}/link` made a link (`ok`) or refused it (`refused`: the proof, the nonce, the rows) | `user`, `link` (the id of the new link, on `ok`) |
| `throttle` | another throttled route refused (`refused`) | `kind` |
| `refresh_reuse`, `code_reuse` | a spent refresh token or code was presented again and its family ended | `family`, `client_id` |
| `mfa_locked` | a factor reached its cap | `user` |

Refused authorization of a record (a 403 of core) is not logged by the module.

**Where the records go** (ASVS V16.1.1). The table above is the module's inventory: the events, their levels and attributes, in the format of the application's `slog` handler (text or JSON, chosen with `slog.SetDefault`).

**The deploy keeps them**: it runs the process and owns its output. It sends the records to its collector, limits the readers to the people who run the service (never the app's users), and sets the retention.

- The records hold no password, code, token or secret (`TestNoSecretInLogsOrOutput`). The user is named by id, so the log needs the care of personal data but not of credentials.
- The audit rows in the database (`contrib/audit`) are another record, kept and erased as "Retention of identity data" says.

## Cryptographic inventory

| Use | Algorithm | Key, where | Rotation |
|---|---|---|---|
| Passwords | argon2id (`m=19456 t=2 p=1`), 16 byte salt | none | the hash is rewritten at a login after the parameters change; the row keeps the SHA-256 of the hash it replaced (`rehashed_from`) until the next set of the password |
| Tokens, client secrets | 256 random bits (`crypto/rand`), SHA-256 digest stored | none | per token life; `client secret` |
| Codes of a mail, recovery codes | random, SHA-256 digest stored | none | single use |
| TOTP | HMAC-SHA-1 (RFC 6238), 160 bit secret | the secret, sealed by core in `mfa.secret` (the app's key encryption key) | enrol again |
| Token, ID token and logout token signatures | RS256 (RSA 3072) and, if listed, ES256 (P-256) | private key sealed in `signing_keys`; public in the JWKS | the scheduled rotation (`identity.signing_key.rotate_every`), or `POST /signing_keys` and the action `rotate` |
| Sealing of the two secrets above | AES-256-GCM, random nonce per row, row identity as additional data | the key encryption key: 32 bytes outside the database, in the app's process only | "Changing the key encryption key" |
| PKCE | SHA-256 | none | per request |
| `at_hash` of an ID token | SHA-256, the left half (OIDC Core 3.1.3.6) | none | per token |
| Throttle keys (`attempt`); the requester of a registration and of a fetched document (`registration`, `client_metadata`); the `ETag` of the JWKS | SHA-256 digest, no secret: a key of an address is pseudonymous, not anonymous (an IPv4 address or an IPv6 /64 is found by trying every candidate) | none | none |
| Verification of other issuers' tokens (`contrib/identity/oidc`) | the algorithms its [README](../contrib/identity/oidc/README.md) lists; RSA of 2048 bits or more (an `n` or `e` with a leading zero octet is read as the number; z0's own keys are written without one) | their JWKS | theirs |

The key encryption key must not be shared with another application; a private signing key leaves no process of the module.

### The life of the keys

ASVS V11.1.1, the phases of NIST SP 800-57 Part 1. The table above is the inventory. The keys that have a life are the signing keys and the key encryption key: a digest and a PKCE value have no key, and a TOTP secret lives as long as its factor.

- **Generation.** A signing key is drawn by the module (Go's `crypto/rand`): the start makes one for each listed algorithm that has no active key, and `POST /signing_keys` or the schedule makes a next one ("The provider keys, the JWKS and the first user").
  Its private half is sealed at once under the key encryption key and opened only in the module's process. The key encryption key is drawn by the deploy, 32 random bytes, kept outside the database.
- **Pre-activation.** A new key is `next`: published in the JWKS and signing nothing until it has been published for `identity.signing_key.jwks_max_age` and the horizon, so every client can have fetched it.
- **Active, and the rotation.** One key of each algorithm is active and signs. The hourly prune rotates it when it is older than `identity.signing_key.rotate_every`: it publishes a next key, then makes it active once the wait above has passed.
  The setting is 0 (off) by default: the application picks its cryptoperiod there, or a person rotates through the API (`POST /signing_keys`, then the action `rotate`).
- **Retired.** The key a rotation replaces signs nothing. It stays in the JWKS for `identity.signing_key.retired_window` from the rotate, on the database's clock, so its tokens and hints still verify; then it leaves the JWKS.
  The window is 24 hours by default, at least the life of the longest token it signed. Its row is never deleted (the trigger of `signing_keys`).
- **The key encryption key.** Changed as "Changing the key encryption key" says: `<app> rewrap` seals again what the old key sealed, and the old key leaves only after a run that fails on nothing it could open.
- **Compromise.** A signing key that leaked is rotated out at once (a next key, its wait, `rotate`). A key encryption key that leaked with the database is changed, and the signing keys are rotated and the factors enrolled anew:
  sealing again does not hide what was already known.

## Retention of identity data

**By default the module keeps a person's login history for ever.** Ended tokens, session records and deleted users are soft-deleted (`deleted_at`), and a deleted row leaves its table only when the app sets `z0.data.erase_after@<resource>` ([schema](schema.md), "Erase").
The default of that key is 0, which is never, and the module ships no window: the app picks one.

Four things remove a row:

- the hourly prune of the module ("Operations", Prune), which deletes outright;
- the delete of a parent, whose cascade soft-deletes the rows that name it;
- core's pass, which erases a row once `erase_after@<resource>` has passed since its `deleted_at` (8 days at least), together with every record that names it;
- core's pass, which deletes a record older than `z0.data.keep_for@<resource>`, for a resource no other names.

An erase also masks the record's own audit rows (`contrib/audit`) to the names of their fields.

| Where | What it holds of a person | What removes it |
|---|---|---|
| `users` (`user`) | `email` (core's `z0.Email`, kept in lower case, so a flow compares it with an app's Email field; a login matches it, as `EmailKey` makes it), `signup_client_id` (the door the user came through), the instants of the account | its delete (soft), then `erase_after@user` |
| `sessions` (`session`), `token` | the login: `auth_time`, `amr`, the clients; a token's `redirect_uri` and `nonce` | the prune ends them, and the user's delete; then `erase_after@session`, `erase_after@token` (a used refresh row stays until its own `expires_at`) |
| `login_identities` (`login_identity`), `passkeys` (`passkey`), `api_keys` (`api_key`), `oauth_grants` (`oauth_grant`) | the other provider's `subject`; a passkey's name; a key's name; a consent's `consent_amr` and `consent_auth_time` | the user's delete, a cut, the prune; then `erase_after@<resource>` |
| `password`, `mfa`, `recovery`, `passkey_credential` | credentials, as digests or sealed | the user's delete, a cut; then `erase_after@<resource>` |
| `otp` with a user | `email`; the new `address` of a change | the prune at its end; the user's delete. No code is kept for the client of a sign-up: the door a user came through is the user's own `users.signup_client_id`, which the verify of the address reads (the mode of that client is asked again) |
| `otp` with no user (a stranger's `/otp`, the sign-up or the change to a taken address) | `email`, `address` | the prune at its end: no user names it, so nothing else reaches it |
| `invitations` (`invitation`) | `email` | `keep_for@invitation`, then `erase_after@invitation` |
| `mails` (`mail`, `contrib/mail`) | `to`, and `purpose`: which security event the address was told of | `keep_for@mail`, then `erase_after@mail` |
| the audit rows of `user`, `invitation` and `mail` | `changes.email`, `changes.to` | the erase of their record |
| `attempt`, `auth_request`, `proof_used`, `passkey_challenge` | throttle keys (digests), a request's `state` and `nonce`, a proof's digest | the module, at their end (`attempt` after 2 hours) |
| `z0_owner` (core, an app that wires decision tables) | `owners`: the addresses `Z0_OWNER` declared, as `EmailKey` gives them (`owners_key` is their digest) | kept: the deploy's own data, which a later declaration does not remove |
| `registration`, `client_metadata` | the digest of the registrant's or the fetcher's address | the prune, once the client is deleted; the module's erase of a document past its use, and `erase_after@client_metadata` for an evicted one |

**The erase of a user does not reach `invitations`, `mails` and their audit rows**: none of them names the user, so their own windows remove them.
Pick a `keep_for@invitation` longer than `identity.invitation.ttl`, so that a pending invitation is not deleted before its end. `keep_for` is refused on a Private table such as `otp`.

### Setting the windows

Each key is a setting, and `contrib/settings` writes it through the API: `POST /settings {"key": "z0.data.erase_after@token", "value": "<milliseconds>"}`.

**Write them from the leaves to `user`.** Core keeps the windows monotone along the edges: a record that names another has a window no longer than the one it names, and a window written out of that order is refused with 422. The order:

1. `token`
2. `otp`, `password`, `mfa`, `recovery`, `passkey_credential`, `login_identity` and `api_key`
3. `session`, `passkey` and `oauth_grant`
4. for a provider, `oauth_client_secret` and `oauth_client`
5. every resource of the app's own that names `user`
6. `user`

**The recipe: 30 days.** A deploy that keeps no login history past an incident inquiry sets 30 days (`2592000000` ms) on `token`, `session` and `user`.
Each resource that names `user` takes a window no longer first, so the recipe writes the same 30 days on every key of the order above, leaves first.

An ended token has no use after its end but the reuse check, which core serves until the row's own `expires_at` whatever the window.
So a month after the end leaves a month for an inquiry and removes the history after it.

```bash
for r in token otp password mfa recovery passkey_credential login_identity api_key session passkey oauth_grant oauth_client_secret oauth_client user; do
  curl -s -X POST $B/settings -H "Authorization: Bearer $ADMIN" -H 'Content-Type: application/json' \
    -d '{"key":"z0.data.erase_after@'$r'","value":"2592000000"}'   # 201 each; a 422 names the key written out of order
done
```

An app whose own resources name `user` adds them before `user`. Without the provider, leave out the three `oauth_*` keys: a resource the app does not have is a 422.

- **Each key is as strong as a delete or an erase of its resource**, so hold the keys with an approval row, as `examples/settings-approval` does.
- **The windows only say when; a row of each table says whether.** Core's pass acts as `z0_retention`, or as the plugin whose `Only` claims the delete (`mail` for `mail`), and the rows of each table judge it.
  A table with no row that admits it keeps its records, and the pass says so in one line.

## What the module does not do

- It writes through z0's write path (the rows of "The rows the module needs"), with one named exception, a single statement with its reason in the `wrote` analyzer: `touchKey` (the last-used time of a key).
  A command-line write leaves no outbox row because the command line has no handler (its record keeps `created_by`/`updated_by` `cli`, kind `person`).
- It knows the columns of its own `User`. An app that adds a **required** field to its embedded `User` (a column that is NOT NULL and has no default) makes every sign-up and every `CreateUser` fail, as a 503, until the field has a default.
  Give the column a `DEFAULT` in the migration, or make the field optional. `TestARequiredFieldOfTheAppBreaksSignupUntilItHasADefault` measures it.

## Operations

- **Pool.** `New` takes a `*pgxpool.Pool` on the primary: the throttle counts its own commits, which a replica would not show yet. `z0.WithPool` shares it with z0.
- **Role.** One role serves z0 and the module. It needs the usual rights on the tables of `public` (the module's are there, Private resources of core) and `USAGE` and `EXECUTE` on the schema `identity`, which holds the functions of the module's SQL file.
  (The grants are not run in any test; the rest is what the module's queries need.)
  - z0 warns at start when the role has no `statement_timeout`, `idle_in_transaction_session_timeout` and `lock_timeout`: set them (`ALTER ROLE ... IN DATABASE ... SET statement_timeout = '30s'`).
  - One role, and not one per module, is a choice (ASVS V13.3.2): the module writes through core's write path, in the same transaction as core's rows, so a role of its own could not hold the transaction alone.
  - Least privilege over the secrets holds without it: the role reads no secret in clear. The key encryption key is outside the database, and tokens, codes and client secrets are digests.
    A TOTP secret, a private signing key and every `Secret()` field are sealed per row and opened only in the process, by the code of the module that owns them (`TestSealAndOpenAreThePrivateOwnersAlone`).
- **Prune.** The app runs it itself, every hour on every instance, as the `Prune` of the module's plugin: no call, no cron. See "What the hourly prune does", below.
- **Migrations.** The module's tables are Private resources of core in the schema `public`: no route, scope or tool reaches them, and a parent's delete ends them by its cascade, in its statement. So `migrate diff` writes and `check` compares them with the app's.
  - Its functions and triggers are its one SQL file (`identity.SQL`, `z0.Plugin.SQL`), which `migrate diff` writes after the tables whenever its digest is not in the directory.
    The start compares it with the database (a function's body, a trigger present and enabled) and refuses to start on a difference, naming it.
  - A rule of the file refuses a write with an SQLSTATE of the class `Z0` of its own, which core answers 422 `database_refused`: `Z0I01`, `Z0I02` (a key's minter); `Z0S01` to `Z0S07` (a signing key's life).
- **A cancelled request.** The request's own cancelled context cannot send a `ROLLBACK`. The pool closes a connection whose transaction is still open when it is released, so PostgreSQL ends the transaction.
  No write of a cancelled request survives, no token row and no `idle in transaction` connection stays (`TestACancelledRequestLeavesNoOpenTransactionAndNoToken`).
- **Close.** `id.Close()` stops the module's goroutines and cancels the writes of mail still running (the plugin's handler runs with the app).

### What the hourly prune does

The hourly loop of the app that purges the Idempotency-Keys calls it with the context of the app, after the retention pass. An error is one line on stderr, and the next hour tries again. It never deletes a live token.

**It ends, as a z0 delete does** (`deleted_at` set, a new `version`; the row stays until core's retention erases it):

- the tokens that have expired, in one statement, found by the index on `expires_at`.
  An ended token stays a row, a used refresh token too so its reuse is still seen, until core's retention erases it after `z0.data.erase_after@token`. No other path removes a token row;
- the expired keys, and the keys and the links a change of their owner's credentials left (`module-ends-keys`, `module-ends-links`);
- the session records whose family has lapsed (`module-ends-sessions`);
- the registered clients nobody consented to after `identity.registration.unused_ttl` (`module-deletes-clients`).

The delete of a key and the delete of a client are the engine's set delete, as the handler, one transaction for each resource, with the outbox row of each: a Handler on `api_key` or `oauth_client` hears it, with no actor (see "The rows the module needs").

**It erases at once** (a `DELETE`, no row kept):

- the codes of a mail that have expired (`otp`, used or not, of a user or of none), in one statement at READ COMMITTED. No guess is judged against one past its end.
  The client of a sign-up is on its user's row, so no code is kept for it. A code gone lowers no mark: `sessions_valid_after` and `factors_reset_at` keep their own value, and a credential change stamps above `credentials_changed_at`;
- the passkey ceremonies' challenges past their end, a chunk at a time, each chunk at READ COMMITTED. A ceremony slower than its challenge's life may then be refused, as its end refuses it;
- the client metadata documents past their use that no grant and no live token stands on, and an evicted one never.

**It publishes and rotates the next signing key** when `identity.signing_key.rotate_every` is set.

The old throttle rows are not the prune's: a goroutine of the module deletes them, every minute.
