# z0casbin: a Casbin enforcer as a z0 rule

```go
func (Doc) Policy() z0.Rule { return z0casbin.Rule(enforcer) }
```

`Rule` asks `enforcer.Enforce(actor, resource, op)`: the resource is its singular name (`doc`) and the op is one of `get`,
`list`, `create`, `replace`, `patch`, `delete`, `restore`. A yes allows every record, a no refuses (403), and an error of the
enforcer refuses and is logged. A yes on `get` allows every record, deleted ones too when the get asks for them (the
Casbin request does not say that it does). The answer is for the whole resource; to narrow it to rows, ask the enforcer in a rule of
your own and return `z0.Allow(z0.Eq(...))` (see the doc comment of `Rule` and `docs/policy.md`).

A z0 rule runs inside the transaction and may run again on a serialization failure, so keep the Casbin policy in memory and
use no watcher or adapter that calls a service from the enforcer.

This is a module of its own (`github.com/agentum-cloud/z0/contrib/casbin`) so that z0 does not depend on Casbin. Its
third-party modules: `github.com/casbin/casbin/v2` v2.135.0 (Apache-2.0), `github.com/casbin/govaluate` v1.3.0 (MIT),
`github.com/bmatcuk/doublestar/v4` v4.6.1 (MIT), besides those of z0 (see `THIRD_PARTY.md` at the root).
