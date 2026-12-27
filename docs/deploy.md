# Deploy

Your application runs on your own machine. This page puts it on a server, and later puts a new version in the place of the one that runs, so that
nobody is shut out and nothing is lost. You need a server with Docker, a PostgreSQL 18, a mail server, and a proxy that ends TLS.

The example is `shop`, made by `z0 init shop` ([start](start.md)). Each version has a number: the image `shop:1`, then `shop:2`.

## The first version

Make a file `.env.server` beside `.env.example`. It holds secrets, and git and the image leave it out. One `NAME=value` to a line, with no quotes: Docker
takes them for a part of the value. `.env.example` says more of each.

| Variable | What it is |
|---|---|
| `DATABASE_URL` | the PostgreSQL: `postgres://shop:password@db.example.com:5432/shop` |
| `PUBLIC_URL` | the address people open: `https://` and the name |
| `TRUSTED_PROXIES` | the addresses of the proxy, as the application sees them |
| `Z0_OWNER` | the email address of who owns the rules |
| `APP_KEK` | the key that seals the secrets: `openssl rand -hex 32`, once. Keep a copy apart from the backups: no other key opens them |
| `SMTP_URL`, `MAIL_FROM` | the mail server and the sender, for the codes of the sign-in |

Build the image, make the tables (z0 writes the SQL and never runs it), and start:

```sh
docker build --tag shop:1 .
```

```sh
cat z0/migrations/*.sql | docker run --rm --interactive --env-file .env.server postgres:18 sh -c 'psql "$DATABASE_URL" -v ON_ERROR_STOP=1 -1'
```

```sh
docker run --detach --name shop-1 --restart unless-stopped --env-file .env.server --publish 127.0.0.1:8081:8080 shop:1
curl --fail --silent --show-error --retry 60 --retry-delay 1 --retry-all-errors http://127.0.0.1:8081/healthz
```

The last line waits until the application answers. If it gives up, `docker logs shop-1` says why. Then point the proxy at `127.0.0.1:8081`, and let the
owner open `/forgot` and choose a password.

## Every version after it

You changed a resource, and wrote its migration with the commands of the application's `README.md`. Here the invoice has got the date it is `due`, and the
files are `*_due*.sql`. The version that runs goes on serving until the last step.

**1. Build.**

```sh
docker build --tag shop:2 .
```

**2. Look before you switch.** The new version reads the live database and says what of it would not work any more. It writes nothing and starts nothing:

```sh
docker run --rm --env-file .env.server shop:2 check
```

| Exit code | What it means |
|---|---|
| 0 | the new version fits every rule and flow in force; or the database is new, and `check` says so |
| 1 | it does not. A line for each thing says the rule or the flow, its version and the name that is gone. Repair it [first](#when-it-takes-two-releases) |
| 2 | it could not look: no connection, no right to read, a table or a column that is missing, a wrong variable. This is never a yes |

In a pipeline, let any code but 0 stop the deploy. `DATABASE_URL` may be that of a role that can only read.

**3. Read what the migration does to the data.** On your own machine; `-n 2` judges the last two files, those you wrote now:

```sh
(set -a; . ./.env; go run . migrate lint -n 2)
```

It is silent when nothing is lost. The old version works on the new tables for a while, so:

- **What adds goes before the switch,** as here: a table, a field that is `Optional()`, a new value of a status.
- **What takes away goes after it:** [a field that is dropped](#a-field-is-dropped), a table, a value.
- **A field that must have a value takes two releases:** `Optional()` first, and required when every record has one. A new name for a field too:
  add the new one, copy the data, then drop the old one.

**4. Back up,** and look whether the file is as large as you expect:

```sh
docker run --rm --env-file .env.server postgres:18 sh -c 'pg_dump --format=custom "$DATABASE_URL"' > before-2.dump
```

**5. Migrate,** the new files alone. All of it happens or nothing:

```sh
cat z0/migrations/*_due*.sql | docker run --rm --interactive --env-file .env.server postgres:18 sh -c 'psql "$DATABASE_URL" -v ON_ERROR_STOP=1 -1'
```

A file that begins with `-- atlas:txmode none` goes alone and without the `-1` ([why](schema.md#5-migrations-and-the-check-at-start)).

**6. Look again.** An owner may have changed a rule meanwhile:

```sh
docker run --rm --env-file .env.server shop:2 check
```

**7. Switch.** Start the new version beside the old one:

```sh
docker run --detach --name shop-2 --restart unless-stopped --env-file .env.server --publish 127.0.0.1:8082:8080 shop:2
curl --fail --silent --show-error --retry 60 --retry-delay 1 --retry-all-errors http://127.0.0.1:8082/healthz
```

If it does not answer, `docker logs shop-2` says why, `docker rm --force shop-2` takes it away, and the old one still serves. When it answers, point the
proxy at `127.0.0.1:8082`, and only then stop the old version:

```sh
docker stop --time 120 shop-1
```

- **Give it these two minutes.** It ends the requests, the mails and the flows it is at. What a version leaves that is killed earlier is done a second time.
- **Keep one version up at all times.** The timers of flows, the schedules, the mail and every other handler run inside the program: while none is up, nothing
  of it happens.
- **While both run, put no rule in force that names what only the new one knows.** It closes the resource on the old one.

**An upgrade of z0** is a release like any other. Read "Database" in its [changelog](../CHANGELOG.md) before: where the old release does not run on the new
tables, stop the old version before step 4. From v0.7.0 or before, read [Upgrades](operating.md#upgrades) too.

## When it takes two releases

### A field is dropped

A rule that names a field the application has not any more lets nobody in. So the rules go first, then the code, and the column last. You have taken
`note` out of the invoice:

```sh
docker build --tag shop:3 .
docker run --rm --env-file .env.server shop:3 check
```

```text
the table "invoices" of "invoice", version 3f0c9b1e-6d0a-4c55-9f0e-1b2a7c8d9e10 in force: /rows/0/when: unknown_name: unknown_path at /all/1/field: "note" is not a field of the record
```

**The rules.** An owner puts a version of that table in force that does not name `note`, on the screen under System, Rules. The version that runs works with it. A
flow the same; a run on an older version of a flow has to end, by itself or by a person. Look until the answer is 0:

```sh
docker run --rm --env-file .env.server shop:3 check
```

**The code.** Switch as in step 7, and **do not apply the migration that drops the column yet**: the version that runs reads it. The new one starts without it
and warns. (A field that was required is made `Optional()` in a release before this one, or no record can be written.)

```sh
docker run --detach --name shop-3 --restart unless-stopped --env-file .env.server --publish 127.0.0.1:8083:8080 shop:3
curl --fail --silent --show-error --retry 60 --retry-delay 1 --retry-all-errors http://127.0.0.1:8083/healthz
```

```sh
docker stop --time 120 shop-2
```

**The column,** when you are sure that you do not go back. This loses the data:

```sh
docker run --rm --env-file .env.server postgres:18 sh -c 'pg_dump --format=custom "$DATABASE_URL"' > before-the-drop.dump
```

```sh
cat z0/migrations/*_drop*.sql | docker run --rm --interactive --env-file .env.server postgres:18 sh -c 'psql "$DATABASE_URL" -v ON_ERROR_STOP=1 -1'
```

An action or a value of a status goes the same way. **A resource** has a table of rules of its own, and no owner can take that away. Whoever runs the database does,
right before the switch, for it closes the resource at once (here `receipt`):

```sql
UPDATE decisions SET deleted_at = now() WHERE resource = 'receipt' AND deleted_at IS NULL;
```

### A handler needs a row

A version whose handler lists a `Need` that no rule in force meets does not start, and the version that runs refuses a rule for a handler it does not know:

1. Release the handler with no `Needs`.
2. An owner puts the table with its row in force.
3. Release the `Needs`. `check` is 0 when the row is there.

### A plugin is added

One release: a plugin that is new, or that gains a resource, brings the first rules of its own resources, and `check` counts them
([more](plugins.md#the-first-tables-of-a-plugin)). It is two when z0 is upgraded [from v0.7.0 or before](operating.md#upgrades): the upgrade alone, then the plugin.
A new resource of your own takes one, and is closed until an owner puts its rule in force.

## The way back

Before step 5 nothing has happened. After it, ask the old version whether it fits what is there now:

```sh
docker run --rm --env-file .env.server shop:2 check
```

- **0, and the migrations only added:** switch to the old image as in step 7. What people wrote meanwhile stays.
- **1:** a rule or a flow in force names what only the new version knows. An owner puts the version before it in force again, then as above.
- **A migration took something away:** only the backup has it, and everything written since the backup is lost. Stop the application, make a new, empty
  database, name it in `DATABASE_URL`, and keep the old one. Then start the old version on this:

```sh
docker run --rm --interactive --env-file .env.server postgres:18 sh -c 'pg_restore --exit-on-error --no-owner --dbname "$DATABASE_URL"' < before-the-drop.dump
```

What does not go back: a mail that was sent, a call that a flow made, the rules after a change of `Z0_OWNER`, the first rules of a plugin that was added, and
what was sealed with [a new key](operating.md#the-key-encryption-key).

## What `check` does not see

The start also refuses tables that [do not match the program](schema.md#the-check-at-start), a rule that lets a visitor in where nobody signs in, a new owner whose
account cannot be one, and what a plugin asks of its own data. The new version then does not answer, and you do not switch.
