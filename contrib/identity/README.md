# contrib/identity: users, passwords and a login throttle for a z0 application

A module of its own (`github.com/agentum-cloud/z0/contrib/identity`): z0 itself depends on no password library. It gives an
application the table of its users, `POST /signup` and `POST /login` with an email and a password, and a throttle that stops
guessing. Experimental until a tag. It renders no mail and issues no token: you give it a `Sender` and a `TokenIssuer`.

```go
id, err := identity.New(ctx, pool, identity.Config{
    Prefix:     "/auth",       // routes /auth/signup and /auth/login
    Tokens:     myIssuer,      // turns a user id into an access token; the token's subject must be that id
    SignupOpen: true,          // off (the default): POST /signup answers 404
})
z0.Run(append(schema.All, id.Resources()...), id.Options()...) // or declare your own User, below
```

`pool` is a `*pgxpool.Pool` on the **primary**: the throttle counts its own commits, which a replica would not show yet.

## Install the tables

The module keeps its tables in the schema `identity` (z0 compares the schema `public` only). `identity.Migrations()` is an
`fs.FS` with the SQL: copy the files into your migration directory under names that sort **after** the migration that creates
`users` (the shipped file is dated 2026-11-29: rename it when your `users` migration is newer), then run `migrate hash`:

```
identity.password (user_id uuid PRIMARY KEY REFERENCES public.users ON DELETE CASCADE, hash text, changed_at)
identity.attempt  (id uuid PRIMARY KEY, key text, at timestamptz)   -- index (key, at)
```

`New` checks that the tables exist and refuses to start when they do not.

## Users

The resource `users` (declared by the module, in `public`): `email` (as typed, `Filter`), `email_key` (the match key, unique),
`email_verified_at`, `disabled_at`, `external_id` (unique, optional). Its policy lets an actor `GET /users/{id}` of **their own**
record and refuses everything else: the API cannot list, create, change or delete users, in REST, batch or MCP. The module writes
the table through its own pool; `id.CreateUser(ctx, email, identity.Verified(true))` makes a user the way the API would have
(UUID v4, version 1, timestamps), so the API reads it like any other row. The password hash is **not** a column of any resource.

**Add fields** by embedding: `type User struct { z0.Schema; identity.User }` with your own `Fields`, `Policy` kept or replaced. A
struct that embeds only `identity.User` has no `z0.Schema` in it, and `z0 generate` skips it without a word: always hold both.

### The email key

A login matches `email_key`, the address in ASCII lower case. An address is refused unless it is printable ASCII: one `@`, a
dot-atom local part of at most 64 characters, a domain of letters, digits and hyphens with at least two labels, at most 254 bytes.
So bidirectional controls, zero-width and default-ignorable characters, fullwidth forms and lookalike letters cannot make two
spellings of one person, or one spelling of two. **Known limit: internationalized addresses (non-ASCII local part or domain) are
refused.** Accepting them needs NFC and a decision on punycode; it is left until an application asks.

## Passwords

argon2id, the OWASP floor `m=19456 t=2 p=1`, 16 bytes of salt, 32 of key, as a PHC string in `identity.password.hash`. The parameters are
constants, not options. A stored hash is read with the parameters it carries, but only inside ceilings (memory 1 GiB, time 10,
threads 16, salt and key sizes bounded): a hostile string is refused without being computed. A good login with a hash made with other
parameters writes a new one (compare-and-swap, in a transaction of its own). A password is 8 to 1024 **bytes**, with no composition rule.
The hash is made before any transaction (a retried transaction would repeat it), at most 8 at a time; a request that finds no free slot in a
second answers 503. An unknown email, a user with no password and a disabled user verify a dummy hash: same answer, same time class.

## Login and signup

`POST /login` `{"email","password"}`: 200 `{"access_token","token_type":"Bearer","expires_in"}`, or 401 `invalid_credentials` with the **same**
body for a wrong password, an unknown email, a disabled user and an unverified one; 429 `too_many_attempts` with `Retry-After`; 503
when a decision cannot be made (a database error: the module fails closed, it never admits what it could not count).

**A login needs a verified email** (`email_verified_at` set) unless `Config.AllowUnverifiedLogin`. Without that, whoever signs up
first with someone else's address and a password of their own would own the account the owner meets later. `Verified(true)` is for an address your
application already knows belongs to the user. `AllowUnverifiedLogin` removes that protection: turn it on only when no one can sign up with an address they do not own. A user your application makes with
`CreateUser` has **no password**: it cannot log in with one (the answer is the same 401) until a later flow sets one. Verification itself (the code by mail) is a later part of this module.

`POST /signup` (only with `SignupOpen`; otherwise 404 `not_found`): 202 `{"challenge":{}}` for a new address **and** for a taken one, the
same statements and the same time, no second user, no change to the first. The new user is unverified.

## The throttle

Each attempt writes one row per key to `identity.attempt` in a transaction of its own (a blind insert), and then a read-only transaction
counts the rows of each key in the window (`at >= now() - window`, closed); the attempt is admitted iff the count is at most the limit, so
under any interleaving at most the limit are judged. Keys: (email, address) 5 per 15 minutes; address 50 per 15 minutes (an IPv4 address as is,
an IPv6 cut to its /64); account 100 per hour, charged only for an attempt that passed the first two, so a stranger already refused
cannot use up the owner's budget. A refused attempt costs no hash; the success of a login writes and reads nothing of the table. The two reads of a login (the count and the account) are `REPEATABLE READ READ ONLY`: one snapshot, taken after the insert committed, and they wait for nothing (a
`DEFERRABLE` read would wait for every open serializable write of the whole server, and a `SERIALIZABLE` one would fill PostgreSQL's SSI conflict pool under a flood).
Every write is `SERIALIZABLE` and retried. Rows older than two
hours are deleted by a goroutine every minute; `Close` stops it.

The address is `RemoteAddr`. Behind a reverse proxy set `Config.TrustedProxies`: for a request that arrives from one of them the address is
the first hop of `X-Forwarded-For`, from the right, that is not a proxy. Without it a header is never read.

Known limits: a refused attempt still writes two rows (fsynced), so put an ordinary rate limiter in front of the two routes; a holder of a whole IPv6 /48
can rotate its /64s past the address key (the pair and account keys still hold).

## Tests

`go test ./...` needs PostgreSQL 18 (`Z0_TEST_PG`, default `postgres://z0:z0@127.0.0.1:5464/postgres`); each test makes a database of its own and the
tests are skipped when none answers (`Z0_REQUIRE_PG=1` turns the skip into a failure).
