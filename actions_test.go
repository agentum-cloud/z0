// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
	"github.com/agentum-cloud/z0/pgtest"
)

// ---- actions ----

// Journal is a schema whose rule writes down every operation it is asked about.
type Journal struct{ Schema }

func (Journal) Fields() []Field { return []Field{String("name").MaxLen(20)} }

var journalSeen struct {
	sync.Mutex
	ops []string
}

// journalSpy writes down the operation of each request the rule of Journal is asked (spyOf); the allow-all row answers.
func journalSpy(_ context.Context, req Request) {
	journalSeen.Lock()
	defer journalSeen.Unlock()
	journalSeen.ops = append(journalSeen.ops, string(req.Op))
}

// seenSince returns the operations the rule was asked about since the last call.
func seenSince() []string {
	journalSeen.Lock()
	defer journalSeen.Unlock()
	defer func() { journalSeen.ops = nil }()
	return slices.Clone(journalSeen.ops)
}

// TestTheActionStringsAreFixed: the eight action strings are spelled as docs/stability.md says, on every surface they show on:
// the Go constants, the Request.Op a rule sees through a real write, the Event.Op a handler gets, the op of a batch and the names
// of the hypermedia controls. A change of the spelling of one fails here. The outbox op column of a stored row is pinned on the
// PostgreSQL by the suite of internal/postgres (emissionOfTheOps). "An unknown action is denied" has no test here: a rule is never asked one (the set is
// these eight) and a batch with an unknown op answers 400 invalid_operation before any rule.
//
//testhygiene:serial writes journalSeen, package state other tests share
func TestTheActionStringsAreFixed(t *testing.T) {
	eight := []string{"get", "list", "create", "update", "patch", "delete", "restore", "erase"}
	for i, a := range []model.Op{model.OpGet, model.OpList, model.OpCreate, model.OpUpdate, model.OpPatch, model.OpDelete, model.OpRestore, model.OpErase} {
		if string(a) != eight[i] {
			t.Errorf("model.Op %d is %q, want %q", i, a, eight[i])
		}
	}
	for i, a := range []Op{OpGet, OpList, OpCreate, OpUpdate, OpPatch, OpDelete, OpRestore, OpErase} {
		if string(a) != eight[i] {
			t.Errorf("z0.Op %d is %q, want %q", i, a, eight[i])
		}
	}

	s := &sink{}
	_, ts := postgresApp(t, []Interface{Journal{}}, withHandler(th("h1", s.handle)), quick)
	url := ts.URL + "/journals"
	seenSince()
	// a real write of each operation: the rule is asked with that string (it may be asked about get too, to see the record)
	var id string
	step := func(op, method, path, body, version string) string {
		t.Helper()
		h := []string{"Accept", "application/json"}
		if version != "" {
			h = append(h, "If-Match", `"`+version+`"`)
		}
		c, b := send(t, method, url+path, body, "", h...)
		if c/100 != 2 {
			t.Fatalf("%s: %d %s", op, c, b)
		}
		if got := seenSince(); !slices.Contains(got, op) || slices.ContainsFunc(got, func(s string) bool { return !slices.Contains(eight, s) }) { // the rule is asked about an erase too (retention_test.go runs one)
			t.Errorf("%s: the rule was asked about %v", op, got)
		}
		return b
	}
	var rec struct{ ID string }
	_ = json.Unmarshal([]byte(step("create", "POST", "", `{"name":"a"}`, "")), &rec)
	id = "/" + rec.ID
	step("get", "GET", id, "", "")
	step("list", "GET", "", "", "")
	step("update", "PUT", id, `{"name":"b"}`, "1")
	step("patch", "PATCH", id, `{"name":"c"}`, "2")
	if got := controlNamesOf(t, url+id); !slices.Equal(got, []string{"delete", "patch", "update"}) {
		t.Errorf("a live record offers the controls %v", got)
	}
	step("delete", "DELETE", id, "", "3")
	if got := controlNamesOf(t, url+id+"?include_deleted=true"); !slices.Equal(got, []string{"erase", "restore"}) {
		t.Errorf("a deleted record offers the controls %v", got)
	}
	step("restore", "POST", id+"/restore", "", "4")
	s.ops(t, "create", "update", "patch", "delete", "restore") // Event.Op of a handler

	// the op of a batch: the five writes
	for _, o := range []string{
		`{"resource":"journals","op":"create","body":{"name":"d"}}`,
		`{"resource":"journals","op":"update","id":"` + rec.ID + `","if_match":5,"body":{"name":"e"}}`,
		`{"resource":"journals","op":"patch","id":"` + rec.ID + `","if_match":6,"body":{"name":"f"}}`,
		`{"resource":"journals","op":"delete","id":"` + rec.ID + `","if_match":7}`,
		`{"resource":"journals","op":"restore","id":"` + rec.ID + `","if_match":8}`,
	} {
		if c, b := send(t, "POST", ts.URL+"/batch", `{"operations":[`+o+`]}`, ""); c != 200 {
			t.Errorf("the batch operation %s: %d %s", o, c, b)
		}
	}
}

// controlNamesOf is the sorted names of the controls of the hypermedia document at url.
func controlNamesOf(t *testing.T, url string) []string {
	t.Helper()
	c, b := send(t, "GET", url, "", "", "Accept", "application/vnd.z0+json")
	var d struct {
		Controls map[string]any `json:"_controls"`
	}
	if c != 200 || json.Unmarshal([]byte(b), &d) != nil {
		t.Fatalf("GET %s: %d %s", url, c, b)
	}
	var out []string
	for n := range d.Controls {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

// ---- actions_named ----

// The laws of z0-laws Actions.lean (immutable_only_by_named_input, unnamed_keeps_immutable, named_body_sets_input,
// plain_action_witness) and ModuleWrite.lean (module_mark_person): an action with no Enum, an Immutable field opened by the action a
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
// "stay" back to no action.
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

// immutable_only_by_named_input: a Hook that turns the route of close into cancel, or into no action, is a 400 action_refused, so the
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

// Reopener has close (open to closed) and reopen, an action with no To whose Input holds the Immutable ref. Its table grants every action.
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

// immutable_only_by_named_input: the route of reopen whose body also makes close's edge is judged as close, as a PATCH of the same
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

// immutable_only_by_named_input and named_body_sets_input: the route of rebase, and Tx.Action, change the Immutable ref (the Hook's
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

// unnamed_keeps_immutable: a PATCH (one that derives close, whose Input holds ref, included), a PUT, a batch patch, a Do's Tx.Patch and a Hook's Writer never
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

// module_mark_person: AsHandlerFor(h, p) is the handler's Do with p's actor, via and kind, never a higher kind; its Hook's writes keep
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

// ---- high_impact ----

// Deed declares its delete high impact: a posted entry is not something an agent deletes without asking. Its move is plain.
type Deed struct{ Schema }

func (Deed) Fields() []Field {
	return []Field{Enum("state").Values("draft", "filed").Default("draft"), String("note").Optional()}
}
func (Deed) Actions() []Action { return []Action{Act("file").Sets("state", "filed").From("draft")} }
func (Deed) HighImpact() []Op  { return []Op{OpDelete} }

// Jotting declares nothing high impact.
type Jotting struct{ Schema }

func (Jotting) Fields() []Field { return []Field{String("note").Optional()} }

type patchHigh struct{ Schema }

func (patchHigh) Fields() []Field  { return []Field{String("note").Optional()} }
func (patchHigh) HighImpact() []Op { return []Op{OpDelete, OpPatch} }

type noneHigh struct{ Schema }

func (noneHigh) Fields() []Field  { return []Field{String("note").Optional()} }
func (noneHigh) HighImpact() []Op { return nil }

type payHigh struct{ Schema }

func (payHigh) Fields() []Field  { return []Field{String("note").Optional()} }
func (payHigh) HighImpact() []Op { return []Op{"pay"} }

type restoreHigh struct{ Schema }

func (restoreHigh) Fields() []Field  { return []Field{String("note").Optional()} }
func (restoreHigh) HighImpact() []Op { return []Op{OpRestore} }

type boolHigh struct{ Schema }

func (boolHigh) Fields() []Field  { return []Field{String("note").Optional()} }
func (boolHigh) HighImpact() bool { return true }

// highControls reads the _controls of a hypermedia document as members, so a missing member and a false one differ.
func highControls(t *testing.T, doc string) map[string]map[string]any {
	t.Helper()
	var d struct {
		Controls map[string]map[string]any `json:"_controls"`
	}
	if err := json.Unmarshal([]byte(doc), &d); err != nil {
		t.Fatalf("%v: %s", err, doc)
	}
	return d.Controls
}

// markedControls lists the controls that carry high_impact, and fails on a member that is not true.
func markedControls(t *testing.T, doc string) (marked []string) {
	t.Helper()
	for name, c := range highControls(t, doc) {
		if v, ok := c["high_impact"]; ok {
			if v != true {
				t.Errorf("control %s: high_impact is %v, it is written only when true", name, v)
			}
			marked = append(marked, name)
		}
	}
	return marked
}

func highID(t *testing.T, body string) string {
	t.Helper()
	var o struct{ ID string }
	if err := json.Unmarshal([]byte(body), &o); err != nil || o.ID == "" {
		t.Fatalf("%v: %s", err, body)
	}
	return o.ID
}

// TestAHighImpactRowIsMarkedOnEverySurface: a move declared HighImpact() and a delete the schema lists in HighImpact() are
// high_impact in the catalogue, in the OpenAPI document, in the controls of the record and in what MCP opens; a plain move and a
// plain delete carry no member at all, and the collection and the batch (which are never high impact) carry none. In the request
// body of /batch the variant of such an operation is marked, and no other.
func TestAHighImpactRowIsMarkedOnEverySurface(t *testing.T) {
	t.Parallel()
	ops, err := Operations([]Interface{Purchase{}, Deed{}})
	if err != nil {
		t.Fatal(err)
	}
	effects := map[string]Effect{}
	for _, o := range ops {
		effects[o.Resource+"."+o.Name] = o.Effect
	}
	for key, want := range map[string]Effect{"deed.delete": EffectHighImpact, "deed.patch": EffectWrite, "purchase.delete": EffectWrite,
		"deed.erase": EffectHighImpact, "purchase.erase": EffectWrite, "purchase.cancel": EffectHighImpact, "purchase.pay": EffectWrite, "deed.restore": EffectWrite, "deed.file": EffectWrite, ".batch": EffectWrite} {
		if effects[key] != want {
			t.Errorf("%s: effect %q, want %q", key, effects[key], want)
		}
	}
	onPostgres(t, func(t *testing.T, mk appMaker) {
		_, ts := mk(t, []Interface{Purchase{}, Deed{}})
		hyper := []string{"Accept", "application/vnd.z0+json"}
		pid := highID(t, func() string { _, _, b := hdo(t, "POST", ts.URL+"/purchases", `{}`); return b }())
		iid := highID(t, func() string { _, _, b := hdo(t, "POST", ts.URL+"/deeds", `{}`); return b }())

		_, _, rec := hdo(t, "GET", ts.URL+"/purchases/"+pid, "", hyper...)
		if m := markedControls(t, rec); len(m) != 1 || m[0] != "cancel" {
			t.Errorf("the purchase marks %v, want only cancel (the delete of Purchase is plain)", m)
		}
		if _, ok := highControls(t, rec)["delete"]; !ok {
			t.Errorf("the purchase offers no delete control: %s", rec)
		}
		_, _, rec = hdo(t, "GET", ts.URL+"/deeds/"+iid, "", hyper...)
		if m := markedControls(t, rec); len(m) != 1 || m[0] != "delete" {
			t.Errorf("the deed marks %v, want only delete", m)
		}
		if _, ok := highControls(t, rec)["file"]; !ok {
			t.Errorf("the deed offers no file control: %s", rec)
		}
		for _, url := range []string{"/deeds", "/purchases", "/"} { // the collections and the entry (the batch): no row of them is high impact
			if _, _, doc := hdo(t, "GET", ts.URL+url, "", hyper...); len(markedControls(t, doc)) != 0 {
				t.Errorf("GET %s marks a control: %s", url, doc)
			}
		}
		_, _, page := hdo(t, "GET", ts.URL+"/deeds", "", hyper...)
		var p struct {
			Items []json.RawMessage `json:"_items"`
		}
		if err := json.Unmarshal([]byte(page), &p); err != nil || len(p.Items) != 1 {
			t.Fatalf("%v: %s", err, page)
		}
		if m := markedControls(t, string(p.Items[0])); len(m) != 1 || m[0] != "delete" {
			t.Errorf("the deed in a page marks %v, want only delete", m)
		}

		_, _, spec := hdo(t, "GET", ts.URL+"/openapi.json", "")
		var oa struct {
			Paths map[string]map[string]json.RawMessage
		}
		if err := json.Unmarshal([]byte(spec), &oa); err != nil {
			t.Fatal(err)
		}
		for _, c := range []struct {
			path, method string
			high         bool
		}{{"/deeds/{id}", "delete", true}, {"/deeds/{id}", "get", false}, {"/deeds/{id}", "put", false}, {"/deeds/{id}/restore", "post", false}, {"/deeds/{id}/erase", "post", true}, {"/purchases/{id}/erase", "post", false}, {"/deeds/{id}/file", "post", false},
			{"/purchases/{id}", "delete", false}, {"/purchases/{id}/cancel", "post", true}, {"/purchases/{id}/pay", "post", false}, {"/batch", "post", false}} {
			var op map[string]any
			if err := json.Unmarshal(oa.Paths[c.path][c.method], &op); err != nil {
				t.Fatalf("%s %s: %v", c.method, c.path, err)
			}
			v, ok := op["x-z0-high-impact"]
			if ok != c.high || ok && v != true {
				t.Errorf("OpenAPI %s %s: x-z0-high-impact %v (present %v), want present %v and true", c.method, c.path, v, ok, c.high)
			}
		}
		var variants []map[string]any
		var batch struct {
			RequestBody struct {
				Content map[string]struct {
					Schema struct {
						Properties struct {
							Operations struct {
								Items struct {
									OneOf []map[string]any `json:"oneOf"`
								}
							}
						}
					}
				}
			} `json:"requestBody"`
		}
		if err := json.Unmarshal(oa.Paths["/batch"]["post"], &batch); err != nil {
			t.Fatal(err)
		}
		variants = batch.RequestBody.Content["application/json"].Schema.Properties.Operations.Items.OneOf
		var markedVariants []string
		for _, v := range variants {
			if m, ok := v["x-z0-high-impact"]; ok {
				props := v["properties"].(map[string]any)
				name := func(k string) any { return props[k].(map[string]any)["const"] }
				markedVariants = append(markedVariants, fmt.Sprintf("%v %v %#v", name("resource"), name("op"), m))
			}
		}
		slices.Sort(markedVariants)
		if want := []string{"deeds delete true", "deeds erase true", "flow_runs compensate true", "flow_runs terminate true", "purchases cancel true"}; len(variants) <= len(want) || !slices.Equal(markedVariants, want) {
			t.Errorf("of %d /batch variants these are marked: %q, want %q", len(variants), markedVariants, want)
		}
		if strings.Contains(spec, `"x-z0-high-impact":false`) || strings.Contains(spec, `"high_impact":false`) {
			t.Errorf("a false member is written")
		}

		cs := mcpSession(t, ts.URL+"/mcp")
		text, isErr := tool(t, cs, "open", map[string]any{"href": "/purchases/" + pid})
		if isErr || strings.Count(text, `"high_impact":true`) != 1 {
			t.Errorf("MCP open of the purchase: %v %s", isErr, text)
		}
	})
}

// TestAnAppWithNoHighImpactRowWritesNoMember: no control member, and no OpenAPI extension but those of core's own two, the compensate and the
// terminate of a run, each at its path and in the batch.
func TestAnAppWithNoHighImpactRowWritesNoMember(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		_, ts := mk(t, []Interface{Jotting{}})
		id := highID(t, func() string { _, _, b := hdo(t, "POST", ts.URL+"/jottings", `{}`); return b }())
		for _, url := range []string{"/jottings/" + id, "/jottings", "/", "/openapi.json"} {
			_, _, doc := hdo(t, "GET", ts.URL+url, "", "Accept", "application/vnd.z0+json")
			want := 0
			if url == "/openapi.json" {
				want = 4
			}
			if n := strings.Count(doc, "high-impact"); strings.Contains(doc, "high_impact") || n != want {
				t.Errorf("GET %s has %d marks, want %d: %s", url, n, want, doc)
			}
		}
	})
}

// TestHighImpactNamesOnlyTheDelete: any other operation, an empty list and a method of another signature refuse the start with a
// line that says what to name.
func TestHighImpactNamesOnlyTheDelete(t *testing.T) {
	t.Parallel()
	_, err := Operations([]Interface{patchHigh{}})
	if err == nil || !strings.Contains(err.Error(), `HighImpact() names patch: only OpDelete may be declared high impact`) {
		t.Errorf("OpPatch: %v", err)
	}
	if _, err = Operations([]Interface{noneHigh{}}); err == nil || !strings.Contains(err.Error(), "HighImpact() names no operation") {
		t.Errorf("no operation: %v", err)
	}
	for _, c := range []struct {
		schema Interface
		want   string
	}{
		{payHigh{}, "HighImpact() names pay: only OpDelete may be declared high impact"},
		{restoreHigh{}, "HighImpact() names restore: only OpDelete may be declared high impact"},
		{boolHigh{}, "HighImpact() []z0.Op"},
	} {
		if _, err = Operations([]Interface{c.schema}); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%T: %v, want %q", c.schema, err, c.want)
		}
	}
}

// TestAControlIsMarkedExactlyWhenItsCatalogueRowIsHighImpact: the one source. Over every record and collection of the schemas below,
// a control carries high_impact if and only if the catalogue row of the same resource and name has the effect high_impact.
func TestAControlIsMarkedExactlyWhenItsCatalogueRowIsHighImpact(t *testing.T) {
	t.Parallel()
	schemas := []Interface{Purchase{}, Deed{}, Jotting{}}
	ops, err := Operations(schemas)
	if err != nil {
		t.Fatal(err)
	}
	effects := map[string]Effect{}
	for _, o := range ops {
		effects[o.Resource+"."+o.Name] = o.Effect
	}
	onPostgres(t, func(t *testing.T, mk appMaker) {
		_, ts := mk(t, schemas)
		hyper := []string{"Accept", "application/vnd.z0+json"}
		seen := 0
		for _, res := range []string{"purchases", "deeds", "jottings"} {
			_, _, made := hdo(t, "POST", ts.URL+"/"+res, `{}`)
			id := highID(t, made)
			for _, url := range []string{"/" + res + "/" + id, "/" + res} {
				_, _, doc := hdo(t, "GET", ts.URL+url, "", hyper...)
				for name, c := range highControls(t, doc) {
					row := effects[strings.TrimSuffix(res, "s")+"."+name]
					if marked := c["high_impact"] == true; marked != (row == EffectHighImpact) {
						t.Errorf("GET %s, control %s: marked %v, the catalogue effect is %q", url, name, marked, row)
					}
					if row == EffectHighImpact {
						seen++
					}
				}
			}
		}
		if seen < 2 { // the guard of the test itself: cancel and the deed's delete were compared
			t.Errorf("%d high-impact controls compared, want at least 2", seen)
		}
	})
}

// ---- high_impact_golden ----

// Plain has moves, a delete and a policy, and nothing high impact.
type Plain struct{ Schema }

func (Plain) Fields() []Field {
	return []Field{Enum("status").Values("new", "paid", "shipped").Default("new"), String("note").MaxLen(50).Optional()}
}

func (Plain) Actions() []Action {
	return []Action{Act("pay").Sets("status", "paid").From("new"), Act("ship").Sets("status", "shipped").From("paid")}
}

var goldenTime = regexp.MustCompile(`\d{4}-\d\d-\d\dT[0-9:.]+Z`)

// TestTheDocumentsOfAnAppWithNoHighImpactRowAreTheBytesOfBefore compares the record, the collection, the entry and the OpenAPI
// paths and schemas of an app with no high-impact operation of its own, byte for byte, with files (times replaced; -update rewrites them: do it only to review
// a change of the document grammar).
func TestTheDocumentsOfAnAppWithNoHighImpactRowAreTheBytesOfBefore(t *testing.T) {
	t.Parallel()
	const id = "7c9e6679-7425-40de-944b-e07fc1f90ae7"
	onPostgres(t, func(t *testing.T, mk appMaker) {
		_, ts := mk(t, []Interface{Plain{}})
		if code, _, b := hdo(t, "POST", ts.URL+"/plains", `{"id":"`+id+`","note":"a"}`); code != 201 {
			t.Fatalf("create: %d %s", code, b)
		}
		for name, url := range map[string]string{"record": "/plains/" + id, "collection": "/plains", "entry": "/", "openapi": "/openapi.json"} {
			_, _, got := hdo(t, "GET", ts.URL+url, "", "Accept", "application/vnd.z0+json")
			got = goldenTime.ReplaceAllString(got, "TIME")
			if name == "openapi" {
				var doc struct {
					Paths      map[string]json.RawMessage
					Components struct{ Schemas map[string]json.RawMessage }
				}
				if err := json.Unmarshal([]byte(got), &doc); err != nil {
					t.Fatal(err)
				}
				for path := range doc.Paths {
					if path != "/plains" && !strings.HasPrefix(path, "/plains/") {
						delete(doc.Paths, path)
					}
				}
				for schema := range doc.Components.Schemas {
					if schema != "plain" && !strings.HasPrefix(schema, "plain_") {
						delete(doc.Components.Schemas, schema)
					}
				}
				part, err := json.Marshal(doc)
				if err != nil {
					t.Fatal(err)
				}
				got = string(part) + "\n"
			}
			file := filepath.Join("testdata", "no_high_impact_"+name+".json")
			if *update {
				if err := os.WriteFile(file, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if string(want) != got {
				t.Errorf("GET %s differs from %s:\n%s", url, file, got)
			}
		}
	})
}

// ---- moves ----

// Purchase is the schema of the lifecycle: new, paid, shipped, cancelled, and a reopen from anywhere.
type Purchase struct{ Schema }

func (Purchase) Fields() []Field {
	return []Field{
		Enum("status").Values("new", "paid", "shipped", "cancelled").Default("new"),
		String("cancel_reason").MaxLen(50).Optional(),
		String("note").MaxLen(50).Optional(),
	}
}

// Scopes declares billing:audit, a name no operation of the purchase names (scopes_auto_test).
func (Purchase) Scopes() []string { return []string{"billing:audit"} }

func (Purchase) Actions() []Action {
	return []Action{
		Act("pay").Sets("status", "paid").From("new"),
		Act("ship").Sets("status", "shipped").From("paid"),
		Act("cancel").Sets("status", "cancelled").From("new", "paid").Input("cancel_reason").HighImpact(),
		Act("reopen").Sets("status"),
	}
}

var orderSeen struct {
	sync.Mutex
	asked []string // "op/move" of every write the rule was asked about
}

// purchaseSpy records what Purchase's table is asked; its rows, allow-all unless a test activates others, answer.
func purchaseSpy(_ context.Context, req Request) {
	orderSeen.Lock()
	defer orderSeen.Unlock()
	if req.Op != OpGet && req.Op != OpList {
		orderSeen.asked = append(orderSeen.asked, string(req.Op)+"/"+req.Action)
	}
}

func askedSince() []string {
	orderSeen.Lock()
	defer orderSeen.Unlock()
	defer func() { orderSeen.asked = nil }()
	return append([]string(nil), orderSeen.asked...)
}

// do is one request; it returns the status, the answer headers and the body.
func hdo(t *testing.T, method, url, body string, h ...string) (int, http.Header, string) {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i < len(h); i += 2 {
		req.Header.Set(h[i], h[i+1])
	}
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Body.Close() }()
	b, _ := io.ReadAll(r.Body)
	return r.StatusCode, r.Header, string(b)
}

func orderStatus(t *testing.T, body string) (status string, version string) {
	t.Helper()
	var o struct {
		Status  string `json:"status"`
		Version json.Number
	}
	if err := json.Unmarshal([]byte(body), &o); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	return o.Status, o.Version.String()
}

// TestTheOrderLifecycleIsMoves: the moves over REST, a raw PATCH on an edge as the move for the rule and the outbox, the batch, the
// controls, the request id, and the refusals of a move from the wrong state.
//
//testhygiene:serial writes orderSeen, package state other tests share
func TestTheOrderLifecycleIsMoves(t *testing.T) {
	onPostgres(t, func(t *testing.T, mk appMaker) {
		s := &sink{}
		_, ts := mk(t, []Interface{Purchase{}}, withHandler(th("h1", s.handle)), quick)
		url := ts.URL + "/purchases"
		c, _, b := hdo(t, "POST", url, `{}`)
		var o struct{ ID string }
		_ = json.Unmarshal([]byte(b), &o)
		one := url + "/" + o.ID
		if c != 201 {
			t.Fatalf("create: %d %s", c, b)
		}
		askedSince()

		// a new order offers pay, cancel and reopen, not ship
		if got := controlNamesOf(t, one); strings.Join(got, " ") != "cancel delete patch pay reopen update" {
			t.Errorf("the controls of a new order: %v", got)
		}
		askedSince()
		// If-Match is required
		if c, _, b := hdo(t, "POST", one+"/pay", ""); c != 428 {
			t.Errorf("pay without If-Match: %d %s", c, b)
		}
		c, h, b := hdo(t, "POST", one+"/pay", "", "If-Match", `"1"`)
		if st, v := orderStatus(t, b); c != 200 || st != "paid" || v != "2" || h.Get("X-Request-Id") == "" {
			t.Fatalf("pay: %d %v %s", c, h, b)
		}
		if got := askedSince(); got[len(got)-1] != "patch/pay" {
			t.Errorf("the rule was asked %v for POST pay", got)
		}
		// a stale version is 412; the wrong state is a 400 action_refused, not offered either
		if c, _, b := hdo(t, "POST", one+"/pay", "", "If-Match", `"1"`); c != 412 {
			t.Errorf("a stale pay: %d %s", c, b)
		}
		c, _, b = hdo(t, "POST", one+"/pay", "", "If-Match", `"2"`)
		if c != 400 || !strings.Contains(b, "action_refused") {
			t.Errorf("pay from paid: %d %s", c, b)
		}
		if got := controlNamesOf(t, one); strings.Contains(strings.Join(got, " "), "pay") && !strings.Contains(strings.Join(got, " "), "ship") {
			t.Errorf("the controls of a paid order: %v", got)
		}
		// a body member that is no input is refused
		if c, _, b := hdo(t, "POST", one+"/cancel", `{"note":"x"}`, "If-Match", `"2"`); c != 400 || !strings.Contains(b, "unknown_field") {
			t.Errorf("cancel with a field that is no input: %d %s", c, b)
		}
		// a raw PATCH that makes the edge is the move: for the rule, and for the outbox
		askedSince()
		if c, _, b := hdo(t, "PATCH", one, `{"status":"shipped"}`, "If-Match", `"2"`, "Content-Type", "application/merge-patch+json"); c != 200 {
			t.Fatalf("patch: %d %s", c, b)
		}
		if got := askedSince(); strings.Join(got, " ") != "patch/ship" {
			t.Errorf("the rule was asked %v for a PATCH that ships", got)
		}
		// a PATCH that is no declared edge is no move, and a field that is a field stays one
		if c, _, b := hdo(t, "PATCH", one, `{"note":"x"}`, "If-Match", `"3"`, "Content-Type", "application/merge-patch+json"); c != 200 {
			t.Errorf("a patch of a plain field: %d %s", c, b)
		}
		if got := askedSince(); strings.Join(got, " ") != "patch/" {
			t.Errorf("the rule was asked %v for a plain patch", got)
		}
		// cancel from shipped is refused with its input named; reopen takes any state
		if c, _, b := hdo(t, "POST", one+"/cancel", `{"cancel_reason":"late"}`, "If-Match", `"4"`); c != 400 || !strings.Contains(b, "action_refused") {
			t.Errorf("cancel from shipped: %d %s", c, b)
		}
		if c, _, b := hdo(t, "POST", one+"/reopen", `{"status":"shipped"}`, "If-Match", `"4"`); c != 400 || !strings.Contains(b, "action_refused") {
			t.Errorf("reopen to the same value: %d %s", c, b)
		}
		if c, _, b := hdo(t, "POST", one+"/reopen", `{"status":"new"}`, "If-Match", `"4"`); c != 200 {
			t.Errorf("reopen: %d %s", c, b)
		}
		// the batch takes a move by name
		if c, _, b := send2(t, ts.URL+"/batch", `{"operations":[{"resource":"purchases","op":"cancel","id":"`+o.ID+`","if_match":5,"body":{"cancel_reason":"changed my mind"}}]}`); c != 200 || !strings.Contains(b, `"cancelled"`) {
			t.Errorf("batch cancel: %d %s", c, b)
		}
		// the outbox says the move and the request id
		ev := waitEvents(t, s, 6)
		var actions []string
		for _, e := range ev {
			actions = append(actions, e.Action)
			if e.RequestID == "" && e.Op != OpCreate {
				t.Errorf("an event with no request id: %+v", e)
			}
		}
		if got := strings.Join(actions, ","); got != ",pay,ship,,reopen,cancel" {
			t.Errorf("the actions of the events: %q", got)
		}
	})
}

func send2(t *testing.T, url, body string) (int, http.Header, string) {
	return hdo(t, "POST", url, body)
}

// TestARuleThatDeniesAMoveRefusesItAndHidesItsControl: the control and the write ask the rule the same Move.
func TestARuleThatDeniesAMoveRefusesItAndHidesItsControl(t *testing.T) {
	t.Parallel()
	a, ts := postgresApp(t, []Interface{Purchase{}}, owned)
	_, _, b := hdo(t, "POST", ts.URL+"/purchases", `{}`)
	var o struct{ ID string }
	_ = json.Unmarshal([]byte(b), &o)
	one := ts.URL + "/purchases/" + o.ID
	activate(t, a, "", Purchase{}, denyAction("cancel"))
	if got := strings.Join(controlNamesOf(t, one), " "); strings.Contains(got, "cancel") || !strings.Contains(got, "pay") {
		t.Errorf("the controls with cancel denied: %s", got)
	}
	if c, _, b := hdo(t, "POST", one+"/cancel", `{}`, "If-Match", `"1"`); c != 403 {
		t.Errorf("a denied cancel: %d %s", c, b)
	}
	// a PATCH that makes the denied edge is denied too
	if c, _, b := hdo(t, "PATCH", one, `{"status":"cancelled"}`, "If-Match", `"1"`, "Content-Type", "application/merge-patch+json"); c != 403 {
		t.Errorf("a raw patch of the denied edge: %d %s", c, b)
	}
}

// TestTheRequestIDIsOneForTheRequest: the header of the answer, an id taken from a proxy only when the option is on and it is a UUID
// v4, a replay that answers with the id of the first request, and a batch whose events all have the id of its answer.
func TestTheRequestIDIsOneForTheRequest(t *testing.T) {
	t.Parallel()
	good := "0b9c8f6e-1d2a-4c3b-8a4d-5e6f70819a2b"
	for _, on := range []bool{false, true} {
		opts := []Option{}
		if on {
			opts = append(opts, WithRequestIDHeader())
		}
		_, ts := postgresApp(t, []Interface{Purchase{}}, opts...)
		_, h, _ := hdo(t, "GET", ts.URL+"/purchases", "", "X-Request-Id", good)
		if got := h.Get("X-Request-Id"); (got == good) != on || got == "" {
			t.Errorf("option %v: the id of a request that sent %s is %q", on, good, got)
		}
		_, h, _ = hdo(t, "GET", ts.URL+"/purchases", "", "X-Request-Id", "not-a-uuid")
		if got := h.Get("X-Request-Id"); got == "" || got == "not-a-uuid" {
			t.Errorf("option %v: a bad id was kept: %q", on, got)
		}
	}
	_, ts := postgresApp(t, []Interface{Purchase{}})
	_, h1, b := hdo(t, "POST", ts.URL+"/purchases", `{}`, "Idempotency-Key", "k1")
	_, h2, b2 := hdo(t, "POST", ts.URL+"/purchases", `{}`, "Idempotency-Key", "k1")
	if h2.Get("Idempotent-Replayed") != "true" || b != b2 || h1.Get("X-Request-Id") == "" || h1.Get("X-Request-Id") != h2.Get("X-Request-Id") {
		t.Errorf("a replay: %q then %q, replayed %q", h1.Get("X-Request-Id"), h2.Get("X-Request-Id"), h2.Get("Idempotent-Replayed"))
	}
	// a batch is one request: the Request of each of its writes and every event has the id of its answer
	s := &sink{}
	tagged := th("h1", s.handle)
	tagged.Match = func(_ context.Context, r Request) []string { return []string{r.ID} }
	_, ts = postgresApp(t, []Interface{Purchase{}}, withHandler(tagged), quick)
	c, h, b := hdo(t, "POST", ts.URL+"/batch", `{"operations":[{"resource":"purchases","op":"create","body":{}},{"resource":"purchases","op":"create","body":{}}]}`)
	id := h.Get("X-Request-Id")
	if c != 200 || id == "" {
		t.Fatalf("a batch: %d %q %s", c, id, b)
	}
	for _, e := range waitEvents(t, s, 2) {
		if e.RequestID != id || !slices.Equal(e.Tags, []string{id}) {
			t.Errorf("an event of the batch %s has the request id %q, its Request had %q", id, e.RequestID, e.Tags)
		}
	}
}

// TestTwoRacingMovesHaveOneWinner: two pays with one version: one 200 and one 412.
func TestTwoRacingMovesHaveOneWinner(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		_, ts := mk(t, []Interface{Purchase{}})
		_, _, b := hdo(t, "POST", ts.URL+"/purchases", `{}`)
		var o struct{ ID string }
		_ = json.Unmarshal([]byte(b), &o)
		codes := make(chan int, 2)
		for range 2 {
			go func() { c, _, _ := hdo(t, "POST", ts.URL+"/purchases/"+o.ID+"/pay", "", "If-Match", `"1"`); codes <- c }()
		}
		a, b2 := <-codes, <-codes
		if (a != 200 || b2 != 412) && (a != 412 || b2 != 200) {
			t.Errorf("two racing pays answered %d and %d", a, b2)
		}
	})
}

// Wrong declares moves that must be refused at start.
type Wrong struct{ Schema }

func (Wrong) Fields() []Field {
	return []Field{Enum("s").Values("a", "b").Default("a"), String("n").MaxLen(5).Optional(), String("free").MaxLen(5).Optional().Immutable(), String("gen").MaxLen(5).Generated(), Enum("fixed").Values("a", "b").Default("a").Immutable(), Enum("t").Values("a", "b").Default("a")}
}

var wrongMoves []Action

func (Wrong) Actions() []Action { return wrongMoves }

//testhygiene:serial writes wrongMoves, package state other tests share
func TestBadMovesAreRefusedAtStart(t *testing.T) {
	t.Cleanup(func() { wrongMoves = nil })
	for want, ms := range map[string][]Action{
		"the name is one of the operations":                    {Act("patch").Sets("s", "b").From("a")},
		"the name is used by another action":                   {Act("proceed").Sets("s", "b").From("a"), Act("proceed").Sets("s", "a").From("b")},
		"is also the edge of another action":                   {Act("x").Sets("s", "b").From("a"), Act("y").Sets("s", "b").From("a")},
		"an action that goes nowhere":                          {Act("x").Sets("s", "a").From("a")},
		"is not a value of the Enum":                           {Act("x").Sets("s", "zzz").From("a")},
		"is no Enum field":                                     {Act("x").Sets("n", "b").From("a")},
		"needs From":                                           {Act("x").Sets("s", "b")},
		"is the field the action changes":                      {Act("x").Sets("s", "b").From("a").Input("s")},
		"Sets takes at most one value":                         {Act("x").Sets("s", "a", "b").From("a")},
		"is Immutable, Generated, HookSet, a Digest or a hint": {Act("x").Sets("fixed", "b").From("a")},
		"Input \"gen\" cannot be written":                      {Act("x").Sets("s", "b").From("a").Input("gen")},
		"is no field of the resource":                          {Act("x").Sets("s", "b").From("a").Input("nope")},
		"From \"zzz\" is not a value":                          {Act("x").Sets("s", "b").From("zzz")},
		"is the field of another action":                       {Act("x").Sets("s", "b").From("a").Input("t"), Act("y").Sets("t", "b").From("a")},
		"the name must match":                                  {Act("Bad Name").Sets("s", "b").From("a")},
		"has another action with no To":                        {Act("x").Sets("s"), Act("y").Sets("s")},
	} {
		wrongMoves = ms
		_, err := pgNew(t, []Interface{Wrong{}}, allowAllSeed([]Interface{Wrong{}})...)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("moves %v: want an error with %q, got %v", ms, want, err)
		}
	}
	// every action string and every route word is refused as a move's name
	for _, name := range []string{"get", "list", "create", "update", "patch", "delete", "restore", "erase", "read", "search", "batch", "mcp", "healthz"} {
		wrongMoves = []Action{Act(name).Sets("s", "b").From("a")}
		if _, err := pgNew(t, []Interface{Wrong{}}, allowAllSeed([]Interface{Wrong{}})...); err == nil || !strings.Contains(err.Error(), "the name is one of the operations") {
			t.Errorf("a move named %q: %v", name, err)
		}
	}
	// an Immutable Input (its route alone changes it) and an action with no Sets are good
	wrongMoves = []Action{Act("x").Sets("s", "b").From("a").Input("free"), Act("y").Sets("s").Input("n"), Act("z")}
	if a, err := pgNew(t, []Interface{Wrong{}}, allowAllSeed([]Interface{Wrong{}})...); err != nil {
		t.Errorf("good moves: %v", err)
	} else {
		a.Close()
	}
}

// WrongHookSet has HookSet fields, for the actions that name them.
type WrongHookSet struct{ Schema }

func (WrongHookSet) Fields() []Field {
	return []Field{Enum("s").Values("a", "b").Default("a"), Enum("hs").Values("a", "b").HookSet().Optional(), String("hx").MaxLen(5).HookSet().Optional()}
}
func (WrongHookSet) Hook() Hook {
	return func(context.Context, Request, map[string]any) error { return nil }
}
func (WrongHookSet) Actions() []Action { return hookSetMoves }

var hookSetMoves []Action // not wrongMoves: that one is read by the tests that list every schema

// An action whose Input or whose field is a HookSet field can never run (every route answers 400 generated): New refuses it.
//
//testhygiene:serial writes hookSetMoves, package state other tests share
func TestAnActionOfAHookSetFieldIsRefusedAtStart(t *testing.T) {
	for want, ms := range map[string][]Action{
		"Input \"hx\" cannot be written":                       {Act("x").Sets("s", "b").From("a").Input("hx")},
		"is Immutable, Generated, HookSet, a Digest or a hint": {Act("x").Sets("hs", "b").From("a")},
	} {
		hookSetMoves = ms
		_, err := pgNew(t, []Interface{WrongHookSet{}}, allowAllSeed([]Interface{WrongHookSet{}})...)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("moves %v: want an error with %q, got %v", ms, want, err)
		}
	}
}

// waitEvents waits for n events of a handler.
func waitEvents(t *testing.T, s *sink, n int) []Event {
	t.Helper()
	for deadline := time.Now().Add(pgtest.Patience); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		s.mu.Lock()
		got := append([]Event(nil), s.events...)
		s.mu.Unlock()
		if len(got) >= n {
			return got
		}
	}
	t.Fatalf("fewer than %d events", n)
	return nil
}

// TestAMovePlusAnEditAsksTheRuleTwice: a PATCH that makes an edge and edits another field is the move and the plain patch to the
// rule; a move with only its own input asks once.
//
//testhygiene:serial writes orderSeen, package state other tests share
func TestAMovePlusAnEditAsksTheRuleTwice(t *testing.T) {
	_, ts := postgresApp(t, []Interface{Purchase{}})
	_, _, b := hdo(t, "POST", ts.URL+"/purchases", `{}`)
	var o struct{ ID string }
	_ = json.Unmarshal([]byte(b), &o)
	one := ts.URL + "/purchases/" + o.ID
	askedSince()
	if c, _, b := hdo(t, "PATCH", one, `{"status":"cancelled","cancel_reason":"x"}`, "If-Match", `"1"`, "Content-Type", "application/merge-patch+json"); c != 200 {
		t.Fatalf("patch: %d %s", c, b)
	}
	if got := askedSince(); strings.Join(got, " ") != "patch/cancel" {
		t.Errorf("a move and its own input asked the rule %v", got)
	}
	if c, _, b := hdo(t, "POST", one+"/reopen", `{"status":"new"}`, "If-Match", `"2"`); c != 200 {
		t.Fatalf("reopen: %d %s", c, b)
	}
	askedSince()
	if c, _, b := hdo(t, "PATCH", one, `{"status":"paid","note":"n"}`, "If-Match", `"3"`, "Content-Type", "application/merge-patch+json"); c != 200 {
		t.Fatalf("patch: %d %s", c, b)
	}
	if got := askedSince(); strings.Join(got, " ") != "patch/pay patch/" {
		t.Errorf("a move and another edit asked the rule %v", got)
	}
}

// Pairing has two Enum fields with a move each.
type Pairing struct{ Schema }

func (Pairing) Fields() []Field {
	return []Field{Enum("a").Values("x", "y").Default("x"), Enum("b").Values("p", "q").Default("p")}
}

func (Pairing) Actions() []Action {
	return []Action{Act("flip_a").Sets("a", "y").From("x"), Act("flip_b").Sets("b", "q").From("p")}
}

// TestAWriteThatMakesTwoMovesIsRefused: the moves of two fields in one write are one too many; each alone is fine.
func TestAWriteThatMakesTwoMovesIsRefused(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Pairing{}})
	_, _, b := hdo(t, "POST", ts.URL+"/pairings", `{}`)
	var o struct{ ID string }
	_ = json.Unmarshal([]byte(b), &o)
	one := ts.URL + "/pairings/" + o.ID
	merge := []string{"If-Match", `"1"`, "Content-Type", "application/merge-patch+json"}
	if c, _, b := hdo(t, "PATCH", one, `{"a":"y","b":"q"}`, merge...); c != 400 || !strings.Contains(b, "action_refused") {
		t.Errorf("two moves in one patch: %d %s", c, b)
	}
	if c, _, b := hdo(t, "PATCH", one, `{"a":"y"}`, merge...); c != 200 {
		t.Errorf("one move: %d %s", c, b)
	}
}

// TestAMoveAnyRouteIsTheMoveItMakes: POST /purchases/{id}/reopen {"status":"paid"} makes the edge pay, so the rule, the scope check
// and the outbox see pay (what a PATCH of the same body is), never the route's own name.
//
//testhygiene:serial writes orderSeen, package state other tests share
func TestAMoveAnyRouteIsTheMoveItMakes(t *testing.T) {
	onPostgres(t, func(t *testing.T, mk appMaker) {
		s := &sink{}
		f := newScoped(t, mk, []Interface{Purchase{}}, withHandler(th("h1", s.handle, "purchase")), quick, owned) // not the tables' events
		fresh := func() string {
			_, _, b := f.call("admin|purchases:create", "POST", "/purchases", `{}`)
			return "/purchases/" + idOf(t, b)
		}
		one := fresh()
		activate(t, f.app, ownerBearer, Purchase{}, denyAction("pay"))
		if c, _, b := f.call("admin|purchases:read purchases:pay", "POST", one+"/reopen", `{"status":"paid"}`, "If-Match", `"1"`); c != 403 {
			t.Errorf("a reopen to paid past a rule that denies pay: %d %s", c, b)
		}
		activate(t, f.app, ownerBearer, Purchase{}, "["+allowRow+"]")
		c, h, b := f.call("u|purchases:read purchases:reopen", "POST", one+"/reopen", `{"status":"paid"}`, "If-Match", `"1"`)
		wantScope(t, "a reopen to paid with only reopen", c, h, b, "purchases:pay")
		askedSince()
		if c, _, b := f.call("u|purchases:pay", "POST", one+"/reopen", `{"status":"paid"}`, "If-Match", `"1"`); c != 200 {
			t.Fatalf("a reopen to paid with pay: %d %s", c, b)
		}
		if got := askedSince(); strings.Join(got, " ") != "patch/pay" {
			t.Errorf("the rule was asked %v for a reopen that pays", got)
		}
		// a reopen that makes no declared edge stays the reopen
		two := fresh()
		if c, _, b := f.call("u|purchases:pay", "POST", two+"/pay", "", "If-Match", `"1"`); c != 200 {
			t.Fatalf("pay: %d %s", c, b)
		}
		askedSince()
		if c, _, b := f.call("u|purchases:reopen", "POST", two+"/reopen", `{"status":"new"}`, "If-Match", `"2"`); c != 200 {
			t.Errorf("a reopen to new with reopen: %d %s", c, b)
		}
		if got := askedSince(); strings.Join(got, " ") != "patch/reopen" {
			t.Errorf("the rule was asked %v for a reopen to new", got)
		}
		var actions []string
		for _, e := range waitEvents(t, s, 5) {
			actions = append(actions, e.Action)
		}
		if got := strings.Join(actions, ","); got != ",pay,,pay,reopen" {
			t.Errorf("the actions of the events: %q", got)
		}
	})
}

// Steered has a hook that turns paid into shipped: the route pay is then the write of the edge ship, which the route refuses.
type Steered struct{ Schema }

func (Steered) Fields() []Field {
	return []Field{Enum("status").Values("new", "paid", "shipped").Default("new")}
}

func (Steered) Actions() []Action {
	return []Action{Act("pay").Sets("status", "paid").From("new"), Act("ship").Sets("status", "shipped").From("paid", "new")}
}

func (Steered) Hook() Hook {
	return func(_ context.Context, _ Request, rec map[string]any) error {
		if rec["status"] == "paid" {
			rec["status"] = "shipped"
		}
		return nil
	}
}

var steeredSeen struct {
	sync.Mutex
	asked []string
}

// steeredSpy records what Steered's allow-all table is asked.
func steeredSpy(_ context.Context, req Request) {
	if req.Op != OpGet && req.Op != OpList {
		steeredSeen.Lock()
		steeredSeen.asked = append(steeredSeen.asked, string(req.Op)+"/"+req.Action)
		steeredSeen.Unlock()
	}
}

// TestAHookThatSteersTheRouteIsRefused: a route is the write of its own move: a Hook that
// turns pay into ship is a 400 action_refused and writes nothing; a PATCH of the same body is the move the final record makes, for the
// rule and the outbox.
//
//testhygiene:serial writes steeredSeen, package state other tests share
func TestAHookThatSteersTheRouteIsRefused(t *testing.T) {
	onPostgres(t, func(t *testing.T, mk appMaker) {
		s := &sink{}
		_, ts := mk(t, []Interface{Steered{}}, withHandler(th("h2", s.handle)), quick)
		fresh := func() string {
			_, _, b := hdo(t, "POST", ts.URL+"/steereds", `{}`)
			return ts.URL + "/steereds/" + idOf(t, b)
		}
		one, two := fresh(), fresh()
		steeredSeen.Lock()
		steeredSeen.asked = nil
		steeredSeen.Unlock()
		if c, _, b := hdo(t, "POST", one+"/pay", "", "If-Match", `"1"`); c != 400 || !strings.Contains(b, "action_refused") {
			t.Fatalf("pay with a hook that ships: %d %s", c, b)
		}
		c, _, b := hdo(t, "PATCH", two, `{"status":"paid"}`, "If-Match", `"1"`, "Content-Type", "application/merge-patch+json")
		if st, _ := orderStatus(t, b); c != 200 || st != "shipped" {
			t.Fatalf("the PATCH of the same body: %d %s", c, b)
		}
		steeredSeen.Lock()
		got := strings.Join(steeredSeen.asked, " ")
		steeredSeen.Unlock()
		if got != "patch/ship patch/ship" {
			t.Errorf("the rule was asked %q: the refused route and the PATCH ask the move the final record makes", got)
		}
		var actions []string
		for _, e := range waitEvents(t, s, 3) {
			actions = append(actions, e.Action)
		}
		if got := strings.Join(actions, ","); got != ",,ship" {
			t.Errorf("the actions of the events: %q", got)
		}
		// the From of the route is still its check: pay from shipped is refused
		if c, _, b := hdo(t, "POST", two+"/pay", "", "If-Match", `"2"`); c != 400 || !strings.Contains(b, "action_refused") {
			t.Errorf("pay from shipped: %d %s", c, b)
		}
	})
}

// Owned lets anyone pay and limits a plain patch to the creator's records.
type Owned struct{ Schema }

func (Owned) Fields() []Field {
	return []Field{Enum("status").Values("new", "paid").Default("new"), String("note").MaxLen(50).Optional()}
}
func (Owned) Actions() []Action { return []Action{Act("pay").Sets("status", "paid").From("new")} }

// TestAMovePlusAnEditIsHeldToThePatchScope: eve may pay bob's record, not patch it, so her pay with an edit is refused.
func TestAMovePlusAnEditIsHeldToThePatchScope(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{Owned{}})
		_, _, b := f.call("n-bob|", "POST", "/owneds", `{}`)
		one := "/owneds/" + idOf(t, b)
		if c, _, b := f.call("n-eve|", "PATCH", one, `{"status":"paid","note":"eve"}`, "If-Match", `"1"`, "Content-Type", "application/merge-patch+json"); c != 403 {
			t.Errorf("eve's pay plus an edit passed the creator-only patch scope: %d %s", c, b)
		}
		if c, _, b := f.call("n-eve|", "POST", one+"/pay", "", "If-Match", `"1"`); c != 200 {
			t.Errorf("eve's pay alone: %d %s", c, b)
		}
	})
}

// Two resources whose moves make one operationId, and a move whose id is the list operation of a resource.
type (
	FooBarBaz struct{ Schema }
	BarBaz    struct{ Schema }
	Listed    struct{ Schema }
)

func (FooBarBaz) Fields() []Field   { return []Field{Enum("s").Values("a", "b").Default("a")} }
func (BarBaz) Fields() []Field      { return []Field{Enum("s").Values("a", "b").Default("a")} }
func (Listed) Fields() []Field      { return []Field{Enum("s").Values("a", "b").Default("a")} }
func (FooBarBaz) Actions() []Action { return []Action{Act("run").Sets("s", "b").From("a")} }
func (BarBaz) Actions() []Action    { return []Action{Act("run_foo").Sets("s", "b").From("a")} }
func (Listed) Actions() []Action    { return []Action{Act("list_x").Sets("s", "b").From("a")} }
func (Listed) Plural() string       { return "x_listed" }

func TestTwoMovesMayNotShareAnOperationID(t *testing.T) {
	t.Parallel()
	for name, schemas := range map[string][]Interface{
		"two resources":          {FooBarBaz{}, BarBaz{}}, // run_foo_bar_baz twice
		"the list of a resource": {Listed{}},              // list_x_listed
	} {
		if _, err := pgNew(t, schemas, allowAllSeed(schemas)...); err == nil || !strings.Contains(err.Error(), "is another operation's") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// TestTheAnswerOfTheAuthLayerHasTheRequestID: a 401 has the X-Request-Id too, the request's own when the option trusts it.
func TestTheAnswerOfTheAuthLayerHasTheRequestID(t *testing.T) {
	t.Parallel()
	good := "0b9c8f6e-1d2a-4c3b-8a4d-5e6f70819a2b"
	f := newScoped(t, postgresApp, []Interface{Purchase{}}, WithRequestIDHeader())
	for _, path := range []string{"/purchases", "/openapi.json", "/mcp"} {
		c, h, _ := hdo(t, "GET", f.url+path, "")
		if c != http.StatusUnauthorized || h.Get("X-Request-Id") == "" {
			t.Errorf("%s with no token: %d, X-Request-Id %q", path, c, h.Get("X-Request-Id"))
		}
		if _, h, _ := hdo(t, "GET", f.url+path, "", "X-Request-Id", good); h.Get("X-Request-Id") != good {
			t.Errorf("%s with no token and an id: %q", path, h.Get("X-Request-Id"))
		}
	}
	// the id of a request that passes the auth layer is the same one the handler uses
	_, h, _ := f.call("u|purchases:create", "POST", "/purchases", `{}`, "X-Request-Id", good)
	if h.Get("X-Request-Id") != good {
		t.Errorf("an authenticated request: %q", h.Get("X-Request-Id"))
	}
}

// TestAMoveWithNothingToInputIsPostedWithNoBody: no body and no Content-Type is the empty object, for a move whose Input is all
// optional too.
func TestAMoveWithNothingToInputIsPostedWithNoBody(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Purchase{}})
	_, _, b := hdo(t, "POST", ts.URL+"/purchases", `{}`)
	one := ts.URL + "/purchases/" + idOf(t, b)
	if c, _, b := hdo(t, "POST", one+"/cancel", "", "If-Match", `"1"`); c != 200 {
		t.Errorf("cancel (an optional input) with no body: %d %s", c, b)
	}
	if c, _, b := hdo(t, "POST", one+"/reopen", "", "If-Match", `"2"`); c != 400 || !strings.Contains(b, "action_refused") {
		t.Errorf("reopen (the field it ends in is the input) with no body: %d %s", c, b)
	}
}

// TestOpenAPIAsksForTheBodyOfAMoveAnyOnly: a move that ends in the value of the body needs one; the others may be posted bare.
func TestOpenAPIAsksForTheBodyOfAMoveAnyOnly(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Purchase{}})
	_, _, b := hdo(t, "GET", ts.URL+"/openapi.json", "")
	var doc struct {
		Paths map[string]struct {
			Post struct {
				RequestBody *struct{ Required bool } `json:"requestBody"`
			}
		}
	}
	if err := json.Unmarshal([]byte(b), &doc); err != nil {
		t.Fatal(err)
	}
	for move, want := range map[string]bool{"reopen": true, "cancel": false} {
		rb := doc.Paths["/purchases/{id}/"+move].Post.RequestBody
		if rb == nil || rb.Required != want {
			t.Errorf("the body of %s: %+v, want required %v", move, rb, want)
		}
	}
}

// ---- moves_surface ----

// TestMCPRunsAMoveByItsName: an agent opens the record, sees the control `pay`, runs it with the version, and cannot run the move the
// record no longer offers.
func TestMCPRunsAMoveByItsName(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Purchase{}})
	_, _, b := hdo(t, "POST", ts.URL+"/purchases", `{}`)
	var o struct{ ID string }
	_ = json.Unmarshal([]byte(b), &o)
	href := "/purchases/" + o.ID
	cs := mcpSession(t, ts.URL+"/mcp")
	if text, isErr := tool(t, cs, "open", map[string]any{"href": href}); isErr || !strings.Contains(text, `"pay"`) || strings.Contains(text, `"ship"`) {
		t.Fatalf("open: %v %s", isErr, text)
	}
	if text, isErr := tool(t, cs, "run", map[string]any{"href": href, "control": "pay", "version": 1}); isErr || !strings.Contains(text, `"status":200`) || !strings.Contains(text, `"paid"`) {
		t.Fatalf("run pay: %v %s", isErr, text)
	}
	if text, isErr := tool(t, cs, "run", map[string]any{"href": href, "control": "pay", "version": 2}); !isErr {
		t.Errorf("pay again was offered or ran: %s", text)
	}
	if text, isErr := tool(t, cs, "run", map[string]any{"href": href, "control": "cancel", "version": 2, "input": map[string]any{"cancel_reason": "late"}}); isErr || !strings.Contains(text, `"cancelled"`) {
		t.Errorf("run cancel with its input: %v %s", isErr, text)
	}
}

// TestAMoveControlNamesItsInputFieldsOnly: the control of a move says in `fields` the inputs it takes (the explorer draws those and no
// others), a move without input has none and no body type, and a MoveAny asks for the field it ends in.
func TestAMoveControlNamesItsInputFieldsOnly(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Purchase{}})
	_, _, b := hdo(t, "POST", ts.URL+"/purchases", `{}`)
	var o struct{ ID string }
	_ = json.Unmarshal([]byte(b), &o)
	_, _, doc := hdo(t, "GET", ts.URL+"/purchases/"+o.ID, "", "Accept", "application/vnd.z0+json")
	var d struct {
		Controls map[string]struct {
			Method string
			Type   string
			Fields []struct{ Name string }
		} `json:"_controls"`
	}
	if err := json.Unmarshal([]byte(doc), &d); err != nil {
		t.Fatal(err)
	}
	names := func(name string) (out []string) {
		for _, f := range d.Controls[name].Fields {
			out = append(out, f.Name)
		}
		return out
	}
	if c := d.Controls["cancel"]; c.Method != "POST" || c.Type != "application/json" || !slices.Equal(names("cancel"), []string{"cancel_reason"}) {
		t.Errorf("the control cancel: %+v", c)
	}
	if !slices.Equal(names("reopen"), []string{"status"}) {
		t.Errorf("the control reopen asks for %v", names("reopen"))
	}
	if c := d.Controls["pay"]; c.Method != "POST" || c.Type != "" || len(c.Fields) != 0 {
		t.Errorf("the control pay: %+v", c)
	}
}

// TestTheProbeLeavesTheInputOut: the control of a move is judged on the record without the move's input (it has none yet), and only a
// Deny of that hides it; a rule that denies once the input is there refuses the write and keeps the control.
func TestTheProbeLeavesTheInputOut(t *testing.T) {
	t.Parallel()
	a, ts := postgresApp(t, []Interface{Purchase{}}, owned)
	_, _, b := hdo(t, "POST", ts.URL+"/purchases", `{"cancel_reason":"old"}`)
	var o struct{ ID string }
	_ = json.Unmarshal([]byte(b), &o)
	one := ts.URL + "/purchases/" + o.ID
	// a cancel whose new record holds a cancel_reason is refused: what the probe, which leaves the input out, cannot see
	activate(t, a, "", Purchase{}, `[{"key":"no-reason","when":{"all":[{"field":"$request.action","eq":"cancel"},{"field":"$new.cancel_reason","ne":null}]},`+
		`"then":{"effect":"deny"}},`+allowRow+`]`)
	if got := strings.Join(controlNamesOf(t, one), " "); !strings.Contains(got, "cancel") {
		t.Errorf("the controls of a record whose old reason the rule dislikes: %s", got)
	}
	if c, _, b := hdo(t, "POST", one+"/cancel", `{"cancel_reason":"x"}`, "If-Match", `"1"`); c != 403 {
		t.Errorf("a cancel with the reason the rule dislikes: %d %s", c, b)
	}
}

// Parcel belongs to its owner, who is the only one to see it, and has a move.
type Parcel struct{ Schema }

func (Parcel) Fields() []Field {
	return []Field{String("owner").MaxLen(20).Immutable(), Enum("status").Values("new", "paid").Default("new")}
}
func (Parcel) Actions() []Action { return []Action{Act("pay").Sets("status", "paid").From("new")} }

// TestAHiddenRecordNeverAnswersAboutItsState: a stranger who asks a move gets the 404 of an absent record whatever state the record
// is in (never action_refused), and the owner learns the state only after the version.
func TestAHiddenRecordNeverAnswersAboutItsState(t *testing.T) {
	t.Parallel()
	a, err := pgNew(t, []Interface{Parcel{}}, allowAllSeed([]Interface{Parcel{}})...)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	c, b := asUser(a, "alice", "POST", "/parcels", `{"owner":"alice"}`)
	var o struct{ ID string }
	_ = json.Unmarshal([]byte(b), &o)
	if c != http.StatusCreated {
		t.Fatalf("create: %d %s", c, b)
	}
	one := "/parcels/" + o.ID
	for _, state := range []string{"new", "paid"} {
		if state == "paid" {
			if c, b := asUser(a, "alice", "POST", one+"/pay", "", "If-Match", `"1"`); c != 200 {
				t.Fatalf("pay: %d %s", c, b)
			}
		}
		for _, hdr := range [][]string{{"If-Match", `"1"`}, {"If-Match", `"2"`}, nil} {
			if c, b := asUser(a, "bob", "POST", one+"/pay", "", hdr...); c != 404 && c != 428 || strings.Contains(b, "action_refused") {
				t.Errorf("bob asks pay of a %s parcel with %v: %d %s", state, hdr, c, b)
			}
		}
	}
	if c, b := asUser(a, "alice", "POST", one+"/pay", "", "If-Match", `"2"`); c != 400 || !strings.Contains(b, "action_refused") {
		t.Errorf("the owner pays again: %d %s", c, b)
	}
	if c, b := asUser(a, "alice", "POST", one+"/pay", "", "If-Match", `"1"`); c != 412 {
		t.Errorf("the owner pays with a stale version: %d %s", c, b)
	}
}

// TestOpenAPISaysTheMoves: the path and operationId of each move, the ops of the batch, and the code action_refused only when a move or
// a Strict field exists.
func TestOpenAPISaysTheMoves(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Purchase{}})
	_, _, doc := hdo(t, "GET", ts.URL+"/openapi.json", "")
	var d struct {
		Paths map[string]map[string]any
	}
	if err := json.Unmarshal([]byte(doc), &d); err != nil {
		t.Fatal(err)
	}
	for name, id := range map[string]string{"pay": "pay_purchase", "ship": "ship_purchase", "cancel": "cancel_purchase", "reopen": "reopen_purchase"} {
		op, _ := d.Paths["/purchases/{id}/"+name]["post"].(map[string]any)
		if got := op["operationId"]; got != id {
			t.Errorf("the operationId of %s: %q, want %q", name, got, id)
		}
	}
	body := func(name string) map[string]any {
		op, _ := d.Paths["/purchases/{id}/"+name]["post"].(map[string]any)
		rb, _ := op["requestBody"].(map[string]any)
		c, _ := rb["content"].(map[string]any)
		j, _ := c["application/json"].(map[string]any)
		sc, _ := j["schema"].(map[string]any)
		return sc
	}
	if sc := body("cancel"); sc == nil || sc["additionalProperties"] != false || len(sc["properties"].(map[string]any)) != 1 || sc["properties"].(map[string]any)["cancel_reason"] == nil {
		t.Errorf("the body of cancel: %v", sc)
	}
	if sc := body("reopen"); sc == nil || len(sc["properties"].(map[string]any)) != 1 || sc["properties"].(map[string]any)["status"] == nil || len(sc["required"].([]any)) != 1 {
		t.Errorf("the body of reopen: %v", sc)
	}
	if sc := body("pay"); sc != nil {
		t.Errorf("pay takes no body, the document says %v", sc)
	}
	var any_ any
	_ = json.Unmarshal([]byte(doc), &any_)
	var found bool
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			if e, ok := x["enum"].([]any); ok && slices.Contains(e, any("create")) && slices.Contains(e, any("restore")) {
				found = slices.Contains(e, any("pay")) && slices.Contains(e, any("reopen"))
			}
			for _, y := range x {
				walk(y)
			}
		case []any:
			for _, y := range x {
				walk(y)
			}
		}
	}
	walk(any_)
	if !found {
		t.Errorf("the op enum of the batch does not list the moves")
	}
	if !strings.Contains(doc, "action_refused") {
		t.Errorf("the document of an app with moves does not list action_refused")
	}
	_, ts2 := postgresApp(t, []Interface{Note{}})
	if _, _, doc2 := hdo(t, "GET", ts2.URL+"/openapi.json", ""); !strings.Contains(doc2, "action_refused") || strings.Contains(doc2, `"pay"`) {
		t.Errorf("the document of an app whose only moves are core's decision_version ones lists action_refused, and no move of its own")
	}
	_, ts3 := postgresApp(t, []Interface{Shipment{}})
	if _, _, doc3 := hdo(t, "GET", ts3.URL+"/openapi.json", ""); !strings.Contains(doc3, "action_refused") {
		t.Errorf("the document of an app with a Strict field does not list action_refused")
	}
}

// appMaker makes an App on one store and serves it.
type appMaker func(*testing.T, []Interface, ...Option) (*App, *httptest.Server)

// pgStore is WithPool over a scratch database of the PostgreSQL 18 with the tables of the DDL of schemas and opts (the options a test gives
// New, its seed too: a handler needs the outbox table). A test that fails when no PostgreSQL answers: it is never skipped.
func pgStore(t *testing.T, schemas []Interface, opts ...Option) Option {
	t.Helper()
	return pgStoreWith(t, nil, schemas, opts...)
}

// pgNew is New over pgStore of the same options. The app is closed when the test ends, before its pool: an outbox runner left
// running would log its failed steps into whatever slog default a later test has set.
func pgNew(t *testing.T, schemas []Interface, opts ...Option) (*App, error) {
	t.Helper()
	// under -race, on a machine that stops for some seconds, 5 s without a statement is no fault of the app: the idle bound grows with raceScale
	base := []Option{withTuning(tuneOf(t)), WithIdleInTransactionTimeout(raceScale * 5 * time.Second), pgStore(t, schemas, opts...)}
	a, err := newEnv(processEnv(opts), schemas, slices.Concat(base, opts)...) // the store first: a test option reads the pool after it; a fresh slice
	if err == nil {
		after(t, a.Close)
	}
	return a, err
}

// pgStoreWith is pgStore over a pool that tune (when not nil) has changed before it opens, for a tracer.
func pgStoreWith(t testing.TB, tune func(*pgxpool.Config), schemas []Interface, opts ...Option) Option {
	t.Helper()
	if testdb.Protected() {
		var platform, out, errs syncBuffer
		if code := run(context.Background(), []string{"ddl", "--platform"}, envOf(), nil, &platform, &errs, schemas, opts...); code != 0 {
			return WithPool(nil)
		}
		if code := run(context.Background(), []string{"ddl"}, envOf("Z0_PROTECTED", "1"), nil, &out, &errs, schemas, opts...); code != 0 {
			return WithPool(nil) // New diagnoses invalid declarations before opening a pool
		}
		b, c := testdb.Split(t, platform.String(), out.String(), tune)
		return WithPools(b, c)
	}
	u := pgDB(t, schemas, opts...)
	cfg, err := pgxpool.ParseConfig(u)
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = testdb.MaxConns
	if tune != nil {
		tune(cfg)
	}
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	after(t, pool.Close)
	return WithPool(pool)
}

// pgEnv is the environment of a command (run, do, start): DATABASE_URL of the pgDB of schemas and the pairs kv, key and value. A command
// that ends before it touches the store has a database it never opens.
func pgEnv(t testing.TB, schemas []Interface, kv ...string) func(string) string {
	t.Helper()
	return envOf(append([]string{"DATABASE_URL", pgDB(t, schemas, allowAllSeed(schemas)...)}, kv...)...)
}

// pgDB is the URL of a scratch database with the tables of the DDL of schemas and opts, and the three role timeouts.
func pgDB(t testing.TB, schemas []Interface, opts ...Option) string {
	t.Helper()
	var out, errs syncBuffer
	var ddl []string
	// ponytail: options the ddl command refuses are options New refuses too, and such a test asserts New's error: the database stays empty.
	if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &out, &errs, schemas, opts...); code == 0 {
		ddl = append(ddl, out.String())
	}
	// a database of pgtest's pool has the three timeouts z0 warns about when a role has none, so a test that reads the start note reads
	// core's own
	return fromDDL(t, ddl...)
}

// postgresAppWith is postgresApp over a pool that tune (when not nil) has changed before it opens, for a tracer.
func postgresAppWith(t *testing.T, tune func(*pgxpool.Config), schemas []Interface, opts ...Option) (*App, *httptest.Server) {
	t.Helper()
	opts = append(allowAllSeed(schemas), opts...)
	a, err := New(schemas, append([]Option{withTuning(tuneOf(t)), pgStoreWith(t, tune, schemas, opts...)}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	t.Cleanup(func() { ts.Close(); a.Close() })
	return a, ts
}

// onPostgres runs a test on PostgreSQL, where a write is SERIALIZABLE and a loser of a race is rerun. The subtest is named "postgres".
func onPostgres(t *testing.T, test func(*testing.T, appMaker)) {
	t.Run("postgres", func(t *testing.T) { test(t, postgresApp) })
}

// ---- step_mark ----

// Squatter is an app resource whose Hook writes, through the Writer, what only the activate of a flow writes: its pointer.
type Squatter struct{ Schema }

func (Squatter) Fields() []Field {
	return []Field{String("flow").MaxLen(36), String("target").MaxLen(36), String("what").MaxLen(10)}
}

func (Squatter) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if req.Op != OpCreate {
			return nil
		}
		w := WriterFrom(ctx)
		switch rec["what"] {
		case "pointer":
			return w.Patch("flow", rec["flow"].(string), map[string]any{"active_version_id": rec["target"]})
		}
		return nil
	}
}

// A Hook of the app that asks for the pointer of a flow through its Writer is refused before the rows, in the request of one whom they let do everything: only
// a request writes a flow. The pointer stays as the activate left it, and nothing of the create is there.
// (The activate is judged by the parent's table, in policy_test.go.)
func TestAnAppHookCannotMoveThePointer(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		_, ts := mk(t, []Interface{Squatter{}}, withOpenRules(), withOpenFlowRules(), withOpenFlowRules("squatter"), asAnn)
		flow, v1 := flowFixture(t, ts.URL, "squat")
		_, _, b := hdo(t, "POST", ts.URL+"/flow_versions", `{"flow_id":"`+flow+`","definition":{"steps":[{"stepId":"d","delay":"1h"}]}}`)
		v2 := idOf(t, b)
		activateFlowVersion(t, ts.URL, v1)
		if code, _, b := hdo(t, "POST", ts.URL+"/squatters", `{"flow":"`+flow+`","target":"`+v2+`","what":"pointer"}`); code != 403 || !strings.Contains(b, onlyRequests) {
			t.Errorf("a Hook that writes the pointer: %d %s, want 403, that only a request writes a flow", code, b)
		}
		if _, _, b := hdo(t, "GET", ts.URL+"/squatters", ""); !strings.Contains(b, `"items":[]`) {
			t.Errorf("the record of the refused Hook is there: %s", b)
		}
		_, _, b = hdo(t, "GET", ts.URL+"/flows/"+flow, "")
		var m map[string]any
		_ = json.Unmarshal([]byte(b), &m)
		if m["active_version_id"] != v1 {
			t.Errorf("the pointer is %v, want %s", m["active_version_id"], v1)
		}
	})
}

// TestTheLogNamesTheCodeThatAskedForARule: the caller, who may have written none of that code, gets a 403; whoever runs the program finds in its log which code
// asked, on which path. A refusal by a rule writes no such line.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestTheLogNamesTheCodeThatAskedForARule(t *testing.T) {
	var logs syncBuffer
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(was) })
	onPostgres(t, func(t *testing.T, mk appMaker) {
		_, ts := mk(t, []Interface{Squatter{}}, withOpenRules(), withOpenFlowRules(), withOpenFlowRules("squatter"), asAnn)
		const line = "refused a write that no request from outside asked for"
		if code, _, b := hdo(t, "GET", ts.URL+"/decisions/00000000-0000-4000-8000-000000000000", ""); code == 200 || strings.Contains(logs.String(), line) {
			t.Errorf("a request of a person: %d %s, and the log: %s", code, b, logs.String())
		}
		flow, _ := flowFixture(t, ts.URL, "squat")
		_, _, b := hdo(t, "POST", ts.URL+"/flow_versions", `{"flow_id":"`+flow+`","definition":{"steps":[{"stepId":"d","delay":"1h"}]}}`)
		if code, _, b := hdo(t, "POST", ts.URL+"/squatters", `{"flow":"`+flow+`","target":"`+idOf(t, b)+`","what":"pointer"}`); code != 403 {
			t.Fatalf("a Hook that writes the pointer: %d %s", code, b)
		}
		var said []string
		for l := range strings.Lines(logs.String()) {
			if strings.Contains(l, line) {
				said = append(said, l)
			}
		}
		if len(said) != 1 || !strings.Contains(said[0], "level=WARN") || !strings.Contains(said[0], "path=/squatters") || !strings.Contains(said[0], "asked for a write of flow") {
			t.Errorf("the log says %q, want one line that names the path and what was asked", said)
		}
	})
}

// ForgeTarget is a resource whose table refuses every patch; Forger is an app resource whose Hook tries to patch a ForgeTarget as a step,
// through whatever the value WriterFrom gives it offers (a method Step on that value forged the mark).
type ForgeTarget struct{ Schema }

func (ForgeTarget) Fields() []Field { return []Field{String("secret").MaxLen(20)} }

type Forger struct{ Schema }

func (Forger) Fields() []Field {
	return []Field{String("target").MaxLen(36), String("what").MaxLen(10).Optional()}
}

func (Forger) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if req.Op != OpCreate {
			return nil
		}
		patch := map[string]any{"secret": "pwned"}
		w := WriterFrom(ctx)
		if s, ok := w.(interface {
			Step(resource, id string, patch map[string]any) error
		}); ok {
			return s.Step("forge_target", rec["target"].(string), patch)
		}
		return w.Patch("forge_target", rec["target"].(string), patch)
	}
}

// TestAnAppHookCannotForgeAStep: nothing a Hook of an app can reach makes the mark of a step, so the table of a resource that refuses a
// patch refuses the Hook's, whatever method the Writer it holds has.
func TestAnAppHookCannotForgeAStep(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		opts := append(seedTables(table{ForgeTarget{}, denyAction("patch")}), withOpenFlowRules("forger"), asAnn)
		_, ts := mk(t, []Interface{ForgeTarget{}, Forger{}}, opts...)
		code, _, b := hdo(t, "POST", ts.URL+"/forge_targets", `{"secret":"ok"}`)
		if code != 201 {
			t.Fatalf("create the target: %d %s", code, b)
		}
		id := idOf(t, b)
		if code, _, b := hdo(t, "POST", ts.URL+"/forgers", `{"target":"`+id+`"}`); code != 403 {
			t.Errorf("a Hook that patches the target: %d %s, want 403", code, b)
		}
		_, _, b = hdo(t, "GET", ts.URL+"/forge_targets/"+id, "")
		var m map[string]any
		_ = json.Unmarshal([]byte(b), &m)
		if m["secret"] != "ok" {
			t.Errorf("the target reads %v, want ok", m["secret"])
		}
	})
}

// A request is a step only when core queued it: nothing outside the model builds one.
func TestAZeroRequestIsNoStep(t *testing.T) {
	t.Parallel()
	if model.IsStep(model.Request{Outer: &model.Request{}}) || model.IsStep(model.Request{}) {
		t.Error("a request nobody marked is a step")
	}
}

// ---- strict ----

// Shipment is a Strict lifecycle: it starts at new and changes only by its moves.
type Shipment struct{ Schema }

func (Shipment) Fields() []Field {
	return []Field{
		Enum("status").Values("new", "paid", "shipped", "cancelled").Default("new").Strict(),
		String("note").MaxLen(50).Optional(),
	}
}

func (Shipment) Actions() []Action {
	return []Action{
		Act("pay").Sets("status", "paid").From("new"),
		Act("ship").Sets("status", "shipped").From("paid"),
		Act("cancel").Sets("status", "cancelled").From("new", "paid"),
	}
}

func newShipment(t *testing.T, base string) (one string) {
	t.Helper()
	c, _, b := hdo(t, "POST", base+"/shipments", `{}`)
	var o struct{ ID string }
	_ = json.Unmarshal([]byte(b), &o)
	if c != 201 {
		t.Fatalf("create: %d %s", c, b)
	}
	return base + "/shipments/" + o.ID
}

var mergeHdr = []string{"Content-Type", "application/merge-patch+json"}

// TestAStrictFieldOverREST: the create starts at the Default, a plain PATCH and PUT of the field are refused unless they are an edge,
// and a refusal says action_refused after the version is checked.
func TestAStrictFieldOverREST(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		_, ts := mk(t, []Interface{Shipment{}})
		if c, _, b := hdo(t, "POST", ts.URL+"/shipments", `{"status":"shipped"}`); c != 400 || !strings.Contains(b, "action_refused") {
			t.Errorf("a create at shipped: %d %s", c, b)
		}
		one := newShipment(t, ts.URL)
		if c, _, b := hdo(t, "PATCH", one, `{"status":"shipped"}`, append([]string{"If-Match", `"1"`}, mergeHdr...)...); c != 400 || !strings.Contains(b, "action_refused") {
			t.Errorf("new to shipped: %d %s", c, b)
		}
		// the version first: a stale client learns nothing of the state
		if c, _, b := hdo(t, "PATCH", one, `{"status":"shipped"}`, append([]string{"If-Match", `"7"`}, mergeHdr...)...); c != 412 {
			t.Errorf("a stale refused patch: %d %s", c, b)
		}
		if c, _, b := hdo(t, "PATCH", one, `{"status":"paid"}`, append([]string{"If-Match", `"1"`}, mergeHdr...)...); c != 200 {
			t.Fatalf("new to paid: %d %s", c, b)
		}
		// a PUT without the field sets the Default: paid has no edge to new
		if c, _, b := hdo(t, "PUT", one, `{"note":"x"}`, "If-Match", `"2"`); c != 400 || !strings.Contains(b, "action_refused") {
			t.Errorf("a PUT without status on a paid record: %d %s", c, b)
		}
		if c, _, b := hdo(t, "PUT", one, `{"status":"paid","note":"x"}`, "If-Match", `"2"`); c != 200 {
			t.Errorf("a PUT that keeps the status: %d %s", c, b)
		}
		// a delete and a restore keep the value
		if c, _, b := hdo(t, "DELETE", one, "", "If-Match", `"3"`); c != 200 && c != 204 {
			t.Fatalf("delete: %d %s", c, b)
		}
		if c, _, b := hdo(t, "POST", one+"/restore", "", "If-Match", `"4"`); c != 200 || !strings.Contains(b, `"paid"`) {
			t.Errorf("restore: %d %s", c, b)
		}
	})
}

// TestABatchJudgesStrictMovesInOrder: [pay, ship] is the walk new, paid, shipped; [ship, pay] fails at its first item and, the batch
// being atomic, leaves the record where it was.
func TestABatchJudgesStrictMovesInOrder(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		_, ts := mk(t, []Interface{Shipment{}})
		one := newShipment(t, ts.URL)
		id := one[strings.LastIndex(one, "/")+1:]
		item := func(op string, v int) string {
			return `{"resource":"shipments","op":"` + op + `","id":"` + id + `","if_match":` + string(rune('0'+v)) + `}`
		}
		if c, _, b := hdo(t, "POST", ts.URL+"/batch", `{"operations":[`+item("ship", 1)+`,`+item("pay", 2)+`]}`); c == 200 {
			t.Errorf("ship then pay on a new record: %d %s", c, b)
		} else if !strings.Contains(b, "action_refused") {
			t.Errorf("ship then pay: %d %s, want action_refused", c, b)
		}
		if _, _, b := hdo(t, "GET", one, ""); !strings.Contains(b, `"new"`) {
			t.Errorf("a failed batch moved the record: %s", b)
		}
		if c, _, b := hdo(t, "POST", ts.URL+"/batch", `{"operations":[`+item("pay", 1)+`,`+item("ship", 2)+`]}`); c != 200 || !strings.Contains(b, `"shipped"`) {
			t.Errorf("pay then ship: %d %s", c, b)
		}
	})
}

// StrictWrong declares a Strict field wrongly.
type StrictWrong struct{ Schema }

var strictWrong []Field
var strictWrongMoves []Action

func (StrictWrong) Fields() []Field   { return strictWrong }
func (StrictWrong) Actions() []Action { return strictWrongMoves }

//testhygiene:serial writes strictWrong, package state other tests share; writes strictWrongMoves, package state other tests share
func TestAStrictFieldIsRefusedAtStartWithoutItsParts(t *testing.T) {
	to := []Action{Act("proceed").Sets("s", "b").From("a")}
	for want, tc := range map[string]struct {
		f  Field
		ms []Action
	}{
		"needs a Default":               {Enum("s").Values("a", "b").Strict(), to},
		"no action changes it":          {Enum("s").Values("a", "b").Default("a").Strict(), nil},
		"cannot be Optional":            {Enum("s").Values("a", "b").Default("a").Optional().Strict(), to},
		"cannot be Immutable":           {Enum("s").Values("a", "b").Default("a").Immutable().Strict(), to},
		"is no Enum field":              {String("s").Default("a").Strict(), to},
		"needs a Default or Optional()": {Int("s").Strict(), []Action{Act("set").Input("s")}},
		"no action sets it or holds it": {Int("s").Default(0).Strict(), []Action{Act("other")}},
	} {
		strictWrong, strictWrongMoves = []Field{tc.f}, tc.ms
		_, err := pgNew(t, []Interface{StrictWrong{}}, allowAllSeed([]Interface{StrictWrong{}})...)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want an error with %q, got %v", want, err)
		}
	}
	strictWrong, strictWrongMoves = []Field{Enum("s").Values("a", "b").Default("a").Strict()}, to
	if a, err := pgNew(t, []Interface{StrictWrong{}}, allowAllSeed([]Interface{StrictWrong{}})...); err != nil {
		t.Errorf("a good Strict field: %v", err)
	} else {
		a.Close()
	}
}

// ---- strict_any ----

// z0-laws Actions.lean, strict_any_by_action, strict_in_step, strict_in_keeps, strict_any_born: Strict on a field no
// action sets.

// Holder is what a Meter's Strict edge names.
type Holder struct{ Schema }

func (Holder) Fields() []Field { return []Field{String("name").MaxLen(20).Optional()} }

// Meter has Strict fields that no action sets: count (an Int at 0), locked (a Bool at false), level and flag (an Int and a Bool with no
// Default) and the edge holder (none). recount, an action with no Sets, and close, which a PATCH derives, hold them in their Input. Its
// Hook changes count, locked or holder_id when note names it, and on a recount whose note is "other:<id>" asks its Writer to patch the
// count of the meter id.
type Meter struct{ Schema }

func (Meter) Fields() []Field {
	return []Field{
		Enum("status").Values("open", "closed").Default("open").Strict(),
		Int("count").Default(0).Strict(),
		Bool("locked").Default(false).Strict(),
		Int("level").Optional().Strict(),
		Bool("flag").Optional().Strict(),
		String("note").MaxLen(60).Optional(),
	}
}

func (Meter) Edges() []Edge { return []Edge{To("holder", Holder{}).Optional().Strict()} }

func (Meter) Actions() []Action {
	in := []string{"count", "locked", "level", "flag", "holder_id"}
	return []Action{Act("close").Sets("status", "closed").From("open").Input(in...), Act("recount").Input(in...)}
}

func (Meter) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		switch note, _ := rec["note"].(string); {
		case strings.HasPrefix(note, "other:") && req.Action == "recount":
			return WriterFrom(ctx).Patch("meter", strings.TrimPrefix(note, "other:"), map[string]any{"count": json.Number("99")})
		case note == "count":
			rec["count"] = json.Number("7")
		case note == "locked":
			rec["locked"] = rec["locked"] != true
		case strings.HasPrefix(note, "holder:"):
			rec["holder_id"] = strings.TrimPrefix(note, "holder:")
		}
		return nil
	}
}

func init() {
	rowsOf[reflect.TypeOf(Meter{})] = "[" + allowRow + "]"
	rowsOf[reflect.TypeOf(Holder{})] = "[" + allowRow + "]"
}

// meterFields are the fields of a Meter a PUT sends.
var meterFields = []string{"status", "count", "locked", "level", "flag", "holder_id", "note"}

// getMeter is the record at url, numbers as json.Number, and its If-Match.
func getMeter(t *testing.T, url string) (map[string]any, string) {
	t.Helper()
	c, _, b := hdo(t, "GET", url, "")
	var m map[string]any
	d := json.NewDecoder(strings.NewReader(b))
	d.UseNumber()
	if err := d.Decode(&m); err != nil || c != 200 {
		t.Fatalf("GET %s: %d %s", url, c, b)
	}
	return m, `"` + fmt.Sprint(m["version"]) + `"`
}

// putOf is the PUT body of rec's fields, with field set to the JSON v ("" leaves it out).
func putOf(rec map[string]any, field, v string) string {
	put := map[string]any{}
	for _, k := range meterFields {
		if x, ok := rec[k]; ok && k != field {
			put[k] = x
		}
	}
	if v != "" {
		put[field] = json.RawMessage(v)
	}
	b, _ := json.Marshal(put)
	return string(b)
}

func wantStrictRefused(t *testing.T, what string, c int, b string) {
	t.Helper()
	if c != 400 || !strings.Contains(b, model.CodeActionRefused) {
		t.Errorf("%s: %d %s, want 400 %s", what, c, b, model.CodeActionRefused)
	}
}

// Law: Actions.strict_any_born: a create (its body, the Default and the Hook's answer) holds an Int, a Bool and an edge at their start,
// compared by the field's type; a field with no Default starts empty.
func TestAStrictFieldNoActionSetsStartsAtItsStart(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		_, ts := mk(t, []Interface{Meter{}, Holder{}})
		_, _, b := hdo(t, "POST", ts.URL+"/holders", `{}`)
		h := idOf(t, b)
		for _, body := range []string{`{"count":5}`, `{"locked":true}`, `{"level":0}`, `{"flag":false}`, `{"holder_id":"` + h + `"}`, `{"note":"count"}`, `{"note":"holder:` + h + `"}`} {
			c, _, b := hdo(t, "POST", ts.URL+"/meters", body)
			wantStrictRefused(t, "a create with "+body, c, b)
		}
		for _, body := range []string{`{}`, `{"count":0,"locked":false,"level":null,"flag":null,"holder_id":null}`} {
			c, _, b := hdo(t, "POST", ts.URL+"/meters", body)
			if c != 201 {
				t.Errorf("a create at the start %s: %d %s", body, c, b)
				continue
			}
			rec, _ := getMeter(t, ts.URL+"/meters/"+idOf(t, b))
			if fmt.Sprint(rec["count"]) != "0" || rec["locked"] != false || rec["level"] != nil || rec["flag"] != nil || rec["holder_id"] != nil {
				t.Errorf("the record made by %s: %v", body, rec)
			}
		}
	})
}

// Law: Actions.strict_any_by_action and strict_in_keeps: an Int, a Bool and an edge no action sets change only by the route and
// Tx.Action of an action whose Input holds them; a PATCH (one that derives close, whose Input holds them, too), a Hook, a PUT and a
// /batch patch that change one are 400 action_refused, back to the start too, and a GET then a PUT of what it showed is fine. The
// edges of status, which close sets, are as they were.
func TestAStrictFieldNoActionSetsChangesOnlyByItsAction(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		a, ts := mk(t, []Interface{Meter{}, Holder{}})
		_, _, b := hdo(t, "POST", ts.URL+"/holders", `{}`)
		h := idOf(t, b)
		_, _, b = hdo(t, "POST", ts.URL+"/meters", `{}`)
		id := idOf(t, b)
		one := ts.URL + "/meters/" + id
		merge := func(v string) []string {
			return []string{"If-Match", v, "Content-Type", "application/merge-patch+json"}
		}
		for _, f := range []struct{ name, to, back, hook string }{
			{"count", `5`, `0`, "count"},
			{"locked", `true`, `false`, "locked"},
			{"holder_id", `"` + h + `"`, `null`, "holder:" + h},
		} {
			rec, v := getMeter(t, one)
			set := `{"` + f.name + `":` + f.to + `}`
			c, _, b := hdo(t, "PATCH", one, set, merge(v)...)
			wantStrictRefused(t, "PATCH "+set, c, b)
			c, _, b = hdo(t, "PATCH", one, `{"status":"closed","`+f.name+`":`+f.to+`}`, merge(v)...)
			wantStrictRefused(t, "a PATCH that derives close with "+set, c, b)
			c, _, b = hdo(t, "PATCH", one, `{"note":"`+f.hook+`"}`, merge(v)...)
			wantStrictRefused(t, "a PATCH whose Hook changes "+f.name, c, b)
			c, _, b = hdo(t, "PUT", one, putOf(rec, f.name, f.to), "If-Match", v)
			wantStrictRefused(t, "a PUT of "+set, c, b)
			c, _, b = hdo(t, "POST", ts.URL+"/batch", `{"operations":[{"resource":"meters","op":"patch","id":"`+id+`","if_match":`+strings.Trim(v, `"`)+`,"body":`+set+`}]}`)
			if c == 200 || !strings.Contains(b, model.CodeActionRefused) {
				t.Errorf("a batch patch of %s: %d %s", set, c, b)
			}
			if c, _, b := hdo(t, "POST", one+"/recount", set, "If-Match", v); c != 200 {
				t.Fatalf("recount %s: %d %s", set, c, b)
			}
			rec, v = getMeter(t, one)
			if got := fmt.Sprint(rec[f.name]); got != strings.Trim(f.to, `"`) {
				t.Errorf("%s after recount: %s", f.name, got)
			}
			c, _, b = hdo(t, "PATCH", one, `{"`+f.name+`":`+f.back+`}`, merge(v)...)
			wantStrictRefused(t, "a PATCH of "+f.name+" back to its start", c, b)
			c, _, b = hdo(t, "PUT", one, putOf(rec, f.name, ""), "If-Match", v)
			wantStrictRefused(t, "a PUT that leaves "+f.name+" out", c, b)
			if c, _, b := hdo(t, "PUT", one, putOf(rec, "", ""), "If-Match", v); c != 200 {
				t.Errorf("a GET then a PUT of what it showed (%s): %d %s", f.name, c, b)
			}
		}
		if err := Do(a.Context(t.Context()), As(ann), func(tx Tx) error {
			_, err := tx.Action("meter", id, "recount", map[string]any{"count": json.Number("9"), "locked": false, "holder_id": nil})
			return err
		}); err != nil {
			t.Errorf("Tx.Action recount: %v", err)
		}
		if rec, _ := getMeter(t, one); fmt.Sprint(rec["count"]) != "9" || rec["locked"] != false || rec["holder_id"] != nil {
			t.Errorf("the meter after Tx.Action: %v", rec)
		}
		// the edges of status, set by close: a plain PATCH makes the edge, nothing goes back; the route of close changes its Input
		_, v := getMeter(t, one)
		if c, _, b := hdo(t, "PATCH", one, `{"status":"closed"}`, merge(v)...); c != 200 {
			t.Fatalf("a PATCH that closes: %d %s", c, b)
		}
		_, v = getMeter(t, one)
		c, _, b := hdo(t, "PATCH", one, `{"status":"open"}`, merge(v)...)
		wantStrictRefused(t, "closed back to open", c, b)
		_, _, b = hdo(t, "POST", ts.URL+"/meters", `{}`)
		two := ts.URL + "/meters/" + idOf(t, b)
		if c, _, b := hdo(t, "POST", two+"/close", `{"level":3,"flag":true}`, "If-Match", `"1"`); c != 200 {
			t.Errorf("close with its Input: %d %s", c, b)
		} else if rec, _ := getMeter(t, two); fmt.Sprint(rec["level"]) != "3" || rec["flag"] != true || rec["status"] != "closed" {
			t.Errorf("the meter after close: %v", rec)
		}
	})
}

// Law: Actions.strict_any_by_action
// The Writer of a recount's Hook that patches the count of another meter makes a
// plain patch (the route's action names its own record alone), refused as an invalid write of the Hook, and the whole Do with it; the
// /batch operations of recount and of
// close, whose Inputs hold count, are those actions.
func TestAStrictFieldNoActionSetsHoldsInAWritersPatchAndMovesByABatchAction(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		a, ts := mk(t, []Interface{Meter{}, Holder{}})
		_, _, b := hdo(t, "POST", ts.URL+"/meters", `{}`)
		first := idOf(t, b)
		_, _, b = hdo(t, "POST", ts.URL+"/meters", `{}`)
		second := idOf(t, b)
		if c, _, b := hdo(t, "PATCH", ts.URL+"/meters/"+first, `{"note":"other:`+second+`"}`, "If-Match", `"1"`, "Content-Type", "application/merge-patch+json"); c != 200 {
			t.Fatalf("PATCH note: %d %s", c, b)
		}
		err := Do(a.Context(t.Context()), As(ann), func(tx Tx) error {
			_, err := tx.Action("meter", first, "recount", map[string]any{"count": json.Number("3")})
			return err
		})
		if err == nil || !strings.Contains(err.Error(), "the hook wrote an invalid meter") { // the Strict fault of a body the client never sent: a Hook's refusal
			t.Errorf("a recount whose Hook's Writer patches the count of another meter: the Do answered %v, want the hook's invalid write", err)
		}
		for _, id := range []string{first, second} {
			if rec, _ := getMeter(t, ts.URL+"/meters/"+id); fmt.Sprint(rec["count"]) != "0" {
				t.Errorf("the meter %s after the refused Do: %v", id, rec)
			}
		}
		_, v := getMeter(t, ts.URL+"/meters/"+second)
		recount := `{"operations":[{"resource":"meters","op":"recount","id":"` + second + `","if_match":` + strings.Trim(v, `"`) + `,"body":{"count":5}}]}`
		if c, _, b := hdo(t, "POST", ts.URL+"/batch", recount); c != 200 {
			t.Fatalf("a batch recount: %d %s", c, b)
		}
		rec, v := getMeter(t, ts.URL+"/meters/"+second)
		if fmt.Sprint(rec["count"]) != "5" {
			t.Errorf("count after the batch recount: %v", rec)
		}
		closing := `{"operations":[{"resource":"meters","op":"close","id":"` + second + `","if_match":` + strings.Trim(v, `"`) + `,"body":{"count":6}}]}`
		if c, _, b := hdo(t, "POST", ts.URL+"/batch", closing); c != 200 {
			t.Fatalf("a batch close with count: %d %s", c, b)
		}
		if rec, _ := getMeter(t, ts.URL+"/meters/"+second); fmt.Sprint(rec["count"]) != "6" || rec["status"] != "closed" {
			t.Errorf("the meter after the batch close: %v", rec)
		}
	})
}

// Badge holds a Strict Bool no action sets (vip, promote's Input), a required Immutable Int, a required HookSet String its Hook fills on the
// create, an Enum stage that pay and ship move (not Strict: a PATCH that makes an edge is that action) and a plain String memo. Lanyard, Medal
// and Pennant are the same record under other tables: the get row of a badge's and a lanyard's table hides all but note (memo is write-only
// there), a medal's and a pennant's shows them.
type Badge struct{ Schema }

func (Badge) Fields() []Field {
	return []Field{Bool("vip").Default(false).Strict(), Int("imm").Max(100).Immutable(), String("note").MaxLen(60).Optional(), String("hs").MaxLen(20).HookSet(), String("memo").MaxLen(20).Optional(),
		Enum("stage").Values("new", "paid", "shipped").Default("new")}
}

func (Badge) Actions() []Action {
	return []Action{Act("promote").Input("vip"), Act("pay").Sets("stage", "paid").From("new"), Act("ship").Sets("stage", "shipped").From("paid")}
}

func (Badge) Hook() Hook {
	return func(_ context.Context, req Request, rec map[string]any) error {
		if req.Op == OpCreate {
			rec["hs"] = "abc"
		}
		return nil
	}
}

type Lanyard struct{ Schema }

func (Lanyard) Fields() []Field   { return Badge{}.Fields() }
func (Lanyard) Actions() []Action { return Badge{}.Actions() }
func (Lanyard) Hook() Hook        { return Badge{}.Hook() }

type Medal struct{ Schema }

func (Medal) Fields() []Field   { return Badge{}.Fields() }
func (Medal) Actions() []Action { return Badge{}.Actions() }
func (Medal) Hook() Hook        { return Badge{}.Hook() }

type Pennant struct{ Schema }

func (Pennant) Fields() []Field   { return Badge{}.Fields() }
func (Pennant) Actions() []Action { return Badge{}.Actions() }
func (Pennant) Hook() Hook        { return Badge{}.Hook() }

// hiddenTable is the table of res whose get and list row shows note alone, and whose other row allows the actions writes (a JSON list).
func hiddenTable(res, writes string) string { return guardTable(res, `,"fields":["note"]`, writes) }

// guardTable is the table of res whose get and list row gives then (`,"fields":[...]`, or "" for every field), and whose other row allows
// the actions writes (a JSON list).
func guardTable(res, then, writes string) string {
	return `{"name":"m-` + res + `","resource":"` + res + `","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` +
		`{"key":"read","when":{"field":"$request.action","in":["get","list"]},"then":{"effect":"allow"` + then + `}},` +
		`{"key":"write","when":{"field":"$request.action","in":` + writes + `},"then":{"effect":"allow"}}]}}`
}

// guards are the three guarded fields of a Badge: a wrong guess of its stored value, the right one and the code of the guard.
var guards = []struct{ field, wrong, right, code string }{
	{"vip", `false`, `true`, model.CodeActionRefused},
	{"imm", `41`, `42`, model.CodeImmutable},
	{"hs", `"abd"`, `"abc"`, model.CodeGenerated},
}

// promoted is a record of plural made with imm 42 (its Hook sets hs "abc") and promoted to vip, and its URL.
func promoted(t *testing.T, url, plural string) string {
	t.Helper()
	c, _, b := hdo(t, "POST", url+"/"+plural, `{"imm":42}`)
	if c != 201 {
		t.Fatalf("create a %s: %d %s", plural, c, b)
	}
	one := url + "/" + plural + "/" + idOf(t, b)
	if c, _, b := hdo(t, "POST", one+"/promote", `{"vip":true}`, "If-Match", `"1"`); c != 200 {
		t.Fatalf("promote a %s: %d %s", plural, c, b)
	}
	return one
}

// The guards that compare a write with the stored value (a Strict field no action sets, an Immutable
// field, a HookSet field) answer after the rule and the version, on a field the caller's mask shows. A caller the rule refuses the patch (a
// medal) gets the rule's 403 whatever the guess and whatever its If-Match; a caller the rule lets patch (a pennant) gets the 412 of a stale
// If-Match whatever the guess, then the guard's 400 for a changed value and a 200 for the stored one; a pennant's PUT that leaves out the
// required Immutable imm it was shown is 400 required.
func TestAGuardAnswersAfterTheRuleAndTheVersion(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		seed := FixtureTables([]byte("[" + guardTable("medal", "", `["create","promote"]`) + "," + guardTable("pennant", "", `["create","promote","patch","update"]`) + "]"))
		_, ts := mk(t, []Interface{Medal{}, Pennant{}}, seed)
		for _, plural := range []string{"medals", "pennants"} {
			one := promoted(t, ts.URL, plural)
			rec, v := getMeter(t, one)
			if rec["vip"] != true || fmt.Sprint(rec["imm"]) != "42" || rec["hs"] != "abc" {
				t.Fatalf("the get of a %s hides a field: %v", plural, rec)
			}
			for _, g := range guards {
				for _, guess := range []string{g.wrong, g.right} {
					body := `{"` + g.field + `":` + guess + `}`
					for _, ifMatch := range []string{`"99"`, v} {
						c, _, b := hdo(t, "PATCH", one, body, "If-Match", ifMatch, "Content-Type", "application/merge-patch+json")
						want, code := 403, ""
						switch {
						case plural == "medals":
						case ifMatch != v:
							want = 412
						case guess == g.wrong:
							want, code = 400, g.code
						default:
							want = 200
						}
						if c != want || !strings.Contains(b, code) {
							t.Errorf("a %s: PATCH %s with If-Match %s: %d %s, want %d %s", plural, body, ifMatch, c, b, want, code)
						}
						if c == 200 {
							_, v = getMeter(t, one)
						}
					}
				}
			}
		}
		one := promoted(t, ts.URL, "pennants")
		_, v := getMeter(t, one)
		if c, _, b := hdo(t, "PUT", one, `{"vip":true,"hs":"abc"}`, "If-Match", v); c != 400 || !strings.Contains(b, `"/imm"`) || !strings.Contains(b, model.CodeRequired) {
			t.Errorf("a PUT that leaves out the required Immutable imm a pennant's get shows: %d %s, want 400 %s", c, b, model.CodeRequired)
		}
	})
}

// z0-laws MaskWrite, named_outside_unknown, put_of_get_keeps, write_only_writes: a guarded field the caller's mask
// hides is outside its write. A write that names one (by PATCH, PUT, a /batch patch or update, or Tx.Patch) gets the answer of a member that
// is no field of the resource, whatever the guess and whatever the If-Match, whether the rows let the caller patch (a lanyard) or not (a
// badge); a PUT that leaves them out keeps the stored value of each, the required imm and hs and vip off its Default too, so a GET then a PUT
// of what it showed succeeds, and no hidden guarded value changes. The hidden memo, which no guard reads, is written by a PATCH and a PUT as
// before.
func TestAFieldTheMaskHidesIsOutsideTheWrite(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		seed := FixtureTables([]byte("[" + hiddenTable("badge", `["create","promote"]`) + "," + hiddenTable("lanyard", `["create","promote","patch","update","pay","ship"]`) + "]"))
		a, ts := mk(t, []Interface{Badge{}, Lanyard{}}, seed)
		stored := func(resource, url string) model.Record {
			t.Helper()
			var rec model.Record
			if err := a.store.View(t.Context(), func(tx model.Tx) (err error) {
				rec, _, err = tx.Get(resource, url[strings.LastIndex(url, "/")+1:])
				return err
			}); err != nil {
				t.Fatal(err)
			}
			return rec
		}
		unchanged := func(what, resource, url string) {
			t.Helper()
			if rec := stored(resource, url); rec["vip"] != true || fmt.Sprint(rec["imm"]) != "42" || rec["hs"] != "abc" {
				t.Errorf("%s: the hidden fields changed: %v", what, rec)
			}
		}
		for _, res := range []string{"badge", "lanyard"} {
			one := promoted(t, ts.URL, res+"s")
			id := one[strings.LastIndex(one, "/")+1:]
			rec, v := getMeter(t, one)
			if rec["vip"] != nil || rec["imm"] != nil || rec["hs"] != nil {
				t.Fatalf("the get of a %s shows a hidden field: %v", res, rec)
			}
			for _, g := range guards {
				for _, guess := range []string{g.wrong, g.right} {
					for _, ifMatch := range []string{`"99"`, v} {
						c, _, b := hdo(t, "PATCH", one, `{"`+g.field+`":`+guess+`}`, "If-Match", ifMatch, "Content-Type", "application/merge-patch+json")
						uc, _, ub := hdo(t, "PATCH", one, `{"nofield":`+guess+`}`, "If-Match", ifMatch, "Content-Type", "application/merge-patch+json")
						if c != 400 || c != uc || b != strings.ReplaceAll(ub, "nofield", g.field) {
							t.Errorf("a %s: PATCH %s=%s with If-Match %s: %d %s, want the answer of a member that is no field: %d %s", res, g.field, guess, ifMatch, c, b, uc, ub)
						}
					}
					batch := `{"operations":[{"resource":"` + res + `s","op":"patch","id":"` + id + `","if_match":` + strings.Trim(v, `"`) + `,"body":{"` + g.field + `":` + guess + `}}]}`
					if c, _, b := hdo(t, "POST", ts.URL+"/batch", batch); c != 400 || !strings.Contains(b, model.CodeUnknownField) {
						t.Errorf("a %s: a batch patch of %s=%s: %d %s, want 400 %s", res, g.field, guess, c, b, model.CodeUnknownField)
					}
					err := Do(a.Context(t.Context()), As(ann), func(tx Tx) error {
						_, err := tx.Patch(res, id, map[string]any{g.field: json.RawMessage(guess)})
						return err
					})
					if err == nil || !strings.Contains(err.Error(), "unknown field") {
						t.Errorf("a %s: Tx.Patch of %s=%s: %v, want an unknown field", res, g.field, guess, err)
					}
				}
			}
			unchanged("the patches of a "+res, res, one)
			if res == "badge" {
				continue
			}
			if c, _, b := hdo(t, "PUT", one, putOf(rec, "", ""), "If-Match", v); c != 200 { // the GET showed note alone: vip, imm and hs are kept, none at its Default
				t.Errorf("a GET then a PUT of what it showed: %d %s", c, b)
			}
			unchanged("a PUT of what the GET showed", res, one)
			for _, g := range guards {
				_, v = getMeter(t, one)
				for _, guess := range []string{g.wrong, g.right} {
					c, _, b := hdo(t, "PUT", one, `{"note":"seen","`+g.field+`":`+guess+`}`, "If-Match", v)
					uc, _, ub := hdo(t, "PUT", one, `{"note":"seen","nofield":`+guess+`}`, "If-Match", v)
					if c != 400 || c != uc || b != strings.ReplaceAll(ub, "nofield", g.field) {
						t.Errorf("a PUT that names %s=%s: %d %s, want the answer of a member that is no field: %d %s", g.field, guess, c, b, uc, ub)
					}
					batch := `{"operations":[{"resource":"lanyards","op":"update","id":"` + id + `","if_match":` + strings.Trim(v, `"`) + `,"body":{"note":"seen","` + g.field + `":` + guess + `}}]}`
					if c, _, b := hdo(t, "POST", ts.URL+"/batch", batch); c != 400 || !strings.Contains(b, model.CodeUnknownField) {
						t.Errorf("a batch update that names %s=%s: %d %s, want 400 %s", g.field, guess, c, b, model.CodeUnknownField)
					}
				}
			}
			unchanged("the PUTs that name a hidden guarded field", res, one)
			_, v = getMeter(t, one)
			if c, _, b := hdo(t, "PATCH", one, `{"memo":"patched"}`, "If-Match", v, "Content-Type", "application/merge-patch+json"); c != 200 || stored(res, one)["memo"] != "patched" {
				t.Errorf("a PATCH of the write-only memo: %d %s, stored %v", c, b, stored(res, one))
			}
			_, v = getMeter(t, one)
			if c, _, b := hdo(t, "PUT", one, `{"memo":"put"}`, "If-Match", v); c != 200 || stored(res, one)["memo"] != "put" {
				t.Errorf("a PUT of the write-only memo: %d %s, stored %v", c, b, stored(res, one))
			}
			unchanged("the writes of memo", res, one)
		}
	})
}

// lanyardAt is a lanyard made with imm 42 and moved by the actions moves, by their routes, and its URL.
func lanyardAt(t *testing.T, url string, moves ...string) string {
	t.Helper()
	c, _, b := hdo(t, "POST", url+"/lanyards", `{"imm":42}`)
	if c != 201 {
		t.Fatalf("create a lanyard: %d %s", c, b)
	}
	one := url + "/lanyards/" + idOf(t, b)
	for i, m := range moves {
		if c, _, b := hdo(t, "POST", one+"/"+m, `{}`, "If-Match", fmt.Sprintf(`"%d"`, i+1)); c != 200 {
			t.Fatalf("%s a lanyard: %d %s", m, c, b)
		}
	}
	return one
}

// rawSet writes set into the stored record of resource at url, past the engine: a value a limit raised since would refuse.
func rawSet(t *testing.T, a *App, resource, url string, set map[string]any) {
	t.Helper()
	if err := a.store.Do(t.Context(), func(tx model.Tx) error {
		rec, _, err := tx.Get(resource, url[strings.LastIndex(url, "/")+1:])
		if err != nil {
			return err
		}
		for k, v := range set {
			rec[k] = v
		}
		return tx.Update(resource, rec)
	}); err != nil {
		t.Fatal(err)
	}
}

// MaskWrite: an Enum field a declared action moves is guarded, so where the caller's mask hides it a plain
// write that names it, an edge of pay or ship included, answers unknown_field whatever the stored value: lanyards at new, paid and shipped
// give one answer to every value, by PATCH and by a /batch patch; only the action's route moves it, and the PUT of the GET keeps it.
func TestAHiddenMovedEnumIsOutsideAPlainWrite(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		_, ts := mk(t, []Interface{Lanyard{}}, FixtureTables([]byte("["+hiddenTable("lanyard", `["create","patch","update","pay","ship"]`)+"]")))
		stages := map[string]string{"new": lanyardAt(t, ts.URL), "paid": lanyardAt(t, ts.URL, "pay"), "shipped": lanyardAt(t, ts.URL, "pay", "ship")}
		answers := map[string]bool{}
		for at, one := range stages {
			id := one[strings.LastIndex(one, "/")+1:]
			rec, v := getMeter(t, one)
			for _, to := range []string{"new", "paid", "shipped"} {
				c, _, b := hdo(t, "PATCH", one, `{"stage":"`+to+`"}`, "If-Match", v, "Content-Type", "application/merge-patch+json")
				if c != 400 || !strings.Contains(b, model.CodeUnknownField) {
					t.Errorf("a lanyard at %s: PATCH stage=%s: %d %s, want 400 %s", at, to, c, b, model.CodeUnknownField)
				}
				answers[b] = true
				batch := `{"operations":[{"resource":"lanyards","op":"patch","id":"` + id + `","if_match":` + strings.Trim(v, `"`) + `,"body":{"stage":"` + to + `"}}]}`
				if c, _, b := hdo(t, "POST", ts.URL+"/batch", batch); c != 400 || !strings.Contains(b, model.CodeUnknownField) {
					t.Errorf("a lanyard at %s: a batch patch of stage=%s: %d %s, want 400 %s", at, to, c, b, model.CodeUnknownField)
				}
			}
			if c, _, b := hdo(t, "PUT", one, putOf(rec, "", ""), "If-Match", v); c != 200 {
				t.Errorf("a lanyard at %s: a GET then a PUT of what it showed: %d %s", at, c, b)
			}
		}
		if len(answers) != 1 {
			t.Errorf("the PATCHes of a hidden stage answer by its stored value: %v", answers)
		}
	})
}

// MaskWrite (check_all_breaks, check_outside_breaks, check_by_equality_breaks): Check skips, by provenance, a value that comes from
// the store where the caller's mask hides its field, never by comparing values. A lanyard's stored memo (write-only) and imm (outside) break
// limits raised since (written past the engine): a PATCH of note and the PUT of the GET succeed, where a pennant, which shows both, is
// refused; a PATCH that sends the hidden memo with a value that breaks its limit is refused, whether the stored memo is that value or another.
func TestCheckSkipsAHiddenStoredValueByProvenance(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		seed := FixtureTables([]byte("[" + hiddenTable("lanyard", `["create","patch","update"]`) + "," + guardTable("pennant", "", `["create","patch","update"]`) + "]"))
		a, ts := mk(t, []Interface{Lanyard{}, Pennant{}}, seed)
		long := strings.Repeat("x", 25) // memo is MaxLen(20), imm Max(100)
		lan, twin := lanyardAt(t, ts.URL), lanyardAt(t, ts.URL)
		rawSet(t, a, "lanyard", lan, map[string]any{"memo": long, "imm": json.Number("500")})
		rawSet(t, a, "lanyard", twin, map[string]any{"memo": "ok"})
		c, _, b := hdo(t, "POST", ts.URL+"/pennants", `{"imm":42}`)
		if c != 201 {
			t.Fatalf("create a pennant: %d %s", c, b)
		}
		pen := ts.URL + "/pennants/" + idOf(t, b)
		rawSet(t, a, "pennant", pen, map[string]any{"memo": long, "imm": json.Number("500")})
		patch := func(url, body string) (int, string) {
			_, v := getMeter(t, url)
			c, _, b := hdo(t, "PATCH", url, body, "If-Match", v, "Content-Type", "application/merge-patch+json")
			return c, b
		}
		var sent []string
		for _, one := range []string{lan, twin} { // check_by_equality: the sent memo is checked, whatever is stored
			c, b := patch(one, `{"memo":"`+long+`"}`)
			if c != 400 || !strings.Contains(b, `"/memo"`) {
				t.Errorf("a PATCH of the hidden memo past its limit: %d %s, want 400 at /memo", c, b)
			}
			sent = append(sent, b)
		}
		if len(sent) == 2 && sent[0] != sent[1] {
			t.Errorf("a PATCH of the hidden memo answers by its stored value: %s and %s", sent[0], sent[1])
		}
		if c, b := patch(lan, `{"note":"a"}`); c != 200 { // check_all: the memo and imm the PATCH leaves out come from the store
			t.Errorf("a PATCH of note beside a hidden stored memo and imm past their limits: %d %s, want 200", c, b)
		}
		if c, b := patch(pen, `{"note":"a"}`); c != 400 || !strings.Contains(b, `"/memo"`) || !strings.Contains(b, `"/imm"`) {
			t.Errorf("a PATCH of note beside a shown stored memo and imm past their limits: %d %s, want 400 at both", c, b)
		}
		rec, v := getMeter(t, lan)
		if c, _, b := hdo(t, "PUT", lan, putOf(rec, "", ""), "If-Match", v); c != 200 { // check_outside: imm is kept, never checked
			t.Errorf("a GET then a PUT of what it showed, with a hidden imm past its limit: %d %s, want 200", c, b)
		}
		var stored model.Record
		if err := a.store.View(t.Context(), func(tx model.Tx) (err error) {
			stored, _, err = tx.Get("lanyard", lan[strings.LastIndex(lan, "/")+1:])
			return err
		}); err != nil || fmt.Sprint(stored["imm"]) != "500" {
			t.Errorf("the hidden imm after the PUT: %v %v", stored["imm"], err)
		}
	})
}

// MaskWrite: a replace writes each hidden field that is not outside (the body's value, its Default or
// null), so it changes it by provenance. A lanyard whose get row shows note alone and whose edit row lists note: the PUT of what the GET showed
// would wipe the write-only memo, so the row refuses it (403) and memo keeps its value; a PATCH of note leaves memo out and commits, memo kept;
// a PATCH that names memo is refused, as before.
func TestAReplaceChangesAHiddenWriteOnlyField(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		rows := `{"key":"create","when":{"field":"$request.action","eq":"create"},"then":{"effect":"allow"}},` +
			`{"key":"read","when":{"field":"$request.action","in":["get","list"]},"then":{"effect":"allow","fields":["note"]}},` +
			`{"key":"edit","when":{"field":"$request.action","in":["patch","update"]},"then":{"effect":"allow","fields":["note"]}}`
		seed := FixtureTables([]byte(`[{"name":"m-lanyard","resource":"lanyard","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` + rows + `]}}]`))
		a, ts := mk(t, []Interface{Lanyard{}}, seed)
		c, _, b := hdo(t, "POST", ts.URL+"/lanyards", `{"imm":42,"note":"n","memo":"secret"}`)
		if c != 201 {
			t.Fatalf("create a lanyard: %d %s", c, b)
		}
		one := ts.URL + "/lanyards/" + idOf(t, b)
		memo := func(what string) {
			t.Helper()
			var rec model.Record
			if err := a.store.View(t.Context(), func(tx model.Tx) (err error) {
				rec, _, err = tx.Get("lanyard", one[strings.LastIndex(one, "/")+1:])
				return err
			}); err != nil || rec["memo"] != "secret" {
				t.Errorf("%s: the stored memo is %v (%v), want secret", what, rec["memo"], err)
			}
		}
		rec, v := getMeter(t, one)
		if c, _, b := hdo(t, "PUT", one, putOf(rec, "note", `"m"`), "If-Match", v); c != 403 {
			t.Errorf("a PUT of what the GET showed, which leaves the hidden memo out: %d %s, want 403", c, b)
		}
		memo("the refused PUT")
		if c, _, b := hdo(t, "PATCH", one, `{"memo":"x"}`, "If-Match", v, "Content-Type", "application/merge-patch+json"); c != 403 {
			t.Errorf("a PATCH of memo: %d %s, want 403", c, b)
		}
		if c, _, b := hdo(t, "PATCH", one, `{"note":"m"}`, "If-Match", v, "Content-Type", "application/merge-patch+json"); c != 200 {
			t.Errorf("a PATCH of note that leaves the hidden memo out: %d %s, want 200", c, b)
		}
		memo("the PATCH of note")
	})
}

// Coupon holds a Secret pin and a z0-made digest code with its hint beside a plain title and note.
type Coupon struct{ Schema }

func (Coupon) Fields() []Field {
	return []Field{String("title").MaxLen(20), String("note").MaxLen(20).Optional(), String("pin").MaxLen(20).Optional().Secret(),
		String("code").Digest("c_"), String("hint").HintOf("code", 6)}
}

// MaskWrite: a replace keeps an unsent Secret or z0-made field (keepSecrets), so it does not change
// one the caller's mask hides. A coupon whose get row shows title and note and whose edit row lists note: the PUT of what the GET showed,
// with a new note, commits and keeps the stored pin, code and hint.
func TestAReplaceKeepsAHiddenSecretAndDigest(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		rows := `{"key":"create","when":{"field":"$request.action","eq":"create"},"then":{"effect":"allow"}},` +
			`{"key":"read","when":{"field":"$request.action","in":["get","list"]},"then":{"effect":"allow","fields":["title","note"]}},` +
			`{"key":"edit","when":{"field":"$request.action","in":["patch","update"]},"then":{"effect":"allow","fields":["note"]}}`
		seed := FixtureTables([]byte(`[{"name":"m-coupon","resource":"coupon","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` + rows + `]}}]`))
		f := newScoped(t, mk, []Interface{Coupon{}}, seed)
		const tok = "u|coupons:create coupons:read coupons:update"
		c, _, b := f.call(tok, "POST", "/coupons", `{"title":"t","note":"n","pin":"1234"}`)
		if c != 201 {
			t.Fatalf("create a coupon: %d %s", c, b)
		}
		id := idOf(t, b)
		rawSet(t, f.app, "coupon", "/coupons/"+id, map[string]any{"code": model.DigestHex("c_known"), "hint": "c_know"}) // as an activate leaves it
		stored := func() model.Record {
			t.Helper()
			var rec model.Record
			if err := f.app.store.Do(t.Context(), func(tx model.Tx) (err error) { // a write's read: the sealed pin opened
				rec, _, err = tx.Get("coupon", id)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			return rec
		}
		before := stored()
		c, _, b = f.call(tok, "GET", "/coupons/"+id, "")
		var rec map[string]any
		if err := json.Unmarshal([]byte(b), &rec); err != nil || c != 200 {
			t.Fatalf("GET a coupon: %d %s", c, b)
		}
		kept := []string{"pin", "code", "hint"}
		for _, name := range kept {
			if _, has := rec[name]; has {
				t.Fatalf("the GET shows the hidden %s: %s", name, b)
			}
		}
		if c, _, b := f.call(tok, "PUT", "/coupons/"+id, `{"title":"`+fmt.Sprint(rec["title"])+`","note":"n2"}`, "If-Match", `"`+fmt.Sprint(rec["version"])+`"`); c != 200 {
			t.Errorf("a PUT of what the GET showed with a new note, beside a hidden Secret and digest: %d %s, want 200", c, b)
		}
		after := stored()
		for _, name := range kept {
			if before[name] == nil || fmt.Sprint(after[name]) != fmt.Sprint(before[name]) {
				t.Errorf("the hidden %s after the PUT: %v, want %v", name, after[name], before[name])
			}
		}
		if after["note"] != "n2" {
			t.Errorf("the note after the PUT: %v, want n2", after["note"])
		}
	})
}

// Plaque is a Placard whose get row hides its edge: customer_id is write-only to its clients.
type Plaque struct{ Schema }

func (Plaque) Fields() []Field { return Placard{}.Fields() }
func (Plaque) Edges() []Edge   { return []Edge{To("customer", Customer{}).Optional()} }

// MaskWrite (ref_by_value_breaks; RefScope): for a Ref the caller's mask hides, the write changes it when the body names it.
// A PATCH that sends the stored target again asks the token's customers:read as one that names another target does, so a right and a wrong
// guess get one answer; with customers:read it commits, and a PATCH that leaves it out asks nothing. (A shown Ref sent again asks nothing:
// TestAnUnchangedReferenceOfAWriteAsksNoReadScope.)
func TestAHiddenReferenceNamedAgainAsksItsReadScope(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		seed := FixtureTables([]byte("[" + guardTable("plaque", `,"fields":["name"]`, `["create","patch","update"]`) + "," + guardTable("customer", "", `["create"]`) + "]"))
		f := newScoped(t, mk, []Interface{Customer{}, Plaque{}}, seed)
		var ids []string
		for _, name := range []string{"c", "o"} {
			_, _, b := f.call("admin|customers:create", "POST", "/customers", `{"name":"`+name+`"}`)
			ids = append(ids, idOf(t, b))
		}
		c, _, b := f.call("admin|plaques:create customers:read", "POST", "/plaques", `{"name":"p","customer_id":"`+ids[0]+`"}`)
		if c != 201 {
			t.Fatalf("the plaque: %d %s", c, b)
		}
		path := "/plaques/" + idOf(t, b)
		version := 1
		patch := func(tok, body string) (int, string) {
			c, _, b := f.call(tok, "PATCH", path, body, "If-Match", `"`+strconv.Itoa(version)+`"`, "Content-Type", "application/merge-patch+json")
			if c == 200 {
				version++
			}
			return c, b
		}
		var guesses []string
		for _, id := range ids {
			c, b := patch("u|plaques:patch", `{"customer_id":"`+id+`"}`)
			if c != 400 || !strings.Contains(b, `"unknown_reference"`) {
				t.Errorf("a PATCH that names the hidden Ref (%s), no customers:read: %d %s, want 400 unknown_reference", id, c, b)
			}
			guesses = append(guesses, b)
		}
		if guesses[0] != guesses[1] {
			t.Errorf("the right and the wrong guess of a hidden Ref answer apart: %s and %s", guesses[0], guesses[1])
		}
		if c, b := patch("u|plaques:patch customers:read", `{"customer_id":"`+ids[0]+`"}`); c != 200 {
			t.Errorf("a PATCH that names the hidden Ref, with customers:read: %d %s, want 200", c, b)
		}
		if c, b := patch("u|plaques:patch", `{"name":"n"}`); c != 200 {
			t.Errorf("a PATCH that leaves the hidden Ref out: %d %s, want 200", c, b)
		}
	})
}
