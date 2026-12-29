# contrib/audit: the trail of every committed write

A module of its own (`github.com/agentum-cloud/z0/contrib/audit`). Every committed write of a resource leaves one row of `audits` in its own transaction, written by a trigger this module prints; the guide is `docs/audit.md`.

Tagged with each minor release of z0, and by itself for a fix. A name may change in any minor release, with a line in the CHANGELOG, and no clock runs for it until v1.0.0 ([stability](../../docs/stability.md)).

```go
z0.Run(schema.All, append([]z0.Option{audit.Plugin(audit.Of(schema.All, "note"))}, myOptions...)...)
```

```go
sql, err := audit.SQL(schema.All, "note") // the one function and a trigger per stored resource, but note: a migration file
```

- `audit.Audit` is the resource `audit` (table `audits`): Immutable, and read by the owners alone until a row of the policy opens it to others. `audit.Plugin()` makes the
  handler `audit`, whose `Only` claims the create, the delete and the erase of an audit row, so no request writes or erases the trail; core's
  retention pass deletes and erases it as that handler (`z0.data.keep_for@audit`, `z0.data.erase_after@audit`).
- `audit.SQL(rs, off...)` prints `z0_audit()` and, for each stored resource of `rs` but `audit` and the names in `off`, an `AFTER INSERT OR UPDATE OR DELETE`
  row trigger (the DELETE is an erase: it masks the trail of the record to names). The fields stored are the resource's declared ones; a Secret or Digest field the write changed (core's announcement names it), a field the policy hides from some reader and every field
  of a write core did not announce (raw SQL, a Part parent's bump) are `{"changed":true}`, never a value. Of a record that the rules keep from its writer the row has the values they sent and the side they saw.
- The writes that skip core's `commit` are not announced: a decision table put in force, the redaction stamp, the purge. Their rows name the fields only.

- Each start warns of a resource whose trigger is missing, off or not as `audit.SQL` prints it. `audit.Plugin(audit.Of(schema.All, "note"))` says which resources the trail is of, and `audit.Required()` refuses the start instead.
  Missing module triggers for people, clients and settings remain warnings at startup and in `check`.

## Tests

`cd contrib/audit && go test ./...`; they need PostgreSQL (`Z0_TEST_PG`, default `127.0.0.1:5464`) and fail without it.
