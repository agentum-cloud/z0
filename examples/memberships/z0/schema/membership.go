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
