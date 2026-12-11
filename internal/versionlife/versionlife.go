// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package versionlife is the one life of a versioned record that core keeps in two places: a decision and its table, a flow and its
// definition. A parent names the version in force; a version is a draft, which is edited, then active; the activation of another retires
// it; a draft may be discarded. The two hooks of a resource pair are built from a [Spec].
package versionlife

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"

	"github.com/agentum-cloud/z0/internal/model"
)

// The statuses of a version.
const (
	StatusDraft     = "draft"
	StatusActive    = "active"
	StatusRetired   = "retired"
	StatusDiscarded = "discarded"
)

// Spec says what one use of the frame names and checks.
type Spec struct {
	Parent, Version string   // the resources: "decision", "decision_version"
	ParentKey       string   // the field of a version that names its parent: "decision_id"
	Pointer         string   // the field of the parent that names the version in force: "active_version_id"
	Frozen          []string // the content of a version: what only a draft changes, and never the request that moves it
	Activated       string   // the field of a version (HookSet) that every activation stamps with its instant; "" stamps none
	// MayCreate asks the rules whether the caller may create rec: a no is model.ErrAsRule, so the save tells a caller with no right nothing
	// about other records. Nil asks nothing.
	MayCreate func(ctx context.Context, req model.Request, rec map[string]any) error
	// Check judges the content of rec against its parent, as a draft is saved and as a version is activated, and returns the HookSet fields
	// the save writes, each one even when empty (not an activation). req is the request that saves or activates: its At is the clock of the database,
	// and [model.IsStep] says it is core's own declaration of the seed. Nil checks nothing.
	Check func(ctx context.Context, req model.Request, parent, rec map[string]any) (set map[string]any, err error)
	// Activating judges rec as it is activated, after Check, in the transaction of the activation: an error refuses it. Nil asks nothing.
	Activating func(ctx context.Context, parent, rec map[string]any) error
}

// MayCreate asks allowed whether the caller may create rec; it is the MayCreate of a Spec whose core rules are allowed.
func MayCreate(ctx context.Context, allowed func(context.Context, model.Request) error, req model.Request, rec map[string]any) error {
	if req.Op != model.OpCreate || model.IsStep(req) { // core's own declaration of the seed is no caller to ask the rules of
		return nil
	}
	// who asks is the actor of ctx; req gives the instant and the handler's mark (a row on $request.handler reads it)
	err := allowed(ctx, model.Request{Resource: req.Resource, Op: model.OpCreate, New: rec, At: req.At, Handler: req.Handler})
	if errors.Is(err, model.ErrForbidden) {
		return model.ErrAsRule
	}
	return err
}

// step says req is a write the activation of a version of s makes of itself (the pointer of its parent, the retirement of the version it
// replaces): queued by [model.QueueStep] under the version, whose move the table in force judged; its steps are not judged again.
func (s Spec) step(req model.Request) bool {
	return model.IsStep(req) && req.Outer.Resource == s.Version
}

// GuardPointer refuses a write of the pointer of the parent that is not a step of an activation.
func (s Spec) GuardPointer(req model.Request, rec map[string]any) error {
	if rec[s.Pointer] != req.Old[s.Pointer] && !s.step(req) {
		return fmt.Errorf("%s is written only by the activation of a version", s.Pointer)
	}
	return nil
}

// VersionHook is the hook of the version resource: the content of a draft is checked as it is saved, the content of every other version is
// kept, and so is the version in force.
func (s Spec) VersionHook(ctx context.Context, req model.Request, rec map[string]any) error {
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
		if moved && rec["status"] == StatusRetired && !s.step(req) {
			return errors.New("a version is retired by the activation of another, never by itself")
		}
		if moved || req.Old["status"] != StatusDraft { // what is judged for a move is what was stored: no move carries content
			for _, k := range s.Frozen {
				if !SameJSON(req.Old[k], rec[k]) {
					return fmt.Errorf("%s: only a draft is edited, and never by the request that moves it", k)
				}
			}
			if moved && rec["status"] == StatusActive {
				return s.activate(ctx, req, rec)
			}
			return nil
		}
	}
	if s.MayCreate != nil && !model.IsStep(req) { // core's own declaration of the seed is no caller to ask the rules of
		if err := s.MayCreate(ctx, req, rec); err != nil {
			return err
		}
	}
	if s.Check == nil {
		return nil
	}
	parent, err := s.parent(ctx, rec)
	if err != nil {
		return err
	}
	set, err := s.Check(ctx, req, parent, rec)
	if err != nil {
		return err
	}
	for k, v := range set {
		rec[k] = v
	}
	return nil
}

// parent is the parent record of the version rec.
func (s Spec) parent(ctx context.Context, rec map[string]any) (map[string]any, error) {
	id, _ := rec[s.ParentKey].(string)
	p, found, err := model.ReaderFrom(ctx).Get(s.Parent, id)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("%s: no such %s", s.ParentKey, s.Parent)
	}
	return p, nil
}

// activate is the activation: a content the app no longer reads is refused; else the version in force is retired and the parent names
// this one. The two writes are queued: they run after the move is judged (by the table in force before it) and stored.
func (s Spec) activate(ctx context.Context, req model.Request, rec map[string]any) error {
	parent, err := s.parent(ctx, rec)
	if err != nil {
		return err
	}
	if s.Check != nil {
		if _, err := s.Check(ctx, req, parent, rec); err != nil {
			return err
		}
	}
	if s.Activating != nil {
		if err := s.Activating(ctx, parent, rec); err != nil {
			return err
		}
	}
	if s.Activated != "" {
		rec[s.Activated] = model.TimeText(req.At)
	}
	id := Str(req.Old, "id")
	if old := Str(parent, s.Pointer); old != "" && old != id {
		if err := model.QueueStep(ctx, s.Version, old, map[string]any{"status": StatusRetired}); err != nil {
			return err
		}
	}
	return model.QueueStep(ctx, s.Parent, Str(parent, "id"), map[string]any{s.Pointer: id})
}

// SameJSON says a and b marshal to the same JSON: the equality of two values of a decoded record.
func SameJSON(a, b any) bool {
	x, _ := json.Marshal(a) // values of a decoded record marshal
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

var idShape = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// IDShaped says s has the shape of a record id (a UUID in lower case). A parent is named by its name or by its id and a value of this shape
// is an id only, so the name of a parent never has it: the two spaces do not overlap.
func IDShaped(s string) bool { return idShape.MatchString(s) }

// NameNotID refuses a new name of rec that has the shape of an id: a parent (a decision, a flow) is named by its name or by its id, so no
// name is shaped like one.
func NameNotID(req model.Request, rec map[string]any) error {
	if n, _ := rec["name"].(string); IDShaped(n) && (req.Old == nil || req.Old["name"] != rec["name"]) {
		return model.FieldError{Field: "/name", Code: "bad_name", Detail: "a name is never shaped like an id (a UUID)"}
	}
	return nil
}

// Str is the string at k of m, "" when it is none.
func Str(m map[string]any, k string) string { s, _ := m[k].(string); return s }
