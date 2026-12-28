// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/model"
)

// The flow engine's seven resources are core's, as the decision tables are: a flow, the versions of its definition, the runs of a version, the
// steps of a run, the waits of a run, the scan state of an `at` version and the task an ended schedule leaves (docs/flow.md, "The seven resources"). The permission table in force of a
// resource judges it; one with none is closed. The hooks are in internal/flow and are set at assembly with the judge's.

// flow is the name of a flow and the version in force.
type flow struct{ Schema }

// Fields lists the flow.
func (flow) Fields() []Field {
	return []Field{
		String("name").MinLen(1).MaxLen(63).Unique().Filter(),
		String("title").MaxLen(120).Optional(),
		String("description").MaxLen(2000).Optional(),
		Time(fl.FieldActivatedAt).Optional().HookSet().Comment("The instant of the latest activation; stamped by the activate action, never written by a client. No date at or before it makes a run of the flow."),
		Time(fl.FieldScheduleStartedAt).Optional().HookSet().Comment("The start of the flow's schedule: the activation that put a version with a schedule in force while none was. Kept across a handover to a version with one, cleared by one with none; never written by a client. No due instant at or before it makes a run."),
		String("trigger_type").MaxLen(100).Optional().HookSet().Filter().Comment("The event the definition in force is triggered by, <resource>.<op|action>, or at:<resource> for an `at` trigger; copied from the version at each activation, never written by a client."),
		Bool(fl.FieldOneRunPerRecord).Optional().Default(true).Comment("One live run of the flow for a record; copied to each run. Changed only while no run of the flow is live."),
	}
}

// Actor: a run acts as the flow, so z0 draws its id (a client names none).
func (flow) Actor() bool { return true }

// Edges: the version in force, written by the activate action alone (its Input; any other write of it is 400 immutable).
func (flow) Edges() []Edge { return []Edge{To("active_version", flowVersion{}).Optional().Immutable()} }

// Actions: activate puts a version of this flow in force; the request is judged by the table in force of flow.
// Law: Decisions.one_activation_per_revision
func (flow) Actions() []Action { return []Action{Act(model.ActionActivate).Input("active_version_id")} }

// flowVersion is one version of the definition of a flow.
type flowVersion struct{ Schema }

// Immutable: a version is created, read and deleted, never written; the flow's activate action puts one in force.
// Law: Decisions.immutable_resource_constant
func (flowVersion) Immutable() bool { return true }

// Fields lists the version.
func (flowVersion) Fields() []Field {
	return []Field{
		JSON("definition").grammar(fl.DefinitionGrammar).Comment("The flow as data: trigger, steps. Its JSON Schema is the entry z0_flow_definition of components/schemas (OpenAPI; in /catalogue.json a row holds it under $defs); the words are in docs/flow.md."),
		String("trigger_type").MaxLen(100).Optional().HookSet().Filter().Comment("The event the definition is triggered by, <resource>.<op|action>, or at:<resource> for an `at` trigger; written by the save, never by a client."),
		JSON("warnings").Optional().HookSet().Comment("What the save says of the definition it kept, as {field, code, detail}, field a JSON Pointer; written by the save, never by a client."),
	}
}

// Edges: the flow the version is of.
func (flowVersion) Edges() []Edge { return []Edge{To("flow", flow{}).Immutable()} }

// flowRun is one run of a version. A client reads it and asks the actions; the engine writes it.
type flowRun struct{ Schema }

// Fields lists the run.
func (flowRun) Fields() []Field {
	return []Field{
		JSON("input").Optional().Immutable().Comment("The record that started the run, or the body of a manual start."),
		String("started_by").MaxLen(255).Optional().Immutable().Comment("Who started the run; written by the engine."),
		JSON("started_via").Optional().Immutable().Comment("The ids of the accounts the starter acted through (its Via: an agent for a person, the chain of the flow that started this one); written by the engine."),
		String("trigger_key").MaxLen(255).Optional().Unique().Immutable().Comment("One run for each event, each due instant; written by the engine."),
		String("record_id").MaxLen(36).Optional().Filter().Immutable().NotEdge().Comment("The record that started the run, empty for a schedule; written by the engine. Not an edge: the resource is the flow's trigger's, and the run outlives a delete of the record."),
		Bool(fl.FieldOneRunPerRecord).Default(false).Immutable().Comment("Copied from the flow in the transaction that makes the run: one live run of the flow for the record."),
		Enum("status").Values(fl.RunRunning, fl.RunPaused, fl.RunIncident, fl.RunCompensating, fl.RunCompleted, fl.RunCompensated, fl.RunTerminated).Default(fl.RunRunning).Filter(),
		String("node").MaxLen(100).Optional().Comment("The stepId the run is at."),
		String(fl.FieldIncidentCode).MaxLen(40).Optional().Comment("The code of the incident, empty unless the run is one; written by the engine."),
		Int("try").Min(1).Default(1).HookSet().Comment("The count of the operator's retries, plus one: every row the engine makes for the run carries it as its try. Written by the retry action."),
		Time("paused_at").Optional().HookSet().Comment("The database time of the pause; empty when the run is not paused."),
		Bool("planned").Default(false).Comment("True once the undo plan of a compensation is made; written by the engine."),
		JSON("plan").Optional().HookSet().Comment("The stepIds the compensation undoes, in the order it undoes them; written by the engine with planned."),
		Bool(fl.FieldCompensationStarted).Default(false).HookSet().Comment("True once the compensate action was made: a run that began to compensate never goes forward again; written by the action."),
		Time(fl.FieldDueAt).Optional().Filter().Comment("The due instant of a schedule run (the one its trigger_key names); empty for any other run. Written by the Hook of the create."),
		JSON(fl.FieldSettlement).Optional().Immutable().Comment(`The claim of the last settle: {"node", "landed", "outputs"}. Written by the settle action alone; the step row it names keeps what it says, who said it and when.`),
	}
}

// Edges: the flow and the version the run is of.
func (flowRun) Edges() []Edge {
	return []Edge{To("flow", flow{}).Immutable().Optional(), To("flow_version", flowVersion{}).Immutable().Optional()} // a manual start gives one of them, the Hook both
}

// Actions are the ones a person makes of a run; completed, compensated and the actions of the engine itself are its own writes. Settle changes no
// status: it writes the step its claim names, and the run stays an incident. Compensate undoes what the run did and terminate ends it for good, and no
// action takes either back: they are high impact, so a client asks its person first (a mark, which no permission reads).
func (flowRun) Actions() []Action {
	return []Action{
		Act(fl.ActionRetry).Sets("status", fl.RunRunning).From(fl.RunIncident),
		Act(fl.ActionPause).Sets("status", fl.RunPaused).From(fl.RunRunning),
		Act(fl.ActionResume).Sets("status", fl.RunRunning).From(fl.RunPaused),
		Act(fl.ActionCompensate).Sets("status", fl.RunCompensating).From(fl.RunRunning, fl.RunIncident, fl.RunPaused).HighImpact().
			Comment("What the run has done is undone, the last step first, where the flow says how. A step for which it does not say stays done. The run does not go on afterwards."),
		Act(fl.ActionTerminate).Sets("status", fl.RunTerminated).From(fl.RunRunning, fl.RunIncident, fl.RunPaused).HighImpact().
			Comment("The run ends here for good. What it has done stays done: nothing is undone."),
		Act(fl.ActionSettle).Input(fl.FieldSettlement),
	}
}

// partials: one live run of a flow for a record, where the run asks for it.
// The full index of record_id (deleted rows too, which the live one of the Filter leaves out) serves the mask of an erase: namingInput.
func (flowRun) partials() []model.Index {
	return []model.Index{fl.OneLiveRun(), {Name: "flow_runs_record_id_all_idx", Columns: []string{"record_id"}}}
}

// contains: an erase finds the runs that name a record by jsonb containment on the input (internal/postgres, namingInput).
func (flowRun) contains() []string { return []string{"input"} }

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
		Time(fl.FieldDecidedAt).Immutable().Comment("The instant the step was decided at, written once with the row: its when, its values, the rules' check of its call and its end read it as now, on every drive."),
		Int(fl.FieldSends).Min(0).Optional().Comment("How many times the call of the step was sent under its key; each send is recorded, in a write of its own, before it leaves."),
		Time(fl.FieldSentAt).Optional().HookSet().Comment("The database's instant of the first send of the step; empty for a step never sent. Its key's window is counted from it."),
		Time(fl.FieldLastSentAt).Optional().HookSet().Comment("The database's instant of the latest send of the step: no request of it lands after this plus L, from which an unknown outcome may be settled."),
		String(fl.FieldSettledBy).MaxLen(255).Optional().HookSet().Comment("Who settled the unknown outcome of the step (the actor of the settle of its run)."),
		String(fl.FieldSettledKind).MaxLen(40).Optional().HookSet().Comment("The kind of the principal that settled the step."),
		String(fl.FieldSettledVia).Optional().HookSet().Comment("The accounts the principal that settled the step acted through."),
		Time(fl.FieldSettledAt).Optional().HookSet().Comment("The database's instant of the settle of the step."),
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
		String("record_id").MaxLen(36).Filter().NotEdge().Comment("The record waited for, of the resource named in resource. Not an edge: the resource varies, and a wait ends gone when the record is deleted, never blocks its delete."),
		JSON("until").Comment("A copy of the condition, on the fields of the record."),
		Time("deadline").Comment("The instant the wait ends, absolute whichever way the step declared it."),
		Enum("deadline_kind").Values(fl.DeadlineDuration, fl.DeadlineInstant),
		Time(fl.FieldDecidedAt).Immutable().Comment("The instant the driver judged the wait step's when at: the wait is not judged again while this row stands, and the row of the step it ends in takes it."),
		Enum("status").Values(fl.WaitWaiting, fl.WaitMatched, fl.WaitTimedOut, fl.WaitCancelled, fl.WaitGone).Default(fl.WaitWaiting).Filter(),
		String(fl.FieldWakeEventID).MaxLen(36).Optional().Comment("The event that woke the run, for the operator."),
		String("ended_code").MaxLen(40).Optional().Comment("Why a wait that ended gone did: wait_record_gone, or wait_read_refused when the record is there and the run may not read it; written by the Hook."),
	}
}

// Edges: the run.
func (flowWait) Edges() []Edge { return []Edge{To("flow_run", flowRun{}).Immutable()} }

// Indexes: one wait for each try of a node of a run: two drives that both register meet the key, and the second reads the rows again.
// Law: FlowDecide.one_decision_per_try
func (flowWait) Indexes() []Index { return []Index{Unique("flow_run", "node", "try")} }

// partials: the rows still waiting, by the record waited for.
func (flowWait) partials() []model.Index { return []model.Index{fl.WaitingOn()} }

// flowScan is the scan state of an `at` version: one row for each version, made by its first scan. It is a table of its own, never a field of flows: a write
// of a watched record reads the flows table to find the version in force (its Match), and a pass that wrote a flow would abort every such write that is
// open across it (SERIALIZABLE read locks cover the whole of a small table). No Match reads this one.
// Law: FlowAt.due_attempted
type flowScan struct{ Schema }

// Fields lists the scan state.
func (flowScan) Fields() []Field {
	return []Field{
		Time(fl.FieldScannedUntil).Optional().Comment("The instant the last scan of the version reached; written by the engine alone."),
		Time(fl.FieldScanReach).Optional().Comment("The end of the latest scan of the version that began, written before the scan lists, never back; engine only."),
	}
}

// Edges: the version the scan is of; one row for each. A delete of the version deletes its row (Cascade: the row belongs to its version, so a version that was ever
// scanned can be deleted; the Hook and the row `ends-with-version` of the first table let that delete through and no other).
func (flowScan) Edges() []Edge {
	return []Edge{To("flow_version", flowVersion{}).Unique().Immutable().Cascade()}
}

// flowTask is what the end of a flow's schedule leaves for a person: the first due instant of it that no run fired (docs/flow.md, "Schedules"). The
// transaction that ends the schedule makes it, as a step of the activate (internal/flow); no client and no handler makes one, and none is written. A
// person reads it and closes it by deleting it, as the rows of its table let them; the first tables open none.
// Law: Schedule.end_writes_one_task
type flowTask struct{ Schema }

// Immutable: a task is made, read and deleted, never written.
func (flowTask) Immutable() bool { return true }

// Fields lists the task.
func (flowTask) Fields() []Field {
	return []Field{
		Time(fl.FieldScheduleStartedAt).Comment("The start of the schedule that ended: the flow's schedule_started_at then."),
		Time(fl.FieldDueAt).Filter().Comment("The first due instant of the schedule that no run fired: the next after the later of its latest run and its start."),
	}
}

// Edges: the flow whose schedule ended; a delete of the flow deletes its tasks.
func (flowTask) Edges() []Edge { return []Edge{To("flow", flow{}).Immutable().Cascade()} }

// Indexes: one task for each schedule of a flow (its start), however often the end is made again.
func (flowTask) Indexes() []Index { return []Index{Unique("flow", fl.FieldScheduleStartedAt)} }
