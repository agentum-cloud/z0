# memberships

Teams, memberships and the docs of a team: who belongs where is data of the app, and who may read, write, delete and restore a doc is data too: `policy/seed.json` holds the decision tables (the template `z0/team` for the docs), put in force at the first start. [docs/who-is-who.md](../../docs/who-is-who.md) explains it.

It runs on PostgreSQL (the memory store does not run the seed): set `DATABASE_URL`, run `z0 migrate` for its tables and `go run github.com/agentum-cloud/z0/contrib/policy/cmd/z0policy migrations | psql "$DATABASE_URL"` for the SQL of the policy module, then `MEMBERSHIPS_DEV_LOGIN=1 go run .` and send `Authorization: Bearer admin` or `Bearer mona` (the trial login serves this machine only and never behind a proxy). `go test .` runs every case of the page.
