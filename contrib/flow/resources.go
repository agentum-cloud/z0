// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import "github.com/agentum-cloud/z0"

// Flow is the name of a flow and the head: the version that is in force. The head is written only by the activate and retire moves of a
// version of this flow, through their Writer.
type Flow struct{ z0.Schema }

// Fields lists the flow.
func (Flow) Fields() []z0.Field {
	return []z0.Field{
		z0.String("name").MinLen(1).MaxLen(80).Unique().Filter().Comment("[a-z][a-z0-9_-]*"),
		z0.String("title").MaxLen(120),
		z0.Text("description").Optional(),
	}
}

// Edges: the head, kept by the module.
func (Flow) Edges() []z0.Edge {
	return []z0.Edge{z0.To("active_version", FlowVersion{}).Optional().Ref("head_of")}
}

// FlowVersion is one immutable definition and where it stands. An edit is a new draft, never an update. The fields from published_by to
// high_impact are stamped by the publish move and frozen; authority_expires_at and the publisher's token stamps are re-stamped by renew only.
type FlowVersion struct{ z0.Schema }

// Writers keeps everyone who wrote the version: the writers an approval may be apart from.
func (FlowVersion) Writers() bool { return true }

// Fields lists the version.
func (FlowVersion) Fields() []z0.Field {
	return []z0.Field{
		z0.JSON("definition").Immutable().Comment("The flow as data, at most 256 KB, schema 1."),
		z0.String("digest").MaxLen(64).Optional().Immutable().Comment("The sha256 of the stored definition, lowercase hex. Kept by the module."),
		z0.String("reason").MinLen(1).MaxLen(500).Immutable().Comment("Why this version."),
		z0.Enum("status").Values(StatusDraft, StatusPublished, StatusActive, StatusRetired, StatusDiscarded).Default(StatusDraft).Strict().Filter(),
		z0.Enum("renewal").Values("none", "a", "b").Default("none").Strict().Comment("The target of the move renew, which has no state of its own: each renewal flips it between a and b (core refuses a move that changes nothing). Kept by the module."),
		z0.Enum("adoption").Values("none", "a", "b").Default("none").Strict().Comment("The target of the move adopt, which has no state of its own: each adoption flips it between a and b. Kept by the module."),
		z0.String("confirm_digest").MaxLen(64).Optional().Comment("The input of activate: the digest of the definition the person read."),
		z0.String("published_by").MaxLen(255).Optional().Comment("Who published it. Kept by the module."),
		z0.String("published_via").MaxLen(255).Optional().Comment("The agent that published it for them. Kept by the module."),
		z0.String("published_kind").MaxLen(16).Optional().Comment("The kind of the publisher. Kept by the module."),
		z0.String("published_token_kind").MaxLen(32).Optional().Comment("The kind of the token that published. Kept by the module."),
		z0.JSON("published_scopes").Optional().Comment("The scopes of the token that published. Kept by the module."),
		z0.Time("published_at").Optional().Comment("The instant of the publication. Kept by the module."),
		z0.String("published_request").MaxLen(128).Optional().Comment("The id of the request that published. Kept by the module."),
		z0.Time("authority_expires_at").Optional().Comment("When the publisher's authority ends: a run is refused after it. Kept by the module."),
		z0.JSON("allow_list").Optional().Comment("Every resource.control the definition calls or reads (a wait reads the list of its resource, the trigger one get), sorted. Kept by the module."),
		z0.JSON("adopted_from_authors").Optional().Immutable().Comment("Every writer of the version this one was adopted from, its moves included (publisher, activator, earlier adopters), and its own list, as {actor, via}: the policy engine counts them as writers of this copy. Kept by the module; the name and the shape are read by contrib/policy (flowWriters)."),
		z0.JSON("connections").Optional().Comment("The connections the definition names, each as name, id and a hash of its adapter and non-secret config at publish: a change refuses the activation and the renewal. Kept by the module."),
		z0.JSON("scopes").Optional().Comment("The scopes a run may use: the publisher's, cut down to what the allow-list needs. Kept by the module."),
		z0.Bool("high_impact").Optional().Filter().Comment("Whether a target of the allow-list is high impact. Computed by the module."),
	}
}

// Edges: the flow it belongs to and, for an adopted version, the one it was taken from.
func (FlowVersion) Edges() []z0.Edge {
	return []z0.Edge{z0.To("flow", Flow{}).Immutable(), z0.To("adopted_from", FlowVersion{}).Optional().Immutable().Ref("adopted_by")}
}

// Moves are the edges of status and the two that leave it as it is: renew and adopt. Who may make them is the rows of the policy in force.
func (FlowVersion) Moves() []z0.Move {
	return []z0.Move{
		z0.MoveTo("publish", "status", StatusPublished).From(StatusDraft),
		z0.MoveTo("activate", "status", StatusActive).From(StatusPublished, StatusRetired).Input("confirm_digest").HighImpact(),
		z0.MoveTo("retire", "status", StatusRetired).From(StatusActive),
		z0.MoveTo("discard", "status", StatusDiscarded).From(StatusDraft),
		z0.MoveAny("renew", "renewal").Comment("Re-stamp the authority from this request: only who published the version renews it. Body: {\"renewal\": \"a\"} or \"b\"; the module sets the one the version does not hold."),
		z0.MoveAny("adopt", "adoption").Comment("Take this version over: a new draft of the flow with its definition and adopted_from set; its adopter publishes it (the stamps are theirs) and activates it. Only the flip of adoption is written to this version. Body: {\"adoption\": \"a\" or \"b\"}."),
	}
}

// FlowRun is a run of a version. A client reads it and never writes it.
type FlowRun struct{ z0.Schema }

// Fields lists the run.
func (FlowRun) Fields() []z0.Field {
	return []z0.Field{
		z0.Enum("status").Values("pending", "running", "done", "failed", "compensating", "compensated", "escalated", "cancelled", "parked", "stuck").Default("pending").Filter(),
		z0.JSON("input").Optional(),
		z0.JSON("trigger").Optional().Comment("The trigger that fired it: its id and the event id."),
		z0.Time("at").Comment("The start instant of the run, the database's."),
		z0.Time("ended_at").Optional(),
		z0.JSON("error").Optional().Comment("A list of faults, FieldError-shaped."),
		z0.JSON("plan").Optional().Comment("The remaining compensation plan."),
		z0.String("trigger_actor").MaxLen(255).Optional().Comment("The principal that wrote what fired the trigger, stamped by the engine from that request."),
		z0.String("trigger_via").MaxLen(255).Optional(),
		z0.String("trigger_kind").MaxLen(16).Optional(),
		z0.String("trigger_token_kind").MaxLen(32).Optional(),
	}
}

// Edges: the version it runs.
func (FlowRun) Edges() []z0.Edge { return []z0.Edge{z0.To("flow_version", FlowVersion{}).Immutable()} }

// FlowStep is one step of a run, or its compensation. Written by the engine only, every write with if_match.
type FlowStep struct{ z0.Schema }

// Fields lists the step.
func (FlowStep) Fields() []z0.Field {
	return []z0.Field{
		z0.String("node").MaxLen(40),
		z0.Enum("phase").Values("do", "undo"),
		z0.Int("try").Min(1),
		z0.Time("first_send_at").Optional(),
		z0.Time("last_send_at").Optional(),
		z0.Int("sends").Default(0),
		z0.JSON("outcome").Optional().Comment(`{"ok": output} or {"no": problem}; NULL is not sent, or unknown.`),
		z0.Enum("status").Values("pending", "running", "done", "failed", "skipped").Default("pending").Filter(),
		z0.JSON("output").Optional(),
	}
}

// Edges: the run.
func (FlowStep) Edges() []z0.Edge { return []z0.Edge{z0.To("flow_run", FlowRun{}).Immutable()} }

// Indexes: one step of a node in a run, and its compensation.
func (FlowStep) Indexes() []z0.Index { return []z0.Index{z0.Unique("flow_run_id", "node", "phase")} }

// FlowConnection names the outside system a node talks to; a node says which by name. The secret is never read back.
type FlowConnection struct{ z0.Schema }

// Fields lists the connection.
func (FlowConnection) Fields() []z0.Field {
	return []z0.Field{
		z0.String("name").MinLen(1).MaxLen(80).Unique(),
		z0.String("adapter").MinLen(1).MaxLen(80).Comment("The name of the adapter Go configuration registers; the module ships none."),
		z0.JSON("config").Optional().Comment("Not secret."),
		z0.Text("secret").Secret().Optional(),
	}
}

// FlowTask is a thing a person must settle: a run that is stuck, parked or expired. Written by the engine; a person resolves it.
type FlowTask struct{ z0.Schema }

// Fields lists the task.
func (FlowTask) Fields() []z0.Field {
	return []z0.Field{
		z0.Enum("status").Values("open", "resolved").Default("open").Strict().Filter(),
		z0.Enum("kind").Values("stuck", "parked", "expired").Filter(),
		z0.JSON("detail").Optional(),
		z0.String("resolved_by").MaxLen(255).Optional().Comment("Kept by the module."),
		z0.Time("resolved_at").Optional().Comment("Kept by the module."),
		z0.String("reason").MaxLen(500).Optional().Comment("The input of resolve."),
	}
}

// Edges: the run.
func (FlowTask) Edges() []z0.Edge { return []z0.Edge{z0.To("run", FlowRun{})} }

// Moves: resolve.
func (FlowTask) Moves() []z0.Move {
	return []z0.Move{z0.MoveTo("resolve", "status", "resolved").From("open").Input("reason")}
}

// FlowTrigger is what starts a flow: an event on a resource or a schedule. Written by the trigger part of the module; its principal is the
// one that set it, stamped from the request, never the body.
type FlowTrigger struct{ z0.Schema }

// Fields lists the trigger.
func (FlowTrigger) Fields() []z0.Field {
	return []z0.Field{
		z0.Enum("kind").Values("event", "schedule"),
		z0.String("resource").MaxLen(80).Optional().Comment("event: the resource whose writes fire it."),
		z0.String("cron").MaxLen(120).Optional().Comment("schedule."),
		z0.String("zone").MaxLen(64).Optional().Comment("schedule."),
		z0.JSON("writer_kinds").Optional().Comment("The kinds of writer that may fire it. A trigger that admits visitors or agents makes the version high impact: checked where triggers are written."),
		z0.String("principal_actor").MaxLen(255).Optional(),
		z0.String("principal_via").MaxLen(255).Optional(),
		z0.String("principal_kind").MaxLen(16).Optional(),
		z0.String("principal_token_kind").MaxLen(32).Optional(),
		z0.JSON("principal_scopes").Optional(),
		z0.Time("set_at").Optional(),
		z0.Enum("status").Values("active", "suspended").Default("active").Filter(),
		z0.Time("last_due").Optional(),
	}
}

// Edges: the version it fires.
func (FlowTrigger) Edges() []z0.Edge { return []z0.Edge{z0.To("flow_version", FlowVersion{})} }
