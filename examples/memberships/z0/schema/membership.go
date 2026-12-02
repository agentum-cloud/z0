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
