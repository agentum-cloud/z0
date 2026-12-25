// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package agents is the AI side of the ERP (cases 18, 19 and 20): an agent acts in
// one of two modes. In the assistant mode it is a person's consent (the client erp-assistant, $actor.via) and holds no more than that person;
// in the standing mode it is a user of its own (a machine client, client_credentials; never a person: no staff_member, and no password until a reset to its address, a login with a customer's reach) whose
// agent_profile names a sponsor, a mode and caps, which the owner sets and the agent never changes. Who may do what, and every flow, is seed/agents.json, plus its flow's read of a user in the app's seed/identity.json (README).
package agents

import (
	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/examples/erp/z0/app/support"
)

// AgentProfile is a standing agent: its user, the person who sponsors it, its mode, its daily cap and what it may pay (case 19: the rows
// agents-* on finance's payment_run). The owner makes it; the sponsor sets the mode, suspends and resumes it, in person; the flow
// agents-sponsor-gone suspends it when the sponsor's user is disabled. Whatever the status says, the rows refuse an agent whose sponsor is not
// staff and enabled at the request (agent-unsponsored).
type AgentProfile struct{ z0.Schema }

// Fields of a profile.
func (AgentProfile) Fields() []z0.Field {
	return []z0.Field{
		z0.Enum("mode").Values("plan", "ask", "auto").Default("ask").Filter().Comment("plan: drafts only; ask: a person sends; auto: the agent sends up to its cap."),
		z0.Enum("status").Values("active", "suspended").Default("active").Strict().Filter(),
		z0.Int("daily_cap").Label("Messages in a day").Min(0).Default(0).Comment("Messages the agent may send itself in 24 hours."),
		z0.Decimal("pay_envelope", 14, 2).Label("Largest payment run").Optional().Comment("The largest payment run the agent releases alone; over it a person's vote. None: it releases nothing, not even with a vote."),
		z0.Decimal("pay_budget", 14, 2).Label("Payments in a day").Optional().Comment("What the agent may release in 24 hours, summed by the server. None: it releases nothing, not even with a vote."),
	}
}

// Edges: the agent's user (one profile each) and its sponsor.
func (AgentProfile) Edges() []z0.Edge {
	return []z0.Edge{z0.To("user", identity.User{}).Unique().Immutable(), z0.To("sponsor", identity.User{}).Ref("sponsored_agents").Immutable()}
}

// Actions of a profile.
func (AgentProfile) Actions() []z0.Action {
	return []z0.Action{
		z0.Act("suspend").Sets("status", "suspended").From("active"),
		z0.Act("resume").Sets("status", "active").From("suspended"),
	}
}

// AgentTask is a ticket's triage for an agent: the flow agents-task opens one for each new ticket, an agent proposes a category, a person who
// wrote none of it accepts or rejects, and the flow agents-triage writes an accepted category on the ticket.
type AgentTask struct{ z0.Schema }

// Fields of a task.
func (AgentTask) Fields() []z0.Field {
	return []z0.Field{
		z0.Enum("proposal_category").Values("billing", "technical", "legal", "refund", "other").Optional(),
		z0.Int("confidence").Min(0).Max(100).Optional(),
		z0.Enum("status").Values("open", "proposed", "accepted", "rejected").Default("open").Strict().Filter(),
	}
}

// Edges: the ticket, which the flow names.
func (AgentTask) Edges() []z0.Edge { return []z0.Edge{z0.To("ticket", support.Ticket{}).Immutable()} }

// Writers: the accept row reads who wrote the task (the agent, and the person it acts for).
func (AgentTask) Writers() bool { return true }

// Actions of a task.
func (AgentTask) Actions() []z0.Action {
	return []z0.Action{
		z0.Act("propose").Sets("status", "proposed").From("open").Input("proposal_category", "confidence"),
		z0.Act("accept").Sets("status", "accepted").From("proposed"),
		z0.Act("reject").Sets("status", "rejected").From("proposed"),
	}
}

// OutboundMessage is a message to a lead, a draft until it is sent. A standing agent names its own profile on its drafts, so the flow
// agents-tell-sponsor tells the sponsor; what it may send is its mode and its cap.
type OutboundMessage struct{ z0.Schema }

// Fields of a message.
func (OutboundMessage) Fields() []z0.Field {
	return []z0.Field{
		z0.String("template").MaxLen(40),
		z0.Enum("status").Values("draft", "sent").Default("draft").Strict().Filter(),
	}
}

// Edges: the lead, and the profile of the agent that drafted it.
func (OutboundMessage) Edges() []z0.Edge {
	return []z0.Edge{z0.To("lead", support.Lead{}).Immutable(), z0.To("agent_profile", AgentProfile{}).Optional().Immutable()}
}

// Actions of a message.
func (OutboundMessage) Actions() []z0.Action {
	return []z0.Action{z0.Act("send").Sets("status", "sent").From("draft").HighImpact()}
}

// AgentNotice tells the sponsor of a profile of a draft its agent made.
type AgentNotice struct{ z0.Schema }

// Fields of a notice.
func (AgentNotice) Fields() []z0.Field { return []z0.Field{z0.String("text").MaxLen(200)} }

// Edges: the profile whose sponsor reads it, and the draft.
func (AgentNotice) Edges() []z0.Edge {
	return []z0.Edge{z0.To("agent_profile", AgentProfile{}).Immutable(), z0.To("outbound_message", OutboundMessage{}).Immutable()}
}
