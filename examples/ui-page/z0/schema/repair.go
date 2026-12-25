// Package schema declares the resource of the shop.
package schema

import "github.com/agentum-cloud/z0"

// Repair is one bike in the shop.
type Repair struct{ z0.Schema }

// Fields lists what a repair holds. The status changes by the actions alone (Strict).
func (Repair) Fields() []z0.Field {
	return []z0.Field{
		z0.String("number").MaxLen(20).Unique().Title().Filter().Search(),
		z0.String("bike").MaxLen(100).Filter().Search(),
		z0.String("customer").MaxLen(100).Filter().Search(),
		z0.Text("work").MaxLen(2000).Optional().Label("What to do"),
		z0.Date("due_on").Label("Promised for").Filter().Sort(),
		z0.Enum("status").Values("waiting", "in_progress", "ready", "collected").Default("waiting").Strict().Filter(),
	}
}

// Actions lists the steps of a repair, which are the moves of the board.
func (Repair) Actions() []z0.Action {
	return []z0.Action{
		z0.Act("start").Sets("status", "in_progress").From("waiting"),
		z0.Act("finish").Sets("status", "ready").From("in_progress"),
		z0.Act("hand_over").Sets("status", "collected").From("ready").HighImpact().Comment("The bike leaves the shop, and the repair leaves the board."),
		z0.Act("reopen").Sets("status", "in_progress").From("ready").Input("work"),
	}
}
