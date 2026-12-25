package refund_test

import "github.com/agentum-cloud/z0"

// The resources of the trial scenarios of docs/trial-flow/erp.md (1, 2, 3, 10, 11, 13, 16, 18, 19, 20), one small set for each, as an app would
// declare them. Each gets a first table that lets persons do everything; the tests put the rows that make a scenario what it is.

// Quote is submitted, and approved by a person once enough other persons approved it for its level (scenario 1).
type Quote struct{ z0.Schema }

func (Quote) Fields() []z0.Field {
	return []z0.Field{
		z0.Int("discount_pct"), z0.Int("total"), z0.String("approval_level").MaxLen(5).Default("0"),
		z0.Enum("status").Values("draft", "submitted", "approved").Default("draft").Strict().Filter(),
	}
}
func (Quote) Actions() []z0.Action {
	return []z0.Action{z0.Act("submit").Sets("status", "submitted").From("draft"), z0.Act("approve").Sets("status", "approved").From("submitted")}
}

// QuoteApproval is one person's approval of a quote.
type QuoteApproval struct{ z0.Schema }

func (QuoteApproval) Fields() []z0.Field { return nil }
func (QuoteApproval) Edges() []z0.Edge   { return []z0.Edge{z0.To("quote", Quote{})} }

// Requisition is approved, and the flow makes the purchase order of it (scenario 2).
type Requisition struct{ z0.Schema }

func (Requisition) Fields() []z0.Field {
	return []z0.Field{
		z0.String("vendor").MaxLen(50), z0.Int("amount"),
		z0.Enum("status").Values("draft", "approved").Default("draft").Strict().Filter(),
	}
}
func (Requisition) Actions() []z0.Action {
	return []z0.Action{z0.Act("approve").Sets("status", "approved").From("draft")}
}

// PurchaseOrder is the order of a requisition.
type PurchaseOrder struct{ z0.Schema }

func (PurchaseOrder) Fields() []z0.Field { return []z0.Field{z0.Int("amount")} }
func (PurchaseOrder) Edges() []z0.Edge {
	return []z0.Edge{z0.To("requisition", Requisition{})}
}

// Receipt is goods received against an order.
type Receipt struct{ z0.Schema }

func (Receipt) Fields() []z0.Field { return []z0.Field{z0.Int("amount")} }
func (Receipt) Edges() []z0.Edge   { return []z0.Edge{z0.To("purchase_order", PurchaseOrder{})} }

// VendorBill is the vendor's bill for an order; it is approved only for what was received (the three-way match, by totals).
type VendorBill struct{ z0.Schema }

func (VendorBill) Fields() []z0.Field {
	return []z0.Field{z0.Int("amount"), z0.Enum("status").Values("new", "approved").Default("new").Strict().Filter()}
}
func (VendorBill) Actions() []z0.Action {
	return []z0.Action{z0.Act("approve").Sets("status", "approved").From("new")}
}
func (VendorBill) Edges() []z0.Edge { return []z0.Edge{z0.To("purchase_order", PurchaseOrder{})} }

// StockMove is goods in (a positive quantity) or out (a negative one) of a product (scenario 3).
type StockMove struct{ z0.Schema }

func (StockMove) Fields() []z0.Field {
	return []z0.Field{z0.String("product").MaxLen(50), z0.Int("qty_signed"), z0.Enum("direction").Values("in", "out")}
}

// Reorder is a request to buy a product; there is one for each product.
type Reorder struct{ z0.Schema }

func (Reorder) Fields() []z0.Field  { return []z0.Field{z0.String("product").MaxLen(50), z0.Int("qty")} }
func (Reorder) Indexes() []z0.Index { return []z0.Index{z0.Unique("product")} }

// Ticket is a support ticket; an agent replies first, or the flow escalates it (scenarios 10 and 18).
type Ticket struct{ z0.Schema }

func (Ticket) Fields() []z0.Field {
	return []z0.Field{
		z0.String("customer_tier").MaxLen(20), z0.String("channel").MaxLen(20), z0.String("priority").MaxLen(20).Optional(), z0.String("category").MaxLen(20).Optional(),
		z0.Enum("status").Values("new", "replied", "escalated").Default("new").Strict().Filter(),
	}
}
func (Ticket) Actions() []z0.Action {
	return []z0.Action{z0.Act("reply").Sets("status", "replied").From("new"), z0.Act("escalate").Sets("status", "escalated").From("new")}
}

// AgentTask is what an agent proposes for a ticket; a person accepts it (scenario 18).
type AgentTask struct{ z0.Schema }

func (AgentTask) Fields() []z0.Field {
	return []z0.Field{
		z0.String("proposal_category").MaxLen(20).Optional(), z0.String("proposal_priority").MaxLen(20).Optional(), z0.Int("confidence").Optional(),
		z0.Enum("status").Values("open", "proposed", "accepted").Default("open").Strict().Filter(),
	}
}
func (AgentTask) Actions() []z0.Action {
	return []z0.Action{z0.Act("propose").Sets("status", "proposed").From("open"), z0.Act("accept").Sets("status", "accepted").From("proposed")}
}
func (AgentTask) Edges() []z0.Edge { return []z0.Edge{z0.To("ticket", Ticket{})} }

// Lead is a prospect; a person contacts it, or the nurture flow mails it (scenario 11).
type Lead struct{ z0.Schema }

func (Lead) Fields() []z0.Field {
	return []z0.Field{
		z0.Int("size"), z0.String("grade").MaxLen(5).Optional(),
		z0.Enum("status").Values("new", "contacted").Default("new").Strict().Filter(),
	}
}
func (Lead) Actions() []z0.Action {
	return []z0.Action{z0.Act("contact").Sets("status", "contacted").From("new")}
}

// EmailSend is a mail to a lead.
type EmailSend struct{ z0.Schema }

func (EmailSend) Fields() []z0.Field { return []z0.Field{z0.String("template").MaxLen(20)} }
func (EmailSend) Edges() []z0.Edge   { return []z0.Edge{z0.To("lead", Lead{})} }

// AccessRequest is approved, and the flow gives the access for a while (scenario 13).
type AccessRequest struct{ z0.Schema }

func (AccessRequest) Fields() []z0.Field {
	return []z0.Field{
		z0.String("team").MaxLen(50), z0.String("member").MaxLen(50),
		z0.Enum("status").Values("new", "approved").Default("new").Strict().Filter(),
	}
}
func (AccessRequest) Actions() []z0.Action {
	return []z0.Action{z0.Act("approve").Sets("status", "approved").From("new")}
}

// Membership is the access of a member to a team; it is revoked by a move.
type Membership struct{ z0.Schema }

func (Membership) Fields() []z0.Field {
	return []z0.Field{
		z0.String("team").MaxLen(50), z0.String("member").MaxLen(50),
		z0.Enum("status").Values("active", "revoked").Default("active").Strict().Filter(),
	}
}
func (Membership) Actions() []z0.Action {
	return []z0.Action{z0.Act("revoke").Sets("status", "revoked").From("active")}
}

// GroupMember puts a user in a group; a group may need a second factor to make a vault entry (scenario 16).
type GroupMember struct{ z0.Schema }

func (GroupMember) Fields() []z0.Field {
	return []z0.Field{z0.String("member").MaxLen(50), z0.String("team").MaxLen(50)}
}

// VaultEntry is what a second factor guards.
type VaultEntry struct{ z0.Schema }

func (VaultEntry) Fields() []z0.Field { return []z0.Field{z0.String("note").MaxLen(100)} }

// PaymentProposal is an agent's proposal to pay, which a person approves (scenario 19).
type PaymentProposal struct{ z0.Schema }

func (PaymentProposal) Fields() []z0.Field {
	return []z0.Field{
		z0.String("vendor").MaxLen(50), z0.Int("amount"),
		z0.Enum("status").Values("pending", "approved").Default("pending").Strict().Filter(),
	}
}
func (PaymentProposal) Actions() []z0.Action {
	return []z0.Action{z0.Act("approve").Sets("status", "approved").From("pending")}
}

// Payment is a payment to a vendor, made by a person, by an agent within its envelope, or by the flow of an approved proposal.
type Payment struct{ z0.Schema }

func (Payment) Fields() []z0.Field {
	return []z0.Field{z0.String("vendor").MaxLen(50).Filter(), z0.Int("amount")} // the vendor is indexed: a row counts the payments to it
}
func (Payment) Edges() []z0.Edge {
	return []z0.Edge{z0.To("payment_proposal", PaymentProposal{}).Optional()}
}

// AgentProfile is the mode an agent works in: plan, ask or auto (scenario 20).
type AgentProfile struct{ z0.Schema }

func (AgentProfile) Fields() []z0.Field {
	return []z0.Field{z0.String("principal").MaxLen(50), z0.Enum("mode").Values("plan", "ask", "auto")}
}

// OutboundMessage is a message to a prospect, a draft until it is sent.
type OutboundMessage struct{ z0.Schema }

func (OutboundMessage) Fields() []z0.Field {
	return []z0.Field{z0.String("recipient").MaxLen(100), z0.Enum("status").Values("draft", "sent").Default("draft").Strict().Filter()}
}
func (OutboundMessage) Actions() []z0.Action {
	return []z0.Action{z0.Act("send").Sets("status", "sent").From("draft")}
}

// Notification tells a sponsor of a message.
type Notification struct{ z0.Schema }

func (Notification) Fields() []z0.Field { return []z0.Field{z0.String("text").MaxLen(100)} }
func (Notification) Edges() []z0.Edge   { return []z0.Edge{z0.To("outbound_message", OutboundMessage{})} }

func scenarioSchemas() []z0.Interface {
	return []z0.Interface{Quote{}, QuoteApproval{}, Requisition{}, PurchaseOrder{}, Receipt{}, VendorBill{}, StockMove{}, Reorder{}, Ticket{}, AgentTask{},
		Lead{}, EmailSend{}, AccessRequest{}, Membership{}, GroupMember{}, VaultEntry{}, PaymentProposal{}, Payment{}, AgentProfile{}, OutboundMessage{}, Notification{}}
}

// scenarioResources are the names of those resources: each gets a first table that lets persons do everything.
func scenarioResources() []string {
	return []string{"quote", "quote_approval", "requisition", "purchase_order", "receipt", "vendor_bill", "stock_move", "reorder", "ticket", "agent_task",
		"lead", "email_send", "access_request", "membership", "group_member", "vault_entry", "payment_proposal", "payment", "agent_profile", "outbound_message", "notification"}
}
