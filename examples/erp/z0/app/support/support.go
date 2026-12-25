// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package support is the customer side of the ERP (cases 10, 11 and 15): the support tickets and their
// SLA, and the marketing leads, their score, their segment and their nurture. Who may do what, and every flow, is seed/support.json; no Go
// but these schemas (README).
package support

import (
	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/examples/erp/z0/app/master"
)

// Ticket is a customer's request to support. The flow support-sla gives it a priority and the instant it must be answered by, from the tier
// of its customer; the flow support-escalate escalates it at that instant when nobody answered. An agent proposes its category (agent_task,
// the agents module), a person accepts, and the flow agents-triage writes it; a VIP customer's ticket is categorized by a person in person.
type Ticket struct{ z0.Schema }

// Fields of a ticket. customer_tier is the customer's tier when the ticket opens: a row refuses any other value, so the SLA reads the
// server's tier, not the client's.
func (Ticket) Fields() []z0.Field {
	return []z0.Field{
		z0.String("subject").MaxLen(200).Title(),
		z0.Enum("customer_tier").Values("standard", "gold", "vip").Immutable().Filter(),
		z0.Enum("priority").Values("p1", "p2", "p3").Optional().Strict().Filter(),
		z0.Time("respond_due_at").Label("Answer by").Optional().Strict().Filter().Comment("When the ticket must be answered: set by prioritize, read by the flow support-escalate."),
		z0.Enum("category").Values("billing", "technical", "legal", "refund", "other").Optional().Strict().Filter(),
		z0.Enum("status").Values("new", "replied", "escalated").Default("new").Strict().Filter(),
	}
}

// Edges: the customer.
func (Ticket) Edges() []z0.Edge { return []z0.Edge{z0.To("customer", master.Customer{}).Immutable()} }

// Actions of a ticket.
func (Ticket) Actions() []z0.Action {
	return []z0.Action{
		z0.Act("prioritize").Input("priority", "respond_due_at").Comment("Set the priority and the answer-by instant: the SLA flow, or staff bringing it nearer."),
		z0.Act("categorize").Input("category").Comment("Set the category: staff in person, or the triage flow once a person accepted an agent's proposal."),
		z0.Act("reply").Sets("status", "replied").From("new"),
		z0.Act("escalate").Sets("status", "escalated").From("new"),
	}
}

// Lead is a prospect, from a sign-up (a customer's own, with their verified address) or from staff. Its score is computed by the database
// from what the form declares, and its segment by the flow support-lead-intake; a cold lead is mailed by the flow support-nurture at
// follow_up_at unless a person took it.
type Lead struct{ z0.Schema }

// Fields of a lead.
func (Lead) Fields() []z0.Field {
	return []z0.Field{
		z0.String("name").MaxLen(200).Title(),
		// An Email, as identity's user.email is (the seed row own_address compares the two, and core's kind rule refuses a String
		// against an Email). A text function takes an Email as its text, so the database computes the domain.
		z0.Email("email").MaxLen(254).Filter().Immutable(),
		z0.String("email_domain").GeneratedAs(`{"split_part":[{"ref":"$record.email"},"@",2]}`).Comment("The part of the address after the @, in lower case: an Email is kept so."),
		z0.Int("company_size").Min(0).Comment("People at the company, as the form declares it."),
		z0.Int("budget_k").Label("Budget in thousands").Min(0).Default(0).Comment("The budget the form declares, in thousands."),
		z0.Int("score").GeneratedAs(`{"+":[{"min":[{"ref":"$record.company_size"},50]},{"min":[{"ref":"$record.budget_k"},50]}]}`).Comment("0 to 100: the sum of the criteria, computed by the database."),
		z0.Enum("segment").Values("b2c", "b2b", "enterprise").Optional().Strict().Filter(),
		z0.Enum("status").Values("new", "contacted", "qualified").Default("new").Strict().Filter(),
		z0.Time("follow_up_at").Optional().Strict().Filter().Comment("When the flow support-nurture mails a lead still new."),
	}
}

// Edges: the sales rep the lead is given to.
func (Lead) Edges() []z0.Edge { return []z0.Edge{z0.To("sales_rep", SalesRep{}).Optional().Strict()} }

// Actions of a lead.
func (Lead) Actions() []z0.Action {
	return []z0.Action{
		z0.Act("assign").Input("sales_rep_id").Comment("Give the lead to a sales rep: the flow support-lead-assign's alone."),
		z0.Act("classify").Input("segment").Comment("The segment, once: the intake flow's alone."),
		z0.Act("schedule").Input("follow_up_at").Comment("When the nurture mail goes: the intake flow, or staff while the lead is new."),
		z0.Act("contact").Sets("status", "contacted").From("new"),
		z0.Act("qualify").Sets("status", "qualified").From("new"),
	}
}

// SalesRep is a person of sales. The flow support-lead-assign gives each new lead to the rep given one least recently (the first of the list
// sorted by last_assigned_at) and stamps the rep with the run's instant: a round robin (README).
type SalesRep struct{ z0.Schema }

// Fields of a rep.
func (SalesRep) Fields() []z0.Field {
	return []z0.Field{
		z0.String("name").MaxLen(200).Title(),
		z0.Time("last_assigned_at").Default("1970-01-01T00:00:00Z").Strict().Sort().Comment("When the assign flow last gave the rep a lead; a new rep's sorts first."),
	}
}

// Actions of a rep.
func (SalesRep) Actions() []z0.Action {
	return []z0.Action{z0.Act("assign").Input("last_assigned_at").Comment("Stamp a lead given to the rep: the assign flow's alone.")}
}

// FreeMailDomain is a domain of free mail (gmail.com): a lead whose address is at one is a consumer (b2c).
type FreeMailDomain struct{ z0.Schema }

// Comment is what the list is called.
func (FreeMailDomain) Comment() string { return "Domains of free mail" }

// Fields of a domain.
func (FreeMailDomain) Fields() []z0.Field {
	return []z0.Field{z0.String("domain").MaxLen(254).Unique().Filter()}
}
