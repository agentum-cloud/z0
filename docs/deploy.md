# Deploy

This page puts your application on a server, and each new version in its place, with nobody shut out and nothing lost. Does it run already, at another host? [Take it over](operating.md#take-over-a-running-application). You need a server with Docker, a PostgreSQL 18, a mail server, and a proxy that ends TLS.

The example is `shop`, made by `z0 init shop` ([start](start.md)). Each version has a number: the image `shop:1`, then `shop:2`.

## The first version

Make a file `.env.server` beside `.env.example`. It holds secrets, and git and the image leave it out. One `NAME=value` to a line, with no quotes: Docker
takes them for a part of the value. `.env.example` says more of each.

| Variable | What it is |
|---|---|
| `DATABASE_URL` | the PostgreSQL: `postgres://shop:password@db.example.com:5432/shop` |
| `PUBLIC_URL` | the address people open: `https://` and the name. Passkeys and API keys are of it: [before you change it](identity.md#an-application-that-moves-to-another-address) |
| `TRUSTED_PROXIES` | the addresses of the proxy, as the application sees them |
| `Z0_OWNER` | the email address of who owns the rules |
| `APP_KEK` | the key that seals the secrets: `openssl rand -hex 32`, once. Keep a copy apart from the backups: no other opens them ([to change it](operating.md#the-key-encryption-key)) |
| `SMTP_URL`, `MAIL_FROM` | the mail server and the sender, for the codes of the sign-in |

Has the database a certificate of its own, or its address a parameter? Then [two things more](operating.md#the-address-of-the-database).

Build the image, make the tables, and start:

```sh
docker build --tag shop:1 .
```

```sh
cat z0/migrations/*.sql | docker run --rm --interactive --env-file .env.server postgres:18 sh -c 'psql "$DATABASE_URL" -v ON_ERROR_STOP=1 -1'
```

```sh
docker run --detach --name shop-1 --restart unless-stopped --env-file .env.server --publish 127.0.0.1:8081:8080 shop:1
curl -fsS --retry 60 --retry-delay 1 --retry-all-errors http://127.0.0.1:8081/healthz
```

If the last line gives up, `docker logs shop-1` says why. Then point the proxy at `127.0.0.1:8081`. The owner opens `/forgot`, chooses a
password, and then [who may use](start.md#1-run-it) what is yours: nobody may before. A rule of your trial is not here: choose or save it again.

## Every version after it

You wrote the migration with the commands of the application's `README.md`. Here the invoice has got the date it is `due`, and the files are `*_due*.sql`.
The version that runs goes on serving until the last step.

**1. Build.**

```sh
docker build --tag shop:2 .
```

**2. Look before you switch.** The new version reads the live database and says what of it would not work any more. It writes and starts nothing:

```sh
docker run --rm --env-file .env.server shop:2 check
```

| Exit code | What it means |
|---|---|
| 0 | every rule and flow in force fits, or the database is new. It sees no missing migration |
| 1 | it does not. A line for each thing says the rule or the flow, its version and the name that is gone. Repair it [first](#when-it-takes-two-releases) |
| 2 | it could not look: no connection or right to read, no table of the rules, a wrong variable |

In a pipeline, any code but 0 stops the deploy. `DATABASE_URL` may be that of a role that can only read. The start refuses
[a little more](operating.md#what-check-does-not-see) than `check` sees: then the new version does not answer, and you do not switch.

**3. Read what the migration does to the data.** On your own machine; `-n 2` judges the last two files, the new ones:

```sh
(set -a; . ./.env; go run . migrate lint -n 2)
```

Silence means that nothing is lost. The old version works on the new tables for a while:

- **What adds goes before the switch,** as here: a table, a field that is `Optional()`, a new value of a status.
- **What takes away goes after it:** [a field that is dropped](#a-field-is-dropped), a table.
- **A field that must have a value takes two releases:** `Optional()` first, and required when every record has one. So does a new name:
  add the new field, copy the data, drop the old one.

**4. Back up,** and look whether the file is as large as you expect. ([Every night too](operating.md#a-backup-every-day).)

```sh
docker run --rm --env-file .env.server postgres:18 sh -c 'pg_dump --format=custom "$DATABASE_URL"' > ../before-2.dump
```

**5. Migrate,** the new files alone. All of it happens or nothing:

```sh
cat z0/migrations/*_due*.sql | docker run --rm --interactive --env-file .env.server postgres:18 sh -c 'psql "$DATABASE_URL" -v ON_ERROR_STOP=1 -1'
```

If `cat` finds no file, the exit is still 0: in a pipeline, `set -o pipefail`. A file that begins with `-- atlas:txmode none`
goes alone and without the `-1` ([why](schema.md#5-migrations-and-the-check-at-start)).

**6. Look again,** for an owner may have changed a rule meanwhile:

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

- **Give it these two minutes** to end its requests, mails and flows. What it leaves is done a second time.
- **Keep one version up.** Timers, schedules and mail run inside the program: while none is up, nothing of it happens.
- **While both run, put no rule in force that names what only the new one knows.** It closes the resource on the old one.

**An upgrade of z0** is a release like any other: raise [every module](operating.md#upgrades), read "Database" in the [changelog](../CHANGELOG.md): where the old release does not run on the new
tables, stop it before step 4. From v0.7.0 or before, read [Upgrades](operating.md#upgrades) too.

## When it takes two releases

### A field is dropped

A rule that names a field that is gone lets nobody in. So the rules go first, then the code, and the column last. You have taken `note` out of the invoice:

```sh
docker build --tag shop:3 .
docker run --rm --env-file .env.server shop:3 check
```

```text
the table "who-may-use-invoices" of "invoice", version 3f0c9b1e-6d0a-4c55-9f0e-1b2a7c8d9e10 in force: /rows/0/when: unknown_name: unknown_path at /all/1/field: "note" is not a field of the record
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
docker run --rm --env-file .env.server postgres:18 sh -c 'pg_dump --format=custom "$DATABASE_URL"' > ../before-the-drop.dump
```

```sh
cat z0/migrations/*_drop*.sql | docker run --rm --interactive --env-file .env.server postgres:18 sh -c 'psql "$DATABASE_URL" -v ON_ERROR_STOP=1 -1'
```

An action goes the same way. [A resource, or a value of a status](operating.md#taking-away-a-resource-or-a-value-of-a-status), needs a step more.

### A handler needs a row

A version with a `Need` that no rule in force meets does not start, and the one that runs refuses a rule for a handler it does not know:

1. Release the handler with no `Needs`.
2. An owner puts the table with its row in force.
3. Release the `Needs`. `check` is 0 when the row is there.

### A plugin is added

One release: a plugin that is new, or gains a resource, brings [the first rules](plugins.md#the-first-tables-of-a-plugin) of its own resources, and `check` counts
them. Two when z0 is upgraded [from v0.7.0 or before](operating.md#upgrades): the upgrade alone, then the plugin. A new resource of your own takes one, and is
closed until an owner has chosen who may use it.

## The way back

Before step 5 nothing has happened. After it, ask the old version whether it fits what is there now (one made with z0 v0.8.0 or before has no `check`, and says 2):

```sh
docker run --rm --env-file .env.server shop:2 check
```

- **`the app has no resource`, in the line of the table of that resource,** which only the newer version has: this closes nothing of the old one. Leave it.
- **Any other line:** while the newer version still runs, an owner puts a version in force that does not name what the old one lacks.
- **Nothing else, and the migrations only added:** switch to the old image as in step 7. What people wrote stays. Did you take a resource away? Give
  its rules [back first](operating.md#taking-away-a-resource-or-a-value-of-a-status), or it stays closed, and `check` does not say so.
- **A migration took something away:** only the backup has it, and everything written since is lost. Stop the application, [restore](operating.md#a-backup-every-day)
  `../before-the-drop.dump` into a new, empty database, and start the old version on it.

What does not go back: a mail that was sent and a call that a flow made, and after a restore those since the backup are made **again**; the rules after a change of
`Z0_OWNER`; the first rules of a plugin that was added; and what was sealed with [a new key](operating.md#the-key-encryption-key).
