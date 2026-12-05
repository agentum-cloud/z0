// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/agentum-cloud/z0/internal/model"
)

// The statuses of a version: it is drafted, then active; a later activation retires it; a draft may be discarded.
const (
	StatusDraft     = "draft"
	StatusActive    = "active"
	StatusRetired   = "retired"
	StatusDiscarded = "discarded"
)

// The three resources core declares for the decision tables: a decision, its versions, and the approvals of a version.
const (
	ResDecision = "decision"
	ResVersion  = "decision_version"
	ResApproval = "decision_approval"
)

// Hooks is rs with the hooks of the three decision resources and evaluate on decision ([Judge.Read]); every other resource is left as
// it is.
func (j *Judge) Hooks(rs []model.Resource) []model.Resource {
	out := make([]model.Resource, len(rs))
	for i, r := range rs {
		switch r.Name {
		case ResDecision:
			r.Hook, r.Reads = j.decisionHook, []model.ReadOp{j.Read()}
		case ResVersion:
			r.Hook = j.versionHook
		case ResApproval:
			r.Hook = j.approvalHook
		}
		out[i] = r
	}
	return out
}

// decisionHook refuses a resource the app has not, and a client's write of active_version_id.
func (j *Judge) decisionHook(_ context.Context, req model.Request, rec map[string]any) error {
	if req.Op == model.OpDelete || req.Op == model.OpRestore {
		return nil
	}
	if rec["active_version_id"] != req.Old["active_version_id"] && !activationStep(req, rec) {
		return errors.New("active_version_id is written only by the activation of a version")
	}
	if r, ok := rec["resource"].(string); ok && req.Old == nil {
		if _, found := j.cat.Resources[r]; !found {
			return fmt.Errorf("resource: the app has no resource %q", r)
		}
	}
	return nil
}

// versionHook checks the table of a draft as it is saved, keeps the content of every other version, and the version in force undeleted.
func (j *Judge) versionHook(ctx context.Context, req model.Request, rec map[string]any) error {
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
				return j.activateSteps(ctx, req, rec)
			}
			return nil
		}
	}
	if err := j.mayCreate(ctx, req, rec); err != nil {
		return err
	}
	_, err := j.checkVersion(ctx, rec)
	return err
}

// mayCreate asks the rules whether the caller may create rec, for a Hook to call before it reads: a no is model.ErrAsRule, which core
// answers as the rule does, so the hook tells a caller with no right nothing about other records.
func (j *Judge) mayCreate(ctx context.Context, req model.Request, rec map[string]any) error {
	if req.Op != model.OpCreate {
		return nil
	}
	err := j.core.Allowed(ctx, model.Request{Resource: req.Resource, Op: model.OpCreate, New: rec, Actor: req.Actor, Kind: req.Kind})
	if errors.Is(err, model.ErrForbidden) {
		return model.ErrAsRule
	}
	return err
}

// checkVersion checks the table of the version rec against the resources of the app, as the table of its decision, which it returns.
func (j *Judge) checkVersion(ctx context.Context, rec map[string]any) (map[string]any, error) {
	id, _ := rec["decision_id"].(string)
	dec, found, err := model.ReaderFrom(ctx).Get(ResDecision, id)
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
	_, err = CheckDecisionTable(j.cat, resource, raw)
	return dec, err
}

// activateSteps is the activation: a table the app no longer reads is refused; else the version in force is retired and the decision
// names this one. The two writes are queued: they run after the move is judged (by the table in force before it) and stored.
func (j *Judge) activateSteps(ctx context.Context, req model.Request, rec map[string]any) error {
	dec, err := j.checkVersion(ctx, rec)
	if err != nil {
		return err
	}
	w := model.WriterFrom(ctx)
	id := Str(req.Old, "id")
	if old := Str(dec, "active_version_id"); old != "" && old != id {
		if err := w.Patch(ResVersion, old, map[string]any{"status": StatusRetired}); err != nil {
			return err
		}
	}
	return w.Patch(ResDecision, Str(dec, "id"), map[string]any{"active_version_id": id})
}

// activationStep says whether req, which leaves rec, is a write an activation makes of itself: the pointer of its decision, or the
// retirement of the version it replaces. Only the Hook of an activate asked by a client sets such an Outer.
func activationStep(req model.Request, rec map[string]any) bool {
	o := req.Outer
	if o == nil || o.Outer != nil || o.Resource != ResVersion || o.Move != "activate" || req.Old == nil {
		return false
	}
	switch req.Resource {
	case ResDecision:
		return req.Op == model.OpPatch && req.Old["id"] == o.Old["decision_id"] && rec["active_version_id"] == o.Old["id"]
	case ResVersion:
		return req.Move == "retire" && req.Old["id"] != o.Old["id"] && req.Old["decision_id"] == o.Old["decision_id"]
	}
	return false
}

func sameJSON(a, b any) bool {
	x, _ := json.Marshal(a) // values of a decoded record marshal
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// approvalHook compares record_version with the version of the record approved, in the transaction of the approval: an approval of
// anything else is refused as stale (409). One actor approves one content once (a count of approvals counts actors), and an approval is
// append-only.
func (j *Judge) approvalHook(ctx context.Context, req model.Request, rec map[string]any) error {
	switch req.Op {
	case model.OpDelete:
		return nil
	case model.OpCreate:
	default:
		return errors.New("an approval never changes and a withdrawn one is not restored: approve again")
	}
	if err := j.mayCreate(ctx, req, rec); err != nil {
		return err
	}
	id, _ := rec["decision_version_id"].(string)
	v, found, err := model.ReaderFrom(ctx).Get(ResVersion, id)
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
	mine, err := model.ReaderFrom(ctx).List(ResApproval, 1, model.CondEq("decision_version_id", id), model.CondEq("record_version", rec["record_version"]),
		model.CondEq("created_by", req.Actor))
	if err != nil {
		return err
	}
	if len(mine) > 0 {
		return errors.New("you already approved this content")
	}
	return nil
}

func Str(m map[string]any, k string) string { s, _ := m[k].(string); return s }
