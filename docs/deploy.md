# Deploy

Does it run already, at another host? [Take it over](operating.md#take-over-a-running-application). You need a server with Docker, a PostgreSQL 18, a mail server, and a proxy that ends TLS.

The example is `shop`, made by `z0 init shop` ([start](start.md)). Each version has a number: the image `shop:1`, then `shop:2`.

On one login the start warns that application SQL can change rules and flows.
For two logins create a new database by the steps below and bring the records over with your own export.

## The first version

Beside `.env.example` create private `.env.server`, one `NAME=value` per line without quotes.

| Variable | What it is |
|---|---|
| `DATABASE_URL` | business, e.g. `postgres://shop_business:password@db.example.com:5432/shop` |
| `Z0_CONTROL_DATABASE_URL` | control, another login on the same database |
| `PUBLIC_URL` | the address people open: `https://` and the name. Passkeys and API keys are of it: [before you change it](identity.md#an-application-that-moves-to-another-address) |
| `TRUSTED_PROXIES` | the addresses of the proxy, as the application sees them |
| `Z0_OWNER` | the email address of who owns the rules |
| `APP_KEK` | the key that seals the secrets: `openssl rand -hex 32`, once. Keep a copy apart from the backups: no other opens them ([to change it](operating.md#the-key-encryption-key)) |
| `SMTP_URL`, `MAIL_FROM` | the mail server and the sender, for the codes of the sign-in |

Has the database a certificate of its own, or its address a parameter? Then [two things more](operating.md#the-address-of-the-database).

Use a dedicated installer. Have the provider create it and set its password with `\password shop` in psql.

```sql
CREATE ROLE shop LOGIN CREATEDB CREATEROLE;
```

As that login, connected to postgres, run

```sql
CREATE DATABASE shop;
```

Choose three unused lower-case login names and distinct random passwords.
In `.env.installer` put `Z0_INSTALLER_DATABASE_URL` for that owner and `Z0_MIGRATOR_DATABASE_URL` for the third new login. Put the latter line alone in
`.env.migrator`. Keep both files private. The installer creates the roles. Only the migrator runs files.

```sh
docker build --tag shop:1 .
docker run --rm --env-file .env.server --env-file .env.installer shop:1 migrate platform
```

```sh
cat z0/migrations/*.sql | docker run --rm --interactive --env-file .env.migrator postgres:18 sh -c 'psql "$Z0_MIGRATOR_DATABASE_URL" -v ON_ERROR_STOP=1 -1'
```

```sh
docker run --detach --name shop-1 --restart unless-stopped --env-file .env.server --publish 127.0.0.1:8081:8080 shop:1
curl -fsS --retry 60 --retry-delay 1 --retry-all-errors http://127.0.0.1:8081/healthz
```

If it gives up, `docker logs shop-1` says why. Then point the proxy at `127.0.0.1:8081`. The owner opens `/forgot`, chooses a
password, and then [who may use](start.md#1-run-it) what is yours: nobody may before. A rule of your trial is not here: choose or save it again.

## Every version after it

Follow the application's `README.md` to add `due` to invoices (`*_due*.sql`). Keep the old version running.

**1. Build.**

```sh
docker build --tag shop:2 .
```

**2. Look before you switch.** The new version checks the live database without writing.

```sh
docker run --rm --env-file .env.server shop:2 check
```

```text
z0: check: every rule and flow in force fits, but the tables are not those of this program, and the start is refused until they are: column "due" of table "invoices" is missing
z0: check: protected database
z0: check: audit: the audit trail is not whole: "invoice" has a trigger that was made for other fields than it has now. To repair it, print audit.BusinessSQL on two logins or audit.SQL on one with these resources and apply it as a migration (`go run ./z0/trail`, where `z0 init` made the application, prints those of z0/schema): docs/audit.md, "What the start says"
```

| Exit code | What it means |
|---|---|
| 0 | every rule and flow in force fits, or the database is new |
| 1 | one does not: its line says what is gone. Repair it [first](#when-it-takes-two-releases) |
| 2 | it could not look: no connection, no right to read |

Stop on any nonzero exit. The [start checks more](operating.md#what-check-does-not-see).

**3. Check the last two files locally.**

```sh
(set -a; . ./.env; go run . migrate lint -n 2)
```

Review each finding. Both versions must work during the switch.

- **What adds goes before the switch,** as here: a table, a field that is `Optional()`, a new value of a status.
- **What takes away goes after it:** [a field that is dropped](#a-field-is-dropped), a table.
- **A field that must have a value takes two releases:** `Optional()` first, and required when every record has one. So does a new name:
  add the new field, copy the data, drop the old one.

**4. Back up,** and look whether its size is as expected. ([Every night too](operating.md#a-backup-every-day).)

```sh
docker run --rm --env-file .env.installer postgres:18 sh -c 'pg_dump --format=custom "$Z0_INSTALLER_DATABASE_URL"' > ../before-2.dump
```

**5. Install platform additions, then apply only new files.**

```sh
docker run --rm --env-file .env.server --env-file .env.installer shop:2 migrate platform
```

```sh
cat z0/migrations/*_due*.sql | docker run --rm --interactive --env-file .env.migrator postgres:18 sh -c 'psql "$Z0_MIGRATOR_DATABASE_URL" -v ON_ERROR_STOP=1 -1'
```

If `cat` finds no file, the exit is still 0: in a pipeline, `set -o pipefail`. A file that begins with `-- atlas:txmode none`
goes alone and without the `-1` ([why](schema.md#5-migrations-and-the-check-at-start)).

**6. Look again,** for an owner may have changed a rule meanwhile. The tables fit now:

```sh
docker run --rm --env-file .env.server shop:2 check
```

**7. Switch.** Start the new version beside the old one:

```sh
docker run --detach --name shop-2 --restart unless-stopped --env-file .env.server --publish 127.0.0.1:8082:8080 shop:2
curl -fsS --retry 60 --retry-delay 1 --retry-all-errors http://127.0.0.1:8082/healthz
```

If it does not answer, `docker rm --force shop-2` takes it away. When it does, point the proxy at `127.0.0.1:8082`, then stop the old version:

```sh
docker stop -t 120 shop-1
```

Allow two minutes to drain. Keep one version running for mail and timers.
While both serve, keep rules compatible with both.

**Upgrade z0** [together](operating.md#upgrades). Read [Database](../CHANGELOG.md) before step 4.
After a PostgreSQL major upgrade run `migrate platform` before starting. PostgreSQL can print a stored definition differently.

## When it takes two releases

### A field is dropped

A rule that names a field that is gone lets nobody in. So the rules go first, then the code, and the column last. You have taken `note` out of the invoice:

```sh
docker build --tag shop:3 .
docker run --rm --env-file .env.server shop:3 check
```

```text
the table "who-may-use-invoices" of "invoice", version 3f0c9b1e-6d0a-4c55-9f0e-1b2a7c8d9e10 in force: /rows/0/when/all/1/field: unknown_path: "note" is not a field of the record
z0: check: protected database
```

**The rules.** An owner puts a version of that table in force that does not name `note`, on the screen under System, Rules. The version that runs works with it. A
flow the same; a run on an older version of a flow has to end, by itself or by a person. Then `check` is 0:

```sh
docker run --rm --env-file .env.server shop:3 check
```

**The code.** Switch as in step 7, and **do not apply the migration that drops the column yet**: the version that runs reads it. The new one starts without it
and warns. (Make a required field `Optional()` in a release before, or no record can be written.)

```sh
docker run --detach --name shop-3 --restart unless-stopped --env-file .env.server --publish 127.0.0.1:8083:8080 shop:3
curl -fsS --retry 60 --retry-delay 1 --retry-all-errors http://127.0.0.1:8083/healthz
```

```sh
docker stop -t 120 shop-2
```

**The column,** when you will not go back. This loses the data:

```sh
docker run --rm --env-file .env.installer postgres:18 sh -c 'pg_dump --format=custom "$Z0_INSTALLER_DATABASE_URL"' > ../before-the-drop.dump
```

```sh
cat z0/migrations/*_drop*.sql | docker run --rm --interactive --env-file .env.migrator postgres:18 sh -c 'psql "$Z0_MIGRATOR_DATABASE_URL" -v ON_ERROR_STOP=1 -1'
```

An action goes the same way. [A resource, or a value of a status](operating.md#taking-away-a-resource-or-a-value-of-a-status), needs a step more.

### A handler needs a row

`check` and the start warn of missing `Needs`. Writes fail until an owner admits them. A missing platform need stops the start.

### A plugin is added

New resources start closed. Only z0 modules bring [first tables](plugins.md#the-first-tables-of-a-plugin).

## The way back

For a rollback between protected versions ask the earlier one whether it fits before switching.
A rule saved with a `title` is not read by v0.14.1 or an earlier one: after a rollback that table refuses everybody, an owner too. Before a rollback put a version without titles in force.

```sh
docker run --rm --env-file .env.server shop:2 check
```

`the app has no resource`, in the line of the table of that resource, is harmless for a resource only the new version has.
A missing table or column needs the [backup](operating.md#a-backup-every-day). For an extra column, a function or a trigger
[make the tables fit](operating.md#the-tables-of-a-newer-version). An owner can repair a rule or a flow while the newer version runs.
Restore the [rules of a removed resource](operating.md#taking-away-a-resource-or-a-value-of-a-status) before switching back.
Some things [do not go back](operating.md#what-does-not-go-back).
