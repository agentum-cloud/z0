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
