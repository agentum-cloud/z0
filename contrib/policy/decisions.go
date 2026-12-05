// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/model"
)

// Decision is one decision table kept as records; with a resource it is the permission table of that resource, one per resource.
// The table itself is the content of its versions. Experimental.
type Decision struct{ z0.Schema }

// Fields lists the decision.
func (Decision) Fields() []z0.Field {
	return []z0.Field{
		z0.String("name").MinLen(1).MaxLen(63).Unique().Filter(),
		z0.String("title").MaxLen(120).Optional(),
		z0.String("description").MaxLen(2000).Optional(),
		z0.String("resource").MaxLen(40).Optional().Unique().Immutable().Filter().Comment("The resource this table is the permission table of, by name."),
		z0.String("active_version_id").MaxLen(36).Optional().Comment("The version in force; only an activation writes it."),
	}
}

// ScopeActions gives evaluate, which is no move, its own scope: "decisions:evaluate".
func (Decision) ScopeActions() []string { return []string{"evaluate"} }

// Hook refuses a resource the app has not, and a client's write of active_version_id.
func (Decision) Hook() z0.Hook {
	return func(_ context.Context, req model.Request, rec map[string]any) error {
		if req.Op == model.OpDelete || req.Op == model.OpRestore {
			return nil
		}
		if rec["active_version_id"] != req.Old["active_version_id"] && !activationStep(req, rec) {
			return errors.New("active_version_id is written only by the activation of a version")
		}
		if r, ok := rec["resource"].(string); ok && req.Old == nil {
			if _, found := runningCatalogue()[r]; !found {
				return fmt.Errorf("resource: the app has no resource %q", r)
			}
		}
		return nil
	}
}

// DecisionVersion is one version of the table of a decision. Experimental.
type DecisionVersion struct{ z0.Schema }

// Fields lists the version.
func (DecisionVersion) Fields() []z0.Field {
	return []z0.Field{
		z0.JSON("table").Comment("The table: hit, inputs, outputs, default, rows."),
		z0.String("reason").MaxLen(500).Optional().Comment("Why this change."),
		z0.Enum("status").Values(StatusDraft, StatusActive, StatusRetired, StatusDiscarded).Default(StatusDraft).Strict().Filter(),
	}
}

// Edges: the decision the version is of.
func (DecisionVersion) Edges() []z0.Edge {
	return []z0.Edge{z0.To("decision", Decision{}).Immutable()}
}

// Moves are activate, discard and retire; retire is only a step of an activation.
func (DecisionVersion) Moves() []z0.Move {
	return []z0.Move{
		z0.MoveTo("activate", "status", StatusActive).From(StatusDraft, StatusRetired),
		z0.MoveTo("discard", "status", StatusDiscarded).From(StatusDraft),
		z0.MoveTo("retire", "status", StatusRetired).From(StatusActive),
	}
}

// Hook checks the table of a draft as it is saved, keeps the content of every other version, and the version in force undeleted.
func (DecisionVersion) Hook() z0.Hook {
	return func(ctx context.Context, req model.Request, rec map[string]any) error {
		switch req.Op {
		case model.OpRestore:
			return nil
		case model.OpDelete:
			if req.Old["status"] == StatusActive {
				return errors.New("the version in force is not deleted: activate another first")
			}
			return nil
		}
		if req.Old != nil {
			moved := rec["status"] != req.Old["status"]
			if moved && rec["status"] == StatusRetired && !activationStep(req, rec) {
				return errors.New("a version is retired by the activation of another, never by itself")
			}
			if moved || req.Old["status"] != StatusDraft { // what is judged for a move is what was stored: no move carries content
				for _, k := range []string{"table", "reason", "decision_id"} {
					if !sameJSON(req.Old[k], rec[k]) {
						return fmt.Errorf("%s: only a draft is edited, and never by the request that moves it", k)
					}
				}
				if moved && rec["status"] == StatusActive {
					return activateSteps(ctx, req, rec)
				}
				return nil
			}
		}
		if err := mayCreate(ctx, req, rec); err != nil {
			return err
		}
		_, err := checkVersion(ctx, rec)
		return err
	}
}

// mayCreate asks the rules whether the caller may create rec, for a Hook to call before it reads: a no is z0.ErrAsRule, which core
// answers as the rule does, so the hook tells a caller with no right nothing about other records.
func mayCreate(ctx context.Context, req model.Request, rec map[string]any) error {
	if req.Op != model.OpCreate {
		return nil
	}
	p, ok := z0.PrincipalFrom(ctx)
	if !ok { // an app without WithAuth
		p = z0.Principal{Actor: req.Actor, Kind: req.Kind}
	}
	err := z0.Allowed(ctx, model.Request{Resource: req.Resource, Op: model.OpCreate, New: rec}, p)
	if errors.Is(err, model.ErrForbidden) {
		return model.ErrAsRule
	}
	return err
}

// checkVersion checks the table of the version rec against the catalogue of now, as the table of its decision, which it returns.
func checkVersion(ctx context.Context, rec map[string]any) (map[string]any, error) {
	id, _ := rec["decision_id"].(string)
	dec, found, err := model.ReaderFrom(ctx).Get("decision", id)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, errors.New("decision_id: no such decision")
	}
	raw, err := json.Marshal(rec["table"])
	if err != nil {
		return nil, err
	}
	resource, _ := dec["resource"].(string)
	_, err = checkDecisionTable(runningCatalogue(), resource, raw)
	return dec, err
}

// activateSteps is the activation: a table the catalogue no longer reads is refused; else the version in force is retired and the
// decision names this one. The two writes are queued: they run after the move is judged (by the table in force before it) and stored.
func activateSteps(ctx context.Context, req model.Request, rec map[string]any) error {
	dec, err := checkVersion(ctx, rec)
	if err != nil {
		return err
	}
	w := model.WriterFrom(ctx)
	id := str(req.Old, "id")
	if old := str(dec, "active_version_id"); old != "" && old != id {
		if err := w.Patch("decision_version", old, map[string]any{"status": StatusRetired}); err != nil {
			return err
		}
	}
	return w.Patch("decision", str(dec, "id"), map[string]any{"active_version_id": id})
}

// activationStep says whether req, which leaves rec, is a write an activation makes of itself: the pointer of its decision, or the
// retirement of the version it replaces. Only the Hook of an activate asked by a client sets such an Outer.
func activationStep(req model.Request, rec map[string]any) bool {
	o := req.Outer
	if o == nil || o.Outer != nil || o.Resource != "decision_version" || o.Move != "activate" || req.Old == nil {
		return false
	}
	switch req.Resource {
	case "decision":
		return req.Op == model.OpPatch && req.Old["id"] == o.Old["decision_id"] && rec["active_version_id"] == o.Old["id"]
	case "decision_version":
		return req.Move == "retire" && req.Old["id"] != o.Old["id"] && req.Old["decision_id"] == o.Old["decision_id"]
	}
	return false
}

func sameJSON(a, b any) bool {
	x, _ := json.Marshal(a) // values of a decoded record marshal
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// DecisionApproval is one actor's approval of the content of a version: record_version is the version of the record the approver read.
// It is never changed; deleting it withdraws it. Who may approve is a row of its permission table. Experimental.
type DecisionApproval struct{ z0.Schema }

// Fields lists the approval.
func (DecisionApproval) Fields() []z0.Field {
	return []z0.Field{
		z0.Int("record_version").Immutable(),
		z0.String("reason").MaxLen(500).Optional().Immutable(),
	}
}

// Edges: the version approved.
func (DecisionApproval) Edges() []z0.Edge {
	return []z0.Edge{z0.To("decision_version", DecisionVersion{}).Immutable()}
}

// Hook compares record_version with the version of the record approved, in the transaction of the approval: an approval of anything
// else is refused as stale (409). One actor approves one content once (a count of approvals counts actors), and an approval is
// append-only.
func (DecisionApproval) Hook() z0.Hook {
	return func(ctx context.Context, req model.Request, rec map[string]any) error {
		switch req.Op {
		case model.OpDelete:
			return nil
		case model.OpCreate:
		default:
			return errors.New("an approval never changes and a withdrawn one is not restored: approve again")
		}
		if err := mayCreate(ctx, req, rec); err != nil {
			return err
		}
		id, _ := rec["decision_version_id"].(string)
		v, found, err := model.ReaderFrom(ctx).Get("decision_version", id)
		if err != nil {
			return err
		}
		if !found {
			return errors.New("decision_version_id: no such version")
		}
		if fmt.Sprint(rec["record_version"]) != fmt.Sprint(v["version"]) {
			return fmt.Errorf("record_version %v is not the version of the record: read it again before approving: %w", rec["record_version"], model.ErrStale)
		}
		// ponytail: a read, not a unique index (Indexes takes no system column): SERIALIZABLE keeps two of them from both passing.
		mine, err := model.ReaderFrom(ctx).List("decision_approval", 1, model.CondEq("decision_version_id", id), model.CondEq("record_version", rec["record_version"]),
			model.CondEq("created_by", req.Actor))
		if err != nil {
			return err
		}
		if len(mine) > 0 {
			return errors.New("you already approved this content")
		}
		return nil
	}
}

func newJudge(schemas []z0.Interface) *judge {
	j := &judge{moves: map[string][]z0.Move{}}
	for _, s := range schemas {
		if m, ok := s.(interface{ Moves() []z0.Move }); ok {
			j.moves[z0.ResourceName(s)] = m.Moves()
		}
	}
	return j
}

// Decisions is the second engine, the decision tables as records: the list of the app with Decision, DecisionVersion and
// DecisionApproval added, and the options that wire it. An app takes this or [Schemas] and [Options], never both. Every request is judged
// by the version in force of the permission table of its resource; a resource with none is closed, whatever its Go Policy says. POST
// /decisions/{id}/evaluate computes a table without writing. At start an app with no decision gets the first tables, for the ids of
// [WithOwners] and the app's own of [WithSeedFile]; `policy force-activate -reason TEXT seed` puts them back. Experimental.
func Decisions(app []z0.Interface, opts ...CatalogueOption) ([]z0.Interface, []z0.Option, error) {
	all := append(slicesClone(app), Decision{}, DecisionVersion{}, DecisionApproval{})
	if err := register(all, opts...); err != nil {
		return nil, nil, err
	}
	var o catalogueOptions
	for _, f := range opts {
		f(&o)
	}
	j := newJudge(all)
	j.owners, j.seedFile = o.owners, o.seedFile
	return all, []z0.Option{z0.WithRules(j.rules), z0.WithStartup(j.start), z0.WithForceActivate(j.force), z0.WithMiddleware(j.routes), z0.WithDocs(evaluateDocs)}, nil
}
