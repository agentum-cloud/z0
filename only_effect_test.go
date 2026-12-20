// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/model"
)

// The tests of Lean L4b (z0-laws Z0laws/OnlyEffect.lean, G19 to G30): Handler.Only guards the effect of an action, not only its key. For a
// request that is not the owner's, an Only action's Enum field acts as Strict and its Input as Immutable; New refuses another owner's way
// to the same effect. Every table is allow-all, so only Only refuses.

// choreNoCreate claims rebase and close, and leaves the create to anyone.
var choreNoCreate = []Need{{"chore", "rebase"}, {"chore", "close"}}

// An Whim's reset leads its phase to the Default; finish is anyone's.
type Whim struct{ Schema }

func (Whim) Fields() []Field {
	return []Field{Enum("phase").Values("new", "done").Default("new")}
}
func (Whim) Actions() []Action {
	return []Action{Act("reset").Sets("phase", "new").From("done"), Act("finish").Sets("phase", "done").From("new")}
}

// A Hunch has an Optional phase and a note; its reset leads the phase to the Default (S3: an absent phase is kept, not changed).
type Hunch struct{ Schema }

func (Hunch) Fields() []Field {
	return []Field{Enum("phase").Values("new", "done").Default("new").Optional(), String("note").MaxLen(20).Default("")}
}
func (Hunch) Actions() []Action {
	return []Action{Act("reset").Sets("phase", "new").From("done")}
}

// A Fad has reset to the Default and set, a move with no To, both the handler's: an Any move makes a step from a stale value too.
type Fad struct{ Schema }

func (Fad) Fields() []Field {
	return []Field{Enum("phase").Values("new", "done").Default("new")}
}
func (Fad) Actions() []Action {
	return []Action{Act("reset").Sets("phase", "new").From("done"), Act("set").Sets("phase")}
}

// A Twin has several ways to one stage and two actions with one Input, for the checks of New (G22, G26).
type Twin struct{ Schema }

func (Twin) Fields() []Field {
	return []Field{String("ref").MaxLen(20).Default(""), Enum("stage").Values("open", "held", "closed").Default("open")}
}
func (Twin) Actions() []Action {
	return []Action{
		Act("close").Sets("stage", "closed").From("open"), Act("shut").Sets("stage", "closed").From("held"),
		Act("set").Sets("stage"), Act("reset").Sets("stage", "open").From("closed"),
		Act("rebase").Input("ref"), Act("note").Input("ref"),
	}
}

func init() {
	rowsOf[reflect.TypeOf(Whim{})] = "[" + allowRow + "]"
	rowsOf[reflect.TypeOf(Twin{})] = "[" + allowRow + "]"
	rowsOf[reflect.TypeOf(Hunch{})] = "[" + allowRow + "]"
	rowsOf[reflect.TypeOf(Fad{})] = "[" + allowRow + "]"
}

const mergeCT = "application/merge-patch+json"

// choreAs is a chore the authority a makes of body.
func choreAs(t *testing.T, w *flowWorld, a Authority, body map[string]any) map[string]any {
	t.Helper()
	var rec map[string]any
	if err := Do(w.app.Context(t.Context()), a, func(tx Tx) (err error) { rec, err = tx.Create("chore", body); return err }); err != nil {
		t.Fatalf("the create of %v: %v", body, err)
	}
	return rec
}

// refused says the answer is a 400 whose body names code.
func wantBad(t *testing.T, what string, code int, b, want string) {
	t.Helper()
	if code != 400 || !strings.Contains(b, want) {
		t.Errorf("%s: %d %s, want 400 %s", what, code, b, want)
	}
}

// G19 (VERDICT-18-2d1 E2): ann's create born at close's To is refused as Strict; the handler's passes.
func TestOnlyG19ACreateBornAtAnOnlyActionsToIsRefused(t *testing.T) {
	t.Parallel()
	w, h := onlyWorld(t, choreNoCreate)
	code, _, b := hdo(t, "POST", w.base+"/chores", `{"stage":"closed"}`)
	wantBad(t, "ann's create born closed", code, b, model.CodeActionRefused)
	if rec := choreAs(t, w, AsHandler(h), map[string]any{"stage": "closed"}); rec["stage"] != "closed" {
		t.Errorf("the handler's create born closed: %v", rec)
	}
}

// G20 (E3): ann's PATCH of rebase's Input is refused as Immutable; the handler's Tx.Action passes.
func TestOnlyG20APatchOfAnOnlyInputIsImmutable(t *testing.T) {
	t.Parallel()
	w, h := onlyWorld(t, choreNoCreate)
	id := w.make("/chores", `{}`)
	code, _, b := hdo(t, "PATCH", w.base+"/chores/"+id, `{"ref":"forged"}`, "If-Match", `"1"`, "Content-Type", mergeCT)
	wantBad(t, "ann's PATCH of ref", code, b, model.CodeImmutable)
	if err := Do(w.app.Context(t.Context()), AsHandler(h), func(tx Tx) error { _, err := tx.Action("chore", id, "rebase", map[string]any{"ref": "x"}); return err }); err != nil {
		t.Errorf("the handler's rebase: %v", err)
	}
}

// G21: close's field changed by no edge (held to closed) is refused for ann, and so is her create away from the Default.
func TestOnlyG21AnOnlyActionsFieldActsAsStrict(t *testing.T) {
	t.Parallel()
	w, h := onlyWorld(t, choreNoCreate)
	id := choreAs(t, w, AsHandler(h), map[string]any{"stage": "held"})["id"].(string)
	code, _, b := hdo(t, "PATCH", w.base+"/chores/"+id, `{"stage":"closed"}`, "If-Match", `"1"`, "Content-Type", mergeCT)
	wantBad(t, "ann's PATCH held to closed", code, b, model.CodeActionRefused)
	code, _, b = hdo(t, "POST", w.base+"/chores", `{"stage":"held"}`)
	wantBad(t, "ann's create at held", code, b, model.CodeActionRefused)
}

// G22 and G26 (W1): New refuses another owner's or an unowned way to an Only action's effect, and an Only action to the Default without
// the create.
func TestOnlyG22NewRefusesASecondWayToAnOnlyEffect(t *testing.T) {
	t.Parallel()
	all := []Need{{"twin", OpCreate}, {"twin", "close"}, {"twin", "shut"}, {"twin", "set"}, {"twin", "reset"}}
	for name, c := range map[string]struct {
		a, b []Need
		want string
	}{
		"same To, unowned":           {[]Need{{"twin", "close"}, {"twin", "set"}}, nil, "as the action shut"},
		"same To, another owner":     {[]Need{{"twin", "close"}, {"twin", "set"}}, []Need{{"twin", "shut"}}, "as the action shut"},
		"a MoveAny of the field":     {[]Need{{"twin", "close"}, {"twin", "shut"}}, nil, "as the action set"},
		"an Only MoveAny":            {[]Need{{"twin", "set"}}, nil, "the Only action set of \"twin\" changes stage as the action close"},
		"a shared Input":             {[]Need{{"twin", "rebase"}}, nil, "shares an Input with the action note"},
		"a shared Input, two owners": {[]Need{{"twin", "rebase"}}, []Need{{"twin", "note"}}, "shares an Input"},
		"W1: To the Default":         {[]Need{{"twin", "reset"}, {"twin", "close"}, {"twin", "shut"}, {"twin", "set"}}, nil, "claim {\"twin\", create}"},
		"W1: the create another's":   {[]Need{{"twin", "reset"}, {"twin", "close"}, {"twin", "shut"}, {"twin", "set"}}, []Need{{"twin", OpCreate}}, "claim {\"twin\", create}"},
		"good":                       {all, []Need{{"twin", "rebase"}, {"twin", "note"}}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, a := plugHandler(Handler{Name: "one", Only: c.a})
			_, b := plugHandler(Handler{Name: "two", Only: c.b})
			_, err := pgNew(t, []Interface{Twin{}}, a, b)
			if (err == nil) != (c.want == "") || err != nil && !strings.Contains(err.Error(), c.want) {
				t.Errorf("New: %v, want %q", err, c.want)
			}
		})
	}
}

// G23 (review F4): in ann's request a Hook's Writer that changes rebase's Input is refused whole; inside the handler's Do a Hook-inner
// close commits; a flow step's PATCH of ref is a run error.
func TestOnlyG23AHookWriterOrAFlowStepCannotMakeAnOnlyEffect(t *testing.T) {
	t.Parallel()
	quickPoll(t)
	w, h := onlyWorld(t, choreNoCreate, owned, withOpenFlowRules())
	ctx := w.app.Context(t.Context())
	id := w.make("/chores", `{}`)
	if err := Do(ctx, As(ann), create("chore_note", map[string]any{"mode": "rebase", "target": id})); err == nil || rowsIn(t, w.pool, "chore_notes") != 0 {
		t.Errorf("ann's note whose Hook changes ref: %v (%d notes), want a refusal and none", err, rowsIn(t, w.pool, "chore_notes"))
	}
	if err := Do(ctx, AsHandler(h), create("chore_note", map[string]any{"mode": "close", "target": id})); err != nil {
		t.Errorf("the handler's note whose Hook closes the chore: %v", err)
	}
	other := w.make("/chores", `{}`)
	fid, vid := w.flow("rebases", `{"trigger":{"type":"chore_note.create"},"steps":[{"stepId":"p","operationId":"patch_chore","parameters":{"id":"`+other+`"},"requestBody":{"ref":"run"}}]}`)
	w.activateVersion(vid)
	w.make("/chore_notes", `{}`)
	run := w.theRun(fid)
	var ref string
	if err := w.pool.QueryRow(t.Context(), `SELECT ref FROM chores WHERE id = $1`, other).Scan(&ref); w.ends(run) != fl.RunIncident || err != nil || ref != "" {
		t.Errorf("the run that patches ref: %s %v, ref %q (%v), want an incident and no change", w.ends(run), w.steps(run), ref, err)
	}
}

// G24: ann's reopen, an action no handler claims, passes; a partial owner is a non-owner for the other handler's effects.
func TestOnlyG24ThePartialOwnerIsANonOwnerOfTheOthersEffects(t *testing.T) {
	t.Parallel()
	one, o1 := plugHandler(Handler{Name: "one", Only: []Need{{"chore", "close"}}})
	two, o2 := plugHandler(Handler{Name: "two", Only: []Need{{"chore", "rebase"}}})
	w := worldOf(t, postgresApp, []Interface{Chore{}, ChoreNote{}}, o1, o2, asAnnUnlessOwner)
	ctx := w.app.Context(t.Context())
	id := choreAs(t, w, AsHandler(one), map[string]any{"stage": "closed"})["id"].(string)
	if code, _, b := hdo(t, "POST", w.base+"/chores/"+id+"/reopen", `{}`, "If-Match", `"1"`); code != 200 {
		t.Errorf("ann's reopen: %d %s, want 200", code, b)
	}
	if err := Do(ctx, AsHandler(two), create("chore", map[string]any{"stage": "closed"})); err == nil {
		t.Error("two's create born closed (one's effect): nil, want a refusal")
	}
	if err := Do(ctx, AsHandler(one), func(tx Tx) error { _, err := tx.Patch("chore", id, map[string]any{"ref": "x"}); return err }); err == nil {
		t.Error("one's PATCH of ref (two's Input): nil, want a refusal")
	}
	if err := Do(ctx, AsHandler(two), func(tx Tx) error { _, err := tx.Action("chore", id, "rebase", map[string]any{"ref": "x"}); return err }); err != nil {
		t.Errorf("two's rebase: %v", err)
	}
}

// G25: the effect is judged on the record after the Hook: ann's write whose Hook closes the chore is refused, a create and a PATCH.
func TestOnlyG25TheEffectIsJudgedAfterTheHook(t *testing.T) {
	t.Parallel()
	w, _ := onlyWorld(t, choreNoCreate)
	code, _, b := hdo(t, "POST", w.base+"/chores", `{"body":"hookclose"}`)
	wantBad(t, "ann's create the Hook closes", code, b, model.CodeActionRefused)
	id := w.make("/chores", `{}`)
	if code, _, b := hdo(t, "PATCH", w.base+"/chores/"+id, `{"body":"hookclose"}`, "If-Match", `"1"`, "Content-Type", mergeCT); code != 403 {
		t.Errorf("ann's PATCH the Hook closes: %d %s, want 403", code, b)
	}
}

// G26 (W1, W2): ann's step from a stale value to the Default reset leads to is refused; her create sets an Only Input only to its Default
// or empty, never the zero value; the handler's create sets any.
func TestOnlyG26TheDefaultAndTheEmptyInput(t *testing.T) {
	t.Parallel()
	w, h := onlyWorld(t, choreNoCreate)
	for _, body := range []string{`{"ref":"x"}`, `{"n":0}`} {
		code, _, b := hdo(t, "POST", w.base+"/chores", body)
		wantBad(t, "ann's create "+body, code, b, model.CodeImmutable)
	}
	for _, body := range []string{`{"ref":""}`, `{"n":null}`, `{}`} {
		if code, _, b := hdo(t, "POST", w.base+"/chores", body); code != 201 {
			t.Errorf("ann's create %s: %d %s, want 201", body, code, b)
		}
	}
	choreAs(t, w, AsHandler(h), map[string]any{"ref": "x", "n": 0})
}

// G26 (W1, the stale step): with {whim, create} and reset the handler's, ann's PATCH from a value no longer in the Enum to the Default
// is refused.
func TestOnlyG26TheStaleStepToAnOnlyDefaultIsClosed(t *testing.T) {
	t.Parallel()
	h, o := plugHandler(Handler{Name: "whims", Only: []Need{{"whim", OpCreate}, {"whim", "reset"}}})
	w := worldOf(t, postgresApp, []Interface{Whim{}}, o, asAnnUnlessOwner)
	var rec map[string]any
	if err := Do(w.app.Context(t.Context()), AsHandler(h), func(tx Tx) (err error) { rec, err = tx.Create("whim", map[string]any{}); return err }); err != nil {
		t.Fatal(err)
	}
	id := rec["id"].(string)
	if _, err := w.pool.Exec(t.Context(), `UPDATE whims SET phase = 'gone' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	code, _, b := hdo(t, "PATCH", w.base+"/whims/"+id, `{"phase":"new"}`, "If-Match", `"1"`, "Content-Type", mergeCT)
	wantBad(t, "ann's stale step to new", code, b, model.CodeActionRefused)
	if code, _, b := hdo(t, "POST", w.base+"/whims", `{}`); code != 403 {
		t.Errorf("ann's create: %d %s, want 403", code, b)
	}
}

// S1 (RT81): an Any move of the field does not open the stale step: with {fad, create}, reset and set the handler's, ann's PATCH from a
// value no longer in the Enum to the Default is refused (the Any move makes it, and set is the handler's: the key check, 403).
func TestOnlyS1AnAnyMoveDoesNotOpenTheStaleStep(t *testing.T) {
	t.Parallel()
	h, o := plugHandler(Handler{Name: "fads", Only: []Need{{"fad", OpCreate}, {"fad", "reset"}, {"fad", "set"}}})
	w := worldOf(t, postgresApp, []Interface{Fad{}}, o, asAnnUnlessOwner)
	var rec map[string]any
	if err := Do(w.app.Context(t.Context()), AsHandler(h), func(tx Tx) (err error) { rec, err = tx.Create("fad", map[string]any{}); return err }); err != nil {
		t.Fatal(err)
	}
	id := rec["id"].(string)
	if _, err := w.pool.Exec(t.Context(), `UPDATE fads SET phase = 'gone' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	code, _, b := hdo(t, "PATCH", w.base+"/fads/"+id, `{"phase":"new"}`, "If-Match", `"1"`, "Content-Type", mergeCT)
	if code != 403 {
		t.Errorf("ann's stale step to new: %d %s, want 403", code, b)
	}
}

// S3 (REV-absent): with {hunch, create} and reset the handler's and phase NULL, ann's PATCH of another field keeps the absent phase: 200,
// not a refusal that prints %!q(<nil>).
func TestOnlyS3AnAbsentValueKeptIsNoChange(t *testing.T) {
	t.Parallel()
	h, o := plugHandler(Handler{Name: "hunches", Only: []Need{{"hunch", OpCreate}, {"hunch", "reset"}}})
	w := worldOf(t, postgresApp, []Interface{Hunch{}}, o, asAnnUnlessOwner)
	var rec map[string]any
	if err := Do(w.app.Context(t.Context()), AsHandler(h), func(tx Tx) (err error) { rec, err = tx.Create("hunch", map[string]any{}); return err }); err != nil {
		t.Fatal(err)
	}
	id := rec["id"].(string)
	if _, err := w.pool.Exec(t.Context(), `UPDATE hunches SET phase = NULL WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if code, _, b := hdo(t, "PATCH", w.base+"/hunches/"+id, `{"note":"x"}`, "If-Match", `"1"`, "Content-Type", mergeCT); code != 200 {
		t.Errorf("ann's PATCH of note on a record whose phase is NULL: %d %s, want 200", code, b)
	}
}

// G27 and G28 (PUT): a PATCH or a PUT of a missing record is a 404; ann's PUT that closes, changes ref, or leaves out the ref the
// handler set is refused.
func TestOnlyG27G28APutIsJudgedOnTheStoredRecord(t *testing.T) {
	t.Parallel()
	w, h := onlyWorld(t, choreNoCreate)
	missing := "00000000-0000-4000-8000-000000000000"
	for _, m := range []string{"PATCH", "PUT"} {
		if code, _, b := hdo(t, m, w.base+"/chores/"+missing, `{"body":"x","ref":"","stage":"open"}`, "If-Match", `"1"`, "Content-Type", "application/json"); code != 404 {
			t.Errorf("ann's %s of a missing chore: %d %s, want 404", m, code, b)
		}
	}
	if err := Do(w.app.Context(t.Context()), AsHandler(h), func(tx Tx) error { _, err := tx.Patch("chore", missing, map[string]any{"ref": "x"}); return err }); !errors.Is(err, ErrNotFound) {
		t.Errorf("the handler's PATCH of a missing chore: %v, want ErrNotFound", err)
	}
	id := w.make("/chores", `{}`)
	put := func(body string) (int, string) {
		code, _, b := hdo(t, "PUT", w.base+"/chores/"+id, body, "If-Match", `"1"`, "Content-Type", "application/json")
		return code, b
	}
	if code, b := put(`{"body":"b","ref":"","stage":"closed"}`); code != 403 {
		t.Errorf("ann's PUT that closes: %d %s, want 403", code, b)
	}
	code, b := put(`{"body":"b","ref":"forged","stage":"open"}`)
	wantBad(t, "ann's PUT of ref", code, b, model.CodeImmutable)
	set := choreAs(t, w, AsHandler(h), map[string]any{"ref": "x"})["id"].(string)
	code, _, b = hdo(t, "PUT", w.base+"/chores/"+set, `{"body":"b","stage":"open"}`, "If-Match", `"1"`, "Content-Type", "application/json")
	wantBad(t, "ann's PUT that leaves the handler's ref out", code, b, model.CodeImmutable)
}

// G29: ann's restore of a chore the handler closed passes, judged against the deleted row.
func TestOnlyG29ARestoreOfAClosedChorePasses(t *testing.T) {
	t.Parallel()
	w, h := onlyWorld(t, choreNoCreate)
	id := choreAs(t, w, AsHandler(h), map[string]any{"stage": "closed", "ref": "x"})["id"].(string)
	if code, _, b := hdo(t, "DELETE", w.base+"/chores/"+id, "", "If-Match", `"1"`); code != 204 && code != 200 {
		t.Fatalf("ann's delete: %d %s", code, b)
	}
	if code, _, b := hdo(t, "POST", w.base+"/chores/"+id+"/restore", "", "If-Match", `"2"`); code != 200 {
		t.Errorf("ann's restore: %d %s, want 200", code, b)
	}
}

// G30 (D1): null is not zero on a change: ann's PATCH of n from null to 0 is refused, and so is her PUT that turns the handler's 0 to null.
func TestOnlyG30NullIsNotZero(t *testing.T) {
	t.Parallel()
	w, h := onlyWorld(t, choreNoCreate)
	id := w.make("/chores", `{}`)
	code, _, b := hdo(t, "PATCH", w.base+"/chores/"+id, `{"n":0}`, "If-Match", `"1"`, "Content-Type", mergeCT)
	wantBad(t, "ann's PATCH of n from null to 0", code, b, model.CodeImmutable)
	zero := choreAs(t, w, AsHandler(h), map[string]any{"n": 0})["id"].(string)
	code, _, b = hdo(t, "PUT", w.base+"/chores/"+zero, `{"body":"","ref":"","stage":"open","n":null}`, "If-Match", `"1"`, "Content-Type", "application/json")
	wantBad(t, "ann's PUT of n from 0 to null", code, b, model.CodeImmutable)
}
