// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	fl "github.com/agentum-cloud/z0/internal/flow"
)

// An Chore has a no-Enum action rebase and an Enum action close that a PATCH of its stage derives. The handler of the tests claims its
// create, rebase and close with Only; every table is allow-all, so only Only refuses (Lean L4, only_write_by_handler, G15 to G17).
type Chore struct{ Schema }

func (Chore) Fields() []Field {
	return []Field{String("body").MaxLen(20).Default(""), String("ref").MaxLen(20).Default(""), Int("n").Optional(), Enum("stage").Values("open", "held", "closed").Default("open")}
}
func (Chore) Actions() []Action {
	return []Action{Act("rebase").Input("ref", "n"), Act("close").Sets("stage", "closed").From("open"), Act("reopen").Sets("stage", "open").From("closed")}
}

// A Chore's Hook closes the chore whose body says "hookclose" (G25: the effect is judged on the record after the Hook).
func (Chore) Hook() Hook {
	return func(_ context.Context, _ Request, rec map[string]any) error {
		if rec["body"] == "hookclose" {
			rec["stage"] = "closed"
		}
		return nil
	}
}

// A ChoreNote's Hook writes a chore through its Writer: mode "create" makes one, mode "close" patches the stage of target to closed.
type ChoreNote struct{ Schema }

func (ChoreNote) Fields() []Field {
	return []Field{String("mode").MaxLen(12).Default(""), String("target").MaxLen(40).Default("")}
}
func (ChoreNote) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if req.Op != OpCreate {
			return nil
		}
		switch rec["mode"] {
		case "create":
			_, err := WriterFrom(ctx).Create("chore", map[string]any{"body": "inner"})
			return err
		case "close":
			return WriterFrom(ctx).Patch("chore", rec["target"].(string), map[string]any{"stage": "closed"})
		case "rebase":
			return WriterFrom(ctx).Patch("chore", rec["target"].(string), map[string]any{"ref": "forged"})
		}
		return nil
	}
}

func init() {
	rowsOf[reflect.TypeOf(Chore{})] = "[" + allowRow + "]"
	rowsOf[reflect.TypeOf(ChoreNote{})] = "[" + allowRow + "]"
}

var choreOnly = []Need{{"chore", OpCreate}, {"chore", "rebase"}, {"chore", "close"}}

// onlyWorld is an App of the chores and their notes with the handler h, which claims choreOnly, and every request of a client ann's.
func onlyWorld(t *testing.T, only []Need, opts ...Option) (*flowWorld, Handler) {
	t.Helper()
	h, o := plugHandler(Handler{Name: "chores", Only: only})
	return worldOf(t, postgresApp, []Interface{Chore{}, ChoreNote{}}, append([]Option{o, asAnnUnlessOwner}, opts...)...), h
}

// choreBy is a chore made by the authority a.
func choreBy(t *testing.T, w *flowWorld, a Authority) map[string]any {
	t.Helper()
	var rec map[string]any
	if err := Do(w.app.Context(t.Context()), a, func(tx Tx) (err error) { rec, err = tx.Create("chore", map[string]any{}); return err }); err != nil {
		t.Fatalf("the handler's create: %v", err)
	}
	return rec
}

// A person's route to an Only action is 403 under the allow-all table.
func TestAPersonsRouteToAnOnlyActionIsForbidden(t *testing.T) {
	t.Parallel()
	w, h := onlyWorld(t, choreOnly)
	id := choreBy(t, w, AsHandler(h))["id"].(string)
	if code, _, b := hdo(t, "POST", w.base+"/chores/"+id+"/rebase", `{"ref":"x"}`, "If-Match", `"1"`); code != 403 {
		t.Errorf("ann's rebase: %d %s, want 403", code, b)
	}
	if code, _, b := hdo(t, "POST", w.base+"/chores", `{}`); code != 403 {
		t.Errorf("ann's create: %d %s, want 403", code, b)
	}
}

// z0.Do as a person makes neither an Only action nor an Only create.
func TestAnAsDoCannotMakeAnOnlyWrite(t *testing.T) {
	t.Parallel()
	w, h := onlyWorld(t, choreOnly)
	ctx := w.app.Context(t.Context())
	id := choreBy(t, w, AsHandler(h))["id"].(string)
	if err := Do(ctx, As(ann), func(tx Tx) error { _, err := tx.Action("chore", id, "rebase", map[string]any{"ref": "x"}); return err }); !errors.Is(err, ErrForbidden) {
		t.Errorf("ann's Do of rebase: %v, want ErrForbidden", err)
	}
	if err := Do(ctx, As(ann), create("chore", map[string]any{})); !errors.Is(err, ErrForbidden) || rowsIn(t, w.pool, "chores") != 1 {
		t.Errorf("ann's Do of a create: %v (%d chores), want ErrForbidden and the one chore", err, rowsIn(t, w.pool, "chores"))
	}
}

// The handler makes its Only writes, as itself and for a person.
func TestTheHandlersDoMakesItsOnlyWrites(t *testing.T) {
	t.Parallel()
	w, h := onlyWorld(t, choreOnly)
	for _, a := range []Authority{AsHandler(h), AsHandlerFor(h, ann)} {
		id := choreBy(t, w, a)["id"].(string)
		if err := Do(w.app.Context(t.Context()), a, func(tx Tx) error { _, err := tx.Action("chore", id, "rebase", map[string]any{"ref": "x"}); return err }); err != nil {
			t.Errorf("the handler's rebase: %v", err)
		}
	}
}

// A Hook of another resource, in a person's request, cannot create a chore through its Writer: the whole write is refused.
// A flow step that creates one is refused too: the run is an incident.
func TestAHookWriterAndAFlowStepCannotMakeAnOnlyCreate(t *testing.T) {
	t.Parallel()
	quickPoll(t)
	w, _ := onlyWorld(t, choreOnly, owned, withOpenFlowRules())
	if err := Do(w.app.Context(t.Context()), As(ann), create("chore_note", map[string]any{"mode": "create"})); !errors.Is(err, ErrForbidden) {
		t.Errorf("ann's note whose Hook creates a chore: %v, want ErrForbidden", err)
	}
	if n, m := rowsIn(t, w.pool, "chores"), rowsIn(t, w.pool, "chore_notes"); n != 0 || m != 0 {
		t.Errorf("%d chores and %d notes after the refusal, want none", n, m)
	}
	before := rowsIn(t, w.pool, "chores")
	fid, vid := w.flow("chores", `{"trigger":{"type":"chore_note.create"},"steps":[{"stepId":"make","operationId":"create_chore","requestBody":{"body":"run"}}]}`)
	w.activateVersion(vid)
	w.make("/chore_notes", `{}`)
	run := w.theRun(fid)
	if got := w.ends(run); got != fl.RunIncident || rowsIn(t, w.pool, "chores") != before {
		t.Errorf("the run that creates a chore: %s %v (%d chores, %d before), want an incident and none made", got, w.steps(run), rowsIn(t, w.pool, "chores"), before)
	}
}

// A Hook's Writer has no action, but its PATCH of the stage derives close, an Only action: judged by its action, it is refused (L4's F2).
func TestAHookWritersPatchThatDerivesAnOnlyActionIsRefused(t *testing.T) {
	t.Parallel()
	w, h := onlyWorld(t, choreOnly)
	id := choreBy(t, w, AsHandler(h))["id"].(string)
	err := Do(w.app.Context(t.Context()), As(ann), create("chore_note", map[string]any{"mode": "close", "target": id}))
	var stage string
	if qerr := w.pool.QueryRow(t.Context(), `SELECT stage FROM chores WHERE id = $1`, id).Scan(&stage); !errors.Is(err, ErrForbidden) || qerr != nil || stage != "open" {
		t.Errorf("ann's note whose Hook closes the chore: %v, the stage %q (%v), want ErrForbidden and open", err, stage, qerr)
	}
}

// Only on patch covers every action of the resource: a person's PATCH that derives close is 403 under the allow-all table (G15).
func TestAnOnlyPatchCoversADerivedAction(t *testing.T) {
	t.Parallel()
	w, h := onlyWorld(t, []Need{{"chore", OpPatch}, {"chore", OpCreate}})
	id := choreBy(t, w, AsHandler(h))["id"].(string)
	if code, _, b := hdo(t, "PATCH", w.base+"/chores/"+id, `{"stage":"closed"}`, "If-Match", `"1"`, "Content-Type", "application/merge-patch+json"); id == "" || code != 403 {
		t.Errorf("ann's PATCH that closes chore %q: %d %s, want 403", id, code, b)
	}
}

// Only on patch covers a PUT too: both modify the record, so one claim covers both, and a person's PUT is 403 under the allow-all table.
func TestAnOnlyPatchCoversAPut(t *testing.T) {
	t.Parallel()
	w, h := onlyWorld(t, []Need{{"chore", OpPatch}, {"chore", OpCreate}})
	id := choreBy(t, w, AsHandler(h))["id"].(string)
	if code, _, b := hdo(t, "PUT", w.base+"/chores/"+id, `{"body":"put","ref":"","stage":"open"}`, "If-Match", `"1"`, "Content-Type", "application/json"); id == "" || code != 403 {
		t.Errorf("ann's PUT of chore %q: %d %s, want 403", id, code, b)
	}
}

// Only on delete covers an erase (G4 M1: an erase is never easier than a delete): under the allow-all table a person's erase of the chore the
// handler deleted is 403, and so is a person's delete (the plugin's own pass erases it: TestKeepForIsTheOnlyDeleter).
func TestAnOnlyDeleteCoversAnErase(t *testing.T) {
	t.Parallel()
	w, h := onlyWorld(t, []Need{{"chore", OpCreate}, {"chore", OpDelete}})
	id := choreBy(t, w, AsHandler(h))["id"].(string)
	ctx := w.app.Context(t.Context())
	if code, _, b := hdo(t, "DELETE", w.base+"/chores/"+id, "", "If-Match", `"1"`); code != 403 {
		t.Fatalf("ann's delete: %d %s, want 403", code, b)
	}
	if err := Do(ctx, AsHandler(h), func(tx Tx) error { _, err := tx.Delete("chore", id); return err }); err != nil {
		t.Fatalf("the handler's delete: %v", err)
	}
	if code, b := erase(t, w.base, "chores", id, `"2"`); code != 403 {
		t.Errorf("ann's erase of the chore the handler deleted: %d %s, want 403", code, b)
	}
}

// The world line of L4 (G17): inside the handler's own Do an app Hook's Writer keeps the mark, so it can make an Only create. That is the
// app's own Go code running with the handler's authority, not a request's.
func TestAnAppHookInsideTheHandlersDoKeepsTheMarkForAnOnlyCreate(t *testing.T) {
	t.Parallel()
	w, h := onlyWorld(t, choreOnly)
	if err := Do(w.app.Context(t.Context()), AsHandler(h), create("chore_note", map[string]any{"mode": "create"})); err != nil || rowsIn(t, w.pool, "chores") != 1 {
		t.Errorf("the handler's note whose Hook creates a chore: %v (%d chores), want nil and one", err, rowsIn(t, w.pool, "chores"))
	}
}

// An Only action is no control a person is offered, and z0.Allowed answers no for it, but to its owner asking inside its own Do for the
// principal that Do acts for (Actions.only_owner_asks): then the rows judge it. In that Do for another principal, in a Do of AsHandler or As,
// and outside a Do it stays refused.
func TestAnOnlyActionIsNoControlAndAllowedSaysNo(t *testing.T) {
	t.Parallel()
	w, h := onlyWorld(t, choreOnly)
	rec := choreBy(t, w, AsHandler(h))
	id := rec["id"].(string)
	if code, _, b := hdo(t, "GET", w.base+"/chores/"+id, "", "Accept", "application/vnd.z0+json"); code != 200 || !strings.Contains(b, `"_controls"`) || strings.Contains(b, `"rebase"`) || strings.Contains(b, `"close"`) {
		t.Errorf("ann's GET: %d %s, want 200 with no rebase or close control", code, b)
	}
	ctx := w.app.Context(t.Context())
	rebase := Request{Resource: "chore", Op: OpPatch, Action: "rebase", Old: rec, New: rec}
	if err := Allowed(ctx, rebase, ann); !errors.Is(err, ErrForbidden) {
		t.Errorf("Allowed of ann's rebase: %v, want ErrForbidden", err)
	}
	other := Principal{Actor: "00000000-0000-4000-8000-0000000000b0", Kind: KindPerson}
	for name, c := range map[string]struct {
		auth Authority
		who  Principal
		ok   bool
	}{
		"the owner's Do for ann, ann":   {AsHandlerFor(h, ann), ann, true},
		"the owner's Do for ann, other": {AsHandlerFor(h, ann), other, false},
		"the owner's own Do, ann":       {AsHandler(h), ann, false},
		"ann's own Do, ann":             {As(ann), ann, false},
	} {
		var err error
		if derr := Do(ctx, c.auth, func(tx Tx) error { err = Allowed(tx.Context(), rebase, c.who); return nil }); derr != nil {
			t.Fatalf("%s: the Do: %v", name, derr)
		}
		if c.ok && err != nil || !c.ok && !errors.Is(err, ErrForbidden) {
			t.Errorf("%s: Allowed of the rebase: %v, want allowed %v", name, err, c.ok)
		}
	}
}

// New refuses an Only of no resource, of a name that is no write operation and no action, an entry claimed by two handlers, and an
// action of a resource whose patch or update another handler claims, and a patch and an update of one resource split between two handlers.
func TestWithHandlerRefusesABadOnly(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		a, b []Need
		want string
	}{
		"no resource":     {[]Need{{"nope", OpCreate}}, nil, "no resource of the app"},
		"no action":       {[]Need{{"chore", "nope"}}, nil, "neither a write operation nor an action"},
		"two owners":      {[]Need{{"chore", "rebase"}}, []Need{{"chore", "rebase"}}, "one entry has one owner"},
		"under the patch": {[]Need{{"chore", OpPatch}}, []Need{{"chore", "close"}}, "covers every action"},
		"under the put":   {[]Need{{"chore", OpUpdate}}, []Need{{"chore", "close"}}, "covers every action"},
		"put and patch":   {[]Need{{"chore", OpPatch}}, []Need{{"chore", OpUpdate}}, "one entry has one owner"},
		"core's resource": {[]Need{{"decision", "activate"}}, nil, `the resource "decision" is core's: no handler claims its actions`},
		"good":            {[]Need{{"chore", OpPatch}, {"chore", "close"}, {"chore", OpCreate}}, nil, ""},
		"patch alone":     {[]Need{{"chore", OpPatch}}, nil, "leads stage to its Default"},                         // reopen's To is the Default: the patch claim takes it, so create is needed (S1)
		"patch, create 2": {[]Need{{"chore", OpPatch}}, []Need{{"chore", OpCreate}}, "leads stage to its Default"}, // create by another handler is no help
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, a := plugHandler(Handler{Name: "one", Only: c.a})
			_, b := plugHandler(Handler{Name: "two", Only: c.b})
			_, err := pgNew(t, []Interface{Chore{}}, a, b)
			if (err == nil) != (c.want == "") || err != nil && !strings.Contains(err.Error(), c.want) {
				t.Errorf("New: %v, want %q", err, c.want)
			}
		})
	}
}

// ReleasedKey is a key with a second way to active (hold, then release).
type ReleasedKey struct{ Schema }

func (ReleasedKey) Fields() []Field {
	return []Field{String("name"), Enum("status").Values("pending", "active", "held").Default("pending").Strict(), String("token").Digest("p_")}
}
func (ReleasedKey) Actions() []Action {
	return []Action{Act("activate").Sets("status", "active").From("pending"), Act("hold").Sets("status", "held").From("pending"), Act("release").Sets("status", "active").From("held")}
}

// AnyKey is a key with a second way to active that names no To (a MoveAny of the field, beside the activate).
type AnyKey struct{ Schema }

func (AnyKey) Fields() []Field {
	return []Field{String("name"), Enum("status").Values("pending", "active", "held").Default("pending").Strict(), String("token").Digest("p_")}
}
func (AnyKey) Actions() []Action {
	return []Action{Act("activate").Sets("status", "active").From("pending"), Act("set").Sets("status")}
}

// Go-must (Lean L5 wf_activate_same_to, op_claim_kills_activate): the activate of a Digest resource is core's Only entry, so New refuses a
// handler's claim of the activate or of the patch of that resource, and another action that leads the activate's field to its To or takes
// any value of it. What is core's is said in resource words: no WithHandler, which the developer could not give the entry to.
func TestTheActivateIsCoresOnlyEntry(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		schema Interface
		only   []Need
		want   string
		core   bool // core's entry is the one said: the text names no WithHandler
	}{
		"a handler's activate":   {StatusKey{}, []Need{{"status_key", "activate"}}, "is core's: only the route of the activate", true},
		"a handler's patch":      {StatusKey{}, []Need{{"status_key", OpPatch}}, "its action activate is core's", true},
		"another way to active":  {ReleasedKey{}, nil, "the action release changes status as the action activate does", true},
		"a MoveAny of the field": {AnyKey{}, nil, "the action set changes status as the action activate does", true},
		"good":                   {StatusKey{}, nil, "", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, h := plugHandler(Handler{Name: "one", Only: c.only})
			_, err := pgNew(t, []Interface{c.schema}, h)
			if (err == nil) != (c.want == "") || err != nil && !strings.Contains(err.Error(), c.want) {
				t.Errorf("New: %v, want %q", err, c.want)
			}
			if err != nil && c.core && strings.Contains(err.Error(), "z0:core") {
				t.Errorf("New: %v, names core's owner string", err)
			}
		})
	}
}
