// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// Story 18.2a, laws L1 (z0-laws Actions.lean: immutable_only_by_named_input, unnamed_keeps_immutable, named_body_sets_input,
// plain_action_witness) and L2 (ModuleWrite.lean: module_mark_person): an action with no Enum, an Immutable field opened by the action a
// route names, and a Handler's Do as a person.

// Errand has an Immutable ref that only the actions whose Input holds it change (rebase, with no Enum, and close, which a PATCH can
// derive), and two actions with no Enum. Its Hook turns a ref "hook" into
// "by-hook", changes ref when note is "hook-ref", closes the errand when note is "close-too", and patches the ref of the errand
// "poke:<id>" names through its Writer.
type Errand struct{ Schema }

func (Errand) Fields() []Field {
	return []Field{
		Enum("status").Values("open", "closed").Default("open"),
		String("ref").MaxLen(20).Optional().Immutable(),
		String("note").MaxLen(60).Optional(),
	}
}

func (Errand) Actions() []Action {
	return []Action{
		Act("close").Sets("status", "closed").From("open").Input("ref"),
		Act("rebase").Input("ref"),
		Act("remark").Input("note"),
	}
}

func (Errand) Hook() Hook {
	return func(ctx context.Context, _ Request, rec map[string]any) error {
		note, _ := rec["note"].(string)
		switch {
		case rec["ref"] == "hook":
			rec["ref"] = "by-hook"
		case note == "hook-ref":
			rec["ref"] = "changed"
		case note == "close-too":
			rec["status"] = "closed"
		case strings.HasPrefix(note, "poke:"):
			return WriterFrom(ctx).Patch("errand", strings.TrimPrefix(note, "poke:"), map[string]any{"ref": "poked"})
		}
		return nil
	}
}

var errandSeen struct {
	sync.Mutex
	asked []string // "op/action" of every write the rule was asked about
}

func errandSpy(_ context.Context, req Request) {
	if req.Op != OpGet && req.Op != OpList {
		errandSeen.Lock()
		errandSeen.asked = append(errandSeen.asked, string(req.Op)+"/"+req.Action)
		errandSeen.Unlock()
	}
}

func errandAsked() string {
	errandSeen.Lock()
	defer errandSeen.Unlock()
	defer func() { errandSeen.asked = nil }()
	return strings.Join(errandSeen.asked, " ")
}

func init() {
	rowsOf[reflect.TypeOf(Errand{})] = "[" + allowRow + "]"
	spyOf[reflect.TypeOf(Errand{})] = errandSpy
	rowsOf[reflect.TypeOf(Rev{})] = "[" + allowRow + "]"
}

// Rev has an Immutable ref that close holds in its Input and cancel does not. Its Hook turns a ref "divert" into a cancel and a ref
// "stay" back to no action (review 18.2a F1).
type Rev struct{ Schema }

func (Rev) Fields() []Field {
	return []Field{
		Enum("status").Values("open", "closed", "cancelled").Default("open"),
		String("ref").MaxLen(20).Optional().Immutable(),
	}
}

func (Rev) Actions() []Action {
	return []Action{
		Act("close").Sets("status", "closed").From("open").Input("ref"),
		Act("cancel").Sets("status", "cancelled").From("open"),
	}
}

func (Rev) Hook() Hook {
	return func(_ context.Context, _ Request, rec map[string]any) error {
		switch rec["ref"] {
		case "divert":
			rec["status"] = "cancelled"
		case "stay":
			rec["status"] = "open"
		}
		return nil
	}
}

// L1 immutable_only_by_named_input: a Hook that turns the route of close into cancel, or into no action, is a 400 action_refused, so the
// Immutable ref never changes under a write the rule judges as cancel or as a plain PATCH.
func TestAHookThatDivertsANamedActionIsRefused(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		_, ts := mk(t, []Interface{Rev{}})
		for _, body := range []string{`{"ref":"divert"}`, `{"ref":"stay"}`} {
			_, _, b := hdo(t, "POST", ts.URL+"/revs", `{"ref":"r1"}`)
			one := ts.URL + "/revs/" + idOf(t, b)
			if c, _, b := hdo(t, "POST", one+"/close", body, "If-Match", `"1"`); c != 400 || !strings.Contains(b, model.CodeActionRefused) {
				t.Errorf("close %s: %d %s", body, c, b)
			}
			if c, _, b := hdo(t, "POST", one+"/close", `{"ref":"r2"}`, "If-Match", `"1"`); c != 200 || refOf(t, b) != "r2" { // version 1: nothing was written
				t.Errorf("close after %s: %d %s", body, c, b)
			}
		}
	})
}

// Reopener has close (open to closed) and reopen, an action with no To whose Input holds the Immutable ref. Its table grants every action
// (ruling Q2 of 18.2a, phase 4).
type Reopener struct{ Schema }

func (Reopener) Fields() []Field {
	return []Field{
		Enum("status").Values("open", "closed").Default("open"),
		String("ref").MaxLen(20).Optional().Immutable(),
	}
}

func (Reopener) Actions() []Action {
	return []Action{
		Act("close").Sets("status", "closed").From("open"),
		Act("reopen").Sets("status").Input("ref"),
	}
}

var reoSeen struct {
	sync.Mutex
	asked []string
}

func init() {
	rowsOf[reflect.TypeOf(Reopener{})] = "[" + allowRow + "]"
	spyOf[reflect.TypeOf(Reopener{})] = func(_ context.Context, req Request) {
		if req.Op != OpGet && req.Op != OpList {
			reoSeen.Lock()
			reoSeen.asked = append(reoSeen.asked, string(req.Op)+"/"+req.Action)
			reoSeen.Unlock()
		}
	}
}

// L1 immutable_only_by_named_input: the route of reopen whose body also makes close's edge is judged as close, as a PATCH of the same
// body is (TestAMoveAnyRouteIsTheMoveItMakes), and a write judged as another action opens no Input of the route's: ref is refused as
// immutable, and the record stays.
//
//testhygiene:serial writes reoSeen, package state other tests share
func TestANamedRouteJudgedAsAnotherActionOpensNoInput(t *testing.T) {
	onPostgres(t, func(t *testing.T, mk appMaker) {
		_, ts := mk(t, []Interface{Reopener{}})
		_, _, b := hdo(t, "POST", ts.URL+"/reopeners", `{"ref":"r1"}`)
		one := ts.URL + "/reopeners/" + idOf(t, b)
		reoSeen.Lock()
		reoSeen.asked = nil
		reoSeen.Unlock()
		if c, _, b := hdo(t, "POST", one+"/reopen", `{"status":"closed","ref":"x"}`, "If-Match", `"1"`); c != 400 || !strings.Contains(b, `"immutable"`) || !strings.Contains(b, `/ref`) {
			t.Errorf("reopen to closed with a ref: %d %s, want 400 immutable on /ref", c, b)
		}
		reoSeen.Lock()
		asked := strings.Join(reoSeen.asked, " ")
		reoSeen.Unlock()
		if strings.Contains(asked, "reopen") {
			t.Errorf("the write was judged as reopen: %q", asked)
		}
		if _, _, b := hdo(t, "GET", one, ""); !strings.Contains(b, `"ref":"r1"`) || !strings.Contains(b, `"status":"open"`) {
			t.Errorf("the reopener changed: %s", b)
		}
	})
}

// refOf is the ref of a errand's body.
func refOf(t *testing.T, body string) string {
	t.Helper()
	var o struct{ Ref string }
	if err := json.Unmarshal([]byte(body), &o); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	return o.Ref
}

// L1 immutable_only_by_named_input and named_body_sets_input: the route of rebase, and Tx.Action, change the Immutable ref (the Hook's
// change of it included); the route's body holds the Input alone; the Hook of another named action cannot change ref.
func TestAnImmutableFieldChangesOnlyByTheNamedActionThatInputsIt(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		a, ts := mk(t, []Interface{Errand{}})
		_, _, b := hdo(t, "POST", ts.URL+"/errands", `{"ref":"r1"}`)
		id := idOf(t, b)
		one := ts.URL + "/errands/" + id
		c, _, b := hdo(t, "POST", one+"/rebase", `{"ref":"r2"}`, "If-Match", `"1"`)
		if c != 200 || refOf(t, b) != "r2" {
			t.Fatalf("rebase: %d %s", c, b)
		}
		for _, body := range []string{`{"note":"x"}`, `{"status":"closed"}`} {
			if c, _, b := hdo(t, "POST", one+"/rebase", body, "If-Match", `"2"`); c != 400 || !strings.Contains(b, model.CodeUnknownField) {
				t.Errorf("rebase with %s, outside its Input: %d %s", body, c, b)
			}
		}
		c, _, b = hdo(t, "POST", one+"/rebase", `{"ref":"hook"}`, "If-Match", `"2"`)
		if c != 200 || refOf(t, b) != "by-hook" {
			t.Errorf("rebase whose Hook changes ref: %d %s", c, b)
		}
		if c, _, b := hdo(t, "POST", one+"/remark", `{"note":"hook-ref"}`, "If-Match", `"3"`); c != 400 || !strings.Contains(b, model.CodeImmutable) {
			t.Errorf("remark whose Hook changes ref: %d %s", c, b)
		}
		if err := Do(a.Context(t.Context()), As(ann), func(tx Tx) error {
			_, err := tx.Action("errand", id, "rebase", map[string]any{"ref": "r4"})
			return err
		}); err != nil {
			t.Errorf("Tx.Action rebase: %v", err)
		}
		if _, _, b := hdo(t, "GET", one, ""); !strings.Contains(b, `"ref":"r4"`) {
			t.Errorf("the errand after Tx.Action: %s", b)
		}
	})
}

// L1 unnamed_keeps_immutable: a PATCH (one that derives close, whose Input holds ref, included), a PUT, a batch patch, a Do's Tx.Patch and a Hook's Writer never
// change the Immutable ref, even inside the route of an action that names another record.
func TestADerivedActionNeverOpensAnImmutableField(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		a, ts := mk(t, []Interface{Errand{}})
		_, _, b := hdo(t, "POST", ts.URL+"/errands", `{"ref":"r1"}`)
		id := idOf(t, b)
		one := ts.URL + "/errands/" + id
		merge := []string{"If-Match", `"1"`, "Content-Type", "application/merge-patch+json"}
		for _, body := range []string{`{"ref":"x"}`, `{"status":"closed","ref":"x"}`} {
			if c, _, b := hdo(t, "PATCH", one, body, merge...); c != 400 || !strings.Contains(b, model.CodeImmutable) {
				t.Errorf("PATCH %s: %d %s", body, c, b)
			}
		}
		if c, _, b := hdo(t, "PUT", one, `{"status":"open","ref":"x"}`, "If-Match", `"1"`); c != 400 || !strings.Contains(b, model.CodeImmutable) {
			t.Errorf("PUT: %d %s", c, b)
		}
		if c, _, b := send2(t, ts.URL+"/batch", `{"operations":[{"resource":"errands","op":"patch","id":"`+id+`","if_match":1,"body":{"ref":"x"}}]}`); c == 200 || !strings.Contains(b, model.CodeImmutable) {
			t.Errorf("batch patch: %d %s", c, b)
		}
		if err := Do(a.Context(t.Context()), As(ann), func(tx Tx) error {
			_, err := tx.Patch("errand", id, map[string]any{"ref": "x"})
			return err
		}); !errors.Is(err, ErrInvalid) {
			t.Errorf("Tx.Patch: %v, want ErrInvalid", err)
		}
		_, _, b = hdo(t, "POST", ts.URL+"/errands", `{}`)
		other := ts.URL + "/errands/" + idOf(t, b)
		if c, _, b := hdo(t, "POST", other+"/remark", `{"note":"poke:`+id+`"}`, "If-Match", `"1"`); c != 422 || !strings.Contains(b, `"code":"hook_refused"`) { // a Writer's invalid write is the Hook's 422: the answer never carries the inner write's code (the engine logs it), so the GET below shows ref kept; "poked" is otherwise a valid ref
			t.Errorf("remark whose Hook's Writer patches another errand's ref: %d %s", c, b)
		}
		if _, _, b := hdo(t, "GET", one, ""); !strings.Contains(b, `"ref":"r1"`) {
			t.Errorf("the errand changed: %s", b)
		}
	})
}

// An action with no Enum (Act with no Sets) is offered on every record, is asked of the rule and written to the outbox under its name,
// writes no "" key, is never derived from a PATCH, and refuses a Hook that makes another action with it.
//
//testhygiene:serial writes errandSeen, package state other tests share
func TestAnActionOfNoEnumIsOfferedAndNeverDerived(t *testing.T) {
	onPostgres(t, func(t *testing.T, mk appMaker) {
		s := &sink{}
		_, ts := mk(t, []Interface{Errand{}}, withHandler(th("h1", s.handle)), quick)
		_, _, b := hdo(t, "POST", ts.URL+"/errands", `{}`)
		one := ts.URL + "/errands/" + idOf(t, b)
		errandAsked()
		for _, v := range []string{"1", "2"} {
			if got := controlNamesOf(t, one); !slices.Contains(got, "rebase") || !slices.Contains(got, "remark") {
				t.Errorf("the controls at version %s: %v", v, got)
			}
			if v == "1" {
				if c, _, b := hdo(t, "POST", one+"/close", "", "If-Match", `"1"`); c != 200 {
					t.Fatalf("close: %d %s", c, b)
				}
			}
		}
		errandAsked()
		c, _, b := hdo(t, "POST", one+"/remark", `{"note":"n"}`, "If-Match", `"2"`)
		if c != 200 || strings.Contains(b, `"":`) {
			t.Fatalf("remark: %d %s", c, b)
		}
		if got := errandAsked(); got != "patch/remark" {
			t.Errorf("the rule was asked %q for the route remark", got)
		}
		if c, _, b := hdo(t, "PATCH", one, `{"note":"m"}`, "If-Match", `"3"`, "Content-Type", "application/merge-patch+json"); c != 200 {
			t.Fatalf("patch: %d %s", c, b)
		}
		if got := errandAsked(); got != "patch/" {
			t.Errorf("the rule was asked %q for a PATCH of the remark's Input", got)
		}
		var actions []string
		for _, e := range waitEvents(t, s, 4) {
			actions = append(actions, e.Action)
		}
		if got := strings.Join(actions, ","); got != ",close,remark," {
			t.Errorf("the actions of the events: %q", got)
		}
		_, _, b = hdo(t, "POST", ts.URL+"/errands", `{}`)
		two := ts.URL + "/errands/" + idOf(t, b)
		if c, _, b := hdo(t, "POST", two+"/remark", `{"note":"close-too"}`, "If-Match", `"1"`); c != 400 || !strings.Contains(b, model.CodeActionRefused) {
			t.Errorf("remark whose Hook closes the errand: %d %s", c, b)
		}
	})
}

// The scope of an action with no Enum is its name, as any action's.
func TestTheScopeOfAnActIsItsName(t *testing.T) {
	t.Parallel()
	got, err := Scopes([]Interface{Errand{}})
	if err != nil || !slices.Contains(got, "errands:remark") || !slices.Contains(got, "errands:rebase") {
		t.Errorf("the scopes: %v %v", got, err)
	}
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{Errand{}})
		_, _, b := f.call("admin|errands:create", "POST", "/errands", `{}`)
		one := "/errands/" + idOf(t, b)
		c, h, b := f.call("u|errands:read errands:update", "POST", one+"/remark", `{"note":"x"}`, "If-Match", `"1"`)
		wantScope(t, "remark with the patch scope", c, h, b, "errands:remark")
		if c, _, b := f.call("u|errands:remark", "POST", one+"/remark", `{"note":"x"}`, "If-Match", `"1"`); c != 200 {
			t.Errorf("remark with its scope: %d %s", c, b)
		}
	})
}

// L2 module_mark_person: AsHandlerFor(h, p) is the handler's Do with p's actor, via and kind, never a higher kind; its Hook's writes keep
// the mark; a handle the app did not issue cannot act.
//
//testhygiene:serial writes modSeen, package state other tests share
func TestAHandlerDoAsAPersonKeepsKindAndHandler(t *testing.T) {
	h, opt := plugHandler(Handler{Name: "app_mod"})
	a, _ := modApp(t, opt)
	ctx := a.Context(t.Context())
	alice := Principal{Actor: "alice", Via: "app", Kind: KindPerson}
	var made map[string]any
	if err := Do(ctx, AsHandlerFor(h, alice), func(tx Tx) (err error) { made, err = tx.Create("mod_rowed", map[string]any{"body": "p"}); return err }); err != nil {
		t.Fatalf("the Do as alice: %v", err)
	}
	bot := Principal{Actor: "bot", Kind: KindAgent}
	if err := Do(ctx, AsHandlerFor(h, bot), create("mod_rowed", map[string]any{"body": "a"})); err != nil {
		t.Fatalf("the Do as an agent, on the handler's row: %v", err)
	}
	modSeen.mu.Lock()
	asked := modSeen.asked
	modSeen.mu.Unlock()
	if len(asked) != 2 {
		t.Fatalf("the rule was asked %d times, want 2", len(asked))
	}
	for i, p := range []Principal{alice, bot} {
		if r := asked[i]; r.Handler != "app_mod" || r.Actor != p.Actor || r.Via != p.Via || r.Kind != p.Kind {
			t.Errorf("request %d was %+v, want internal, handler app_mod, actor %q, via %q, kind %v", i, r, p.Actor, p.Via, p.Kind)
		}
	}
	if made["created_by"] != "alice" {
		t.Errorf("the record's created_by is %v, want alice", made["created_by"])
	}
	// a row on the kind person admits alice and never the agent: the mark lifts no kind
	if err := Do(ctx, AsHandlerFor(h, alice), create("mod_closed", map[string]any{})); err != nil {
		t.Errorf("alice on the person row: %v", err)
	}
	if err := Do(ctx, AsHandlerFor(h, bot), create("mod_closed", map[string]any{})); !errors.Is(err, ErrForbidden) {
		t.Errorf("the agent on the person row: %v, want ErrForbidden", err)
	}
	// the writes its Hook asks for keep the mark and the person
	if err := Do(ctx, AsHandlerFor(h, bot), create("mod_hooked", map[string]any{"body": "gated"})); err != nil {
		t.Errorf("the Do whose Hook writes a gated line: %v", err)
	}
	modSeen.mu.Lock()
	gated := modSeen.gated
	modSeen.mu.Unlock()
	if len(gated) != 1 || gated[0].Handler != "app_mod" || gated[0].Actor != "bot" || gated[0].Kind != KindAgent {
		t.Errorf("the line was judged as %+v", gated)
	}
	other, _ := plugHandler(Handler{Name: "app_mod"})
	for name, auth := range map[string]Authority{"literal": AsHandlerFor(Handler{Name: "app_mod"}, alice), "not issued": AsHandlerFor(other, alice)} {
		if err := Do(ctx, auth, create("mod_rowed", map[string]any{})); err == nil || !strings.Contains(err.Error(), "cannot act here") {
			t.Errorf("%s handle: %v, want a refusal", name, err)
		}
	}
}
