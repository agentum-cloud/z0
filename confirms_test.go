// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

// The tests of story 18.48 (Lean z0-laws Z0laws/ConfirmFact.lean, D2 narrowed): Handler.Confirms names the actions of Only whose write by the
// handler's own mark, with nobody behind it, needs no row. The rows of each test say "create" and nothing else (no row for the action) or deny
// the actions (deny-all beyond the create), so only the stage can admit them.

// An Attest has prove, a confirming action with an Enum edge and an Input; lock, an owned edge that is no fact; tag, an owned Input.
type Attest struct{ Schema }

func (Attest) Fields() []Field {
	return []Field{String("note").MaxLen(20).Default(""), String("ref").MaxLen(20).Default(""), Enum("state").Values("new", "proved", "locked").Default("new")}
}
func (Attest) Actions() []Action {
	return []Action{Act("prove").Sets("state", "proved").From("new").Input("note"), Act("lock").Sets("state", "locked").From("new", "proved"), Act("tag").Input("ref")}
}

// An AttestNote's Hook proves the attest target through its Writer: a Hook's inner write.
type AttestNote struct{ Schema }

func (AttestNote) Fields() []Field { return []Field{String("target").MaxLen(40).Default("")} }
func (AttestNote) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if req.Op != OpCreate {
			return nil
		}
		return WriterFrom(ctx).Patch("attest", rec["target"].(string), map[string]any{"state": "proved"})
	}
}

func init() {
	rowsOf[reflect.TypeOf(Attest{})] = "[" + allowRow + "]"
	rowsOf[reflect.TypeOf(AttestNote{})] = "[" + allowRow + "]"
}

const (
	// createOnlyRows say nothing of any action: only the create and the read are allowed (a refusal of a record the rows do not let be read is a 404).
	createOnlyRows = `[{"key":"create","when":{"field":"$request.action","in":["create","get"]},"then":{"effect":"allow"}}]`
	// denyActionRows deny every action and every patch, and allow the create: deny-all beyond create.
	denyActionRows = `[{"key":"deny","when":{"field":"$request.action","in":["prove","lock","tag","patch","update"]},"then":{"effect":"deny"}},` +
		`{"key":"create","when":{"field":"$request.action","in":["create","get"]},"then":{"effect":"allow"}}]`
	allowAllRows = "[" + allowRow + "]"
)

var attestOnly = []Need{{"attest", "prove"}, {"attest", "lock"}, {"attest", "tag"}}

// attestWorld is an App of attests with the handler keeper, which owns every action and confirms prove, and rival, a name only. fn is the
// keeper's Func (nil: none).
func attestWorld(t *testing.T, fn func(context.Context, http.Handler, Event) error) (w *flowWorld, keeper, rival Handler) {
	t.Helper()
	k := Handler{Name: "keeper", Func: fn, Only: attestOnly, Confirms: []Need{{"attest", "prove"}}}
	if fn != nil {
		k.Resources = []string{"attest"}
	}
	keeper, o1 := plugHandler(k)
	rival, o2 := plugHandler(Handler{Name: "rival"})
	return worldOf(t, postgresApp, []Interface{Attest{}, AttestNote{}}, o1, o2, owned, asAnnUnlessOwner), keeper, rival
}

func (w *flowWorld) setRows(rows string) { activate(w.t, w.app, "", Attest{}, rows) }

// attest makes a attest as the keeper, under the rows now in force.
func (w *flowWorld) attest(keeper Handler) string {
	w.t.Helper()
	var rec map[string]any
	if err := Do(w.app.Context(w.t.Context()), AsHandler(keeper), func(tx Tx) (err error) { rec, err = tx.Create("attest", map[string]any{}); return err }); err != nil {
		w.t.Fatalf("the attest: %v", err)
	}
	return rec["id"].(string)
}

func (w *flowWorld) do(a Authority, fn func(Tx) error) error {
	w.t.Helper()
	return Do(w.app.Context(w.t.Context()), a, fn)
}

func (w *flowWorld) act(a Authority, id, action string, body map[string]any) error {
	w.t.Helper()
	return w.do(a, func(tx Tx) error { _, err := tx.Action("attest", id, action, body); return err })
}

func (w *flowWorld) stateOf(id string) string {
	w.t.Helper()
	var s string
	if err := w.pool.QueryRow(w.t.Context(), `SELECT state FROM attests WHERE id = $1`, id).Scan(&s); err != nil {
		w.t.Fatal(err)
	}
	return s
}

// (1, fact_admits_holder, d2_witness) The keeper's own prove, by AsHandler, commits under rows that say nothing of it and under rows that deny it.
func TestAConfirmingWriteOfTheHandlerNeedsNoRow(t *testing.T) {
	t.Parallel()
	for name, rows := range map[string]string{"no row": createOnlyRows, "deny-all": denyActionRows} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w, keeper, _ := attestWorld(t, nil)
			id := w.attest(keeper)
			w.setRows(rows)
			if err := w.act(AsHandler(keeper), id, "prove", map[string]any{"note": "ok"}); err != nil || w.stateOf(id) != "proved" {
				t.Errorf("the keeper's prove: %v, state %q, want nil and proved", err, w.stateOf(id))
			}
			// a PATCH that derives it, with no route, is the same write (Request.Move on a PATCH)
			id = w.attest(keeper)
			if err := w.do(AsHandler(keeper), func(tx Tx) error { _, err := tx.Patch("attest", id, map[string]any{"state": "proved"}); return err }); err != nil || w.stateOf(id) != "proved" {
				t.Errorf("the keeper's PATCH that derives prove: %v, state %q, want nil and proved", err, w.stateOf(id))
			}
		})
	}
}

// (1, write_back_default) The keeper's write-back, with no authority given, is the same request: its prove commits with no row.
func TestAConfirmingWriteBackNeedsNoRow(t *testing.T) {
	t.Parallel()
	quickPoll(t)
	for name, rows := range map[string]string{"no row": createOnlyRows, "deny-all": denyActionRows} {
		t.Run(name, func(t *testing.T) {
			got := make(chan int, 4)
			w, keeper, _ := attestWorld(t, func(ctx context.Context, api http.Handler, e Event) error {
				if e.Op != OpCreate {
					return nil
				}
				code, _, _ := apiReq(ctx, api, "POST", "/attests/"+e.RecordID+"/prove", `{"note":"wb"}`, "If-Match", `"1"`)
				got <- code
				return nil
			})
			w.setRows(rows)
			id := w.attest(keeper)
			if code := <-got; code != 200 {
				t.Errorf("the write-back's prove: %d, want 200", code)
			}
			if w.stateOf(id) != "proved" {
				t.Errorf("state %q, want proved", w.stateOf(id))
			}
		})
	}
}

// (2, rows_judge_the_rest) The keeper acting for a person is judged by the rows: refused with no row, admitted with one.
func TestAConfirmingWriteForAPersonIsJudgedByTheRows(t *testing.T) {
	t.Parallel()
	w, keeper, _ := attestWorld(t, nil)
	id := w.attest(keeper)
	w.setRows(createOnlyRows)
	if err := w.act(AsHandlerFor(keeper, ann), id, "prove", map[string]any{}); !errors.Is(err, ErrForbidden) || w.stateOf(id) != "new" {
		t.Errorf("prove for ann with no row: %v, state %q, want ErrForbidden and new", err, w.stateOf(id))
	}
	w.setRows(allowAllRows)
	if err := w.act(AsHandlerFor(keeper, ann), id, "prove", map[string]any{}); err != nil || w.stateOf(id) != "proved" {
		t.Errorf("prove for ann with a row: %v, state %q, want nil and proved", err, w.stateOf(id))
	}
}

// (L2) The visitor behind the handler (AsHandlerFor with the empty Principal) fails closed: the rows judge it.
func TestAConfirmingWriteForTheVisitorIsJudgedByTheRows(t *testing.T) {
	t.Parallel()
	w, keeper, _ := attestWorld(t, nil)
	id := w.attest(keeper)
	w.setRows(createOnlyRows)
	if err := w.act(AsHandlerFor(keeper, Principal{}), id, "prove", map[string]any{}); err == nil || w.stateOf(id) != "new" {
		t.Errorf("prove for the visitor with no row: %v, state %q, want a refusal and new", err, w.stateOf(id))
	}
}

// (3) An Only action that is not in Confirms is judged by the rows, though its handler owns it: Only alone admits nothing.
func TestAnOnlyActionThatIsNoFactIsJudgedByTheRows(t *testing.T) {
	t.Parallel()
	w, keeper, _ := attestWorld(t, nil)
	id := w.attest(keeper)
	w.setRows(createOnlyRows)
	if err := w.act(AsHandler(keeper), id, "lock", nil); !errors.Is(err, ErrForbidden) || w.stateOf(id) != "new" {
		t.Errorf("the keeper's lock with no row: %v, state %q, want ErrForbidden and new", err, w.stateOf(id))
	}
	w.setRows(allowAllRows)
	if err := w.act(AsHandler(keeper), id, "lock", nil); err != nil || w.stateOf(id) != "locked" {
		t.Errorf("the keeper's lock with a row: %v, state %q, want nil and locked", err, w.stateOf(id))
	}
}

// (4, 5) No mark, or another handler's mark, is refused by the Only key check, whatever the rows say: the stage stands after it.
func TestAConfirmingActionIsStillTheOwnersAlone(t *testing.T) {
	t.Parallel()
	w, keeper, rival := attestWorld(t, nil)
	id := w.attest(keeper)
	for _, rows := range []string{createOnlyRows, allowAllRows} {
		w.setRows(rows)
		if code, _, b := hdo(t, "POST", w.base+"/attests/"+id+"/prove", `{}`, "If-Match", `"1"`); code != 403 {
			t.Errorf("ann's route to prove (%s): %d %s, want 403", rows, code, b)
		}
		if err := w.act(As(ann), id, "prove", nil); !errors.Is(err, ErrForbidden) {
			t.Errorf("ann's Do of prove (%s): %v, want ErrForbidden", rows, err)
		}
		if err := w.act(AsHandler(rival), id, "prove", nil); !errors.Is(err, ErrForbidden) {
			t.Errorf("the rival's prove (%s): %v, want ErrForbidden", rows, err)
		}
	}
	if w.stateOf(id) != "new" {
		t.Errorf("state %q, want new", w.stateOf(id))
	}
}

// (6) A Hook's inner write that derives prove, inside the keeper's own Do, has a parent: the rows judge it.
func TestAHooksInnerWriteThatDerivesAConfirmingActionIsJudgedByTheRows(t *testing.T) {
	t.Parallel()
	w, keeper, _ := attestWorld(t, nil)
	id := w.attest(keeper)
	w.setRows(createOnlyRows)
	note := create("attest_note", map[string]any{"target": id})
	if err := w.do(AsHandler(keeper), note); !errors.Is(err, ErrForbidden) || w.stateOf(id) != "new" {
		t.Errorf("the note whose Hook proves, with no row: %v, state %q, want ErrForbidden and new", err, w.stateOf(id))
	}
	w.setRows(allowAllRows)
	if err := w.do(AsHandler(keeper), note); err != nil || w.stateOf(id) != "proved" {
		t.Errorf("the note whose Hook proves, with a row: %v, state %q, want nil and proved", err, w.stateOf(id))
	}
}

// (7) A missing record is not found, whatever the rows say: the stage runs after the read of the record.
func TestAConfirmingWriteOfAMissingRecordIsNotFound(t *testing.T) {
	t.Parallel()
	w, keeper, _ := attestWorld(t, nil)
	w.setRows(denyActionRows)
	if err := w.act(AsHandler(keeper), "00000000-0000-4000-8000-000000000000", "prove", nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("the keeper's prove of a missing attest: %v, want ErrNotFound", err)
	}
}

// (L1) A PUT that makes the edge of prove is judged by the rows: only the PATCH of the action is a fact.
func TestAPutThatDerivesAConfirmingActionIsJudgedByTheRows(t *testing.T) {
	t.Parallel()
	w, keeper, _ := attestWorld(t, nil)
	id := w.attest(keeper)
	w.setRows(createOnlyRows)
	put := func(tx Tx) error {
		_, err := tx.Update("attest", id, map[string]any{"note": "", "ref": "", "state": "proved"})
		return err
	}
	if err := w.do(AsHandler(keeper), put); !errors.Is(err, ErrForbidden) || w.stateOf(id) != "new" {
		t.Errorf("the keeper's PUT that proves, with no row: %v, state %q, want ErrForbidden and new", err, w.stateOf(id))
	}
	w.setRows(allowAllRows)
	if err := w.do(AsHandler(keeper), put); err != nil || w.stateOf(id) != "proved" {
		t.Errorf("the keeper's PUT that proves, with a row: %v, state %q, want nil and proved", err, w.stateOf(id))
	}
}

// (M1) A confirming write that also holds another owned action's Input is judged by the rows (the effect check of the stage).
func TestAConfirmingWriteThatHoldsAnotherActionsInputIsJudgedByTheRows(t *testing.T) {
	t.Parallel()
	w, keeper, _ := attestWorld(t, nil)
	id := w.attest(keeper)
	w.setRows(createOnlyRows)
	both := func(tx Tx) error {
		_, err := tx.Patch("attest", id, map[string]any{"state": "proved", "ref": "y"})
		return err
	}
	if err := w.do(AsHandler(keeper), both); !errors.Is(err, ErrForbidden) || w.stateOf(id) != "new" {
		t.Errorf("the keeper's prove that also sets ref, with no row: %v, state %q, want ErrForbidden and new", err, w.stateOf(id))
	}
	w.setRows(allowAllRows)
	if err := w.do(AsHandler(keeper), both); err != nil || w.stateOf(id) != "proved" {
		t.Errorf("the keeper's prove that also sets ref, with a row: %v, state %q, want nil and proved", err, w.stateOf(id))
	}
}

// (fact_skips_no_guard, Derive) The stage asks the action the request names, which the state decides: prove of a record that is locked is no
// edge of prove (From new), so the rows judge it and, under deny-all, refuse it.
func TestAConfirmingActionFromAStateOutsideItsFromIsJudgedByTheRows(t *testing.T) {
	t.Parallel()
	w, keeper, _ := attestWorld(t, nil)
	id := w.attest(keeper)
	w.setRows(allowAllRows)
	if err := w.act(AsHandler(keeper), id, "lock", nil); err != nil {
		t.Fatalf("the keeper's lock: %v", err)
	}
	w.setRows(denyActionRows)
	if err := w.act(AsHandler(keeper), id, "prove", nil); err == nil || w.stateOf(id) != "locked" {
		t.Errorf("the keeper's prove of a locked attest under deny-all: %v, state %q, want a refusal and locked", err, w.stateOf(id))
	}
}

// (fact_skips_no_guard, the version) The stage keeps the If-Match check: a write-back of prove with a stale version is 412 under deny-all.
func TestAConfirmingWriteBackWithAStaleVersionIsRefused(t *testing.T) {
	t.Parallel()
	quickPoll(t)
	got := make(chan int, 4)
	w, keeper, _ := attestWorld(t, func(ctx context.Context, api http.Handler, e Event) error {
		if e.Op != OpCreate {
			return nil
		}
		code, _, _ := apiReq(ctx, api, "POST", "/attests/"+e.RecordID+"/prove", `{"note":"wb"}`, "If-Match", `"7"`)
		got <- code
		return nil
	})
	w.setRows(denyActionRows)
	id := w.attest(keeper)
	if code := <-got; code != 412 {
		t.Errorf("the write-back's prove with a stale version: %d, want 412", code)
	}
	if w.stateOf(id) != "new" {
		t.Errorf("state %q, want new", w.stateOf(id))
	}
}

// (8) New refuses a Confirms entry that is not an Only action of its own handler, and a write operation.
func TestWithHandlerRefusesABadConfirms(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		a, b []Need // Only and Confirms of handler one; Only of handler two
		two  []Need
		want string
	}{
		"not in Only":         {[]Need{{"attest", "lock"}}, []Need{{"attest", "prove"}}, nil, "is not in its Only"},
		"another's Only":      {nil, []Need{{"attest", "prove"}}, []Need{{"attest", "prove"}}, "is not in its Only"},
		"under the patch":     {[]Need{{"attest", OpPatch}, {"attest", OpCreate}}, []Need{{"attest", "prove"}}, nil, "is not in its Only"},
		"a write operation":   {[]Need{{"attest", OpCreate}}, []Need{{"attest", OpCreate}}, nil, "names the write operation"},
		"a patch":             {[]Need{{"attest", OpPatch}, {"attest", OpCreate}}, []Need{{"attest", OpPatch}}, nil, "names the write operation"},
		"no resource":         {[]Need{{"nope", "prove"}}, []Need{{"nope", "prove"}}, nil, "no resource of the app"},
		"no action":           {[]Need{{"attest", "nope"}}, []Need{{"attest", "nope"}}, nil, "neither a write operation nor an action"},
		"good":                {attestOnly, []Need{{"attest", "prove"}}, nil, ""},
		"good, every action":  {attestOnly, attestOnly, nil, ""},
		"good, no Only claim": {nil, nil, nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, a := plugHandler(Handler{Name: "one", Only: c.a, Confirms: c.b})
			_, b := plugHandler(Handler{Name: "two", Only: c.two})
			_, err := pgNew(t, []Interface{Attest{}}, a, b)
			if (err == nil) != (c.want == "") || err != nil && !strings.Contains(err.Error(), c.want) {
				t.Errorf("New: %v, want %q", err, c.want)
			}
		})
	}
}
