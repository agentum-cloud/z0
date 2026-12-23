// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package versionlife is the one life of a versioned record that core keeps in two places: a decision and its table, a flow and its
// definition. A version is immutable: it is created, read and deleted, never written. The parent names the version in force by a pointer
// that only its `activate` action writes (the engine's own: If-Match, the parent's table in force); [Spec.ParentHook] checks the activation,
// [Spec.VersionHook] the create of a version.
package versionlife

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/agentum-cloud/z0/internal/model"
)

// Spec says what one use of the frame names and checks.
type Spec struct {
	Parent, Version string   // the resources: "decision", "decision_version"
	ParentKey       string   // the field of a version that names its parent: "decision_id"
	Pointer         string   // the field of the parent that names the version in force: "active_version_id"
	Copy            []string // the fields of the version the parent copies at each activation (a flow's trigger_type); HookSet on the parent
	Activated       string   // the field of the parent (HookSet) that every activation stamps with its instant; "" stamps none
	// MayCreate asks the rules whether the caller may create rec: a no is model.ErrAsRule, so the save tells a caller with no right nothing
	// about other records. Nil asks nothing.
	MayCreate func(ctx context.Context, req model.Request, rec map[string]any) error
	// Check judges the content of a version against its parent, as it is created and as it is activated, and returns the HookSet fields
	// the create writes, each one even when empty (not an activation). req is the request that creates or activates: its At is the clock of the
	// database, and [model.IsStep] says it is core's own declaration of the seed. Nil checks nothing.
	Check func(ctx context.Context, req model.Request, parent, rec map[string]any) (set map[string]any, err error)
	// Activating judges the version rec as it is activated, after Check, in the transaction of the activation: an error refuses it. Nil asks nothing.
	Activating func(ctx context.Context, parent, rec map[string]any) error
}

// MayCreate asks allowed whether the caller may create rec, or activate a version of the stored parent req.Old (an activation: the Hook reads
// the version it names, so the rule is asked first, and a caller refused is told nothing about it); it is the MayCreate of a Spec whose core
// rules are allowed.
func MayCreate(ctx context.Context, allowed func(context.Context, model.Request) error, req model.Request, rec map[string]any) error {
	if req.Op != model.OpCreate && req.Action != model.ActionActivate || model.IsStep(req) { // core's own declaration of the seed is no caller to ask the rules of
		return nil
	}
	// who asks is the actor of ctx; req gives the instant and the handler's mark (a row on $request.handler reads it)
	err := allowed(ctx, model.Request{Resource: req.Resource, Op: req.Op, Action: req.Action, Old: req.Old, New: rec, At: req.At, Handler: req.Handler})
	if errors.Is(err, model.ErrForbidden) {
		return model.ErrAsRule
	}
	return err
}

// VersionHook is the hook of the version resource: a create is asked of the rules and its content checked. A version is never written after
// it (the resource is Immutable), and a delete needs nothing here: the pointer of the parent is an edge, so the version in force answers 409.
func (s Spec) VersionHook(ctx context.Context, req model.Request, rec map[string]any) error {
	if req.Op != model.OpCreate {
		return nil
	}
	if s.MayCreate != nil { // it is MayCreate, which leaves core's own declaration of the seed alone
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

// ParentHook is the hook of the parent: a create and an activate are asked of the rules first; the activate action (or a create that names a
// version) is refused unless the version it names is a live version of this very parent and not the one in force; then the version is checked
// as it is activated (Check, Activating), and the parent stamps the instant and copies the version's fields. Any other write of the pointer is
// left to the engine, which refuses it as Immutable. The version is read in the write's own transaction, so an activation and a delete of the version end with one refused.
// Law: Decisions.active_is_section
func (s Spec) ParentHook(ctx context.Context, req model.Request, rec map[string]any) error {
	if req.Op == model.OpDelete || req.Op == model.OpRestore {
		return nil
	}
	if s.MayCreate != nil {
		if err := s.MayCreate(ctx, req, rec); err != nil {
			return err
		}
	}
	id, was := Str(rec, s.Pointer), Str(req.Old, s.Pointer)
	if req.Action != model.ActionActivate && (req.Old != nil || id == "") { // any other write of the pointer is no activation: the engine refuses it as Immutable
		return nil
	}
	fault := func(code, detail string) error {
		if _, ok := rec[s.Pointer]; !ok {
			rec[s.Pointer] = nil // so that the pointer of the fault names a member of the record
		}
		return model.FieldError{Field: "/" + s.Pointer, Code: code, Detail: detail}
	}
	switch id {
	case "":
		return fault("bad_version", "an activation names a version; closing a "+s.Parent+" is no activation")
	case was:
		return fault("already_active", "the version is in force already")
	}
	v, found, err := model.ReaderFrom(ctx).Get(s.Version, id)
	if err != nil {
		return err
	}
	if !found || Str(v, s.ParentKey) != Str(req.Old, "id") { // one answer for a missing version and another parent's: no other record is told of
		return fault(model.CodeUnknownReference, "no such version of this "+s.Parent)
	}
	if s.Check != nil {
		if _, err := s.Check(ctx, req, req.Old, v); err != nil {
			return s.reroot(rec, err)
		}
	}
	if s.Activating != nil {
		if err := s.Activating(ctx, req.Old, v); err != nil {
			return s.reroot(rec, err)
		}
	}
	if s.Activated != "" {
		rec[s.Activated] = model.TimeText(req.At)
	}
	for _, k := range s.Copy {
		rec[k] = v[k]
	}
	return nil
}

// reroot turns a fault about the content of the version (its pointers name members of the version, which the write of the parent does
// not hold) into a fault of the pointer: the code stays, the detail carries the inner pointer. Any other error is returned as it is.
func (s Spec) reroot(rec map[string]any, err error) error {
	fes := model.FieldErrors(err)
	if len(fes) == 0 {
		return err
	}
	if _, ok := rec[s.Pointer]; !ok {
		rec[s.Pointer] = nil // so that the pointer of the fault names a member of the record
	}
	out := make([]error, len(fes))
	for i, fe := range fes {
		out[i] = model.FieldError{Field: "/" + s.Pointer, Code: fe.Code, Detail: fe.Field + ": " + fe.Detail}
	}
	return errors.Join(out...)
}

// SameJSON says a and b are the same JSON value: the equality of two values of a decoded record. Numbers are equal by value (3e2 is 300), so
// a spelling of a number never makes two versions different.
func SameJSON(a, b any) bool {
	x, errx := json.Marshal(a)
	y, erry := json.Marshal(b)
	if errx != nil || erry != nil { // values of a decoded record marshal; two that do not are not known to be the same
		return false
	}
	if string(x) == string(y) {
		return true
	}
	vx, okx := decodeNumbers(x)
	vy, oky := decodeNumbers(y)
	return okx && oky && sameValue(vx, vy)
}

func decodeNumbers(b []byte) (v any, ok bool) {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	return v, d.Decode(&v) == nil
}

// sameValue compares decoded JSON (UseNumber): a number by its exact value, the rest by shape.
func sameValue(a, b any) bool {
	switch x := a.(type) {
	case json.Number:
		y, ok := b.(json.Number)
		if !ok {
			return false
		}
		cx, okx := canonNumber(x.String())
		cy, oky := canonNumber(y.String())
		return okx && oky && cx == cy
	case []any:
		y, ok := b.([]any)
		return ok && slices.EqualFunc(x, y, sameValue)
	case map[string]any:
		y, ok := b.(map[string]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for k, v := range x {
			if w, has := y[k]; !has || !sameValue(v, w) {
				return false
			}
		}
		return true
	}
	return a == b
}

// canonNumber is the canonical decimal form of a JSON number: the sign, the mantissa digits without leading and trailing zeros and the
// adjusted exponent (the exponent of the first digit). It never expands the exponent, so a 1e999999999 costs the length of its text. A zero
// has no sign. An exponent that does not fit 56 bits is refused (ok false): no stored number has one.
func canonNumber(s string) (canon string, ok bool) {
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	mant, exps, _ := strings.Cut(strings.ToLower(s), "e")
	exp := int64(0)
	if exps != "" {
		var err error
		if exp, err = strconv.ParseInt(strings.TrimPrefix(exps, "+"), 10, 56); err != nil {
			return "", false
		}
	}
	whole, frac, _ := strings.Cut(mant, ".")
	digits := whole + frac
	lead := len(digits) - len(strings.TrimLeft(digits, "0"))
	digits = strings.TrimRight(digits[lead:], "0")
	if digits == "" {
		return "0", true
	}
	adj := exp + int64(len(whole)-lead-1) // the length of a body bounds len(whole), far below 2^55
	if neg {
		digits = "-" + digits
	}
	return digits + "e" + strconv.FormatInt(adj, 10), true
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
