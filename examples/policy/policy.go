// Package policy declares documents that belong to teams: a user reads and writes the documents of the teams they are a member of.
package policy

import (
	"context"

	"github.com/agentum-cloud/z0"
)

// Team groups users. Anyone may read teams; only the actor "admin" changes them.
type Team struct{ z0.Schema }

// Fields lists the fields of a team.
func (Team) Fields() []z0.Field { return []z0.Field{z0.String("name").MaxLen(100)} }

// Policy is the rule of Team.
func (Team) Policy() z0.Rule {
	return func(_ context.Context, _ z0.Reader, req z0.Request) (z0.Decision, error) {
		if req.Actor == "admin" || req.Op == z0.OpGet || req.Op == z0.OpList {
			return z0.Allow(), nil
		}
		return z0.Deny(), nil
	}
}

// Member puts a user in a team. A user reads their own memberships; only "admin" changes them.
type Member struct{ z0.Schema }

// Fields lists the fields of a member.
func (Member) Fields() []z0.Field { return []z0.Field{z0.String("user").MaxLen(100).Filter()} }

// Edges names the team of a member.
func (Member) Edges() []z0.Edge { return []z0.Edge{z0.To("team", Team{})} }

// Policy is the rule of Member.
func (Member) Policy() z0.Rule {
	return func(_ context.Context, _ z0.Reader, req z0.Request) (z0.Decision, error) {
		switch {
		case req.Actor == "admin":
			return z0.Allow(), nil
		case req.Op == z0.OpGet || req.Op == z0.OpList:
			return z0.Allow(z0.Eq("user", req.Actor)), nil
		}
		return z0.Deny(), nil
	}
}

// Doc belongs to a team.
type Doc struct{ z0.Schema }

// Fields lists the fields of a doc.
func (Doc) Fields() []z0.Field { return []z0.Field{z0.String("title").MaxLen(200)} }

// Edges names the team of a doc.
func (Doc) Edges() []z0.Edge { return []z0.Edge{z0.To("team", Team{})} }

// Policy is the rule of Doc: the actor acts on the docs of the teams that a member record puts them in. The rule reads the
// members through the Reader, as they are, whatever the rule of Member says.
func (Doc) Policy() z0.Rule {
	return func(_ context.Context, r z0.Reader, req z0.Request) (z0.Decision, error) {
		if req.Actor == "" {
			return z0.Deny(), nil
		}
		members, err := r.List("member", 200, z0.Eq("user", req.Actor))
		if err != nil || len(members) == 0 {
			return z0.Deny(), err // an error of the Reader is not a refusal: it is returned as it is
		}
		teams := make([]any, len(members))
		for i, m := range members {
			teams[i] = m["team_id"]
		}
		return z0.Allow(z0.In("team_id", teams...)), nil
	}
}
