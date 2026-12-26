# Who is who

Mona manages team 7. Where does z0 keep that? It does not: z0 has no users, teams or roles. Who belongs where is data of your
application, and your table reads it. The code below is `examples/memberships`, and its test runs every case this page names.

## The words

- **Actor**: the id of whoever acts. A write stamps it in `created_by`, and a row reads it as `$actor.id`. With `contrib/identity` one account is one ID.
  A person's sign-in at another provider acts as that account's id too, once the person linked it (`id.Linked`, [identity.md](identity.md), "Sign-in through another provider"), never as the provider's `sub`.
- **Principal**: what a verified token says about the caller, the actor and more (`z0.PrincipalFrom`).
- **Kind** of a principal: `person` (signed in with their own login), `agent` (an AI acting for a person, with a key that person made),
  `service` (a script or a job) or `unknown` (never a person). The issuer of the token sets it, not the caller
  ([auth.md](auth.md), "Who is calling").
- **Key**: a token a person mints for a script or an agent. It has the kind agent or service ([identity.md](identity.md)).
- **Chain**: when an agent acts for a person, `Actor` is the person and `Via` is the agent (`$actor.via`). The agent has the rights of
  the person cut to its scopes, no more, as long as no row rewards the delegation: a row that reads the delegation (the kind, `$actor.via`, the
  token's kind or scopes, the writers, or a count over them) can give the agent what the person lacks, and so can a deny row on
  `$request.kind eq person`; that is your table's choice. A standing agent (a
  `client_credentials` token) has its own account's rights, whoever asks it ([auth.md](auth.md), "Who is calling").
- **Empty actor**: a request with no sign-in, or a handler's own write (kind `z0.KindUnknown`, told by `$request.handler`). A row that allows needs `$actor.present` true, so that no request with no user is let in by it.
  `serve` refuses to listen outside loopback while a table lets it in ([auth.md](auth.md), "A table that lets a request with no user in").

## Roles are not in the core

A membership is a resource of your app: a user, a team and a role. The policy is data (`policy/seed.json`): the table of `Doc`
(`team-doc`, rows `members` and `managers`) says "an active member of the team this doc names
reads and writes it, an active manager of that team deletes and restores it". It counts the memberships in an input and its row asks for one:

```json
"inputs": [{"name": "member", "value": {"count": {"resource": "membership", "where": {"all": [
  {"field": "team_id", "eq": {"ref": "$record.team_id"}}, {"field": "user", "eq": {"ref": "$actor.id"}}, {"field": "active", "eq": true}]}}}}],
"rows": [{"key": "members", "then": {"effect": "allow"}, "when": {"all": [
  {"field": "$request.action", "in": ["create", "get", "list", "patch", "update"]},
  {"field": "$input.member", "gte": 1}, {"field": "$actor.present", "eq": true}]}}]
```

A list and a get run the count as one correlated subquery, so a doc the actor may not see is neither counted, filtered nor ordered
([policy-reference.md](policy-reference.md#the-record-in-an-aggregate), "The record in an aggregate"). Admin is the literal actor `admin`, a shortcut of this demo: a hand table of the seed.

```go
// Package schema declares the resources of the memberships application.
package schema

import "github.com/agentum-cloud/z0"

// Team groups users. A signed-in actor reads teams (a reference to a team is checked by reading it as the actor); only "admin" changes them:
// the tables team-admin of policy/seed.json say so.
type Team struct{ z0.Schema }

// Fields lists the fields of a team.
func (Team) Fields() []z0.Field { return []z0.Field{z0.String("name").MaxLen(100)} }

// Membership says that a user belongs to a team, as a member or a manager. Setting active to false ends it at once. Only "admin" reads or
// changes it. A literal admin is a shortcut of this demo; a real application keeps who may administer in its own data.
type Membership struct{ z0.Schema }

// Fields lists the fields of a membership.
func (Membership) Fields() []z0.Field {
	return []z0.Field{
		z0.String("user").MaxLen(100).Filter(),
		z0.Enum("role").Values("member", "manager").Default("member").Optional(),
		z0.Bool("active").Default(true).Optional().Filter(),
	}
}

// Edges names the team of a membership.
func (Membership) Edges() []z0.Edge { return []z0.Edge{z0.To("team", Team{})} }
```

```go
package schema

import "github.com/agentum-cloud/z0"

// Doc is a document of a team. Who reads, writes, deletes and restores it is data: the team table of policy/seed.json.
type Doc struct{ z0.Schema }

// Fields lists the fields of a doc.
func (Doc) Fields() []z0.Field { return []z0.Field{z0.String("title").MaxLen(200)} }

// Edges names the team of a doc.
func (Doc) Edges() []z0.Edge { return []z0.Edge{z0.To("team", Team{})} }
```

`main.go` runs it on PostgreSQL, with a trial login of two users (bearer `admin` or `mona`, both persons) only when `MEMBERSHIPS_DEV_LOGIN` is set, for a caller on this
machine and never behind a reverse proxy, where every caller looks local. A real application puts `z0.WithAuth` there ([auth.md](auth.md)); the tables do not change. The test has
ann in teams A and B, bob in A, mona managing A:

- A member reads and writes the docs of her teams. A doc of another team answers 404, and a list leaves it out; so does a team that is only called the same.
- A member who is not a manager cannot delete or restore (the doc is not there for that, 404); the manager can. A manager of A cannot touch a doc of B (404).
- A patch that moves a doc to another team is judged on both teams.
- An agent acting for ann (`Via` set) is allowed exactly as ann, and no further.
- The empty actor is refused everywhere, and the app passes the closed start.

## Which tool, when

| Use this | When |
|---|---|
| A membership resource, read by the table | The app decides who belongs where, and it changes at runtime. The default. |
| A token claim (`PrincipalFrom`, `Claims`), read by a hook or a middleware | Your identity provider already holds a coarse role or group (`groups`, `org_id`) and you trust its token ([auth.md](auth.md)); a row reads the kind, the scopes and `amr` of the token, not a claim of your own. |
| Token scopes | A token is limited to some actions whoever carries it: a key for a script, an agent ([policy-reference.md](policy-reference.md), "Scopes"). |

## The leaver

A token of an identity provider lives until it expires, often 60 to 90 minutes, after the person has left. The table reads the
memberships at each request, so a membership set `active: false` ends access with the next one. Keep the flag on the membership,
or on your own user resource.

## Limits

- A membership with no team, or a doc with no team, matches nothing: nobody reads that doc.
- A reference to a team is checked by reading it as the actor, so the team table lets every signed-in actor read.
