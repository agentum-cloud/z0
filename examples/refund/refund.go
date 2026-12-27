// Package refund is the refund flow of docs/flow.md: a request for a refund is held, waits for a manager when it is over 100, and is paid once.
//
// The resources are the app's, the flow is data (Definition), who may do what is data (policy/seed.json) and, for the flow, rows that name its id
// once it exists (a flow holds nothing until a row names it).
package refund

import (
	"context"
	"fmt"
	"os"

	"github.com/agentum-cloud/z0"
)

// RefundRequest is what a clerk files. The hold is an action (the engine's call of the flow), status changes by approve only.
type RefundRequest struct{ z0.Schema }

// Fields lists the request.
func (RefundRequest) Fields() []z0.Field {
	return []z0.Field{
		z0.Int("amount").Min(1),
		z0.String("channel").MaxLen(20).Optional(),
		z0.Enum("status").Values("new", "approved").Default("new").Strict().Filter(),
		z0.Enum("hold").Values("none", "held").Default("none").Strict(),
		z0.String("hold_id").MaxLen(60).Optional().NotEdge().Comment("The id of the hold on the payment, given by the hold action. Not an edge: a name made for the flow, which no table holds."),
	}
}

// Actions are approve, hold and release.
func (RefundRequest) Actions() []z0.Action {
	return []z0.Action{
		z0.Act("approve").Sets("status", "approved").From("new"),
		z0.Act("hold").Sets("hold", "held").From("none"),
		z0.Act("release").Sets("hold", "none").From("held"),
	}
}

// Writers keeps who wrote a request, so that nobody approves an amount of their own.
func (RefundRequest) Writers() bool { return true }

// Hook gives a hold its id, and lets no client name it.
func (RefundRequest) Hook() z0.Hook {
	return func(_ context.Context, req z0.Request, rec map[string]any) error {
		switch {
		case req.Action == "hold":
			rec["hold_id"] = fmt.Sprint("hold-", rec["id"])
		case req.Action == "release":
			rec["hold_id"] = nil
		case req.Op == z0.OpDelete || req.Op == z0.OpRestore:
		case req.Old == nil && rec["hold_id"] != nil, req.Old != nil && rec["hold_id"] != req.Old["hold_id"]:
			return fmt.Errorf("hold_id is given by the hold")
		}
		return nil
	}
}

// Payout is the payment of a request, as the flow makes it.
type Payout struct{ z0.Schema }

// Fields lists the payout.
func (Payout) Fields() []z0.Field {
	return []z0.Field{z0.String("hold_id").MaxLen(60).Optional().NotEdge().Comment("The id of the hold the payout was made with. Not an edge: a name made for the flow, which no table holds.")}
}

// Edges: the request paid.
func (Payout) Edges() []z0.Edge { return []z0.Edge{z0.To("refund_request", RefundRequest{})} }

// Definition is the flow: a request made by the web or the phone is held; one over 100 waits for its approval (timeout is how long, "72h" in
// production); then it is paid once, with the hold. A request of 100 or less is paid at once.
func Definition(timeout string) string {
	return `{"trigger":{"type":"refund_request.create","criteria":{"field":"$input.channel","in":["web","phone"]}},"steps":[
  {"stepId":"hold","operationId":"hold_refund_request","parameters":{"id":"$input.id"},"outputs":{"hold_id":"$response.body#/hold_id"},
   "compensate":{"operationId":"release_refund_request","parameters":{"id":"$input.id"}}},
  {"stepId":"approval","when":{"field":"$input.amount","gt":100},
   "wait":{"record":{"resource":"refund_request","id":"$input.id"},"until":{"field":"status","eq":"approved"},"timeout":"` + timeout + `"}},
  {"stepId":"pay","operationId":"create_payout","requestBody":{"refund_request_id":"$input.id","hold_id":"$steps.hold.hold_id"}}]}`
}

// Schemas are the resources of the app; the flow resources are core's.
func Schemas() []z0.Interface { return []z0.Interface{RefundRequest{}, Payout{}} }

// Options put the first tables in force: the owner "admin" manages the tables and the flows, and policy/seed.json says who files and approves.
func Options() ([]z0.Option, error) {
	seed, err := os.ReadFile("policy/seed.json")
	if err != nil {
		return nil, err
	}
	return []z0.Option{z0.WithSeed(seed)}, nil
}
