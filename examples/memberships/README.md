# memberships

Teams, memberships and the docs of a team: who belongs where is data of the app, and who may read, write, delete and restore a doc is data too, a table that counts the memberships of whoever asks. [docs/who-is-who.md](../../docs/who-is-who.md) shows and explains it.

**It starts closed**: nobody may use a team or a doc, `admin` neither, until an owner has put a rule in force ([how](../../docs/policy.md)). This example has no screens, so an owner sends requests; its tests do, as `admin`, for every rule of that page.

It runs on PostgreSQL: set `DATABASE_URL`, run `z0 migrate` for its tables, then `Z0_OWNER=admin MEMBERSHIPS_DEV_LOGIN=1 go run .` and send `Authorization: Bearer admin` or `Bearer mona` (the trial login serves this machine only and never behind a proxy). With those rules in force, a delete or restore the table refuses is 403 with `decision` and `row` when the caller can get the record, 404 when they cannot. `go test .` runs every case of the page.
