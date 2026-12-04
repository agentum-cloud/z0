// Command ddldecisions prints the DDL of the app of the decision tables with the refunds of the tests: go run ./testdata/ddldecisions ddl > testdata/schema_decisions.sql
package main

import (
	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/policy"
)

// Refund and RefundApproval are those of decisions_test.go.
type Refund struct{ z0.Schema }

// Fields lists the refund.
func (Refund) Fields() []z0.Field {
	return []z0.Field{z0.Int("amount"), z0.Enum("status").Values("pending", "approved").Default("pending").Filter()}
}

// Moves is approve.
func (Refund) Moves() []z0.Move {
	return []z0.Move{z0.MoveTo("approve", "status", "approved").From("pending")}
}

// RefundApproval is one approval of a refund.
type RefundApproval struct{ z0.Schema }

// Fields lists the approval.
func (RefundApproval) Fields() []z0.Field { return []z0.Field{z0.Int("refund_version")} }

// Edges is the refund.
func (RefundApproval) Edges() []z0.Edge { return []z0.Edge{z0.To("refund", Refund{})} }

func main() {
	s, opts, err := policy.Decisions([]z0.Interface{Refund{}, RefundApproval{}})
	if err != nil {
		panic(err)
	}
	z0.Run(s, opts...)
}
