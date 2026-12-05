// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/decision"
	"github.com/agentum-cloud/z0/internal/model"
)

// tableJSON is one table of the format, as a version holds it; extra is the members it adds before the rows. A pseudo atom
// {"exists": "resource.ref", "where": [...]} in a row stands for the count of the related records, an input of the table, read with gte 1.
func tableJSON(extra string, rows ...string) string {
	var inputs []string
	lifted := liftExists(strings.Join(rows, ","), &inputs)
	if len(inputs) > 0 {
		extra += `"inputs":[` + strings.Join(inputs, ",") + `],`
	}
	return fmt.Sprintf(`{"hit":"PRIORITY",%s"outputs":%s,"rows":[%s]}`, extra, outputsJSON, lifted)
}

const outputsJSON = `[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}]`

func liftExists(rows string, inputs *[]string) string {
	for {
		at := strings.Index(rows, `{"exists":"`)
		if at < 0 {
			return rows
		}
		d := json.NewDecoder(strings.NewReader(rows[at:]))
		var x struct {
			Exists string
			Where  []json.RawMessage
		}
		if err := d.Decode(&x); err != nil {
			panic(err)
		}
		rel, ref, joined := strings.Cut(x.Exists, ".")
		if joined {
			x.Where = append([]json.RawMessage{json.RawMessage(`{"field":"` + ref + `","eq":{"ref":"$record.id"}}`)}, x.Where...)
		}
		where := x.Where[0]
		if len(x.Where) > 1 {
			where, _ = json.Marshal(map[string]any{"all": x.Where})
		}
		name := fmt.Sprintf("e%d", len(*inputs))
		*inputs = append(*inputs, fmt.Sprintf(`{"name":%q,"value":{"count":{"resource":%q,"where":%s}}}`, name, rel, where))
		rows = rows[:at] + fmt.Sprintf(`{"field":"$input.%s","gte":1}`, name) + rows[at+int(d.InputOffset()):]
	}
}

// rowJSON is a row: when is the atoms it asks all of (none: every request), extra the members of then beside the effect.
func rowJSON(key, effect, when string, extra ...string) string {
	if when != "" {
		when = `"when":{"all":[` + when + `]},`
	}
	e := ""
	for _, x := range extra {
		e += "," + x
	}
	return fmt.Sprintf(`{"key":%q,%s"then":{"effect":%q%s}}`, key, when, effect, e)
}

// seeded: a, b and c have a value in every field the rows test; d has none (every field NULL).
func seeded(t *testing.T) *world {
	w := newWorld(t, "memory")
	w.seed([]string{"ann", "bob", "cat", "ann"}, []string{
		`{"label":"a","status":"new","amount":1,"flag":true,"owner":"ann"}`,
		`{"label":"b","status":"open","amount":5,"flag":true,"owner":"bob"}`,
		`{"label":"c","status":"closed","amount":9,"flag":false}`,
		`{"label":"d"}`,
	})
	return w
}

func same(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if want == nil {
		want = []string{}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("%s: got %v, want %v", what, got, want)
	}
}

const (
	listAll = `{"field":"$request.action","eq":"list"}`
	anyList = `{"field":"$request.action","in":["list","get"]}`
)

// One plan per table, asked by request and list alike; no row that matches denies; a deny above an allow; the order of rows changes nothing.
func TestCompileNoMatchDeniesAndADenyBeatsAnAllowInAnyOrder(t *testing.T) {
	w := seeded(t)
	c := w.install(tableJSON("", rowJSON("get", "allow", `{"field":"$request.action","eq":"get"}`)))
	if c.Closed != "" {
		t.Fatalf("one plan for the table: %v", c.Closed)
	}
	same(t, "no allow row for list", w.visible("bob"), "403")
	w.install("")
	same(t, "no table", w.visible("bob"), "403")
	allow := rowJSON("all", "allow", anyList)
	deny := []string{rowJSON("closed", "deny", listAll+`,{"field":"status","eq":"closed"}`), rowJSON("amount", "deny", listAll+`,{"field":"amount","lt":2}`)}
	for _, doc := range []string{tableJSON("", append([]string{allow}, deny...)...), tableJSON("", append(deny, allow)...)} {
		w.install(doc)
		same(t, "deny above allow, NULL fires", w.visible("ann"), "b")
	}
}

// A NULL field fires every deny row that tests it and matches no allow row.
func TestCompileANullFieldFiresADenyRowAndFailsAnAllowRow(t *testing.T) {
	w := seeded(t)
	w.install(tableJSON("", rowJSON("all", "allow", listAll), rowJSON("open", "deny", listAll+`,{"field":"status","in":["open"]}`)))
	same(t, "deny on status", w.visible("ann"), "a", "c")
	w.install(tableJSON("", rowJSON("new", "allow", listAll+`,{"field":"status","eq":"new"}`)))
	same(t, "allow on status", w.visible("ann"), "a")
	w.install(tableJSON("", rowJSON("all", "allow", listAll), rowJSON("flag", "deny", listAll+`,{"field":"flag","ne":true}`)))
	same(t, "ne on a NULL boolean fires", w.visible("ann"), "a", "b")
}

// $actor.id with no actor is folded at compile time: an allow row that needs it is dropped, a deny row that tests it fires, and the
// shared compiler never sees an empty In.
func TestCompileTheActorIdWithNoActorIsFolded(t *testing.T) {
	w := seeded(t)
	w.install(tableJSON("", rowJSON("mine", "allow", listAll+`,{"field":"created_by","eq":{"ref":"$actor.id"}}`)))
	same(t, "ann", w.visible("ann"), "a", "d")
	same(t, "bob", w.visible("bob"), "b")
	same(t, "anonymous: the allow row needing the actor is dropped", w.visible(""), "403")
	w.install(tableJSON("", rowJSON("all", "allow", listAll), rowJSON("not-mine", "deny", listAll+`,{"field":"created_by","eq":{"ref":"$actor.id"}}`)))
	same(t, "ann sees what she did not create", w.visible("ann"), "b", "c")
	same(t, "anonymous: the deny row fires on the missing actor", w.visible(""), "403")
	w.install(tableJSON("", rowJSON("all", "allow", listAll), rowJSON("visitor", "deny", listAll+`,{"field":"$request.anonymous","eq":true}`)))
	same(t, "a request cell, judged once", w.visible("ann"), "a", "b", "c", "d")
	same(t, "a visitor", w.visible(""), "403")
}

func catalogueWith(w *world, edit func(*model.Resource)) decision.App {
	cat := decision.App{Resources: maps.Clone(w.cat.Resources), Scopes: w.cat.Scopes}
	r := cat.Resources["item"]
	r.Fields = slices.Clone(r.Fields)
	edit(&r)
	cat.Resources["item"] = r
	return cat
}

// without drops the field name of r.
func without(r *model.Resource, name string) {
	r.Fields = slices.DeleteFunc(r.Fields, func(f model.Field) bool { return f.Name == name })
}

// ne is the <> of the store, never an in over the domain of a catalogue: a record whose value the running catalogue no longer lists is
// still not "open", so the deny row holds on it.
func TestCompileNeIsNotExpandedOverACatalogue(t *testing.T) {
	w := seeded(t)
	doc := tableJSON("", rowJSON("all", "allow", listAll), rowJSON("not-open", "deny", listAll+`,{"field":"status","ne":"open"}`))
	w.install(doc)
	same(t, "running domain new, open, closed", w.visible("ann"), "b")
	old := catalogueWith(w, func(r *model.Resource) {
		i := slices.IndexFunc(r.Fields, func(f model.Field) bool { return f.Name == "status" })
		r.Fields[i].Enum = []string{"new", "open"}
	})
	w.installIn(old, doc)
	same(t, "a domain without closed", w.visible("ann"), "b")
}

// A name the running catalogue lacks closes the resource with a health line. A deny row on a field the catalogue lost still DENIES, an
// allow row on it matches nothing: nothing is let through for want of the field.
func TestCompileAFieldTheCatalogueLostClosesTheResource(t *testing.T) {
	w := seeded(t)
	lost := catalogueWith(w, func(r *model.Resource) { without(r, "status") })
	denyRow := rowJSON("closed", "deny", listAll+`,{"field":"status","eq":"closed"}`)
	allowRow := rowJSON("new", "allow", listAll+`,{"field":"status","eq":"new"}`)
	for name, doc := range map[string]string{
		"a deny row on the lost field":          tableJSON("", rowJSON("all", "allow", listAll), denyRow),
		"an allow row on it beside an open one": tableJSON("", rowJSON("all", "allow", listAll), allowRow),
		"an allow row on it alone":              tableJSON("", allowRow),
	} {
		c := w.installIn(lost, doc)
		if len(healthOf(c)) == 0 || !strings.HasPrefix(healthOf(c)[0], "closed: ") {
			t.Fatalf("%s: no health line: %v", name, healthOf(c))
		}
		for _, tok := range []string{"ann", "bot", ""} {
			same(t, name+" as "+tok, w.visible(tok), "403")
		}
	}
	// the same documents against the running catalogue are open
	if c := w.install(tableJSON("", rowJSON("all", "allow", listAll), denyRow)); len(healthOf(c)) != 0 {
		t.Fatalf("%v", healthOf(c))
	}
	for name, doc := range map[string]struct{ res, table string }{
		"an unknown resource": {"nothing", tableJSON("", rowJSON("all", "allow", listAll))},
		"an unknown action":   {"item", tableJSON("", rowJSON("all", "allow", `{"field":"$request.action","eq":"explode"}`))},
	} {
		if c := decision.PlanOf(w.cat, doc.res, []byte(doc.table)); c.Closed == "" {
			t.Fatalf("%s: no health line", name)
		}
	}
}

// Every answer carries the keys of the rows that decided it.
func TestCompileTheAnswerCarriesTheDecidingRowKeys(t *testing.T) {
	w := seeded(t)
	doc := checked(t, w.cat, "item", tableJSON("",
		rowJSON("k2", "allow", anyList), rowJSON("k1", "allow", listAll), rowJSON("agent", "deny", `{"field":"$request.kind","eq":"agent"}`)))
	c := decision.Compile(w.cat, w.cat.Resources["item"], doc)
	person := z0.Request{Resource: "item", Op: z0.OpList, Actor: "ann", Kind: z0.KindPerson}
	bot := z0.Request{Resource: "item", Op: z0.OpList, Actor: "bot", Kind: z0.KindAgent}
	if _, tr, _ := c.Decide(person, decision.Credential{}); !slices.Equal(tr.Allow, []string{"k1", "k2"}) || len(tr.Deny) != 0 {
		t.Fatalf("%+v", tr)
	}
	if _, tr, _ := c.Decide(bot, decision.Credential{}); !slices.Equal(tr.Deny, []string{"agent"}) {
		t.Fatalf("%+v", tr)
	}
	if a, err := doc.Eval(w.cat, nil, person, decision.Credential{}, nil); err != nil || !a.Allow || !slices.Equal(a.Rows, []string{"k1", "k2"}) {
		t.Fatalf("%+v %v", a, err)
	}
	if a, err := doc.Eval(w.cat, nil, bot, decision.Credential{}, nil); err != nil || a.Allow || !slices.Equal(a.Rows, []string{"agent"}) {
		t.Fatalf("%+v %v", a, err)
	}
}

// The writers are judged in Go, on a write of a resource that keeps writers: an empty writers set fires the deny row.
func TestCompileTheWritersCellIsJudgedInGoOnWritesOnly(t *testing.T) {
	cat := catalogue(t)
	doc := func(denyWhen string) decision.Table {
		return checked(t, cat, "order", tableJSON("",
			rowJSON("ok", "allow", `{"field":"$request.action","in":["pay","get"]}`), rowJSON("self", "deny", denyWhen)))
	}
	d := doc(`{"field":"$request.action","eq":"pay"},{"any":[{"field":"$request.writers","has":{"ref":"$actor.writer"}},{"field":"$request.writers","has":{"ref":"$actor.writer_via"}}]}`)
	c := decision.Compile(cat, cat.Resources["order"], d)
	if len(healthOf(c)) != 0 {
		t.Fatal(healthOf(c))
	}
	pay := func(actor, via string, writers ...z0.Author) z0.Request {
		return z0.Request{Resource: "order", Op: z0.OpUpdate, Move: "pay", Actor: actor, Via: via, Kind: z0.KindPerson, Writers: writers}
	}
	for name, r := range map[string]z0.Request{
		"the requester wrote it":       pay("mona", "", z0.Author{Actor: "mona"}),
		"the agent behind wrote it":    pay("bob", "mona", z0.Author{Actor: "mona"}),
		"a writer made it through bob": pay("mona", "", z0.Author{Actor: "clara", Via: "mona"}),
		"no recorded writer":           pay("mona", ""),
		"no requester":                 {Resource: "order", Op: z0.OpUpdate, Move: "pay", Writers: []z0.Author{{Actor: "clara"}}},
	} {
		a, err := d.Eval(cat, nil, r, decision.Credential{}, nil)
		_, tr, err2 := c.Decide(r, decision.Credential{})
		if err != nil || err2 != nil || a.Allow || !slices.Equal(a.Rows, []string{"self"}) || !slices.Equal(tr.Deny, []string{"self"}) {
			t.Fatalf("%s: %+v %+v %v %v", name, a, tr, err, err2)
		}
	}
	ok := pay("mona", "", z0.Author{Actor: "clara"})
	if a, _ := d.Eval(cat, nil, ok, decision.Credential{}, nil); !a.Allow || !slices.Equal(a.Rows, []string{"ok"}) {
		t.Fatalf("another writer: %+v", a)
	}
	if _, tr, _ := c.Decide(ok, decision.Credential{}); len(tr.Deny) != 0 || !slices.Equal(tr.Allow, []string{"ok"}) {
		t.Fatalf("%+v", tr)
	}
	if a, _ := d.Eval(cat, nil, z0.Request{Resource: "order", Op: z0.OpGet, Actor: "mona"}, decision.Credential{}, map[string]any{}); !a.Allow {
		t.Fatalf("a read carries no writers and the row does not fire: %+v", a)
	}
}

// a count of related records in an allow row; a table that compiles past the bounds closes the resource.
func TestCompileACountInAnAllowRowAndTheBoundsClose(t *testing.T) {
	cat := catalogue(t)
	build := func(effect string) *decision.Plan {
		return decision.PlanOf(cat, "order", []byte(tableJSON("",
			rowJSON("r", effect, `{"field":"$request.action","eq":"list"},{"exists":"membership.order_id","where":[{"field":"role","eq":"admin"}]}`))))
	}
	c := build("allow")
	_, tr, err := c.Decide(z0.Request{Resource: "order", Op: z0.OpList, Actor: "ann", Kind: z0.KindPerson}, decision.Credential{})
	if len(healthOf(c)) != 0 || err != nil || !slices.Equal(tr.Allow, []string{"r"}) {
		t.Fatalf("exists on an allow row: %v %+v %v", healthOf(c), tr, err)
	}
	var rows []string
	for i := range 41 { // an all (1) of an any (1) of 6 atoms each: 1 + 41*8 = 329 conditions for list
		rows = append(rows, rowJSON(fmt.Sprintf("r%d", i), "allow", listAll+`,{"any":[`+strings.TrimSuffix(strings.Repeat(`{"field":"amount","gt":0},`, 6), ",")+`]}`))
	}
	many := tableJSON("", rows...)
	if c := decision.PlanOf(w0(t).cat, "item", []byte(many)); len(healthOf(c)) == 0 {
		t.Fatal("41 rows compile to more than 327 conditions")
	}
}

func w0(t *testing.T) *world { return &world{t: t, cat: itemCatalogue(t)} }

// An allow row that names fields lets a patch touch those only; the keys of the deny rows are listed in order.
func TestCompileAnAllowRowNamesTheFieldsAPatchMayTouch(t *testing.T) {
	w := seeded(t)
	doc := checked(t, w.cat, "item", tableJSON("",
		rowJSON("label-only", "allow", `{"field":"$request.action","eq":"patch"}`, `"fields":["label"]`),
		rowJSON("z", "deny", `{"field":"$request.action","eq":"delete"}`), rowJSON("a", "deny", `{"field":"$request.action","eq":"delete"}`)))
	c := decision.Compile(w.cat, w.cat.Resources["item"], doc)
	old := map[string]any{"id": "x", "label": "a", "amount": json.Number("1")}
	patch := func(label string, amount json.Number) z0.Request {
		return z0.Request{Resource: "item", Op: z0.OpPatch, Actor: "ann", Kind: z0.KindPerson, Old: old, New: map[string]any{"id": "x", "label": label, "amount": amount}}
	}
	for name, r := range map[string]struct {
		req   z0.Request
		allow []string
	}{
		"the field the row names":      {patch("b", "1"), []string{"label-only"}},
		"a field it does not name":     {patch("a", "2"), nil},
		"both":                         {patch("b", "2"), nil},
		"a patch that changes nothing": {patch("a", "1"), []string{"label-only"}},
	} {
		_, tr, err := c.Decide(r.req, decision.Credential{})
		a, err2 := doc.Eval(w.cat, nil, r.req, decision.Credential{}, r.req.New)
		if err != nil || err2 != nil || !slices.Equal(tr.Allow, r.allow) || a.Allow != (r.allow != nil) {
			t.Fatalf("%s: %+v %+v %v %v", name, tr, a, err, err2)
		}
	}
	if _, tr, _ := c.Decide(z0.Request{Resource: "item", Op: z0.OpDelete, Actor: "ann", Kind: z0.KindPerson}, decision.Credential{}); !slices.Equal(tr.Deny, []string{"a", "z"}) {
		t.Fatalf("the keys come in order: %v", tr.Deny)
	}
}

// A reference to a field of the request is read as the actor id is: the record's flag is compared with whether the caller is a visitor.
func TestCompileAReferenceToTheRequestIsBound(t *testing.T) {
	w := seeded(t)
	w.install(tableJSON("", rowJSON("r", "allow", anyList+`,{"field":"flag","eq":{"ref":"$request.anonymous"}}`)))
	same(t, "a person: flag false", w.visible("ann"), "c")
	same(t, "a visitor: flag true", w.visible(""), "a", "b")
}

// A key the catalogue does not list that changes is a field no row names: the allow row that lists fields does not match (closed). A deny
// row has no fields to list (the decoder refuses them), so it never reads the change. A field the catalogue lost is such a key.
func TestCompileAChangedKeyTheCatalogueDoesNotListFailsClosed(t *testing.T) {
	w := seeded(t)
	doc := checked(t, w.cat, "item", tableJSON("", rowJSON("label-only", "allow", `{"field":"$request.action","eq":"patch"}`, `"fields":["label"]`)))
	old := map[string]any{"id": "x", "label": "a", "amount": json.Number("1")}
	patch := func(old, new map[string]any) z0.Request {
		return z0.Request{Resource: "item", Op: z0.OpPatch, Actor: "ann", Kind: z0.KindPerson, Old: old, New: new}
	}
	c := decision.Compile(w.cat, w.cat.Resources["item"], doc)
	for name, req := range map[string]struct {
		r     z0.Request
		allow bool
	}{
		"the named field only":      {patch(old, map[string]any{"id": "x", "label": "b", "amount": json.Number("1")}), true},
		"and an unlisted key added": {patch(old, map[string]any{"id": "x", "label": "b", "amount": json.Number("1"), "extra": "y"}), false},
		"an unlisted key removed":   {patch(map[string]any{"id": "x", "label": "a", "extra": "y"}, map[string]any{"id": "x", "label": "b"}), false},
		"a differently cased key":   {patch(map[string]any{"id": "x", "label": "a", "Label": "1"}, map[string]any{"id": "x", "label": "a", "Label": "2"}), false},
		"a stamp of z0's own":       {patch(map[string]any{"id": "x", "label": "a", "version": 1}, map[string]any{"id": "x", "label": "b", "version": 2}), true},
	} {
		_, tr, err := c.Decide(req.r, decision.Credential{})
		a, err2 := doc.Eval(w.cat, nil, req.r, decision.Credential{}, req.r.New)
		if err != nil || err2 != nil || (len(tr.Allow) == 1) != req.allow || a.Allow != req.allow {
			t.Fatalf("%s: %+v %+v %v %v", name, tr, a, err, err2)
		}
	}
	// a catalogue that lost `amount`: a write that changes it is a key no row names
	lost := catalogueWith(w, func(r *model.Resource) { without(r, "amount") })
	req := patch(old, map[string]any{"id": "x", "label": "a", "amount": json.Number("2")})
	if _, tr, _ := decision.Compile(lost, lost.Resources["item"], doc).Decide(req, decision.Credential{}); len(tr.Allow) != 0 {
		t.Fatalf("a changed field the catalogue lost matched a row that lists fields: %+v", tr)
	}
	if a, _ := doc.Eval(lost, nil, req, decision.Credential{}, req.New); a.Allow {
		t.Fatalf("Eval: %+v", a)
	}
}

// Eval reads a record in the Record form, as the store gives it.
func TestCompileEvalReadsTheRecordFormAndRefusesTheRest(t *testing.T) {
	cat := itemCatalogue(t)
	deny := checked(t, cat, "item", tableJSON("", rowJSON("all", "allow", listAll), rowJSON("big", "deny", listAll+`,{"field":"amount","gt":5}`)))
	allow := checked(t, cat, "item", tableJSON("", rowJSON("big", "allow", listAll+`,{"field":"amount","gte":5},{"field":"amount","lte":10}`)))
	req := z0.Request{Resource: "item", Op: z0.OpList, Actor: "ann", Kind: z0.KindPerson}
	for name, c := range map[string]struct {
		amount     any
		denied, ok bool // the deny row fires; the allow row matches
	}{
		"int":         {9, true, true},
		"int64":       {int64(9), true, true},
		"json.Number": {json.Number("9"), true, true},
		"a small int": {3, false, false},
		"NULL":        {nil, true, false},
	} {
		rec := map[string]any{"amount": c.amount}
		a, err := deny.Eval(cat, nil, req, decision.Credential{}, rec)
		b, err2 := allow.Eval(cat, nil, req, decision.Credential{}, rec)
		if err != nil || err2 != nil || a.Allow == c.denied || b.Allow != c.ok {
			t.Fatalf("%s: deny doc %+v, allow doc %+v %v %v", name, a, b, err, err2)
		}
	}
	// a value of another shape is no record of the store: an error and no answer, as z0.Match gives
	for _, v := range []any{uint16(9), float64(9), math.NaN(), "nine", true, []any{}, struct{}{}} {
		rec := map[string]any{"amount": v}
		a, err := deny.Eval(cat, nil, req, decision.Credential{}, rec)
		b, err2 := allow.Eval(cat, nil, req, decision.Credential{}, rec)
		if err == nil || err2 == nil || a.Allow || b.Allow {
			t.Fatalf("%T %v: deny doc %+v, allow doc %+v %v %v", v, v, a, b, err, err2)
		}
	}
}
