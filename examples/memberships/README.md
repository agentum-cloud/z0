# memberships

Teams, memberships and the docs of a team: who belongs where is data of the app, and who may read, write, delete and restore a doc is data too: `policy/seed.json` holds the decision tables (a team table for the docs), put in force at the first start. [docs/who-is-who.md](../../docs/who-is-who.md) explains it.

It runs on PostgreSQL (the memory store does not run the seed): set `DATABASE_URL`, run `z0 migrate` for its tables, then `MEMBERSHIPS_DEV_LOGIN=1 go run .` and send `Authorization: Bearer admin` or `Bearer mona` (the trial login serves this machine only and never behind a proxy). A delete or restore the table refuses is 403 with `decision` and `row` when the caller can get the record, 404 when they cannot. `go test .` runs every case of the page.
