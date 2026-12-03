package schema

import "github.com/agentum-cloud/z0"

// Doc is a document of a team. Who reads, writes, deletes and restores it is data: the team table of policy/seed.json (the template z0/team).
type Doc struct{ z0.Schema }

// Fields lists the fields of a doc.
func (Doc) Fields() []z0.Field { return []z0.Field{z0.String("title").MaxLen(200)} }

// Edges names the team of a doc.
func (Doc) Edges() []z0.Edge { return []z0.Edge{z0.To("team", Team{})} }
