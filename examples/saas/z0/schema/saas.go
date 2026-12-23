// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package schema declares the resources of the multi-org SaaS: an org is an Immutable edge on every record (docs/relations.md, "Tenancy
// through an edge"), and who may do what is policy/seed.json.
package schema

import (
	"context"
	"errors"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
)

// User is the module's user with a name. Hold z0.Schema as well as identity.User, or "z0 generate" does not see the type.
type User struct {
	z0.Schema
	identity.User
}

// Fields are the module's fields and ours: the name is optional, a sign-up makes a user with an address only.
func (User) Fields() []z0.Field {
	return append(identity.User{}.Fields(), z0.String("name").MaxLen(100).Optional())
}

// Org is a tenant. The name is not unique: a global unique would tell that a name is taken in another org.
type Org struct{ z0.Schema }

// Fields lists the fields of an org.
func (Org) Fields() []z0.Field { return []z0.Field{z0.String("name").MaxLen(100)} }

// Hook seats the creator: the first member of an org is its admin, written in the transaction of the create as the same actor. The row
// first-seat of member judges it, and a refusal rolls the org back.
func (Org) Hook() z0.Hook {
	return func(ctx context.Context, req z0.Request, rec map[string]any) error {
		if req.Op != z0.OpCreate {
			return nil
		}
		_, err := z0.WriterFrom(ctx).Create("member", map[string]any{"org_id": rec["id"], "user_id": req.Actor, "seat": "admin", "status": "active"})
		return err
	}
}

// Member seats a person in an org: invited by an address, then active when the person accepts, then removed.
type Member struct{ z0.Schema }

// Fields lists the fields of a member. The key of the address is the Hook's, the one identity matches a login by.
func (Member) Fields() []z0.Field {
	return []z0.Field{
		z0.String("email").MaxLen(254).Optional().Immutable(),
		z0.Email("email_key").MaxLen(254).Optional().HookSet().Filter(), // an Email, as identity's addresses are: the invitee row compares it with user.email_key
		// actor_id is user_id as text: created_by is a string, and a row cannot compare it with a ref (finding F1), so "the docs of my reports" reads it.
		z0.String("actor_id").MaxLen(36).Optional().HookSet().NotEdge().Comment("The user of the seat, as a principal's id. Not an edge: user_id is the edge, this is its text."),
		z0.Enum("seat").Values("admin", "member").Default("member").Optional(),
		z0.Enum("status").Values("invited", "active", "removed").Default("invited").Optional(),
		z0.Bool("leads").Default(false).Optional(),
		z0.Decimal("salary", 12, 2).Optional(),
	}
}

// Edges: the org of a seat never changes; the others are the structure of the org.
func (Member) Edges() []z0.Edge {
	return []z0.Edge{
		z0.To("org", Org{}).Immutable(),
		z0.To("user", User{}).Optional(),
		z0.To("department", Department{}).Optional(),
		z0.To("position", Position{}).Optional(),
		z0.To("manager", Member{}).Optional().Ref("reports"),
	}
}

// Indexes: an address and a person are in an org once, and the key is per org, so the same address in two orgs is no clash.
func (Member) Indexes() []z0.Index {
	return []z0.Index{z0.Unique("org", "email_key"), z0.Unique("org", "user")}
}

// Actions: accept is the invitee's, remove is the admin's.
func (Member) Actions() []z0.Action {
	return []z0.Action{
		z0.Act("accept").Sets("status", "active").From("invited"),
		z0.Act("remove").Sets("status", "removed").From("invited", "active"),
	}
}

// Hook keeps the key of the address and seats the one who accepts.
func (Member) Hook() z0.Hook {
	return func(_ context.Context, req z0.Request, rec map[string]any) error {
		if req.Op == z0.OpDelete || req.Op == z0.OpRestore {
			return nil
		}
		if email, _ := rec["email"].(string); email != "" {
			key, err := identity.EmailKey(email)
			if err != nil {
				return errors.New("the address is not valid")
			}
			rec["email_key"] = key
		}
		if req.Action == "accept" {
			rec["user_id"] = req.Actor
		}
		rec["actor_id"] = rec["user_id"]
		return nil
	}
}

// Department is a unit of an org; a department may have a parent.
type Department struct{ z0.Schema }

// Fields lists the fields of a department.
func (Department) Fields() []z0.Field { return []z0.Field{z0.String("name").MaxLen(100)} }

// Edges names the org and the parent.
func (Department) Edges() []z0.Edge {
	return []z0.Edge{z0.To("org", Org{}).Immutable(), z0.To("parent", Department{}).Optional().Ref("children")}
}

// Indexes: a name is unique in an org.
func (Department) Indexes() []z0.Index { return []z0.Index{z0.Unique("org", "name")} }

// Position is a job of a department.
type Position struct{ z0.Schema }

// Fields lists the fields of a position.
func (Position) Fields() []z0.Field { return []z0.Field{z0.String("title").MaxLen(100)} }

// Edges names the org and the department.
func (Position) Edges() []z0.Edge {
	return []z0.Edge{z0.To("org", Org{}).Immutable(), z0.To("department", Department{})}
}

// Doc is a document of a department.
type Doc struct{ z0.Schema }

// Fields lists the fields of a doc.
func (Doc) Fields() []z0.Field { return []z0.Field{z0.String("title").MaxLen(200).Filter().Search()} }

// Edges names the org and the department.
func (Doc) Edges() []z0.Edge {
	return []z0.Edge{z0.To("org", Org{}).Immutable(), z0.To("department", Department{})}
}

// Indexes: the row of a manager reads created_by in the docs of the reports, and each branch of a scoped list needs the index that answers it.
func (Doc) Indexes() []z0.Index { return []z0.Index{z0.Fields("created_by")} }

// Note is what a flow writes about a doc (row 17 of the isolation matrix): an org edge and a title, nothing else.
type Note struct{ z0.Schema }

func (Note) Fields() []z0.Field { return []z0.Field{z0.String("title").MaxLen(200)} }

func (Note) Edges() []z0.Edge { return []z0.Edge{z0.To("org", Org{}).Immutable()} }
