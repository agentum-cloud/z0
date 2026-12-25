// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package versionlife

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// A8 (D209): the create question of a version is asked with the handler's mark of the write (a row on $request.handler answers it as it
// judged the write), and a no is ErrAsRule.
func TestMayCreateAsksWithTheMarkOfTheWrite(t *testing.T) {
	t.Parallel()
	var got model.Request
	yes := func(_ context.Context, r model.Request) error { got = r; return nil }
	req := model.Request{Resource: "decision_version", Op: model.OpCreate, Actor: "pat", Via: "bot", Handler: "z0_mod"}
	if err := MayCreate(context.Background(), yes, req, map[string]any{"table": 1}); err != nil || got.Handler != "z0_mod" ||
		got.Actor != "" || got.Via != "" || got.Op != model.OpCreate || got.New["table"] != 1 {
		t.Errorf("asked %+v (%v), want the create with the mark of the write and no actor or agent (the rules read those from the context)", got, err)
	}
	no := func(context.Context, model.Request) error { return model.ErrForbidden }
	if err := MayCreate(context.Background(), no, req, map[string]any{}); !errors.Is(err, model.ErrAsRule) {
		t.Errorf("a no: %v, want ErrAsRule", err)
	}
	// an activation is asked first as well (with the stored parent), a plain update is not
	old := map[string]any{"id": "d"}
	act := model.Request{Resource: "decision", Op: model.OpUpdate, Action: "activate", Old: old}
	if err := MayCreate(context.Background(), no, act, map[string]any{}); !errors.Is(err, model.ErrAsRule) {
		t.Errorf("a no to an activate: %v, want ErrAsRule", err)
	}
	if err := MayCreate(context.Background(), yes, act, map[string]any{}); err != nil || got.Action != "activate" || got.Old["id"] != "d" {
		t.Errorf("asked %+v (%v), want the activate of the stored parent", got, err)
	}
	if err := MayCreate(context.Background(), no, model.Request{Resource: "decision", Op: model.OpUpdate, Old: old}, map[string]any{}); err != nil {
		t.Errorf("a plain update asked the rules: %v", err)
	}
}

// reads is a Reader of rows keyed "resource/id".
type reads map[string]map[string]any

func (r reads) Get(res, id string) (map[string]any, bool, error) {
	m, ok := r[res+"/"+id]
	return m, ok, nil
}
func (reads) List(string, int, ...model.Cond) ([]map[string]any, error) {
	return nil, nil
}

func inTx(r reads) context.Context {
	return model.WithHooked(context.Background(), &model.Hooked{Reader: r})
}

var spec = Spec{Parent: "decision", Version: "decision_version", ParentKey: "decision_id", Pointer: "active_version_id", Activated: "activated_at", Copy: []string{"trigger_type"}}

var world = reads{
	"decision_version/v1": {"id": "v1", "decision_id": "d", "trigger_type": "t1"},
	"decision_version/v2": {"id": "v2", "decision_id": "d", "trigger_type": "t2"},
	"decision_version/x":  {"id": "x", "decision_id": "other"},
}

func activate(s Spec, old, rec map[string]any) error {
	at := time.Date(2026, 12, 12, 8, 0, 0, 0, time.UTC)
	return s.ParentHook(inTx(world), model.Request{Resource: "decision", Op: model.OpUpdate, Action: "activate", Old: old, At: at}, rec)
}

// RT98 F3: an activation names a version of this very parent that is not the one in force; null, the version in force, another parent's and
// a version that is not there are refused with the pointer named, and the pointer stays a member of the record (the fault names it).
func TestParentHookRefusesWhatIsNoActivation(t *testing.T) {
	t.Parallel()
	old := map[string]any{"id": "d", "active_version_id": "v1"}
	for name, ptr := range map[string]any{"null": nil, "the version in force": "v1", "another parent's": "x", "not there": "zzz"} {
		rec := map[string]any{}
		if ptr != nil {
			rec["active_version_id"] = ptr
		}
		var fe model.FieldError
		if err := activate(spec, old, rec); !errors.As(err, &fe) || fe.Field != "/active_version_id" {
			t.Errorf("%s: %v, want a FieldError on /active_version_id", name, err)
		}
		if _, ok := rec["active_version_id"]; !ok {
			t.Errorf("%s: the record lost the pointer member the fault names", name)
		}
		if _, ok := rec["activated_at"]; ok {
			t.Errorf("%s: a refused activation stamped the instant", name)
		}
	}
}

// RT98 F1, F2: an activation of a live version of this parent stamps the instant, copies the version's fields, and runs Check (with the stored
// parent and the version) and Activating, either of which may refuse it.
func TestParentHookActivates(t *testing.T) {
	t.Parallel()
	old := map[string]any{"id": "d", "active_version_id": "v1"}
	rec := map[string]any{"active_version_id": "v2"}
	var checked, needed map[string]any
	s := spec
	s.Check = func(_ context.Context, _ model.Request, parent, v map[string]any) (map[string]any, error) {
		checked = parent
		return nil, nil
	}
	s.Activating = func(_ context.Context, parent, v map[string]any) error { needed = v; return nil }
	if err := activate(s, old, rec); err != nil {
		t.Fatal(err)
	}
	if want := model.TimeText(time.Date(2026, 12, 12, 8, 0, 0, 0, time.UTC)); rec["activated_at"] != want {
		t.Errorf("activated_at = %v", rec["activated_at"])
	}
	if rec["trigger_type"] != "t2" {
		t.Errorf("trigger_type = %v, want the version's", rec["trigger_type"])
	}
	if checked["id"] != "d" || needed["id"] != "v2" {
		t.Errorf("Check saw the parent %v, Activating the version %v", checked, needed)
	}
	boom := errors.New("boom")
	for name, mod := range map[string]func(*Spec){
		"Check": func(s *Spec) {
			s.Check = func(context.Context, model.Request, map[string]any, map[string]any) (map[string]any, error) {
				return nil, boom
			}
		},
		"Activating": func(s *Spec) {
			s.Activating = func(context.Context, map[string]any, map[string]any) error { return boom }
		},
		"MayCreate": func(s *Spec) {
			s.MayCreate = func(context.Context, model.Request, map[string]any) error { return boom }
		},
	} {
		s := spec
		mod(&s)
		if err := activate(s, old, map[string]any{"active_version_id": "v2"}); !errors.Is(err, boom) {
			t.Errorf("%s refusing: %v, want its error", name, err)
		}
	}
}

// RT98 F1: a write that leaves the pointer as stored (a rename) is no activation; a delete and a restore are not asked; a create naming any
// version is refused (the record has no stored id yet, so no version is its own).
func TestParentHookLetsOtherWritesBe(t *testing.T) {
	t.Parallel()
	old := map[string]any{"id": "d", "active_version_id": "v1"}
	same := model.Request{Resource: "decision", Op: model.OpUpdate, Old: old}
	if err := spec.ParentHook(inTx(world), same, map[string]any{"active_version_id": "v1", "name": "n"}); err != nil {
		t.Errorf("a write that leaves the pointer: %v", err)
	}
	for name, rec := range map[string]map[string]any{"omits the pointer": {"name": "n"}, "changes it": {"active_version_id": "v2"}, "nulls it": {"active_version_id": nil}} {
		if err := spec.ParentHook(inTx(world), same, rec); err != nil { // the engine answers 400 immutable: the hook has no word on it
			t.Errorf("a write that %s: %v, want none from the hook", name, err)
		}
	}
	for _, op := range []model.Op{model.OpDelete, model.OpRestore} {
		if err := spec.ParentHook(inTx(world), model.Request{Op: op, Old: old}, map[string]any{"active_version_id": "zzz"}); err != nil {
			t.Errorf("%v: %v", op, err)
		}
	}
	create := model.Request{Resource: "decision", Op: model.OpCreate}
	if err := spec.ParentHook(inTx(world), create, map[string]any{"active_version_id": "v1"}); err == nil {
		t.Errorf("a create naming a version of another record was allowed")
	}
}

// RT98: VersionHook asks the rules of a create, then Check, and writes the fields Check returns; any other op needs nothing here.
//
//testhygiene:serial writes world, package state other tests share
func TestVersionHookCreateOnly(t *testing.T) {
	s := spec
	s.Check = func(context.Context, model.Request, map[string]any, map[string]any) (map[string]any, error) {
		return map[string]any{"trigger_type": "set"}, nil
	}
	rec := map[string]any{"decision_id": "d"}
	world["decision/d"] = map[string]any{"id": "d"}
	if err := s.VersionHook(inTx(world), model.Request{Op: model.OpCreate}, rec); err != nil || rec["trigger_type"] != "set" {
		t.Errorf("create: %v %v", err, rec)
	}
	if err := s.VersionHook(inTx(world), model.Request{Op: model.OpUpdate}, map[string]any{"decision_id": "none"}); err != nil {
		t.Errorf("an update is no business of the hook (the resource is Immutable): %v", err)
	}
	if err := s.VersionHook(inTx(world), model.Request{Op: model.OpCreate}, map[string]any{"decision_id": "none"}); err == nil {
		t.Errorf("a version of a parent that is not there was created")
	}
}

// RT98 P3: a fault about the content of the version (a table that no longer compiles, a deadline that has passed) points into the version,
// where the write of the parent has no such member; ParentHook re-roots each one at the pointer (code kept, inner pointer in the detail), so
// the engine can resolve it in the record (a pointer that does not resolve is a 500). Other errors pass as they are.
func TestParentHookRerootsAFaultOfTheVersion(t *testing.T) {
	t.Parallel()
	old := map[string]any{"id": "d", "active_version_id": "v1"}
	inner := model.FieldError{Field: "/table/rows/0/effect", Code: "bad_effect", Detail: "no such effect"}
	other := model.FieldError{Field: "/table/rows/1", Code: "bad_row", Detail: "no such row"}
	for name, mod := range map[string]func(*Spec, error){
		"Check": func(s *Spec, err error) {
			s.Check = func(context.Context, model.Request, map[string]any, map[string]any) (map[string]any, error) {
				return nil, err
			}
		},
		"Activating": func(s *Spec, err error) {
			s.Activating = func(context.Context, map[string]any, map[string]any) error { return err }
		},
	} {
		s := spec
		mod(&s, fmt.Errorf("saved: %w", errors.Join(inner, other)))
		rec := map[string]any{"active_version_id": "v2"}
		fes := model.FieldErrors(activate(s, old, rec))
		if len(fes) != 2 {
			t.Fatalf("%s: %d faults, want 2", name, len(fes))
		}
		for i, fe := range fes {
			in := []model.FieldError{inner, other}[i]
			if fe.Field != "/active_version_id" || fe.Code != in.Code || !strings.Contains(fe.Detail, in.Field) || !strings.Contains(fe.Detail, in.Detail) {
				t.Errorf("%s: fault %d = %+v, want the pointer, the code %q and the inner %q in the detail", name, i, fe, in.Code, in.Field)
			}
			if !model.ResolvePointer(rec, fe.Field) {
				t.Errorf("%s: the pointer %s does not resolve in the record, so the answer would be a 500", name, fe.Field)
			}
		}
	}
	s := spec
	s.Check = func(context.Context, model.Request, map[string]any, map[string]any) (map[string]any, error) {
		return nil, errors.New("plain")
	}
	if err := activate(s, old, map[string]any{"active_version_id": "v2"}); err == nil || err.Error() != "plain" {
		t.Errorf("an error with no pointer: %v, want it as it is", err)
	}
}

// F21 (671): a number is equal by value, whatever its spelling, so a seed that spells 300 as 3e2 is no second draft; other values still differ.
func TestSameJSONComparesNumbersByValue(t *testing.T) {
	t.Parallel()
	num := func(s string) json.Number { return json.Number(s) }
	for _, c := range []struct {
		a, b any
		same bool
	}{
		{num("3e2"), num("300"), true},
		{num("1.50"), num("1.5"), true},
		{map[string]any{"a": []any{num("3e2"), "x"}}, map[string]any{"a": []any{num("300"), "x"}}, true},
		{num("300"), num("301"), false},
		{num("3e2"), "300", false},
		{map[string]any{"a": num("1")}, map[string]any{"a": num("1"), "b": nil}, false},
		{[]any{num("1"), num("2")}, []any{num("2"), num("1")}, false},
		{nil, nil, true},
	} {
		if got := SameJSON(c.a, c.b); got != c.same {
			t.Errorf("SameJSON(%v, %v) = %v, want %v", c.a, c.b, got, c.same)
		}
	}
}

// rwf-5: SameJSON fails closed. Two values that do not marshal (a json.Number that is no number, NaN, an infinity) are not known to be the same, as
// they would be if both marshalled to "".
func TestSameJSONOfValuesThatDoNotMarshalIsFalse(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ a, b any }{
		{json.Number("abc"), json.Number("xyz")},
		{json.Number("abc"), json.Number("abc")},
		{math.NaN(), math.Inf(1)},
		{math.NaN(), math.NaN()},
		{json.Number("abc"), json.Number("1")},
		{map[string]any{"a": math.NaN()}, map[string]any{"a": math.Inf(-1)}},
	} {
		if SameJSON(c.a, c.b) {
			t.Errorf("SameJSON(%v, %v) is true: a value that does not marshal is equal to nothing", c.a, c.b)
		}
	}
}

// F21 (ruling): numbers compare by canonical decimal form, never by expanding the exponent.
func TestSameJSONNumbersByCanonicalForm(t *testing.T) {
	t.Parallel()
	num := func(s string) any { return json.Number(s) }
	for _, c := range []struct {
		a, b string
		same bool
	}{
		{"1", "1.0", true}, {"1", "10e-1", true}, {"1", "0.1e1", true}, {"10e-1", "0.1e1", true},
		{"300", "3E2", true}, {"0.05", "5e-2", true}, {"-1.50", "-15e-1", true}, {"0", "-0.0e5", true},
		{"1", "-1", false}, {"1", "10", false}, {"0.1", "0.01", false}, {"1e999999999", "1", false},
		{"1e999999999", "10e999999998", true}, {"1e-999999999", "1e999999999", false},
		{"1e99999999999999999999", "1", false}, // an exponent past 56 bits is refused, never expanded
	} {
		if got := SameJSON(num(c.a), num(c.b)); got != c.same {
			t.Errorf("SameJSON(%s, %s) = %v, want %v", c.a, c.b, got, c.same)
		}
	}
}

// A huge exponent compares at once: the mutant (big.Rat.SetString on the number) needs memory and time without bound.
func TestSameJSONHugeExponentReturnsAtOnce(t *testing.T) {
	t.Parallel()
	done := make(chan bool, 1)
	go func() {
		done <- SameJSON(json.Number("1e999999999"), json.Number("1")) ||
			!SameJSON(map[string]any{"a": json.Number("2e999999999")}, map[string]any{"a": json.Number("20e999999998")})
	}()
	select {
	case bad := <-done:
		if bad {
			t.Error("1e999999999 equals 1, or 2e999999999 differs from 20e999999998")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("comparing 1e999999999 with 1 did not return within 2s: the exponent is expanded")
	}
}
