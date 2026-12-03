# relations

The relations of [docs/relations.md](../../docs/relations.md): an edge, a join resource and a tenant kept together by data. Who may do what is `policy/seed.json` (the template `z0/owner-only` for the four edge resources, two hand tables for `Client` and `Job`), put in force at the first start. It runs on PostgreSQL: the memory store does not run the seed. `go test .` makes a database of its own on the PostgreSQL of `Z0_TEST_PG` (default `127.0.0.1:5464`) and is skipped when none answers.
