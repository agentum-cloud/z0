// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/model"
)

// ---- only ----

// An Chore has a no-Enum action rebase and an Enum action close that a PATCH of its stage derives. The handler of the tests claims its
// create, rebase and close with Only; every table is allow-all, so only Only refuses (Lean only_write_by_handler, G15 to G17).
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

// A ChoreNote's Hook writes a chore through its Writer: mode "create" makes one, mode "close" patches the stage of target to closed, mode "replace" puts a whole record in its place.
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
		case "replace":
			return WriterFrom(ctx).Update("chore", rec["target"].(string), map[string]any{"body": "forged"})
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

// A Hook's Writer has no action, but its PATCH of the stage derives close, an Only action: judged by its action, it is refused.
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

// A Hook's Writer asks the table of the other resource, for a patch and for a whole record in its place: what the table does not allow is not written.
func TestAHookWritersChangeIsJudgedByTheTableOfItsRecord(t *testing.T) {
	t.Parallel()
	w, _ := onlyWorld(t, nil, owned, withOpenFlowRules())
	id := choreBy(t, w, As(ann))["id"].(string)
	activate(t, w.app, "", Chore{}, `[{"key":"look","when":{"field":"$request.action","in":["get","list","create"]},"then":{"effect":"allow"}}]`)
	for _, mode := range []string{"rebase", "replace"} {
		err := Do(w.app.Context(t.Context()), As(ann), create("chore_note", map[string]any{"mode": mode, "target": id}))
		var body, ref string
		if qerr := w.pool.QueryRow(t.Context(), `SELECT body, ref FROM chores WHERE id = $1`, id).Scan(&body, &ref); !errors.Is(err, ErrForbidden) || qerr != nil || body == "forged" || ref == "forged" {
			t.Errorf("ann's note whose Hook makes a %s: %v, the chore %q %q (%v), want ErrForbidden and no change", mode, err, body, ref, qerr)
		}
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

// Only on delete covers an erase (an erase is never easier than a delete): under the allow-all table a person's erase of the chore the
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

// G17: inside the handler's own Do an app Hook's Writer keeps the mark, so it can make an Only create. That is the
// app's own Go code running with the handler's authority, not a request's.
func TestAnAppHookInsideTheHandlersDoKeepsTheMarkForAnOnlyCreate(t *testing.T) {
	t.Parallel()
	w, h := onlyWorld(t, choreOnly)
	if err := Do(w.app.Context(t.Context()), AsHandler(h), create("chore_note", map[string]any{"mode": "create"})); err != nil || rowsIn(t, w.pool, "chores") != 1 {
		t.Errorf("the handler's note whose Hook creates a chore: %v (%d chores), want nil and one", err, rowsIn(t, w.pool, "chores"))
	}
}

// An Only action is no control a person is offered, and z0.Allowed answers no for it, but to its owner asking inside its own Do for the
// principal that Do acts for (ModuleWrite.only_owner_asks): then the rows judge it. In that Do for another principal, in a Do of AsHandler or As,
// and outside a Do it stays refused.
// Law: ModuleWrite.only_others_no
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

// A Bastion's create is claimed by the handler bastions (G19's tests). Its rows: the handler's mark; mfa-admin with a login of mfa; kind-admin as a
// person; age-admin with a login younger than five minutes. No row admits anyone else.
type Bastion struct{ Schema }

func (Bastion) Fields() []Field { return []Field{String("label").MaxLen(20).Default("")} }

func init() {
	rowsOf[reflect.TypeOf(Bastion{})] = `[{"key":"handler","when":{"field":"$request.handler","eq":"bastions"},"then":{"effect":"allow"}},` +
		`{"key":"mfa","when":{"all":[{"field":"$actor.id","eq":"mfa-admin"},{"field":"$request.amr","has":"mfa"}]},"then":{"effect":"allow"}},` +
		`{"key":"person","when":{"all":[{"field":"$actor.id","eq":"kind-admin"},{"field":"$request.kind","eq":"person"}]},"then":{"effect":"allow"}},` +
		`{"key":"fresh","when":{"all":[{"field":"$actor.id","eq":"age-admin"},{"field":"$request.auth_age","lt":300}]},"then":{"effect":"allow"}}]`
}

// G19 (ModuleWrite.only_owner_asks, only_others_no, owner_module_do_no): the owner's Allowed of its claimed create judges the principal the
// request's verifier gave, recorded by the Do of AsHandlerFor, never the claims the module passes; the Do's principal and the recorded one must
// both be who (actor, kind, via, and each login claim who carries); with nothing recorded the rows meet no login. Every other question is no.
// Law: ModuleWrite.only_owner_asks
// Law: ModuleWrite.only_others_no
// Law: ModuleWrite.owner_module_do_no
func TestTheOwnerJudgesTheVerifiedPrincipalNeverTheClaimsItPasses(t *testing.T) {
	t.Parallel()
	h, o := plugHandler(Handler{Name: "bastions", Only: []Need{{"bastion", OpCreate}}})
	w := worldOf(t, postgresApp, []Interface{Bastion{}}, o, asAnnUnlessOwner)
	base := w.app.Context(t.Context())
	request := func(p Principal) context.Context { return authConfig{}.into(base, p) } // as the edge's verifier puts p on a request
	create := Request{Resource: "bastion", Op: OpCreate, New: map[string]any{}}
	now := time.Now().Unix()
	mfa := map[string]any{"token_kind": "access", "amr": []string{"pwd", "otp", "mfa"}, "auth_time": now}
	pwd := map[string]any{"token_kind": "access", "amr": []string{"pwd"}, "auth_time": now}
	person := func(id string, claims map[string]any) Principal {
		return Principal{Actor: id, Kind: KindPerson, Claims: claims}
	}
	mfaOn, mfaOff, mfaBare := person("mfa-admin", mfa), person("mfa-admin", pwd), person("mfa-admin", nil)
	kindAdmin, ageAdmin := person("kind-admin", nil), person("age-admin", nil)
	agent := Principal{Actor: "kind-admin", Kind: KindAgent}
	viaBot := Principal{Actor: "kind-admin", Kind: KindPerson, Via: "bot"}
	bob := person("bob", pwd)
	ask := func(name string, ctx context.Context, a Authority, who Principal) error {
		t.Helper()
		var err error
		if derr := Do(ctx, a, func(tx Tx) error { err = Allowed(tx.Context(), create, who); return nil }); derr != nil {
			t.Fatalf("%s: the Do: %v", name, derr)
		}
		return err
	}
	for _, c := range []struct {
		name string
		ctx  context.Context
		auth Authority
		who  Principal
		ok   bool
	}{
		{"an admin who logged in with mfa", request(mfaOn), AsHandlerFor(h, mfaOn), mfaOn, true},
		{"an admin who logged in with mfa, asked with no claims", request(mfaOn), AsHandlerFor(h, mfaBare), mfaBare, true},
		{"an admin who logged in without mfa", request(mfaOff), AsHandlerFor(h, mfaOff), mfaOff, false},
		{"an admin who logged in without mfa, asked with no claims", request(mfaOff), AsHandlerFor(h, mfaBare), mfaBare, false},
		{"an admin who logged in without mfa, asked with fabricated mfa claims", request(mfaOff), AsHandlerFor(h, mfaOn), mfaOn, false},
		{"a Do off a request, asked with fabricated mfa claims", base, AsHandlerFor(h, mfaOn), mfaOn, false},
		{"a person's Do, asked as that person", base, AsHandlerFor(h, kindAdmin), kindAdmin, true},
		{"an agent's Do, asked as a person of the same actor", base, AsHandlerFor(h, agent), kindAdmin, false},
		{"a Do with a via, asked with none", base, AsHandlerFor(h, viaBot), kindAdmin, false},
		{"a Do for the admin started from bob's request", request(bob), AsHandlerFor(h, kindAdmin), kindAdmin, false},
		{"a Do for another admin started from an admitted request", request(mfaOn), AsHandlerFor(h, kindAdmin), kindAdmin, false},
		{"an admin who logged in with mfa, asked with another login", request(mfaOn), AsHandlerFor(h, mfaOff), mfaOff, false},
		{"a fresh login, recorded", request(person("age-admin", pwd)), AsHandlerFor(h, ageAdmin), ageAdmin, true},
		{"nothing recorded, asked with a fresh auth_time", base, AsHandlerFor(h, ageAdmin), person("age-admin", pwd), false},
		{"a row on the handler alone", base, AsHandlerFor(h, ann), ann, false},
		{"the owner's AsHandler Do", request(mfaOn), AsHandler(h), mfaOn, false},
		{"the admin's own As Do", request(mfaOn), As(mfaOn), mfaOn, false},
		{"the owner's Do, asked of another principal", request(mfaOn), AsHandlerFor(h, mfaOn), kindAdmin, false},
	} {
		if err := ask(c.name, c.ctx, c.auth, c.who); c.ok && err != nil || !c.ok && !errors.Is(err, ErrForbidden) {
			t.Errorf("%s: Allowed of the claimed create: %v, want allowed %v", c.name, err, c.ok)
		}
	}
	if err := Allowed(request(mfaOn), create, mfaOn); !errors.Is(err, ErrForbidden) {
		t.Errorf("the admin's plain request, no Do: %v, want ErrForbidden", err)
	}
	// the claims PrincipalFrom answers are a copy: a module that writes mfa into them changes nothing of the request its Do records
	ctx := request(mfaOff)
	forged, _ := PrincipalFrom(ctx)
	forged.Claims["amr"] = []string{"pwd", "otp", "mfa"}
	if err := ask("a forged copy of the request's principal", ctx, AsHandlerFor(h, forged), mfaBare); !errors.Is(err, ErrForbidden) {
		t.Errorf("an admin without mfa whose module wrote mfa into PrincipalFrom's claims: %v, want ErrForbidden", err)
	}
	// nor does one that writes mfa into the amr slice of the copy, in place
	ctx = request(person("mfa-admin", map[string]any{"token_kind": "access", "amr": []string{"pwd", "otp", "x"}, "auth_time": now}))
	inPlace, _ := PrincipalFrom(ctx)
	inPlace.Claims["amr"].([]string)[2] = "mfa"
	if again, _ := PrincipalFrom(ctx); !reflect.DeepEqual(again.Claims["amr"], []string{"pwd", "otp", "x"}) {
		t.Errorf("the request's amr after a write into the copy: %v, want [pwd otp x]", again.Claims["amr"])
	}
	if err := ask("a copy written in place", ctx, AsHandlerFor(h, inPlace), mfaBare); !errors.Is(err, ErrForbidden) {
		t.Errorf("an admin without mfa whose module wrote mfa into the amr of PrincipalFrom's claims: %v, want ErrForbidden", err)
	}
	// an AsHandlerFor whose context an As built records none (Do refuses it there; its authority would record nothing)
	if err := Do(request(mfaOn), As(mfaOn), func(tx Tx) error {
		actx, ok := AsHandlerFor(h, mfaOn).ctx(tx.Context())
		if rec, _ := actx.Value(recordedKey{}).(*Principal); !ok || rec != nil {
			t.Errorf("an AsHandlerFor under an As: %v, recorded %v, want none", ok, rec)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// PrincipalFrom answers deep copies: a write into a slice or a map of its Scopes, Audience or Claims, at any depth, changes nothing of the
// request, and a nil claim stays a nil claim.
func TestPrincipalFromAnswersDeepCopies(t *testing.T) {
	t.Parallel()
	given := func() Principal {
		return Principal{Actor: "ann", Kind: KindPerson, Scopes: []string{"a"}, Audience: []string{"https://x"}, Claims: map[string]any{
			"amr": []string{"pwd"}, "groups": []any{"g", []any{"h"}}, "ext": map[string]any{"m": map[string]any{"k": "v"}}, "none": nil}}
	}
	ctx := authConfig{}.into(t.Context(), given())
	p, ok := PrincipalFrom(ctx)
	if !ok || !reflect.DeepEqual(p, given()) {
		t.Fatalf("PrincipalFrom: %v %+v, want the principal given", ok, p)
	}
	p.Scopes[0], p.Audience[0] = "b", "https://y"
	p.Claims["amr"].([]string)[0] = "mfa"
	p.Claims["groups"].([]any)[1].([]any)[0] = "admin"
	p.Claims["ext"].(map[string]any)["m"].(map[string]any)["k"] = "w"
	if again, _ := PrincipalFrom(ctx); !reflect.DeepEqual(again, given()) {
		t.Errorf("the request's principal after writes into the copy: %+v, want the principal given", again)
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
		"patch alone":     {[]Need{{"chore", OpPatch}}, nil, "leads stage to its Default"},                         // reopen's To is the Default: the patch claim takes it, so create is needed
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

// Lean wf_activate_same_to, op_claim_kills_activate: the activate of a Digest resource is core's Only entry, so New refuses a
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

// ---- only_effect ----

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

// A Hunch has an Optional phase and a note; its reset leads the phase to the Default (an absent phase is kept, not changed).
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

// G19: ann's create born at close's To is refused as Strict; the handler's passes.
func TestOnlyG19ACreateBornAtAnOnlyActionsToIsRefused(t *testing.T) {
	t.Parallel()
	w, h := onlyWorld(t, choreNoCreate)
	code, _, b := hdo(t, "POST", w.base+"/chores", `{"stage":"closed"}`)
	wantBad(t, "ann's create born closed", code, b, model.CodeActionRefused)
	if rec := choreAs(t, w, AsHandler(h), map[string]any{"stage": "closed"}); rec["stage"] != "closed" {
		t.Errorf("the handler's create born closed: %v", rec)
	}
}

// G20: ann's PATCH of rebase's Input is refused as Immutable; the handler's Tx.Action passes.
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

// G22 and G26: New refuses another owner's or an unowned way to an Only action's effect, and an Only action to the Default without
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
		"To the Default":             {[]Need{{"twin", "reset"}, {"twin", "close"}, {"twin", "shut"}, {"twin", "set"}}, nil, "claim {\"twin\", create}"},
		"the create another's":       {[]Need{{"twin", "reset"}, {"twin", "close"}, {"twin", "shut"}, {"twin", "set"}}, []Need{{"twin", OpCreate}}, "claim {\"twin\", create}"},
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

// G23: in ann's request a Hook's Writer that changes rebase's Input is refused whole; inside the handler's Do a Hook-inner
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

// G26: ann's step from a stale value to the Default reset leads to is refused; her create sets an Only Input only to its Default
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

// G26 (the stale step): with {whim, create} and reset the handler's, ann's PATCH from a value no longer in the Enum to the Default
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

// An Any move of the field does not open the stale step: with {fad, create}, reset and set the handler's, ann's PATCH from a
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

// An absent phase: with {hunch, create} and reset the handler's and phase NULL, ann's PATCH of another field keeps the absent phase: 200,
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

// G30: null is not zero on a change: ann's PATCH of n from null to 0 is refused, and so is her PUT that turns the handler's 0 to null.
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
