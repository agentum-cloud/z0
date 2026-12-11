// Command ddldecisions prints the DDL of the app of the decision tables with the refunds of the tests: go run ./testdata/ddldecisions ddl > testdata/schema_decisions.sql
package main

import (
	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/decision/apptest"
)

// Refund and RefundApproval are those of decisions_test.go.
type Refund struct{ z0.Schema }

// Fields lists the refund.
func (Refund) Fields() []z0.Field {
	return []z0.Field{z0.Int("amount"), z0.Enum("status").Values("pending", "approved").Default("pending").Filter()}
}

// Actions is approve.
func (Refund) Actions() []z0.Action {
	return []z0.Action{z0.Act("approve").Sets("status", "approved").From("pending")}
}

// RefundApproval is one approval of a refund.
type RefundApproval struct{ z0.Schema }

// Fields lists the approval.
func (RefundApproval) Fields() []z0.Field { return []z0.Field{z0.Int("refund_version")} }

// Edges is the refund.
func (RefundApproval) Edges() []z0.Edge { return []z0.Edge{z0.To("refund", Refund{})} }

func main() { z0.Run([]z0.Interface{Refund{}, RefundApproval{}, apptest.DecisionApproval{}}) }
