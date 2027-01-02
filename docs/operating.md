# Operating an app

For whoever runs a program built with `z0.Run`. How a version gets on a server, and the next one in its place, is in [Deploy](deploy.md). The full text of each command, flag and variable is in [schema.md](schema.md),
sections 3 and 5; what is promised not to change is in [stability.md](stability.md), section 1.

## Before the first start

1. A PostgreSQL whose tables you made: a serving process never runs DDL ([schema.md](schema.md), section 5).
2. `DATABASE_URL`, `Z0_CONTROL_DATABASE_URL` where protected, and `Z0_LISTEN` when clients are not on the same machine.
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
| `check` | says which tables and flows in force of the database this program does not fit, and whether a migration is missing, before you start it there; it only reads ([Deploy](deploy.md#every-version-after-it)) |
| `migrate platform` | installs the platform as database owner and adds new platform tables on later runs |
| `migrate diff NAME` | writes the migration that reaches the declarations |
| `migrate down NAME` | writes the SQL that goes back over the last migrations (`-n N`; `-allow-destructive` for one that loses data), never applied by z0 |
| `migrate lint` | analyzes the migrations (`-n N`: the last N alone) |
| `migrate check` | fails when the migrations do not reach the declarations |
| `migrate hash` | writes `atlas.sum` for the migration files, after you added one by hand |
| `rewrap` | seals every Secret value again under the current key encryption key, after a rotation, and does nothing else: no message, flow or plugin runs; fails while a value opens under no key given |
| `init --owner OWNER` | declares the owner (an email address or an id) as the start does, once per owner set: their decision tables go in force; a set already declared changes no owner |

A script reads the exit code: 0 done, 1 failed or found something, 2 refused because the command line, the environment or what the program
brings (an option, a setting, a plugin, a first table) is wrong. 2 stays 2 until that is repaired. Of `check` a 2 says that it could not look. Most of it is said before the database is asked, but not
a first table that does not check, nor a Need of z0's own handler that no row in force meets ([stability.md](stability.md), "Exit codes 0, 1, 2" and "Output streams").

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

The application gets business and control only. An embedded host gives `z0.WithPools(business, control)` and closes both pools.
Use `WithPool` for one login. A protected database requires both. `check` names the mode and discrepancies.
On platform tables an extra read grant gets a note. A write grant to another login stops the start. Review any suggested `REVOKE` with the grantor.
A further login that writes a table with a trail gets `permission denied for table audits`. Granting it a write on `audits` stops the start.

Keep installer, migration, scratch and test credentials out of the service. Follow [Deploy](deploy.md) for the order of the two jobs.

`z0 generate` and `generate -check` inspect the Go files of this module outside tests. They refuse a PostgreSQL driver, `database/sql`,
reads of the database addresses by name, `WithPool` and `WithPools`. For a host that supplies a pool, put a reason such as
`//z0:database the host owns the pool` in the file. A reason covers the entire file. The scan misses an address name held in a constant.
It skips files excluded from the build, test files, dependencies, nested modules, `node_modules`, `testdata`, names beginning with a dot or underscore, symlinks and files Go cannot parse.
Regenerate and review every reason in `<app> check`.

`migrate lint` notes data changes, dropped or disabled triggers and changes to `session_replication_role`.
It refuses writes and trigger removal or disabling on tables of installed z0 modules, including file storage.
An `UPDATE` is refused only if it assigns a module column. A trigger added to a sign-in table gets a note unless z0 publishes it.
It does not inspect a DO block or a function body. Read those before deploying.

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

**Keep `z0_flow_triggers` with the runs in backups and restores.** It grows by one row per decided event and version or date key.
The key and result stay permanently so a retry cannot start a run late. For an event the key contains the event and version ids.
For a date the permanent key is a SHA-256 digest of the flow id, record id and due instant. The run itself, if one started, keeps its original `flow_runs.trigger_key` with the record id and due instant.

After seven days retention clears the time and the links to the version, record and run in batches of 1,000. Erasing the record clears those details in the same transaction.
Both runtime logins can read the table and update those details. Only the business login can insert. Neither can delete rows or change the key or result.

How long to wait before you kill it, how the old and the new version run side by side, and what takes two releases: [Deploy](deploy.md).
Another machine, or another host: [Take over a running application](#take-over-a-running-application).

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
[schema.md](schema.md), "Secret", say which app needs one, what a wrong key does, and what a rename does.

What `z0 init` makes reads the current key from `APP_KEK` and, while it changes, a second one from `APP_KEK_PREVIOUS`, which only opens. A `deploy.go` that names `APP_KEK` alone gets the second
key by a line of your own: `z0.WithKeyEncryptionKey(current, previous)`. To rotate it:

1. Deploy the new key as a previous one, the old key still current, on every instance. An instance that lacks the new key fails on what is
   sealed under it, so without this step a rolling deploy of step 2 fails writes. An app that stops all its instances first may skip it.
2. Deploy the new key as the current one and the old key as a previous one, on every instance.
3. Run `<app> rewrap`, until it fails on nothing: `docker run --rm --env-file .env.server shop:1 rewrap`.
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

**A migration writes no rule and no flow.** `migrate lint` and `migrate check` name each `INSERT`, `UPDATE`, `DELETE`, `MERGE`, `COPY` or `TRUNCATE` of a file on
`decisions`, `decision_versions`, `flows`, `flow_versions`, `flow_tasks`, `z0_owner` or `z0_known`, and each trigger that it makes on one, but for those of the [audit trail](audit.md).
`<app> ddl`, `migrate diff` and `migrate check` refuse the same in the SQL of a plugin. An owner saves the rule or the flow and puts it in force, on the screen or by a request.

- This is a tool and no wall: SQL in a `DO` block or in a body of a function that stands in quotes (`$$ ... $$`) passes, and so does whoever does not run it.
- Is such a file applied everywhere already? Take the statements out of it, and run `migrate hash`: the tables that the files make are the same without them.
- `migrate lint` says these alone and looks at nothing else in any file, so ask it again when they are gone.
- It goes by the name, bare or in `public`. A temporary table of your own called `flows`, or one that `SET search_path` leads to, is refused too: write its schema, `pg_temp.flows` or `crm.flows`.
- What no owner can do, whoever runs the database does by hand: the rules of a resource that is [renamed](#a-resource-that-is-renamed) or [taken away](#taking-away-a-resource-or-a-value-of-a-status).

An app that declares `Search()` needs the PostgreSQL extension `pg_trgm`, and its first migration makes it (`CREATE EXTENSION IF NOT EXISTS
pg_trgm`). The role that applies the migrations needs `CREATE` on the database for that line (`GRANT CREATE ON DATABASE shop TO migrator`) and no
superuser; without it PostgreSQL answers `permission denied to create extension`. Where an administrator makes the extension before, the
role needs nothing more. The role the app runs as never needs anything. Without the extension the app starts, warns once for each searched
field that its index is missing, and answers a search by reading every row ([schema.md](schema.md#search), "Search").

Renaming a type or a field is, to the migration, a drop and an add, which loses the data. How to do it without: [Deploy](deploy.md#every-version-after-it), step 3.

## A backup every day

One file has everything of everybody. The first command makes it, the second reads it once, for a file that was cut short is no backup, and the third deletes those of more than 30 days, a number you choose:

```sh
umask 077
docker run --rm --env-file .env.installer postgres:18 sh -c 'pg_dump --format=custom "$Z0_INSTALLER_DATABASE_URL"' > ../shop-$(date +%F).dump
docker run --rm --interactive postgres:18 pg_restore --file=/dev/null < ../shop-$(date +%F).dump
find .. -maxdepth 1 -name 'shop-*.dump' -mtime +30 -delete
```

Put it into a script that begins with `set -e` and a `cd` to the directory of `.env.server`. A timer of the server runs it every night (`cron`, `systemd`), and tells somebody when it exits with another
code than 0. Then three things lie elsewhere:

- **The dumps, on another machine**, or the disk that dies takes both. They hold the names and the records in clear: whoever reads one reads all of it. `umask 077` keeps them from the others on the server.
- **`.env.server`, in a third place**, a password manager for example. Without `APP_KEK` a dump gives back the records and no secret, and with it beside the dump the seal is worth nothing.
- **The files**, where you gave `Plugin.Storage` another store than the database: copy that store too.

**To restore a protected database**, stop the service. Restore the original roles with their memberships first.
For a dedicated server have the administrator save `pg_dumpall --roles-only > roles.sql` privately whenever roles change. This includes password verifiers.

On the replacement server review the file, omit the existing bootstrap role and restore with `psql -X -v ON_ERROR_STOP=1 -d postgres -f roles.sql` as cluster administrator. Use an empty database owned by
the installer. Have the administrator install any extensions that require a superuser first. As installer run `GRANT CREATE ON DATABASE shop TO migrator` and `GRANT CREATE ON SCHEMA public TO migrator` in the target before restoring.
PostgreSQL needs both to transfer ownership. Restore as installer preserving owners and grants. Point both runtime addresses at the copy and run `check` before switching.

For one login put its address in `Z0_INSTALLER_DATABASE_URL` for both commands. When the login changes, add `--no-owner --no-privileges` to `pg_restore`.

```sh
docker run --rm --interactive --env-file .env.installer postgres:18 sh -c 'pg_restore --exit-on-error --single-transaction --no-comments --dbname "$Z0_INSTALLER_DATABASE_URL"' < ../shop-$(date +%F).dump
```

Then `check`, and start. Everything is as it was at the hour of the dump: what was sent since is sent again, and who was signed out or disabled since is not.
[One statement](identity.md#the-sessions) signs everybody out. Try the restore once before you need it.

## Take over a running application

These steps assume one login. For a protected installation preserve the roles and grants as [above](#a-backup-every-day).
Rotate all four passwords and keep the installer and migrator out of the service.

Hoa takes the shop over from the old host, who gives her a dump of the database, the source and `APP_KEK`. She wants everybody and everything in it, and the old host out.
**Let the old host stop the application before the dump.** What people write there afterwards is lost, and as long as both run, both send the mails.

**1. The database and the variables.** The dump is somebody else's, and a restore runs what is in it. So the database belongs to a role that is no superuser, or a dump could run programs on the server of the database:

```sql
CREATE ROLE shop LOGIN PASSWORD 'a long one of your own';
CREATE DATABASE shop OWNER shop;
```

Make `.env.server` as in [Deploy](deploy.md#the-first-version), omitting the control address. Set these five lines:

| Variable | What to write |
|---|---|
| `DATABASE_URL` | the database above, as the role above |
| `PUBLIC_URL` | the address the shop has from now on |
| `Z0_OWNER` | the address of the owner. Is it the old host's, or a mailbox the old host can read? Then yours: that hands the rules over, for good, and is what you want. Else what it was |
| `APP_KEK` | a new one: `openssl rand -hex 32` |
| `APP_KEK_PREVIOUS` | the one of the old host, for step 6 alone |

Whoever runs the mail of an address gets the codes for it. Does the old host run the mail of your domain? Move that first.

**2. Restore.**

```sh
docker run --rm --interactive --env-file .env.server postgres:18 sh -c 'pg_restore --exit-on-error --single-transaction --no-comments --no-owner --no-privileges --dbname "$DATABASE_URL"' < ../shop.dump
```

### Operator recovery before the first start

**3. Cut off what the old host knew,** once, before the first start: later it would sign out everybody who is new. Save this as `../takeover.sql`, with the two addresses changed to yours, the old one first.
Is the address the same? Leave the two as they are, and nothing of it changes. The file is for the modules that `z0 init` lists: take out the line of one you do not have.

```sql
-- The sign-ins, the API keys, the connected applications and their secrets, the codes that wait, the invitations nobody took, and the mails with either.
UPDATE token SET deleted_at = now() WHERE deleted_at IS NULL;
UPDATE api_keys SET deleted_at = now(), version = version + 1 WHERE deleted_at IS NULL;
UPDATE oauth_grants SET deleted_at = now(), version = version + 1 WHERE deleted_at IS NULL;
UPDATE oauth_client_secrets SET deleted_at = now(), version = version + 1 WHERE deleted_at IS NULL;
DELETE FROM otp WHERE used_at IS NULL;
UPDATE invitations SET status = 'revoked', token_digest = NULL, updated_at = now(), version = version + 1 WHERE status = 'pending' AND deleted_at IS NULL;
UPDATE mails SET status = 'dropped', code = NULL, updated_at = now(), version = version + 1 WHERE status = 'queued' AND code IS NOT NULL;
-- The keys that sign for other applications, whatever their status: the start makes a new one.
TRUNCATE signing_keys, signing_horizon;
-- The applications people sign in through send them back to the new address.
UPDATE oauth_clients SET redirect_uris = replace(redirect_uris::text, '"https://old.example.com/', '"https://shop.example.com/')::jsonb,
    post_logout_redirect_uris = replace(post_logout_redirect_uris::text, '"https://old.example.com/', '"https://shop.example.com/')::jsonb,
    updated_at = now(), version = version + 1
 WHERE deleted_at IS NULL AND concat(redirect_uris, post_logout_redirect_uris) LIKE '%"https://old.example.com/%';
-- What to look at.
SELECT 'invite again: ' || email AS look FROM invitations WHERE status = 'revoked' AND updated_at > now() - interval '1 day'
UNION ALL SELECT 'owns the rules: ' || coalesce(u.email, o.id) FROM users u RIGHT JOIN
    jsonb_array_elements_text((SELECT ids::jsonb FROM z0_owner ORDER BY at DESC, id DESC LIMIT 1)) o(id) ON u.id::text = o.id
UNION ALL SELECT 'client ' || client_id || ' (' || name || ') sends people to: ' || concat(redirect_uris, post_logout_redirect_uris) FROM oauth_clients WHERE deleted_at IS NULL
UNION ALL SELECT 'mails that wait: ' || count(*) FROM mails WHERE status = 'queued';
```

```sh
cat ../takeover.sql | docker run --rm --interactive --env-file .env.server postgres:18 sh -c 'psql "$DATABASE_URL" -v ON_ERROR_STOP=1 -1'
```

All of it happens or nothing. Read what it prints:

- **Who owns the rules** is the owner of before. Is it anybody else? Somebody wrote in the database: ask for another dump.
- **A client whose address is not yours** gets the sign-ins of whoever uses it. End it by its id, which only one has (never `web`, by which people take an invitation):

```sh
echo "UPDATE oauth_clients SET deleted_at = now(), version = version + 1 WHERE client_id = 'its id'" |
  docker run --rm --interactive --env-file .env.server postgres:18 sh -c 'psql "$DATABASE_URL" -v ON_ERROR_STOP=1'
```

- **The mails that wait** go out at the start, those with a code or a link aside, which are dropped. What the old host sent after the dump goes out twice, and flows go on where they stood.

**4. Do you trust the old host?** This is what the old host had:

| What | How the old host had it | What ends it |
|---|---|---|
| sign-ins, API keys, codes, invitations, secrets of applications | as digests of long random values, which open nothing; in clear what passed while the shop ran there, or runs there still, as the program of a client does | step 3 |
| the keys that sign | in clear, by the key `APP_KEK` | step 3 |
| the secrets of authenticators | in clear, by the same key | this step |
| passwords | as hashes, from which a weak one is guessed; each in clear as it was typed | this step |
| passkeys | the public half, which opens nothing. But whoever writes the database can add one to any account | this step |
| your own `Secret()` fields, the password of another service for example | in clear, by the same key | you, where it comes from |
| the records | in clear | nothing |

Yes? Go on with step 5. No? Then first look whether something was left in the database that runs by itself. Make a second, empty one, `CREATE DATABASE shop_plan OWNER shop;`, and a file `.env.plan` with one line, its
`DATABASE_URL`. This compares what the migrations make with what you were given:

```sh
(set -a; . ./.env; if [ "${Z0_PROTECTED:-}" = 1 ]; then go run . ddl --platform || exit 1; fi; cat z0/migrations/*.sql) | docker run --rm --interactive --env-file .env.plan postgres:18 sh -c 'psql "$DATABASE_URL" -q -v ON_ERROR_STOP=1 -1'
for of in plan server; do
  docker run --rm --env-file .env.$of postgres:18 sh -c 'pg_dump --schema-only --no-owner --no-privileges --restrict-key=x "$DATABASE_URL"' > ../$of.sql
done
for of in plan server; do
  sed -E 's/^(ALTER TABLE ONLY [^ ]+ ALTER COLUMN [^ ]+ SET \(pg_attver=)[0-9]+(\);)$/\1N\2/' ../$of.sql > ../$of.compare
done
diff ../plan.compare ../server.compare
```

The comparison ignores the server's column version numbers. No line and exit 0 means the schemas agree. A function or a trigger you cannot explain is not yours: drop it, and begin again with step 3.

This showed no row, and nothing that a role or the database is set to. So read next what stands in the tables that make something run, before anything starts. Save it as `../look.sql`:

```sql
SELECT t.what, t.which, coalesce(u.email, t.who, 'no person') AS "written by", t.at FROM (
  SELECT 'set in PostgreSQL' AS what, array_to_string(setconfig, ', ') AS which, NULL AS who, NULL::timestamptz AS at FROM pg_db_role_setting
   WHERE setdatabase IN (0, (SELECT oid FROM pg_database WHERE datname = current_database())) AND setrole IN (0, current_user::regrole)
  UNION ALL SELECT 'owner', coalesce((SELECT email FROM users WHERE id::text = i.id), i.id), NULL, o.at
    FROM (SELECT * FROM z0_owner ORDER BY at DESC, id DESC LIMIT 1) o, jsonb_array_elements_text(o.ids::jsonb) i(id)
  UNION ALL SELECT 'rule in force', concat(d.resource, ', version ', v.id), v.created_by, v.created_at
    FROM decisions d JOIN decision_versions v ON v.id = d.active_version_id WHERE d.deleted_at IS NULL
  UNION ALL SELECT 'flow in force', concat(f.name, ', version ', v.id), v.created_by, v.created_at
    FROM flows f JOIN flow_versions v ON v.id = f.active_version_id WHERE f.deleted_at IS NULL
  UNION ALL SELECT 'flow that is running', concat(f.name, ', version ', v.id, ', ', count(*), ' times'), v.created_by, max(r.created_at)
    FROM flow_runs r JOIN flow_versions v ON v.id = r.flow_version_id JOIN flows f ON f.id = v.flow_id
   WHERE r.status NOT IN ('completed', 'compensated', 'terminated') AND r.deleted_at IS NULL GROUP BY f.name, v.id
  UNION ALL SELECT 'setting', concat(key, ' = ', CASE WHEN redacted THEN 'hidden' ELSE value END), updated_by, updated_at FROM settings WHERE deleted_at IS NULL
  UNION ALL SELECT 'client', concat(client_id, ' (', name, ') ', redirect_uris), created_by, created_at FROM oauth_clients WHERE deleted_at IS NULL
  UNION ALL SELECT 'account', email, created_by, created_at FROM users WHERE disabled_at IS NULL AND deleted_at IS NULL
) t LEFT JOIN users u ON u.id::text = t.who ORDER BY t.what, t.at DESC;
```

```sh
cat ../look.sql | docker run --rm --interactive --env-file .env.server postgres:18 sh -c 'psql "$DATABASE_URL" -v ON_ERROR_STOP=1'
```

"No person" is the start, a module or somebody at the database, and the names and times are rows as well, which can be written. So go by what it says: ask the owners which rule they chose for each resource, and read
what they do not know, by `SELECT "table" FROM decision_versions WHERE id::text = 'its version'` or `SELECT definition FROM flow_versions WHERE id::text = 'its version'`. End what is not yours, by the same command:

| Not yours | What ends it |
|---|---|
| a flow | `UPDATE flows SET active_version_id = NULL, version = version + 1 WHERE name = 'its name'` |
| a flow that is running | `UPDATE flow_runs SET status = 'terminated', version = version + 1 WHERE flow_version_id::text = 'its version'` |
| a rule | `UPDATE decisions SET active_version_id = NULL, version = version + 1 WHERE resource = 'its resource'`. The resource is closed until an owner puts a rule in force, but one of z0's own (`decision`, `flow` and the like) gets z0's own rule at the first start with a new owner; one of a module, which `check` asks for in step 6, has to be there before the start |
| a setting | `DELETE FROM settings WHERE key = 'its key'` |
| an account | `UPDATE users SET disabled_at = now(), version = version + 1 WHERE email = 'its address'` |
| a client | the command of step 3 |
| something set in PostgreSQL | `ALTER ROLE shop RESET ALL`, `ALTER DATABASE shop RESET ALL` |

Then end every password, authenticator and passkey, by a file and the command of step 3:

```sql
DELETE FROM password;
DELETE FROM mfa;
UPDATE users SET factors_reset_at = now(), updated_at = now(), version = version + 1 WHERE deleted_at IS NULL;
```

Everybody chooses a new password at `/forgot`, by a code in their mail, and makes the passkey or the authenticator anew. Step 5 is done with that: go on with step 6.

**5. Is the old address still yours?** A passkey is of the address it was made at. Yes, or it is the same? Then [people keep theirs](identity.md#an-application-that-moves-to-another-address): go on with step 6. No? Then no passkey
works any more, and whoever has one signs in with the password and a recovery code, or an authenticator. Who has neither would stay outside. This takes the second factor of those people away, as an administrator's
`reset_factors` does, and says who they are. Run it as step 3:

```sql
UPDATE users SET factors_reset_at = now(), updated_at = now(), version = version + 1
 WHERE mfa_confirmed_at IS NOT NULL AND recovery_codes_left IS NULL AND NOT identity.totp_on(id) AND deleted_at IS NULL
RETURNING email;
```

They sign in with the password alone, or choose one at `/forgot`. Everybody then removes the old passkey on their account and adds a new one.

**6. The key.** Everything sealed is sealed again with yours. Neither command starts anything:

```sh
docker build --tag shop:1 .
docker run --rm --env-file .env.server shop:1 check
docker run --rm --env-file .env.server shop:1 rewrap
```

When `rewrap` exits with 0, take the line `APP_KEK_PREVIOUS` out of `.env.server`. Keep the old key with the old dump, which opens with no other.

**7. Start, look, open.** Start it with the last command of [the first version](deploy.md#the-first-version). Flows and mails go on from this moment. Before the proxy points at it, sign in as the owner and look, at the screens this time:

- under **People**: disable an account you do not know;
- under **Rules** and **Flows**: who wrote what is in force, and whether you want it;
- under **Settings**: what is not as it comes.

Then point the proxy at it. Invite again whom step 3 named, and make each API key and each secret of an application anew. An application that checks sign-ins made here fetches the new key within ten minutes, and takes the old
one until then.

## Taking away a resource, or a value of a status

[Deploy](deploy.md#a-field-is-dropped) says how a field goes: the rules first, then the code, the column last. An action goes the same way, without a column. Two things have more to them.

**A value of a status** stands in the records too. A record that still has it is shown by the new version, and every edit of it is refused. So bring each to another value first,
by an action or by SQL. Look that none is left, before the switch and again when the old version has stopped (here `void`, of the invoices):

```sql
SELECT count(*) FROM invoices WHERE status = 'void' AND deleted_at IS NULL;
```

### Removing a resource as database operator

**A resource** has a table of rules of its own, and no owner can take that away. Whoever runs the database does, right before the switch, for it closes the resource on the
version that runs (here `receipt`):

```sql
UPDATE decisions SET deleted_at = now() WHERE resource = 'receipt' AND deleted_at IS NULL;
```

To go back to a version that has the resource, take that back **before** you start it. Else the resource is closed there, though `check` says 0:

```sql
UPDATE decisions SET deleted_at = NULL WHERE id = (SELECT id FROM decisions WHERE resource = 'receipt' ORDER BY deleted_at DESC LIMIT 1);
```

On a protected database use the installer for the manual changes to decisions and known names in this section and the next. Use the migrator for application tables.

### A resource that is renamed

To z0 it is a new resource, and one that is gone. What ties its rules to the new name is two rows, and no migration of the application may write them: whoever runs the database does it by
hand, when the migration has given the table its new name and before the new version starts. [Plugins](plugins.md#the-first-tables-of-a-plugin) says what happens without them.

```sql
UPDATE z0_known SET resource = 'new' WHERE resource = 'old';
UPDATE decisions SET resource = 'new' WHERE resource = 'old';
```

### The tables of a newer version

You go [back](deploy.md#the-way-back) to a version, and its `check` says that the tables are not those of the program. Where it names nothing that is missing, nothing is lost, and the tables are made to fit:

- **A column "is not declared and is NOT NULL without a default"**: the newer version added it, and the old one cannot make a record without it. Let it be empty (here `due`, of the invoices):

```sql
ALTER TABLE invoices ALTER COLUMN due DROP NOT NULL;
```

- **"The function", or "the trigger", of a plugin** is missing or not the one it declares: the newer release of z0 brought its own. Read "Database" in the [changelog](../CHANGELOG.md), and apply the SQL of the old version as the migrator on two logins.

```sh
docker run --rm --env-file .env.server shop:1 ddl | sed -n '/^-- Z0:sql /,$p' |
  docker run --rm --interactive --env-file .env.migrator postgres:18 sh -c 'psql "$Z0_MIGRATOR_DATABASE_URL" -v ON_ERROR_STOP=1 -1'
```

On one login use `.env.server` and `DATABASE_URL` in the second command. A trigger "that its file does not make" is of the newer one: drop it. Then ask `check` once more.

- **A field that the newer version made a [`Secret()`](schema.md#a-field-that-has-values-becomes-a-secret)**, and the old one writes as plain text (here `note`): `check` does not name it, and the start warns that the check of its column "is not declared". Drop the check:
  `ALTER TABLE invoices DROP CONSTRAINT invoices_note_sealed;`. What was sealed since stands there as its seal.

### What does not go back

- A mail that was sent, and a call that a flow made. After a restore those since the backup are made **again**.
- The rules after a change of `Z0_OWNER`, and the first rules of a module of z0 that was added.
- What was sealed with [a new key](#the-key-encryption-key).
- A rule whose lines have a `title`, to v0.14.1 or an earlier release ([the way back](deploy.md#the-way-back)).

## What `check` does not see

`<app> check` judges the tables, and the functions and triggers of the plugins, as [the start does](schema.md#the-check-at-start), the rules, the flows, the `Needs` and the variables of the environment.
On one login a reader suffices. On a protected database use both runtime logins exactly as for the service.

Each fault is a line of its own on stdout, and one is exit 1. A line that begins with `z0: check: ` is no fault: it sums up, or it is the note of the tables, which never changes the exit code, for a release asks before its migration too.
An unmet `Need` of your handler is a note too. For a handler of z0 itself it is a fault.
**To compare the tables** the role needs two rights more, else `check` says that nobody looked, and why:

- `TEMPORARY` on the database, as every role has until somebody takes it away, in a session that may write: what is compared stands in a temporary table that no commit keeps;
- `USAGE` on the schemas of the plugins, which a role made for `check` alone lacks: `GRANT USAGE ON SCHEMA identity TO the_reader`.

Like the start, `check` inspects the [audit trail](audit.md). Missing triggers for people, clients and settings give a warning even with `audit.Required()`.

It is no answer to these:

- The start refuses a rule that lets a visitor in where nobody signs in, unless the address is this machine's own.
- It refuses a new owner in `Z0_OWNER` whose account cannot be one, and what a plugin asks in its `Bind` and `Start`.
- What the records hold: a value of a status that is gone, above.
- A resource that is closed because no table of it is in force: that may be meant.

## What no person wrote

Beside the rest `check` lists what is in force and bears no person's name, also in the database of an older release, before its migration:

```text
z0: check: in force and written by no person, as far as the rows say: 2. That is no fault, for a start or a program may put a rule there. Whoever owns the rules may look through them (docs/operating.md, "What no person wrote"):
z0: check:   the table "invoices" of "invoice", version 9ef264b7-4172-4c50-a534-1944efe86b4a in force: its reason says: put in force by the start by the declaration of the owners
z0: check:   the flow "reminders", version 1ecb2583-c6c2-4f06-90bb-3be656cba0ea in force: source unknown
```

They are notes: the exit code is what it was, and nothing is changed or closed. An application that gave its first rules in the program has them here, and they stay in force.

- **What is listed:** a version with nobody in `created_by`, which a start, a program or SQL wrote, and one that a service wrote, as a flow that runs is.
- **What is left out:** the rules and flows that z0 and its modules bring in this release, by their text, so one that an older release brought is listed where this one's differs. What an
  agent wrote for somebody bears the name of that person. And a version with a name whose row does not say of what kind the writer was (`created_kind` is empty): it is taken for a person's.
- **Where it came from** is what the row says of it, its `reason`. A flow has none, nor has what was written without one: "source unknown". Whoever writes a row by SQL writes its reason
  too, and a name in `created_by`, so this is a help to look and no proof.
- **What to do:** let an owner read each under **Rules** and **Flows**. Who wants it saves it again and puts that version in force, which then bears their name.

**New owners.** A set of owners that is new in `Z0_OWNER` puts z0's own tables back in force for `decision`, `flow`, `approval` and the other resources of core.
Where another table is in force, `check` and the start name it. After that start it is an older version, and an owner puts it in force again if it is still wanted.

## Upgrades

Compare local agent guides and copied skills with the new version. Keep local edits. After deployment reopen the MCP entry and check the target and scopes. Review any offered platform table under Rules before activation.

Raise every module of z0 that your `go.mod` names, in one `go get`: `github.com/agentum-cloud/z0` and each `contrib/` one. The first alone leaves the others where they were, and nothing says so.

**On the way back**, keep the same owners. An older program can save drafts of its own. A new set of owners can put its own rules for core back in force.
With no declared owner and no decision at all it can install all its first rules again.

z0 keeps the names of the resources an application has served, in the table `z0_known`. That is how a start tells a module of z0 that is new, whose
first tables go in force, from a resource somebody closed, which stays closed. Releases up to v0.7.0 did not have the table. The
first start after an upgrade from one of them therefore opens nothing: it keeps the names, says so in one line, and the next start knows.

1. **Deploy the upgrade alone:** the migration, and the same modules of z0 that ran before. A module that is
   left out of that deploy and listed again later is new then, and what you had closed of it opens. A resource that a module gains in that same deploy
   is not opened, then or later: its table is a draft, which an owner puts in force.
2. **Upgrade and add modules in the next deploy.** One that needs a table which is not in force is refused in the first, and nothing is written: if it
   ran before, deploy the version that ran; if it is new, leave it out until the next.
3. **While you are rolled back to the older release, add and upgrade no module.** The older release keeps no names, so what it served alone is new to the next start.

Do not edit `z0_known`, but for a resource that is renamed. If it is emptied, the next start takes the database for an older one and opens nothing.

### A module that was tried under an older release

A module of z0 that was added under v0.7.0 or before, and refused there for a table it needs, left its tables as drafts. They look like those of a plugin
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

Then deploy the upgrade alone, if it is not yet, and then the module. **That start puts the module's first tables in force.**
If any of those resources was closed on purpose, keep the module out and leave those rows in place.

## The test databases of z0 itself

To work on z0, start them with `docker compose up -d` (`compose.yaml`: PostgreSQL 18 on 127.0.0.1:5464 and PgBouncer in transaction mode on
127.0.0.1:6432, user and password z0). `Z0_TEST_PG` and `Z0_TEST_PGBOUNCER` name others. A test that needs one fails when it is down. The
gate, `bin/check`, is described in [contributing.md](contributing.md).
