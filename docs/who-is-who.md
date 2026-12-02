# Who is who

Mona manages team 7. Where does z0 keep that? It does not: z0 has no users, teams or roles. Who belongs where is data of your
application, and your rule reads it. The code below is `examples/memberships`, and its test runs every case this page names.

## The words

- **Actor**: the id of whoever acts. A write stamps it in `created_by`, and a rule reads it as `req.Actor`.
- **Principal**: what a verified token says about the caller, the actor and more (`z0.PrincipalFrom`).
- **Kind** of a principal: `person` (signed in with their own login), `agent` (an AI acting for a person, with a key that person made),
  `service` (a script or a job) or `unknown` (never a person). The issuer of the token sets it, not the caller
  ([auth.md](auth.md), "Who is calling").
- **Key**: a token a person mints for a script or an agent. It has the kind agent or service ([identity.md](identity.md)).
- **Chain**: when an agent acts for a person, `Actor` is the person and `Via` is the agent (`req.Via`). The agent has the rights of
  the person, no more.
- **Empty actor**: a request with no sign-in, or z0's own work (kind `z0.KindSystem`). Write `if req.Actor == "" { return z0.Deny(), nil }` first in every rule.
  `serve` refuses to listen outside loopback while a rule lets it in ([auth.md](auth.md), "A rule that lets a request with no user in").

## Roles are not in the core

A membership is a resource of your app: a user, a team and a role. The rule of `Doc` reads the memberships of the actor through
the `Reader` and turns them into a scope, `In("team_id", ...)`. Admin is the literal actor `admin`, a shortcut of this demo.

```go
// Package schema declares the resources of the memberships application.
package schema

import (
	"context"

	"github.com/agentum-cloud/z0"
)

// Admin is a rule to embed in a resource: only the actor "admin" reads or changes it. A literal admin is a shortcut of this demo;
// a real application keeps who may administer in its own data, as Doc does for teams.
type Admin struct{}

// Policy lets "admin" through and refuses everybody else, the empty actor too.
func (Admin) Policy() z0.Rule {
	return func(_ context.Context, _ z0.Reader, req z0.Request) (z0.Decision, error) {
		if req.Actor == "admin" {
			return z0.Allow(), nil
		}
		return z0.Deny(), nil
	}
}

// Team groups users. A signed-in actor reads teams (a reference to a team is checked by reading it as the actor); only "admin" changes them.
type Team struct{ z0.Schema }

// Policy is the rule of Team.
func (Team) Policy() z0.Rule {
	return func(_ context.Context, _ z0.Reader, req z0.Request) (z0.Decision, error) {
		if req.Actor == "admin" || (req.Actor != "" && (req.Op == z0.OpGet || req.Op == z0.OpList)) {
			return z0.Allow(), nil
		}
		return z0.Deny(), nil
	}
}

// Fields lists the fields of a team.
func (Team) Fields() []z0.Field { return []z0.Field{z0.String("name").MaxLen(100)} }

// Membership says that a user belongs to a team, as a member or a manager. Setting active to false ends it at once.
type Membership struct {
	z0.Schema
	Admin
}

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

import (
	"context"

	"github.com/agentum-cloud/z0"
)

// Members is a rule to embed in a resource that has a team: the actor reads and writes the records of the teams they are an active
// member of, and deletes and restores those of the teams they manage. The rule reads the memberships through the Reader, as they are, whatever
// the rule of Membership says.
type Members struct{}

// Policy is the rule of Members.
func (Members) Policy() z0.Rule {
	return func(_ context.Context, r z0.Reader, req z0.Request) (z0.Decision, error) {
		if req.Actor == "" {
			return z0.Deny(), nil
		}
		ms, err := r.List("membership", 200, z0.Eq("user", req.Actor), z0.Eq("active", true))
		if err != nil {
			return z0.Deny(), err // an error of the Reader is not a refusal: it is returned as it is
		}
		var teams, managed []any
		for _, m := range ms {
			teams = append(teams, m["team_id"])
			if m["role"] == "manager" {
				managed = append(managed, m["team_id"])
			}
		}
		if req.Op == z0.OpDelete || req.Op == z0.OpRestore { // a member cannot undo what a manager deleted
			teams = managed
		}
		if len(teams) == 0 {
			return z0.Deny(), nil
		}
		return z0.Allow(z0.In("team_id", teams...)), nil
	}
}

// Doc is a document of a team.
type Doc struct {
	z0.Schema
	Members
}

// Fields lists the fields of a doc.
func (Doc) Fields() []z0.Field { return []z0.Field{z0.String("title").MaxLen(200)} }

// Edges names the team of a doc.
func (Doc) Edges() []z0.Edge { return []z0.Edge{z0.To("team", Team{})} }
```

`main.go` runs it with a dev login of two users read from a header, for a caller on this machine only, and never behind a reverse proxy, where every caller looks local. A real application puts
`z0.WithAuth` there ([auth.md](auth.md)); the rules do not change. The test has ann in teams A and B, bob in A, mona managing A:

- A member reads and writes the docs of her teams. A doc of another team answers 404, and a list leaves it out.
- A member who is not a manager cannot delete or restore (403); the manager can. A manager of A cannot touch a doc of B (404).
- An agent acting for ann (`Via` set) is allowed exactly as ann, and no further.
- The empty actor is refused everywhere, and the app passes the closed start.

## Which tool, when

| Use this | When |
|---|---|
| A membership resource, read by the rule | The app decides who belongs where, and it changes at runtime. The default. |
| A token claim (`PrincipalFrom`, `Claims`) | Your identity provider already holds a coarse role or group (`groups`, `org_id`) and you trust its token ([auth.md](auth.md)). |
| Token scopes | A token is limited to some actions whoever carries it: a key for a script, an agent ([policy.md](policy.md), "Scopes"). |
| Casbin (`contrib/casbin`) | A team already writes its rules as a Casbin model ([policy.md](policy.md), "Another engine"). |

## The leaver

A token of an identity provider lives until it expires, often 60 to 90 minutes, after the person has left. The rule reads the
memberships at each request, so a membership set `active: false` ends access with the next one. Keep the flag on the membership,
or on your own user resource.

## Limits

- The rule reads at most 200 memberships into one `In` list, the oldest first. A team past them is refused, never opened to everyone
  (test: 202 teams). A person in more teams needs another shape, such as a field copied onto the record.
- A scope cannot follow an edge forward: it compares fields of the record itself, such as `team_id`
  ([relations.md](relations.md), "Tenancy through an edge").
- A reference to a team is checked by reading it as the actor, so `Team` lets every signed-in actor read.
