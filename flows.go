// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/versionlife"
)

// The flow engine's five resources are core's, as the decision tables are: a flow, the versions of its definition, the runs of a version, the
// steps of a run and the waits of a run (docs/flow.md, "The five resources"). The permission table in force of a resource judges it; one with none is
// closed. The hooks are in internal/flow and are set at assembly with the judge's.

// flow is the name of a flow and the version in force.
type flow struct{ Schema }

// Fields lists the flow.
func (flow) Fields() []Field {
	return []Field{
		String("name").MinLen(1).MaxLen(63).Unique().Filter(),
		String("title").MaxLen(120).Optional(),
		String("description").MaxLen(2000).Optional(),
		String("active_version_id").MaxLen(36).Optional().Comment("The version in force; only an activation writes it."),
		Bool(fl.OneRunKey).Optional().Default(true).Comment("One live run of the flow for a record; copied to each run. Changed only while no run of the flow is live."),
		Time(fl.CursorKey).Optional().Comment("The instant the last scan of an `at` trigger reached, kept across an activation; written by the engine alone."),
	}
}

// Actor: a run acts as the flow, so z0 draws its id (a client names none).
func (flow) Actor() bool { return true }

// flowVersion is one version of the definition of a flow.
type flowVersion struct{ Schema }

// Fields lists the version.
func (flowVersion) Fields() []Field {
	return []Field{
		JSON("definition").grammar(fl.DefinitionGrammar).Comment("The flow as data: trigger, steps. Its JSON Schema is the entry z0_flow_definition of components/schemas (OpenAPI; in /catalogue.json a row holds it under $defs); the words are in docs/flow.md."),
		String("trigger_type").MaxLen(100).Optional().HookSet().Filter().Comment("The operation event the definition is triggered by, <resource>.<op|action>; written by the save, never by a client."),
		Enum("status").Values(versionlife.StatusDraft, versionlife.StatusActive, versionlife.StatusRetired, versionlife.StatusDiscarded).Default(versionlife.StatusDraft).Strict().Filter(),
		Time(fl.ActivatedKey).Optional().HookSet().Comment("The instant of the latest activation; stamped by the activation, never written by a client. No due instant before it makes a run of the version."),
	}
}

// Edges: the flow the version is of.
func (flowVersion) Edges() []Edge { return []Edge{To("flow", flow{}).Immutable()} }

// Actions are activate, discard and retire; retire is only a step of an activation.
func (flowVersion) Actions() []Action {
	return []Action{
		Act("activate").Sets("status", versionlife.StatusActive).From(versionlife.StatusDraft, versionlife.StatusRetired),
		Act("discard").Sets("status", versionlife.StatusDiscarded).From(versionlife.StatusDraft),
		Act("retire").Sets("status", versionlife.StatusRetired).From(versionlife.StatusActive),
	}
}

// flowRun is one run of a version. A client reads it and asks the actions; the engine writes it.
type flowRun struct{ Schema }

// Fields lists the run.
func (flowRun) Fields() []Field {
	return []Field{
		JSON("input").Optional().Immutable().Comment("The record that started the run, or the body of a manual start."),
		String("started_by").MaxLen(255).Optional().Immutable().Comment("Who started the run; written by the engine."),
		JSON("started_via").Optional().Immutable().Comment("The ids of the accounts the starter acted through (its Via: an agent for a person, the chain of the flow that started this one); written by the engine."),
		String("trigger_key").MaxLen(255).Optional().Unique().Immutable().Comment("One run for each event, each due instant; written by the engine."),
		String("record_id").MaxLen(36).Optional().Filter().Immutable().Comment("The record that started the run, empty for a schedule; written by the engine."),
		Bool("one_per_record").Default(false).Immutable().Comment("Copied from the flow in the transaction that makes the run: one live run of the flow for the record."),
		Enum("status").Values(fl.RunRunning, fl.RunPaused, fl.RunIncident, fl.RunCompensating, fl.RunDone, fl.RunCompensated, fl.RunTerminated).Default(fl.RunRunning).Filter(),
		String("node").MaxLen(100).Optional().Comment("The stepId the run is at."),
		String("why").MaxLen(40).Optional().Comment("The code of the incident, empty unless the run is one; written by the engine."),
		Int("try").Min(1).Default(1).HookSet().Comment("The count of the operator's retries, plus one: every row the engine makes for the run carries it as its try. Written by the retry action."),
		Time("paused_at").Optional().HookSet().Comment("The database time of the pause; empty when the run is not paused."),
		Bool("planned").Default(false).Comment("True once the undo plan of a compensation is made; written by the engine."),
		JSON("plan").Optional().HookSet().Comment("The stepIds the compensation undoes, in the order it undoes them; written by the engine with planned."),
		Bool("undoing").Default(false).HookSet().Comment("True once the compensate action was made: a run that began to compensate never goes forward again; written by the action."),
		Time(fl.DueKey).Optional().Filter().Comment("The due instant of a schedule run (the one its trigger_key names); empty for any other run. Written by the Hook of the create."),
	}
}

// Edges: the flow and the version the run is of.
func (flowRun) Edges() []Edge {
	return []Edge{To("flow", flow{}).Immutable().Optional(), To("flow_version", flowVersion{}).Immutable().Optional()} // a manual start gives one of them, the Hook both
}

// Actions are the ones a person makes of a run; done, compensated and the actions of the engine itself are its own writes.
func (flowRun) Actions() []Action {
	return []Action{
		Act("retry").Sets("status", fl.RunRunning).From(fl.RunIncident),
		Act("pause").Sets("status", fl.RunPaused).From(fl.RunRunning),
		Act("resume").Sets("status", fl.RunRunning).From(fl.RunPaused),
		Act("compensate").Sets("status", fl.RunCompensating).From(fl.RunRunning, fl.RunIncident, fl.RunPaused),
		Act("terminate").Sets("status", fl.RunTerminated).From(fl.RunRunning, fl.RunIncident, fl.RunPaused),
	}
}

// partials: one live run of a flow for a record, where the run asks for it.
func (flowRun) partials() []model.Partial { return []model.Partial{fl.OneLiveRun()} }

// flowStep is one try of one step of a run; the engine writes it.
type flowStep struct{ Schema }

// Fields lists the step.
func (flowStep) Fields() []Field {
	return []Field{
		String("node").MaxLen(100),
		Int("try").Min(1),
		Enum("status").Values(fl.StepActive, fl.StepCompleted, fl.StepSkipped, fl.StepFailed, fl.StepCompensated).Default(fl.StepActive).Filter(),
		JSON("outcome").Optional().Comment("The answer the step keeps, the refusal code a declared expect turned into a result included."),
		String("if_match").MaxLen(255).Optional().Comment("The version of the record the call acts on, read before the send and written once with the step, so a resend is the same request."),
	}
}

// Edges: the run.
func (flowStep) Edges() []Edge { return []Edge{To("flow_run", flowRun{}).Immutable()} }

// Indexes: one row for each try of a node of a run.
func (flowStep) Indexes() []Index { return []Index{Unique("flow_run", "node", "try")} }

// flowWait is the wait of a run for a record to satisfy a condition; the engine writes it.
type flowWait struct{ Schema }

// Fields lists the wait.
func (flowWait) Fields() []Field {
	return []Field{
		String("node").MaxLen(100),
		Int("try").Min(1),
		String("resource").MaxLen(40).Comment("The resource of the record waited for."),
		String("target_id").MaxLen(36).Filter().Comment("The record waited for."),
		JSON("until").Comment("A copy of the condition, on the fields of the record."),
		Time("deadline").Comment("The instant the wait ends, absolute whichever way the step declared it."),
		Enum("deadline_kind").Values(fl.DeadlineDuration, fl.DeadlineInstant),
		Enum("status").Values(fl.WaitWaiting, fl.WaitMatched, fl.WaitTimeout, fl.WaitCancelled, fl.WaitGone).Default(fl.WaitWaiting).Filter(),
		String("woken_by").MaxLen(36).Optional().Comment("The event that woke the run, for the operator."),
		String("ended_code").MaxLen(40).Optional().Comment("Why a wait that ended gone did: wait_record_gone, or wait_read_refused when the record is there and the run may not read it; written by the Hook."),
	}
}

// Edges: the run.
func (flowWait) Edges() []Edge { return []Edge{To("flow_run", flowRun{}).Immutable()} }

// partials: the rows still waiting, by the record waited for.
func (flowWait) partials() []model.Partial { return []model.Partial{fl.WaitingOn()} }
