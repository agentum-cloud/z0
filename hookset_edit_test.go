// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// The tests of Lean L4c (z0-laws Z0laws/HookSetEdit.lean, H1 to H4): a HookSet field is no edit of the request. An action whose Hook
// changes one is asked of the rows as the action alone; no body writes one.

// A Casket is the law's witness: seal and code are HookSet, rewrap and retag have no Input, recode's Input is code. Its Hook re-seals on
// rewrap and retag, and retag changes the plain tag too. A create named w-create, w-patch or w-update writes seal through its Writer, on a
// new locker or on the one its tag names (H4).
type Casket struct{ Schema }

func (Casket) Fields() []Field {
	return []Field{String("name").MaxLen(20).Default(""), String("tag").MaxLen(40).Default(""), String("seal").MaxLen(20).HookSet().Default("s0"),
		String("code").MaxLen(20).Optional().HookSet()}
}
func (Casket) Actions() []Action {
	return []Action{Act("rewrap"), Act("retag"), Act("recode").Input("code")}
}
func (Casket) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if req.Action == "rewrap" || req.Action == "retag" {
			rec["seal"] = rec["seal"].(string) + "+"
		}
		if req.Action == "retag" {
			rec["tag"] = "t"
		}
		if req.Op != OpCreate {
			return nil
		}
		w, target := WriterFrom(ctx), rec["tag"].(string)
		switch rec["name"] {
		case "w-create":
			_, err := w.Create("casket", map[string]any{"seal": "forged"})
			return err
		case "w-patch":
			return w.Patch("casket", target, map[string]any{"seal": "forged"})
		case "w-update":
			return w.Update("casket", target, map[string]any{"name": "", "tag": "", "seal": "forged"})
		}
		return nil
	}
}

// lockerApp is an App of the lockers under rows.
func lockerApp(t *testing.T, rows string) *App {
	t.Helper()
	a, casketApp := pgNew(t, []Interface{Casket{}}, seedTables(table{Casket{}, rows})...)
	if casketApp != nil {
		t.Fatal(casketApp)
	}
	t.Cleanup(func() { a.Close() })
	return a
}

// noPatchRows deny a plain patch (the second ask of an action that carries another edit) and allow the rest.
const noPatchRows = `[{"key":"no-patch","when":{"field":"$request.action","eq":"patch"},"then":{"effect":"deny"}},` + allowRow + `]`

// H1 and H3: under rows that deny a patch, rewrap, whose Hook changes the HookSet seal alone, passes on its own row; retag, whose Hook
// changes the plain tag too, is asked as a patch and refused.
func TestH1H3AHookSetFieldIsNoEditOfTheRequest(t *testing.T) {
	t.Parallel()
	a := lockerApp(t, noPatchRows)
	c, b := asUser(a, "", "POST", "/caskets", `{}`)
	if c != 201 {
		t.Fatalf("create: %d %s", c, b)
	}
	id := idOf(t, b)
	if c, b := asUser(a, "", "POST", "/caskets/"+id+"/rewrap", `{}`, "If-Match", `"1"`); c != 200 || !strings.Contains(b, `"seal":"s0+"`) {
		t.Errorf("H1 rewrap: %d %s, want 200 with the seal the Hook made", c, b)
	}
	if c, b := asUser(a, "", "POST", "/caskets/"+id+"/retag", `{}`, "If-Match", `"2"`); c != 403 {
		t.Errorf("H3 retag: %d %s, want 403 (the patch row denies the tag)", c, b)
	}
}

// H2: a body naming a HookSet field with another value than the stored one is 400 generated on a create (any value), a patch, a replace
// and a batch item; the route of an action with an Input answers unknown_field for a HookSet field that is not one, generated for one
// that is (an action with no Input reads no body); a replace that repeats the stored value passes, and (verdict F4) a replace that leaves the field out keeps it, never its Default.
func TestH2NoBodyWritesAHookSetField(t *testing.T) {
	t.Parallel()
	a := lockerApp(t, "["+allowRow+"]")
	c, b := asUser(a, "", "POST", "/caskets", `{}`)
	if c != 201 {
		t.Fatalf("create: %d %s", c, b)
	}
	id := idOf(t, b)
	for _, s := range []struct{ what, method, path, body, code string }{
		{"create at the Default", "POST", "/caskets", `{"seal":"s0"}`, model.CodeGenerated},
		{"patch", "PATCH", "/caskets/" + id, `{"seal":"x"}`, model.CodeGenerated},
		{"replace", "PUT", "/caskets/" + id, `{"name":"a","tag":"","seal":"x"}`, model.CodeGenerated},
		{"batch item", "POST", "/batch", `{"operations":[{"resource":"caskets","op":"patch","id":"` + id + `","if_match":1,"body":{"seal":"x"}}]}`, model.CodeGenerated},
		{"recode naming seal", "POST", "/caskets/" + id + "/recode", `{"seal":"x"}`, model.CodeUnknownField}, // rewrap has no Input: its route reads no body
		{"recode naming its Input", "POST", "/caskets/" + id + "/recode", `{"code":"x"}`, model.CodeGenerated},
	} {
		if c, b := asUser(a, "", s.method, s.path, s.body, "If-Match", `"1"`); c == 200 || c == 201 || !strings.Contains(b, `"`+s.code+`"`) {
			t.Errorf("%s: %d %s, want a refusal %s", s.what, c, b, s.code)
		}
	}
	if c, b := asUser(a, "", "PUT", "/caskets/"+id, `{"name":"a","tag":"","seal":"s0"}`, "If-Match", `"1"`); c != 200 {
		t.Errorf("replace repeating the stored seal: %d %s, want 200", c, b)
	}
	if c, b := asUser(a, "", "POST", "/caskets/"+id+"/rewrap", `{}`, "If-Match", `"2"`); c != 200 {
		t.Fatalf("rewrap: %d %s", c, b)
	}
	if c, b := asUser(a, "", "PUT", "/caskets/"+id, `{"name":"b","tag":""}`, "If-Match", `"3"`); c != 200 || !strings.Contains(b, `"seal":"s0+"`) {
		t.Errorf("F4 replace leaving seal out: %d %s, want 200 with the seal kept", c, b)
	}
}

// H4: a Hook's Writer that names another record's HookSet field with a new value fails the outer write, and so does z0.Do.
func TestH4AWriterOrADoCannotWriteAHookSetField(t *testing.T) {
	t.Parallel()
	a := lockerApp(t, "["+allowRow+"]")
	ctx := a.Context(t.Context())
	var id string
	if err := Do(ctx, As(ann), func(tx Tx) error {
		rec, err := tx.Create("casket", map[string]any{})
		id, _ = rec["id"].(string)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"w-create", "w-patch", "w-update"} {
		if c, b := asUser(a, "", "POST", "/caskets", `{"name":"`+name+`","tag":"`+id+`"}`); c != 422 || !strings.Contains(b, "hook_refused") {
			t.Errorf("the Writer's %s: %d %s, want the outer write refused (422 hook_refused)", name, c, b)
		}
	}
	for what, f := range map[string]func(Tx) error{
		"create": func(tx Tx) error { _, err := tx.Create("casket", map[string]any{"seal": "x"}); return err },
		"patch":  func(tx Tx) error { _, err := tx.Patch("casket", id, map[string]any{"seal": "x"}); return err },
		"update": func(tx Tx) error {
			_, err := tx.Update("casket", id, map[string]any{"name": "", "tag": "", "seal": "x"})
			return err
		},
	} {
		if err := Do(ctx, As(ann), f); err == nil || !strings.Contains(err.Error(), "seal") {
			t.Errorf("z0.Do %s naming seal: %v, want an error on seal", what, err)
		}
	}
}

// A Tally has an action close and an action rebase, and none that leads to the Default: a patch claim alone is a good declaration for it
// (a Chore's reopen leads to the Default, so New asks {chore, create} too, S1).
type Tally struct{ Schema }

func (Tally) Fields() []Field {
	return []Field{String("ref").MaxLen(20).Default(""), Enum("stage").Values("open", "closed").Default("open")}
}
func (Tally) Actions() []Action {
	return []Action{Act("close").Sets("stage", "closed").From("open"), Act("rebase").Input("ref")}
}

func init() { rowsOf[reflect.TypeOf(Tally{})] = "[" + allowRow + "]" }

// Q-c2: a {tally, patch} claim takes every action of the resource, so each is Only for the effect too: ann's create born at close's To,
// or with rebase's Input, is refused.
func TestOnlyAPatchClaimGuardsTheEffectOfEveryAction(t *testing.T) {
	t.Parallel()
	_, o := WithHandler(Handler{Name: "tallies", Only: []Need{{"tally", OpPatch}}})
	w := worldOf(t, postgresApp, []Interface{Tally{}}, o, asAnnUnlessOwner)
	code, _, b := hdo(t, "POST", w.base+"/tallies", `{"stage":"closed"}`)
	wantBad(t, "ann's create born closed", code, b, model.CodeMoveRefused)
	code, _, b = hdo(t, "POST", w.base+"/tallies", `{"ref":"x"}`)
	wantBad(t, "ann's create with ref", code, b, model.CodeImmutable)
	if code, _, b := hdo(t, "POST", w.base+"/tallies", `{}`); code != 201 {
		t.Errorf("ann's create: %d %s, want 201", code, b)
	}
}
