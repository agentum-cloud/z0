# identity: users, login, API keys and a forgotten password in a z0 app, with screens

A z0 app with users, through `contrib/identity` ([docs/identity.md](../../docs/identity.md)), who work with their notes at `/app`: z0 UI ([docs/ui.md](../../docs/ui.md)) behind
the module's sign-in. `main.go` is the whole app, about 120 lines; the rules of the accounts, the keys and the mail come with the modules:

- `User`: the module's user with one more column (`display_name`), by embedding `identity.User` next to `z0.Schema`.
- `Note`: a resource that is closed until the owner has said who may use it. "Each their own" below: you see and change your own notes only (`e2e_test.go` checks that a second user sees none).
  Each operation has its own scope (`notes:read`, `notes:list`, `notes:create`, `notes:update`, `notes:patch`, `notes:delete`), and the module takes the names of all of them when the app opens; z0 holds a key or a client's token to the scope of the operation, so no row asks for it.
- `ui.New([]z0.Interface{Note{}}, ui.WithSession(id.Session()), ui.WithLogout("/end_session"), ui.WithAccount("/account"))`: the screens, the sign-in in front of them, the sign-out and the person's own account. `Config.Issuer`
  turns the pages of the sign-in on and makes the app an authorization server; who may sign up is then a client's mode, so a sign-up names one, which the owner makes.
- `identity.New`, with no pool and no list of scopes: the app gives it both. Then `z0.Run` with the module's `Plugin()` and `z0.WithAuth(resource, id.Verify, id.Issuer())`. `/auth/signup`, `/auth/login`,
  `/auth/otp`, `/auth/otp/verify`, `/token` and `/revoke` are the module's routes, `POST /users/{id}/change_password` and `/users/{id}/request_email_change` its overrides of two actions of `user`; a key is core's `POST /api_keys`.
- The `mail` plugin (`contrib/mail`) with `mail.SMTP` and the module's texts, `id.MailText("notes")`. With no `SMTP_URL` it sends to a local Mailpit, so you read the codes in a web inbox with no account anywhere. A real server is `SMTP_URL=smtps://user:password@smtp.example.com` and `MAIL_FROM="Notes <noreply@example.com>"`, from your own configuration ([contrib/mail](../../contrib/mail/README.md)).

It is a module of its own (`replace` lines point at this checkout), so z0 itself imports no password library. There is no `.env`, and no secret in
any file but the throwaway database of `compose.yaml`.

## Run it

Needs Go, docker (for the database and Mailpit) and curl; python3 only for the helper `j` below. In a clone of z0:

```bash
cd examples/identity
docker compose -p z0-identity-example up -d --wait       # PostgreSQL 18 on 127.0.0.1:5480, database z0; Mailpit: SMTP 127.0.0.1:1025, inbox http://127.0.0.1:8025
for f in z0/migrations/*.sql; do                          # apply the migrations in the order of their names
  docker compose -p z0-identity-example exec -T db psql -U z0 -d z0 -v ON_ERROR_STOP=1 -q < "$f"
done
export APP_KEK=$(openssl rand -hex 32)                     # the key encryption key: keep it (an .env file out of git); a new one opens nothing sealed before
export Z0_OWNER=owner@example.com                          # who may invite people and disable an account, declared by the deploy
DATABASE_URL=postgres://z0:z0@127.0.0.1:5480/z0 go run .   # serves on http://localhost:8080; the mail goes to Mailpit
```

The app's key encryption key is `APP_KEK`, 64 hex digits (`z0.WithKeyEncryptionKey`): the codes the mail plugin keeps and the private signing keys are
Secret fields, sealed at rest under it, and the app does not serve without one.

Everything below is typed in a second terminal. The app asks for `Z0_RESOURCE` (default `http://localhost:8080`): the address clients use, which is the
audience of the tokens.

```bash
B=http://localhost:8080; J='Content-Type: application/json'
j() { python3 -c 'import sys,json; print(json.load(sys.stdin)[sys.argv[1]])' "$1"; }

# 0. a new app is closed: nobody signs up, and nobody may use a note. The owner comes in first: open http://127.0.0.1:8025, the mail to owner@example.com holds the 8-digit code
CH=$(curl -s $B/auth/otp -H "$J" -d '{"email":"owner@example.com","purpose":"reset"}' | j challenge)
OWNER=$(curl -s $B/auth/otp/verify -H "$J" -d '{"challenge":"'$CH'","email":"owner@example.com","purpose":"reset","code":"12345678","password":"the password of the owner"}' | j access_token)
#    within five minutes of that: the client that people sign up through, and that it is open to anybody
CLIENT=$(curl -s $B/oauth_clients -H "Authorization: Bearer $OWNER" -H "$J" \
  -d '{"name":"Notes","redirect_uris":["http://localhost:3000/callback"],"allowed_scopes":"openid","signup_mode":"open"}' | j client_id)
#    and who may use a note: open http://localhost:8080/app in Chrome or Firefox, sign in as owner@example.com, and at Notes press "Choose who may use them", pick
#    "Each their own", press "Next: read the rule", and "Put in force…"

# 1. sign up: the answer is the same whether the address is new or taken. The inbox has a mail to ann@example.com with her code
CH=$(curl -s $B/auth/signup -H "$J" -d '{"client_id":"'$CLIENT'","email":"ann@example.com","password":"correct horse battery"}' | j challenge)

# 2. prove the address with that code (this answers a login too); a login before this is a 401
curl -s $B/auth/otp/verify -H "$J" -d '{"challenge":"'$CH'","email":"ann@example.com","purpose":"verify","code":"12345678"}'

# 3. log in, and use the token
TOKEN=$(curl -s $B/auth/login -H "$J" -d '{"email":"ann@example.com","password":"correct horse battery"}' | j access_token)
curl -s -X POST $B/notes -H "Authorization: Bearer $TOKEN" -H "$J" -d '{"text":"buy milk"}'
curl -s $B/notes -H "Authorization: Bearer $TOKEN"
curl -si $B/notes | head -1                                # no token: 401

# 4. an API key for a script or an AI agent: read-only, for the API and for /mcp
KEY=$(curl -s -X POST $B/api_keys -H "Authorization: Bearer $TOKEN" -H "$J" \
  -d '{"name":"agent","kind":"agent","scopes":"notes:read notes:list","audience":"http://localhost:8080 http://localhost:8080/mcp"}' | j digest)
curl -s $B/notes -H "Authorization: Bearer $KEY"           # 200
curl -s -o /dev/null -w '%{http_code}\n' -X POST $B/notes -H "Authorization: Bearer $KEY" -H "$J" -d '{"text":"x"}'   # 403: no notes:create

# 5. the same key on /mcp; for Claude Code:
# (not run here: the line is the one of the oidc-keycloak example; the `/mcp` call itself is checked by the e2e)
claude mcp add --transport http --header "Authorization: Bearer $KEY" notes http://localhost:8080/mcp

# 6. forgot the password: a code to the address, then a new password; every token and key of the user dies
CH=$(curl -s $B/auth/otp -H "$J" -d '{"email":"ann@example.com","purpose":"reset"}' | j challenge)
curl -s $B/auth/otp/verify -H "$J" -d '{"challenge":"'$CH'","email":"ann@example.com","purpose":"reset","code":"<the code of the reset mail>","password":"a new password 123"}'
curl -s -o /dev/null -w '%{http_code}\n' $B/notes -H "Authorization: Bearer $KEY"      # 401
```

Now open http://localhost:8080/app in Chrome or Firefox (Safari keeps no `Secure` cookie from `http://localhost`) and sign in as ann@example.com with the last password: the
note made in step 3 is there, and she can change it and write another. "Your account", in the menu of her name, is where she changes the password and sets up a second factor.

**The owner invites the others.** The app was started with `Z0_OWNER=owner@example.com`, so the first start made that account, with no password, and step 0 gave it one ("Forgot your password?" on the sign-in page does the same).
An invitation is accepted through the client of step 0, so tell the app which that is: stop it, and start it again with `NOTES_CLIENT=<the client_id>` beside the rest. Signed in, the owner has "Users" and "Invitations" in the group "System" of the menu. A new invitation sends a mail with a link; whoever opens it
chooses a password and signs in. What ends or opens somebody's way in wants a sign-in of the last five minutes, so the page may ask for the password again. The rows that say so are the module's ([the first tables](../../docs/identity.md#the-first-tables)).

With `NOTES_CLIENT` the sign-in page has "Create an account" too, for as long as that client is open: steps 1 and 2, on a page.

A login is limited to 5 attempts per 15 minutes for one email from one address, a good login too: a sixth one is a 429 with `Retry-After`.

Stop it with Ctrl-C and `docker compose -p z0-identity-example down -v`.

## `e2e_test.go`: the whole path, checked

`go test -tags e2e -count=1 -v .` builds the app, starts it on a database of its own (`Z0_TEST_PG`, default `postgres://z0:z0@127.0.0.1:5464/postgres`,
needs a PostgreSQL where it may make and drop a database; the one of `compose.yaml` is `Z0_TEST_PG=postgres://z0:z0@127.0.0.1:5480/postgres`),
applies `z0/migrations` the way the commands above do, reads the mail from Mailpit's API (`Z0_TEST_SMTP`, default `127.0.0.1:1025`, and `Z0_TEST_MAILPIT`, default `http://127.0.0.1:8025`; `docker compose -p z0-identity-example up -d mailpit`) and has the owner open the app as step 0 does, and checks 79 steps: sign up, the code, the proof, login,
a protected resource, a key on the API and on `/mcp` (initialize, `tools/list`, `open`), a key that lacks a scope or the audience of `/mcp`, a key that holds `api_keys:create` and still cannot make a key, refresh rotation,
revoke, a forgotten password (a live session, its refresh token and the key die), a change of password with a stale session and with a fresh one, a change of address, a second user who sees none of the first one's notes. `TestMail` reads what the mails of a sign up and a reset say, and checks that no code is in the app's log. Both are skipped when no Mailpit answers, and `bin/check` (which sets `Z0_REQUIRE_MAIL`) fails instead. The first step that fails stops
the run with a non-zero exit. `bin/check` runs it too (about 3 s; it fails when no PostgreSQL answers) and fails when the module's SQL file in the migration
here is not the module's text of today.

## The migrations in `z0/migrations`

Made by `Z0_DEV_DATABASE_URL=postgres://... go run . migrate diff init`: every table, the app's and the module's (its Private tables `token`, `otp`,
`mfa`, `recovery`, `password`, `attempt`, `proof_used` come with `id.Plugin()`), and after them the module's SQL file (`identity.SQL`, z0.Plugin.SQL:
its functions and triggers, marked `-- Z0:sql identity <digest>`). A later change of the module's file is written again by the next `migrate diff`;
`migrate check` fails while it is missing, and the start of the app refuses a database whose functions or triggers are not the file's. `go run . migrate ...`
and `ddl` read the declarations only: they open no database, and `identity.New` does neither.

## Keeping 30 days of login history

As it is, the app keeps every ended token, session record and deleted user for ever: a deleted row leaves its table only after a window
`z0.data.erase_after@<resource>`, and the default is 0, never ([docs/identity.md](../../docs/identity.md), "Retention of identity data"). This
example wires no `contrib/settings`, so it writes no window. A deploy that keeps 30 days adds `contrib/settings` (as
[examples/settings-approval](../settings-approval) does, with an approval row: each key is as strong as an erase) and then does two things.

**The rows.** Core's hourly pass erases as the handler `z0_retention`, judged by the rows of each table. The erase of a user takes every record
that names it, each judged by its own table, so the row below goes into the tables of `user` and `session`: an owner puts a new version of each in force. A user who had a key, a link, a passkey, a client or a consent
also needs it in the tables of `api_key`, `login_identity`, `passkey`, `oauth_grant`, `oauth_client` and
`oauth_client_secret`, or that user stays. The module's
own tables of `token`, `otp`, `password`, `mfa`, `recovery` and `passkey_credential` already admit it (`with-parent`).

```json
{"key": "retention-erases", "when": {"all": [{"field": "$request.handler", "eq": "z0_retention"}, {"field": "$request.action", "eq": "erase"}]}, "then": {"effect": "allow"}}
```

**The windows.** 30 days (`2592000000` ms) on every resource that names `user`, leaves first and `user` last, since core refuses (422) a window
longer than the window of a resource that names it. The module declares the provider's `oauth_grant`, `oauth_client_secret` and `oauth_client`
too, and they name `user`, so they take a window as well: 14 writes. `$ADMIN` is the token of a person the rows of `setting` let write it.

```bash
for r in token otp password mfa recovery passkey_credential login_identity api_key session passkey oauth_grant oauth_client_secret oauth_client user; do
  curl -s -X POST $B/settings -H "Authorization: Bearer $ADMIN" -H "$J" \
    -d '{"key":"z0.data.erase_after@'$r'","value":"2592000000"}'   # 201 each; a 422 names the key written out of order
done
```

## Production

This is a demo. Before real users: `SMTP_URL` and `MAIL_FROM` of a real mail server; `Z0_RESOURCE` and `Z0_ALLOWED_HOSTS` set to your name; TLS in front (the tokens are bearer secrets);
`Config.TrustedProxies` behind a proxy, or every client shares one address; a timer that calls `id.Prune`; the client of step 0, which lets
anyone sign up and returns to `http://localhost:3000/callback`: change both; the roles of the database as in
[docs/identity.md](../../docs/identity.md), "Operations".

## The provider through the permission tables

`provider_policy_test.go` starts this example's resources, whose owner puts tables of its own in force in the place of the module's, and walks `/authorize`, `/login`, `/consent` and `/token` against it: who may register a client and who may consent are rows, never code. The row `admin-ends-grants` of `oauth_grant` (an administrator, by id, logged in directly) is what lets a person delete a client that others hold a consent for: a client's delete ends each of its grants as a delete of `oauth_grant`, and with no such row the delete is refused (`docs/identity.md`, "A client's delete ends its secret and every live grant of it"). It needs PostgreSQL (`Z0_TEST_PG`, default `127.0.0.1:5464`) and fails when none answers.
