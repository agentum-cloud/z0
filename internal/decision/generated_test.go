// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

// genUser is a user whose email_domain and score the database gives (Generated, as a trigger or a GeneratedAs gives them), with an action
// that names no field; plainUser is the same resource before a deploy made them Generated.
func genUser(generated bool) model.Resource {
	return model.Resource{Name: "user", Plural: "users", Actions: []model.Action{{Name: "suspend"}}, Fields: []model.Field{
		{Name: "email", Type: model.String}, {Name: "name", Type: model.String, Optional: true},
		{Name: "email_domain", Type: model.String, Optional: true, Generated: generated},
		{Name: "score", Type: model.Int, Optional: true, Generated: generated}}}
}

// genTable is a permission table of user with the inputs (none for "") and one deny row of condition when.
func genTable(inputs, when string) string {
	in := ""
	if inputs != "" {
		in = `"inputs":` + inputs + `,`
	}
	return `{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},` + in +
		`"rows":[{"key":"r","when":` + when + `,"then":{"effect":"deny"}}]}`
}

const evil = `"evil.example"`

// T1: a row that may judge a write and reads a Generated field is refused at save, code kind at /rows/0/when: the
// field bare at the top, $new.g, $record.g or $new.g as the field of an atom of an aggregate's where, through an input and an input of an
// input, for a create, a patch, an action, any write a NOT or an ne leaves open. $old.g, a get or list row, a delete row, and a bare g inside
// a where (a field of the rows read) are saved.
func TestARowReadingAGeneratedFieldOnAWriteIsRefusedAtSave(t *testing.T) {
	t.Parallel()
	cat := AppOf(model.Link([]model.Resource{genUser(true)}))
	on := func(action, atom string) string {
		return `{"all":[{"field":"$request.action","eq":"` + action + `"},` + atom + `]}`
	}
	countWhere := func(where string) string {
		return `[{"name":"n","value":{"count":{"resource":"user","where":` + where + `}}}]`
	}
	patchN := on("patch", `{"field":"$input.n","gt":0}`)
	for name, c := range map[string]struct{ inputs, when string }{
		"bare, on a create":          {"", on("create", `{"field":"email_domain","eq":`+evil+`}`)},
		"bare, on any write":         {"", `{"all":[{"field":"$request.action","ne":"get"},{"field":"email_domain","eq":` + evil + `}]}`},
		"bare, under a not":          {"", `{"not":{"any":[{"field":"$request.action","in":["get","list"]},{"field":"score","lt":1}]}}`},
		"bare, with no action named": {"", `{"field":"score","gt":1}`},
		"$new, on a patch":           {"", on("patch", `{"field":"$new.email_domain","eq":`+evil+`}`)},
		"$new as a value":            {"", on("update", `{"field":"name","eq":{"ref":"$new.email_domain"}}`)},
		"$new, on an action":         {"", on("suspend", `{"field":"$new.score","gt":1}`)},
		"through an input":           {`[{"name":"d","value":{"ref":"$new.email_domain"}}]`, on("patch", `{"field":"$input.d","eq":`+evil+`}`)},
		"through an input of an input": {`[{"name":"d","value":{"ref":"$new.email_domain"}},{"name":"e","value":{"concat":[{"ref":"$input.d"},"x"]}}]`,
			on("patch", `{"field":"$input.e","eq":`+evil+`}`)},
		"an atom's field $new in a where":    {countWhere(`{"field":"$new.email_domain","eq":` + evil + `}`), patchN},
		"an atom's field $record in a where": {countWhere(`{"field":"$record.email_domain","eq":` + evil + `}`), patchN},
		"a $record value in a where":         {countWhere(`{"field":"email","eq":{"ref":"$record.email_domain"}}`), patchN},
		"a $record value in a not of a where": {countWhere(`{"not":{"field":"name","eq":{"ref":"$record.email_domain"}}}`),
			on("create", `{"field":"$input.n","gt":0}`)},
	} {
		_, err := CheckDecisionTable(cat, "user", []byte(genTable(c.inputs, c.when)))
		ce, ok := err.(*condition.Error)
		if !ok || !strings.Contains(err.Error(), "Generated field") || !hasFault(ce, FaultKindMismatch, "/rows/0/when") {
			t.Errorf("%s: %v, want the refusal kind at /rows/0/when", name, err)
		}
	}
	for name, c := range map[string]struct{ inputs, when string }{
		"$old, on a patch":           {"", on("patch", `{"field":"$old.email_domain","eq":`+evil+`}`)},
		"an input of $old":           {`[{"name":"d","value":{"ref":"$old.email_domain"}}]`, on("patch", `{"field":"$input.d","eq":`+evil+`}`)},
		"a get or list row":          {"", `{"all":[{"field":"$request.action","in":["get","list"]},{"field":"email_domain","eq":` + evil + `}]}`},
		"a restore row":              {"", on("restore", `{"field":"score","gt":1}`)},
		"an erase row":               {"", on("erase", `{"field":"score","gt":1}`)},
		"a delete row":               {"", on("delete", `{"field":"email_domain","eq":`+evil+`}`)},
		"a bare name in a where":     {countWhere(`{"field":"email_domain","eq":` + evil + `}`), patchN},
		"a written field on a write": {`[{"name":"d","value":{"ref":"$new.email"}}]`, on("patch", `{"field":"$input.d","eq":`+evil+`}`)},
	} {
		if _, err := CheckDecisionTable(cat, "user", []byte(genTable(c.inputs, c.when))); err != nil {
			t.Errorf("%s: %v, want it saved", name, err)
		}
	}
}

// hasFault says e has a fault of code at ptr.
func hasFault(e *condition.Error, code, ptr string) bool {
	for _, f := range e.Faults {
		if f.Code == code && f.Field == ptr {
			return true
		}
	}
	return false
}

// T3: a table saved while the field was plain, in force when a deploy makes the field Generated, compiles to a closed plan with the
// reason, as a field the catalogue lost does: the resource is closed, never judged on a value the database gives after.
func TestAnInForceTableReadingANewGeneratedFieldClosesTheResource(t *testing.T) {
	t.Parallel()
	doc := genTable(`[{"name":"d","value":{"ref":"$new.email_domain"}}]`,
		`{"all":[{"field":"$request.action","eq":"patch"},{"any":[{"field":"$input.d","eq":`+evil+`},{"field":"email_domain","eq":`+evil+`}]}]}`)
	plain, gen := AppOf(model.Link([]model.Resource{genUser(false)})), AppOf(model.Link([]model.Resource{genUser(true)}))
	saved, err := CheckDecisionTable(plain, "user", []byte(doc))
	if err != nil {
		t.Fatalf("saved before the deploy: %v", err)
	}
	if p := Compile(plain, plain.Resources["user"], saved.Table); p.Closed != "" {
		t.Fatalf("before the deploy the plan is closed: %s", p.Closed)
	}
	p := Compile(gen, gen.Resources["user"], saved.Table)
	if !strings.Contains(p.Closed, "the row r") || !strings.Contains(p.Closed, "email_domain, a Generated field") {
		t.Fatalf("after the deploy: %q, want a closed plan that names the row and the field", p.Closed)
	}
	if p := PlanOf(gen, "user", []byte(doc)); p.Closed == "" {
		t.Fatal("the in-force table is open after the deploy")
	}
	if p := Compile(gen, gen.Resources["user"], Table{Resource: "user", Rows: []Row{{Key: "all", Then: Then{Effect: allow}}}}); p.Closed != "" {
		t.Fatalf("a row with no condition reads no field: %s", p.Closed)
	}
}

// actionIs is sound for the rows the scan lets through (Lean NoWrite): when it says a row cannot be true at a write, the row
// bound at that write is FALSE, never NULL, whatever the record holds, a NULL sibling included (all[action eq get, g gt 1] with g NULL).
func TestActionIsFalseMeansTheRowIsFalseNeverNull(t *testing.T) {
	t.Parallel()
	res := genUser(true)
	rec := map[string]any{"email": "a@b.example"} // score and email_domain NULL
	for _, when := range []string{
		`{"field":"$request.action","eq":"get"}`,
		`{"field":"$request.action","in":["get","list"]}`,
		`{"not":{"field":"$request.action","ne":"get"}}`,
		`{"any":[{"field":"$request.action","eq":"get"},{"field":"$request.action","eq":"list"}]}`,
		`{"all":[{"field":"$request.action","eq":"get"},{"field":"score","gt":1}]}`,
		`{"any":[{"all":[{"field":"score","gt":1},{"field":"$request.action","in":["list"]}]},{"not":{"field":"$request.action","ne":"get"}}]}`,
		`{"all":[{"not":{"field":"$request.action","eq":"patch"}},{"field":"email_domain","eq":"x"}]}`,
	} {
		n, err := condition.ParseNode([]byte(when))
		if err != nil {
			t.Fatal(err)
		}
		if may, _ := actionIs(&n, "patch"); may {
			t.Errorf("%s: actionIs says it may hold at a patch", when)
			continue
		}
		env := FactsOf(res, model.Request{Resource: "user", Op: model.OpPatch, At: time.Now(), Old: rec, New: rec}, Credential{}).env(res)
		inHand(env, res, rec)
		c, err := n.Bind(env)
		if v, constant := model.ConstOf(c); err != nil || !constant || v != model.TriFalse {
			t.Errorf("%s at a patch, its Generated fields NULL: %v %v, want FALSE", when, c, err)
		}
	}
}

// An atom of a where whose field is $record.f names the record judged, so its read is correlated: one
// no index narrows is refused (unindexed_read), never a warning, and a values list of it is no list a List binds once. The store's own check
// (model.Expr.Correlated) never bound such a list once, so no answer was wrong; the save let a read through that runs once a record.
func TestARecordFieldOfAWhereAtomMakesTheReadCorrelated(t *testing.T) {
	t.Parallel()
	cat := AppOf(model.Link([]model.Resource{genUser(false)}))
	var f faults
	warns, lists := checkReads(&f, cat, cat.Resources["user"], []byte(`[{"name":"n","value":{"count":{"resource":"user","where":{"field":"$record.name","eq":"x"}}}},`+
		`{"name":"v","value":{"values":{"resource":"user","field":"email","where":{"field":"$record.name","eq":"x"}}}},`+
		`{"name":"w","value":{"values":{"resource":"user","field":"email","where":{"field":"name","eq":"x"}}}},`+
		`{"name":"m","value":{"values":{"resource":"user","field":"email","where":{"field":"email","in":{"ref":"$input.v"}}}}}]`), "")
	if len(f) != 3 || f[0].Code != condition.FaultUnindexedRead || f[0].Field != "/inputs/0" || f[1].Field != "/inputs/1" || f[2].Field != "/inputs/3" {
		t.Errorf("the faults %v, want unindexed_read of the three correlated reads (m through v)", f)
	}
	if len(warns) != 1 || warns[0].Field != "/inputs/2" || lists["v"] || !lists["w"] || lists["m"] {
		t.Errorf("warns %v lists %v, want the uncorrelated read warned and listed alone", warns, lists)
	}
}

// The refusal of a read by no index names the field that needs one. Of a field that leads one already it says that its comparison does not narrow, how to write
// the read, and which other field would.
func TestTheRefusalOfAnUnindexedReadNamesWhatWouldHelp(t *testing.T) {
	t.Parallel()
	cat := AppOf(model.Link([]model.Resource{genUser(false)}))
	const turned, record = "A list by who asks, then the count", `{"field":"created_by","ne":{"ref":"$record.created_by"}}`
	for where, want := range map[string]struct{ says, not string }{
		`{"field":"name","eq":{"ref":"$record.name"}}`:                                     {`declare one, z0.Fields("name")`, turned},
		`{"all":[{"field":"id","in":{"ref":"$input.v"}},` + record + `]}`:                  {"id leads one, but `in` does not narrow", "z0.Fields"},
		`{"all":[{"field":"id","in":["a","b"]},` + record + `]}`:                           {"id leads one, but `in` does not narrow", "z0.Fields"},
		`{"all":[{"field":"id","ne":{"ref":"$record.id"}},{"field":"name","ne":"x"}]}`:     {"id leads one, but `ne` does not narrow", "z0.Fields"},
		`{"all":[{"field":"id","ne":{"ref":"$record.id"}},{"field":"name","eq":"x"}]}`:     {`; with z0.Fields("name") in Indexes() of user, name does`, "declare one"},
		`{"all":[{"field":"id","eq":null},` + record + `]}`:                                {"id leads one, but `eq` to null does not narrow", "z0.Fields"},
		`{"any":[{"field":"id","eq":{"ref":"$record.id"}},{"field":"name","eq":"x"}]}`:     {"by a field finds its records by no index", turned},
		`{"all":[{"field":"name","ne":{"ref":"$record.name"}},{"field":"name","eq":"x"}]}`: {`declare one, z0.Fields("name")`, turned},
	} {
		var f faults
		checkReads(&f, cat, cat.Resources["user"], []byte(`[{"name":"v","value":{"values":{"resource":"user","field":"id","where":{"field":"id","eq":{"ref":"$record.id"}}}}},`+
			`{"name":"n","value":{"count":{"resource":"user","where":`+where+`}}}]`), "")
		if len(f) != 1 || f[0].Code != condition.FaultUnindexedRead || f[0].Field != "/inputs/1" || !strings.Contains(f[0].Detail, want.says) || strings.Contains(f[0].Detail, want.not) {
			t.Errorf("%s: %+v\nwant one that says %q and not %q", where, f, want.says, want.not)
		}
		if len(f) == 1 && strings.Contains(f[0].Detail, turned) != strings.Contains(f[0].Detail, " leads one") { // the other way there is, for a count of each record alone
			t.Errorf("%s: %s", where, f[0].Detail)
		}
	}
	// one that runs once a request is warned of in the same words, but for the way that is there for a count of each record
	var f faults
	warns, _ := checkReads(&f, cat, cat.Resources["user"], []byte(`[{"name":"n","value":{"count":{"resource":"user","where":{"field":"id","in":["a","b"]}}}}]`), "")
	if len(f) != 0 || len(warns) != 1 || !strings.Contains(warns[0].Detail, "id leads one, but `in` does not narrow") || strings.Contains(warns[0].Detail, turned) {
		t.Errorf("a read that names no record judged: %v, warned %v", f, warns)
	}
}
