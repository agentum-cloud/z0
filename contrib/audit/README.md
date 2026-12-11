# contrib/audit: the trail of every committed write

A module of its own (`github.com/agentum-cloud/z0/contrib/audit`), Experimental until a tag. Every committed write of a resource leaves one row
of `audits` in its own transaction, written by a trigger this module prints; the guide is `docs/audit.md`.

```go
_, plugin := audit.New()
z0.Run(schema.All, append([]z0.Option{plugin}, myOptions...)...)
```

```go
sql, err := audit.SQL(schema.All, "note") // the one function and a trigger per stored resource, but note: a migration file
```

- `audit.Audit` is the resource `audit` (table `audits`): Immutable, closed until a row of the policy opens it. `audit.New()` makes the
  handler `audit`, whose `Only` claims the create and the delete of an audit row, so no request writes or erases the trail.
- `audit.SQL(rs, off...)` prints `z0_audit()` and, for each stored resource of `rs` but `audit` and the names in `off`, an `AFTER INSERT OR UPDATE`
  row trigger. The fields stored are the resource's declared ones; a Secret or Digest field, a field the policy hides on the record and every field
  of a write core did not announce (raw SQL, a Part parent's bump) are `{"changed":true}`, never a value.
- The writes that skip core's `commit` are not announced: a decision table put in force, the redaction stamp, the purge. Their rows name the fields only.

## Tests

`cd contrib/audit && go test ./...`; they need PostgreSQL (`Z0_TEST_PG`, default `127.0.0.1:5464`) and fail without it.
