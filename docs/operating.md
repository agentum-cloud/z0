# Operating an app

For whoever runs a program built with `z0.Run`. How a version gets on a server, and the next one in its place, is in [Deploy](deploy.md). The full text of each command, flag and variable is in [schema.md](schema.md),
sections 3 and 5; what is promised not to change is in [stability.md](stability.md), section 1.

## Before the first start

1. A PostgreSQL whose tables you made: z0 never runs DDL ([schema.md](schema.md), section 5).
2. `DATABASE_URL`, and `Z0_LISTEN` when clients are not on the same machine.
3. `Z0_ALLOWED_HOSTS`, when clients use a name (below).
4. The key encryption key, when the app needs one (below).
5. The first decision tables: until a table names a resource, the resource is closed ([policy.md](policy.md), "Closed by default" and "The
   first policy").
6. Time limits on the database role: the start warns about each one that is unbounded ([schema.md](schema.md), "Operations: the timeouts of
   the role").

## The commands

`<app>` is your program, `go run .` or the binary you built.

| Command | Does |
|---|---|
| `[serve]` | serves the API, `/openapi.json`, `/_explorer` and `/mcp` (the default) |
| `ddl` | prints the `CREATE TABLE` and `CREATE INDEX` statements |
| `mcp` | serves MCP on stdin and stdout |
| `check` | says which tables and flows in force of the database this program does not fit, before you start it there; it only reads ([Deploy](deploy.md#every-version-after-it)) |
| `migrate diff NAME` | writes the migration that reaches the declarations |
| `migrate down NAME` | writes the SQL that goes back over the last migrations (`-n N`; `-allow-destructive` for one that loses data), never applied by z0 |
| `migrate lint` | analyzes the migrations (`-n N`: the last N alone) |
| `migrate check` | fails when the migrations do not reach the declarations |
| `migrate hash` | writes `atlas.sum` for the migration files, after you added one by hand |
| `rewrap` | seals every Secret value again under the current key encryption key, after a rotation; fails while a value opens under no key given |
| `init --owner OWNER` | declares the owner (an email address or an id) as the start does, once per owner set: their decision tables go in force; a set already declared changes no owner |

A script reads the exit code: 0 done, 1 failed or found something, 2 refused because the command line, the environment or what the program
brings (an option, a setting, a seed, a plugin, a first table) is wrong. 2 stays 2 until that is repaired. Of `check` a 2 says that it could not look. Most of it is said before the database is asked, but not
a first table that does not check, nor a handler's Need that no row in force meets ([stability.md](stability.md), "Exit codes 0, 1, 2" and "Output streams").

## The environment

The variables are in the table of [schema.md](schema.md), section 3, and each has its row in [stability.md](stability.md), section 1. Four
are described elsewhere:

| Variable | Read |
|---|---|
| `Z0_OWNER` | the owners of the decision tables, declared at the start: its row in [stability.md](stability.md) |
| `Z0_ALLOW_NO_SIGN_IN` | [auth.md](auth.md), "A table that lets a request with no user in" |
| `Z0_TRUSTED_ORIGINS` | the front ends of another origin that may write: [schema.md](schema.md), section 3 |
| `Z0_SETTINGS` | [settings.md](settings.md), "Pinning a value at the deploy" |

## The address and the host names

The program listens on `localhost:8080`. `PORT` changes the port, still on localhost; `Z0_LISTEN=host:port` gives the whole address, and
`Z0_LISTEN=:8080` is every interface. Outside loopback the start is refused while some table lets a request with no user in.

A request is accepted when its `Host` is an IP address, `localhost`, or a name in `Z0_ALLOWED_HOSTS`. A deployment behind a proxy that
forwards its public name (`api.example.com`) needs that name there (a comma list, exact names), or z0 answers 403 `invalid_host`.

**z0 serves plain HTTP.** Tokens and passwords cross the network in clear unless a proxy in front of it ends TLS, so do not open the port to
clients directly. With `contrib/identity` behind a proxy, set `Config.TrustedProxies`, or the limit on login attempts takes every client for one
address ([identity.md](identity.md), "Behind a proxy").

`GET /healthz` is the liveness probe. It does not ask the database. A middleware of yours that authenticates must let it through.

## The address of the database

`DATABASE_URL` may end with parameters: `?sslmode=verify-full&pool_max_conns=20`.

- **A certificate that no public authority signed**, as a managed PostgreSQL often has: the image of `z0 init` knows the public ones only. End the address with
  `?sslmode=verify-full&sslrootcert=/db-ca.pem`, and give every `docker run` the file of the authority: `--volume "$PWD/db-ca.pem:/db-ca.pem:ro"`.
  The commands with `psql`, `pg_dump` and `pg_restore` need the same.
- **These three refuse a parameter that only z0 reads**, such as `pool_max_conns`: `invalid URI query parameter`. Give them the address without it.

## Start and stop

`serve` compares the database with the declarations before it listens, and does not start on a difference that would break a request
([schema.md](schema.md), section 5).

SIGINT and SIGTERM stop it: it takes no new request, cuts the open `/mcp` requests, answers the others in flight and exits 0.
It waits up to 35 seconds for the requests, then up to 30 for a file sweep and up to 30 for the outbox handlers
that are running, then it leaves the registry of instances. A program killed before that leaves its message claimed until the lease ends, and
the message is delivered a second time ([outbox.md](outbox.md)).

How long to wait before you kill it, how the old and the new version run side by side, and what takes two releases: [Deploy](deploy.md).

## Behind a pooler

z0 keeps no state in a database session: no session-level setting, no session-level advisory lock, no `LISTEN`, no `PREPARE` of its own. So
a pooler in transaction mode is fine (`TestThroughPgBouncer` and `TestStoreThroughPgBouncer` run the store behind one). Check five things:

- **PgBouncer 1.26.2 or later, with `max_prepared_statements` above 0**: pgx names its prepared statements. Earlier versions have
  vulnerabilities on the paths z0 uses. In transaction mode a client could run SQL as another user (CVE-2026-145683), and with prepared
  statements on, an out-of-memory error could free the data of one twice (CVE-2026-145681). Both are in
  [PgBouncer's changelog](https://www.pgbouncer.org/changelog.html), under 1.26.2.
- **`max_client_conn` above the sum of the pools** of the processes that connect: `pool_max_conns` in the URL, by default the number of CPUs
  and at least 4. Leave room beyond it: a cancelled request opens one more connection for a moment, to send its cancel.
- **`Z0_DEV_DATABASE_URL`**, the scratch database of `migrate`, connects to PostgreSQL directly, never through the pooler.
- **A request that ends cancels its statement and keeps the connection.** A pool you build yourself and give to `WithPool` lacks what does
  this, so there a cancelled request closes its connection. It still works.
- **When the connection is lost while a write is being committed**, the write may or may not have happened. z0 does not run it again: it
  answers 503 `outcome_unknown`. Read the record, or send the request again with the same `Idempotency-Key`.

## Other programs on the same PostgreSQL server

**A SERIALIZABLE transaction left open anywhere on the server, in another database too, can make z0's writes fail.** z0 runs them again for two seconds, then answers 409 `contention` or 503 `timeout`, until the long one ends.

So another program that needs SERIALIZABLE keeps its transactions short (`transaction_timeout` on its role), and a long report runs `READ ONLY DEFERRABLE`. READ COMMITTED transactions do not do this, however long.

The reason: PostgreSQL remembers each finished SERIALIZABLE transaction until all those that ran beside it have ended, in one table for the whole server whose size follows `max_connections`.
When it is full, PostgreSQL sums the old ones up and cancels transactions that conflict with nothing (`40001`, "Canceled on identification as a pivot").

## The key encryption key

An app that keeps a `Secret()` field, its own or a module's, needs a key of 32 bytes, which it gets from the option
`WithKeyEncryptionKey`, never from a variable of z0's own. It does not start without one. The bullets under "Sealed at rest" in
[schema.md](schema.md), "Secret", say which app needs one, what a wrong key does, and what a rename does. To rotate it:

1. Deploy the new key as a previous one, the old key still current, on every instance. An instance that lacks the new key fails on what is
   sealed under it, so without this step a rolling deploy of step 2 fails writes. An app that stops all its instances first may skip it.
2. Deploy the new key as the current one and the old key as a previous one, on every instance.
3. Run `<app> rewrap`, until it fails on nothing.
4. Deploy without the old key.
5. Keep the old key safe while anything sealed under it is left: the dead rows of the tables and every backup made before step 3 ("Old copies",
   in the same section). Then destroy it.

## Migrations

`migrate diff` writes the files and your own tool applies them; `migrate down` writes the way back and never applies it
([schema.md](schema.md), section 5). Two checks for CI:

- `go tool z0 generate -check ./z0/schema` exits 1 when `schemas_gen.go` is out of date. A resource added without `go generate` is not
  served, and nothing says so at the start.
- `<app> migrate check` exits 1 when the files do not reach the declarations.

`<app> migrate lint -n N` says what the last N files do to the data: run it, and read it, before you apply them. In CI, N is the number of files that the change adds,
and with `-n 0` it judges none. Without `-n` it judges every file of the directory, those applied long ago too, and one dropped column keeps it red for good.

An app that declares `Search()` needs the PostgreSQL extension `pg_trgm`, and its first migration makes it (`CREATE EXTENSION IF NOT EXISTS
pg_trgm`). The role that applies the migrations needs `CREATE` on the database for that line (`GRANT CREATE ON DATABASE shop TO migrator`) and no
superuser; without it PostgreSQL answers `permission denied to create extension`. Where an administrator makes the extension before, the
role needs nothing more. The role the app runs as never needs anything. Without the extension the app starts, warns once for each searched
field that its index is missing, and answers a search by reading every row ([schema.md](schema.md#search), "Search").

Renaming a type or a field is, to the migration, a drop and an add, which loses the data. How to do it without: [Deploy](deploy.md#every-version-after-it), step 3.

## Taking away a resource, or a value of a status

[Deploy](deploy.md#a-field-is-dropped) says how a field goes: the rules first, then the code, the column last. An action goes the same way, without a column. Two things have more to them.

**A value of a status** stands in the records too. A record that still has it is shown by the new version, and every edit of it is refused. So bring each to another value first,
by an action or by SQL. Look that none is left, before the switch and again when the old version has stopped (here `void`, of the invoices):

```sql
SELECT count(*) FROM invoices WHERE status = 'void' AND deleted_at IS NULL;
```

**A resource** has a table of rules of its own, and no owner can take that away. Whoever runs the database does, right before the switch, for it closes the resource on the
version that runs (here `receipt`):

```sql
UPDATE decisions SET deleted_at = now() WHERE resource = 'receipt' AND deleted_at IS NULL;
```

To go back to a version that has the resource, take that back **before** you start it. Else the resource is closed there, though `check` says 0:

```sql
UPDATE decisions SET deleted_at = NULL WHERE id = (SELECT id FROM decisions WHERE resource = 'receipt' ORDER BY deleted_at DESC LIMIT 1);
```

## What `check` does not see

`<app> check` judges the rules, the flows, the `Needs` and the variables of the environment. It is no answer to these:

- The start refuses tables of the database, and functions and triggers of a plugin, that [do not match the program](schema.md#the-check-at-start).
- It refuses a rule that lets a visitor in where nobody signs in, unless the address is this machine's own.
- It refuses a new owner in `Z0_OWNER` whose account cannot be one, a record of the seed that a first install cannot make, and what a plugin asks in its `Bind` and `Start`.
- What the records hold: a value of a status that is gone, above.
- A resource that is closed because no table of it is in force: that may be meant.

## Upgrades

z0 keeps the names of the resources an application has served, in the table `z0_known`. That is how a start tells a plugin that is new, whose
first tables go in force, from a resource somebody closed, which stays closed ([plugins.md](plugins.md#the-first-tables-of-a-plugin)). Releases up to v0.7.0 did not have the table. The
first start after an upgrade from one of them therefore opens nothing: it keeps the names, says so in one line, and the next start knows.

1. **Deploy the upgrade alone:** the migration, and the plugins that ran before, in the versions that ran, no more and no fewer. A plugin that is
   left out of that deploy and listed again later is new then, and what you had closed of it opens. A resource that a plugin gains in that same deploy
   is not opened, then or later: its table is a draft, which an owner puts in force.
2. **Upgrade and add plugins in the next deploy.** One that needs a table which is not in force is refused in the first, and nothing is written: if it
   ran before, deploy the version that ran; if it is new, leave it out until the next.
3. **While you are rolled back to the older release, add and upgrade no plugin.** The older release keeps no names, so what it served alone is new to the next start.

Do not edit `z0_known`, but for a resource that is renamed. If it is emptied, the next start takes the database for an older one and opens nothing.

### A module that was tried under an older release

A plugin that was added under v0.7.0 or before, and refused there for a table it needs, left its tables as drafts. They look like those of a plugin
whose resources were closed on purpose, so each start with it is refused, and says which resources have one. No owner can clear that through the API,
for a deleted table counts as one. Whoever runs the database does it by SQL, while the plugin is **not** deployed, for the resources of that plugin
alone (here `user` and `session`), and only if none of them has a version in force:

```sql
BEGIN;
DELETE FROM decision_versions v USING decisions d
 WHERE v.decision_id = d.id AND d.active_version_id IS NULL AND d.resource IN ('user', 'session');
DELETE FROM decisions WHERE active_version_id IS NULL AND resource IN ('user', 'session');
COMMIT;
```

Then deploy the upgrade alone, if it is not yet, and then the plugin. **That start puts the plugin's first tables in force.** If you left one of its resources
closed on purpose, first give it a table of your own that refuses every request (`z0.WithSeed`), which takes the place of the plugin's:

```json
[{"name": "user-closed", "resource": "user", "table": {"hit": "PRIORITY", "outputs": [{"name": "effect", "values": ["deny", "allow"]}],
  "default": {"effect": "deny"}, "rows": [{"key": "closed", "then": {"effect": "deny"}}]}}]
```

The row is what closes it. A table with no rows refuses too, until another plugin adds an allow row to it with an entry marked `extend`; a deny row
wins over every row that is added. A plugin that needs a row on a resource you close this way does not start.

## The test databases of z0 itself

To work on z0, start them with `docker compose up -d` (`compose.yaml`: PostgreSQL 18 on 127.0.0.1:5464 and PgBouncer in transaction mode on
127.0.0.1:6432, user and password z0). `Z0_TEST_PG` and `Z0_TEST_PGBOUNCER` name others. A test that needs one fails when it is down. The
gate, `bin/check`, is described in [contributing.md](contributing.md).
