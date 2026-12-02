// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

const itemCols = `[
 {"key":"action","title":"Action","source":"$request","field":"action"},
 {"key":"kind","title":"Kind","source":"$request","field":"kind"},
 {"key":"anon","title":"Anonymous","source":"$request","field":"anonymous"},
 {"key":"actor","title":"Actor","source":"$actor","field":"id"},
 {"key":"status","title":"Status","source":"record","field":"status"},
 {"key":"amount","title":"Amount","source":"record","field":"amount"},
 {"key":"flag","title":"Flag","source":"record","field":"flag"},
 {"key":"owner","title":"Owner","source":"record","field":"owner"},
 {"key":"by","title":"Created by","source":"record","field":"created_by"},
 {"key":"writers","title":"Writers","source":"$request","field":"writers"}]`

func tableJSON(resource, key, extra, columns string, rows ...string) string {
	return fmt.Sprintf(`{"key":%q,"title":"T","resource":%q,%s"columns":%s,"rows":[%s]}`, key, resource, extra, columns, strings.Join(rows, ","))
}

func rowJSON(key, effect, when string, extra ...string) string {
	e := ""
	for _, x := range extra {
		e += "," + x
	}
	return fmt.Sprintf(`{"key":%q,"title":"R","when":{%s},"effect":%q%s}`, key, when, effect, e)
}

func itemDoc(tables ...string) string {
	return fmt.Sprintf(`{"schema":1,"tables":[%s],"meta":%s}`, strings.Join(tables, ","), metaJSON)
}

func itemTable(key string, rows ...string) string {
	return tableJSON("item", key, "", itemCols, rows...)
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
	listAll = `"action":{"eq":"list"}`
	anyList = `"action":{"in":["list","get"]}`
)

// One Rule per resource, asked by request and list alike; no row that matches denies; a deny above an allow across every table; the
// order of tables and of rows changes nothing.
func TestCompileNoMatchDeniesAndADenyBeatsAnAllowInAnyOrder(t *testing.T) {
	w := seeded(t)
	c := w.install(itemDoc(itemTable("t", rowJSON("get", "allow", `"action":{"eq":"get"}`))))
	if len(c.Rules) != 1 || c.Rules["item"] == nil || len(c.Health) != 0 {
		t.Fatalf("one rule for the one resource the tables name: %v %v", c.Rules, c.Health)
	}
	same(t, "no allow row for list", w.visible("bob"), "403")
	w.install(itemDoc())
	same(t, "no table", w.visible("bob"), "403")
	allow := itemTable("allow", rowJSON("all", "allow", anyList))
	deny := itemTable("deny", rowJSON("closed", "deny", listAll+`,"status":{"eq":"closed"}`), rowJSON("amount", "deny", listAll+`,"amount":{"lt":2}`))
	for _, doc := range []string{itemDoc(allow, deny), itemDoc(deny, allow)} {
		w.install(doc)
		same(t, "deny above allow, NULL fires", w.visible("ann"), "b")
	}
}

// A NULL field fires every deny row that tests it and matches no allow row.
func TestCompileANullFieldFiresADenyRowAndFailsAnAllowRow(t *testing.T) {
	w := seeded(t)
	w.install(itemDoc(itemTable("t", rowJSON("all", "allow", listAll), rowJSON("open", "deny", listAll+`,"status":{"in":["open"]}`))))
	same(t, "deny on status", w.visible("ann"), "a", "c")
	w.install(itemDoc(itemTable("t", rowJSON("new", "allow", listAll+`,"status":{"eq":"new"}`))))
	same(t, "allow on status", w.visible("ann"), "a")
	w.install(itemDoc(itemTable("t", rowJSON("all", "allow", listAll), rowJSON("flag", "deny", listAll+`,"flag":{"ne":true}`))))
	same(t, "ne on a NULL boolean fires", w.visible("ann"), "a", "b")
}

// $actor.id with no actor is folded at compile time: an allow row that needs it is dropped, a deny row that tests it fires, and the
// shared compiler never sees an empty In.
func TestCompileTheActorIdWithNoActorIsFolded(t *testing.T) {
	w := seeded(t)
	w.install(itemDoc(itemTable("t", rowJSON("mine", "allow", listAll+`,"by":{"eq":{"ref":"$actor.id"}}`))))
	same(t, "ann", w.visible("ann"), "a", "d")
	same(t, "bob", w.visible("bob"), "b")
	same(t, "anonymous: the allow row needing the actor is dropped", w.visible(""), "403")
	w.install(itemDoc(itemTable("t", rowJSON("all", "allow", listAll), rowJSON("not-mine", "deny", listAll+`,"by":{"eq":{"ref":"$actor.id"}}`))))
	same(t, "ann sees what she did not create", w.visible("ann"), "b", "c")
	same(t, "anonymous: the deny row fires on the missing actor", w.visible(""), "403")
	w.install(itemDoc(itemTable("t", rowJSON("all", "allow", listAll), rowJSON("visitor", "deny", listAll+`,"anon":{"eq":true}`))))
	same(t, "a request cell, judged once", w.visible("ann"), "a", "b", "c", "d")
	same(t, "a visitor", w.visible(""), "403")
}

func catalogueWith(w *world, edit func(*Resource)) Catalogue {
	cat := maps.Clone(w.cat)
	r := cat["item"]
	r.Fields = maps.Clone(r.Fields)
	edit(&r)
	cat["item"] = r
	return cat
}

// ne is expanded over the domain of the RUNNING catalogue: the same document compiled against a catalogue that lists another domain
// denies another set.
func TestCompileNeIsExpandedOverTheRunningCatalogue(t *testing.T) {
	w := seeded(t)
	doc := itemDoc(itemTable("t", rowJSON("all", "allow", listAll), rowJSON("not-open", "deny", listAll+`,"status":{"ne":"open"}`)))
	w.install(doc)
	same(t, "running domain new, open, closed", w.visible("ann"), "b")
	old := catalogueWith(w, func(r *Resource) {
		f := r.Fields["status"]
		f.Enum = []string{"new", "open"}
		r.Fields["status"] = f
	})
	w.installIn(old, doc)
	same(t, "a domain without closed", w.visible("ann"), "b", "c")
}

// disabled and mode: audit change no decision; an audit row is named in the trace.
func TestCompileAuditAndDisabledDecideNothing(t *testing.T) {
	w := seeded(t)
	base := itemTable("t", rowJSON("all", "allow", listAll), rowJSON("closed", "deny", listAll+`,"status":{"eq":"closed"}`))
	w.install(itemDoc(base))
	want := w.visible("ann")
	extra := itemDoc(base,
		itemTable("audit", rowJSON("would", "deny", listAll)),
		itemTable("off", rowJSON("never", "deny", listAll)),
		itemTable("rows", rowJSON("quiet", "deny", listAll+`,"status":{"eq":"new"}`, `"mode":"audit"`), rowJSON("dead", "deny", listAll, `"disabled":true`)))
	extra = strings.Replace(extra, `"key":"audit","title":"T",`, `"key":"audit","title":"T","mode":"audit",`, 1)
	extra = strings.Replace(extra, `"key":"off","title":"T",`, `"key":"off","title":"T","disabled":true,`, 1)
	c := w.install(extra)
	same(t, "the same answer", w.visible("ann"), want...)
	_, tr, err := c.Decide(z0.Request{Resource: "item", Op: z0.OpList, Actor: "ann", Kind: z0.KindPerson})
	if err != nil || !slices.Equal(tr.Audit, []string{"quiet", "would"}) || !slices.Equal(tr.Deny, []string{"closed"}) || !slices.Equal(tr.Allow, []string{"all"}) {
		t.Fatalf("the audit rows are logged, never decide: %+v %v", tr, err)
	}
}

// A name the running catalogue lacks closes the resource with a health line. A deny row on a field the catalogue lost still DENIES, an
// allow row on it matches nothing: nothing is let through for want of the field.
func TestCompileAFieldTheCatalogueLostClosesTheResource(t *testing.T) {
	w := seeded(t)
	lost := catalogueWith(w, func(r *Resource) { delete(r.Fields, "status") })
	denyRow := rowJSON("closed", "deny", listAll+`,"status":{"eq":"closed"}`)
	allowRow := rowJSON("new", "allow", listAll+`,"status":{"eq":"new"}`)
	for name, doc := range map[string]string{
		"a deny row on the lost field":          itemDoc(itemTable("t", rowJSON("all", "allow", listAll), denyRow)),
		"an allow row on it beside an open one": itemDoc(itemTable("t", rowJSON("all", "allow", listAll), allowRow)),
		"an allow row on it alone":              itemDoc(itemTable("t", allowRow)),
	} {
		c := w.installIn(lost, doc)
		if len(c.Health) == 0 || !strings.HasPrefix(c.Health[0], "closed: ") {
			t.Fatalf("%s: no health line: %v", name, c.Health)
		}
		for _, tok := range []string{"ann", "bot", ""} {
			same(t, name+" as "+tok, w.visible(tok), "403")
		}
	}
	// the same documents against the running catalogue are open
	if c := w.install(itemDoc(itemTable("t", rowJSON("all", "allow", listAll), denyRow))); len(c.Health) != 0 {
		t.Fatalf("%v", c.Health)
	}
	for name, doc := range map[string]string{
		"an unknown resource": strings.Replace(itemDoc(itemTable("t", rowJSON("all", "allow", listAll))), `"resource":"item"`, `"resource":"nothing"`, 1),
		"an unknown action":   itemDoc(itemTable("t", rowJSON("all", "allow", `"action":{"eq":"explode"}`))),
	} {
		d, err := ParseDocument([]byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		if c := Compile(d, w.cat, ""); len(c.Health) == 0 {
			t.Fatalf("%s: no health line", name)
		}
	}
}

// A version whose stored catalogue hash is not the running one still compiles, with a health line; the cache is keyed by the version id.
func TestCompileAStaleCatalogueAndTheCacheByVersion(t *testing.T) {
	w := seeded(t)
	d, err := ParseDocument([]byte(itemDoc(itemTable("t", rowJSON("all", "allow", listAll)))))
	if err != nil {
		t.Fatal(err)
	}
	if c := Compile(d, w.cat, w.cat.Hash()); len(c.Health) != 0 {
		t.Fatalf("the hash it was checked against: %v", c.Health)
	}
	c := Compile(d, w.cat, "another")
	if !slices.Equal(c.Health, []string{StaleCatalogue}) || c.Rules["item"] == nil || c.CatalogueHash != w.cat.Hash() {
		t.Fatalf("a stale catalogue still compiles: %+v", c)
	}
	if h2 := catalogueWith(w, func(r *Resource) { delete(r.Fields, "label") }).Hash(); h2 == w.cat.Hash() {
		t.Fatal("the hash does not follow the catalogue")
	}
	var k Cache
	builds := 0
	build := func() (*Compiled, error) { builds++; return c, nil }
	for _, id := range []string{"v1", "v1", "v2", "v1"} {
		if _, err := k.Get(id, build); err != nil {
			t.Fatal(err)
		}
	}
	if builds != 2 {
		t.Fatalf("a version is compiled once: %d", builds)
	}
}

// Every answer carries the keys of the rows that decided it.
func TestCompileTheAnswerCarriesTheDecidingRowKeys(t *testing.T) {
	w := seeded(t)
	doc, err := ParseDocument([]byte(itemDoc(itemTable("t",
		rowJSON("k2", "allow", anyList), rowJSON("k1", "allow", listAll), rowJSON("agent", "deny", `"kind":{"eq":"agent"}`)))))
	if err != nil {
		t.Fatal(err)
	}
	c := Compile(doc, w.cat, "")
	person := z0.Request{Resource: "item", Op: z0.OpList, Actor: "ann", Kind: z0.KindPerson}
	bot := z0.Request{Resource: "item", Op: z0.OpList, Actor: "bot", Kind: z0.KindAgent}
	if _, tr, _ := c.Decide(person); !slices.Equal(tr.Allow, []string{"k1", "k2"}) || len(tr.Deny) != 0 {
		t.Fatalf("%+v", tr)
	}
	if _, tr, _ := c.Decide(bot); !slices.Equal(tr.Deny, []string{"agent"}) {
		t.Fatalf("%+v", tr)
	}
	if a, err := doc.Eval(w.cat, nil, person, nil); err != nil || !a.Allow || !slices.Equal(a.Rows, []string{"k1", "k2"}) {
		t.Fatalf("%+v %v", a, err)
	}
	if a, err := doc.Eval(w.cat, nil, bot, nil); err != nil || a.Allow || !slices.Equal(a.Rows, []string{"agent"}) {
		t.Fatalf("%+v %v", a, err)
	}
}

// The writers cell is judged in Go, on a write of a resource that keeps writers: an empty writers set fires the deny row, a row that tests it
// on a read closes the resource.
func TestCompileTheWritersCellIsJudgedInGoOnWritesOnly(t *testing.T) {
	cat := catalogue(t)
	wcols := `[{"key":"action","title":"A","source":"$request","field":"action"},{"key":"writers","title":"W","source":"$request","field":"writers"}]`
	doc := func(denyWhen string) Document {
		d, err := ParseDocument([]byte(fmt.Sprintf(`{"schema":1,"tables":[%s],"meta":%s}`, tableJSON("order", "t", "", wcols,
			rowJSON("ok", "allow", `"action":{"in":["pay","get"]}`), rowJSON("self", "deny", denyWhen)), metaJSON)))
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	d := doc(`"action":{"eq":"pay"},"writers":{"includes_actor":true}`)
	c := Compile(d, cat, "")
	if len(c.Health) != 0 {
		t.Fatal(c.Health)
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
		a, err := d.Eval(cat, nil, r, nil)
		_, tr, err2 := c.Decide(r)
		if err != nil || err2 != nil || a.Allow || !slices.Equal(a.Rows, []string{"self"}) || !slices.Equal(tr.Deny, []string{"self"}) {
			t.Fatalf("%s: %+v %+v %v %v", name, a, tr, err, err2)
		}
	}
	ok := pay("mona", "", z0.Author{Actor: "clara"})
	if a, _ := d.Eval(cat, nil, ok, nil); !a.Allow || !slices.Equal(a.Rows, []string{"ok"}) {
		t.Fatalf("another writer: %+v", a)
	}
	if _, tr, _ := c.Decide(ok); len(tr.Deny) != 0 || !slices.Equal(tr.Allow, []string{"ok"}) {
		t.Fatalf("%+v", tr)
	}
	if a, _ := d.Eval(cat, nil, z0.Request{Resource: "order", Op: z0.OpGet, Actor: "mona"}, map[string]any{}); !a.Allow {
		t.Fatalf("a read carries no writers and the row does not fire: %+v", a)
	}
	if c := Compile(doc(`"action":{"in":["get","list"]},"writers":{"includes_actor":true}`), cat, ""); len(c.Health) == 0 {
		t.Fatal("a writers cell on a read has no writers to read: the resource is closed")
	}
}

// exists is for allow rows; a deny row that reads data closes the resource; a table that compiles past the bounds closes it.
func TestCompileExistsOnAllowRowsOnlyAndTheBoundsClose(t *testing.T) {
	cat := catalogue(t)
	ecols := `[{"key":"action","title":"A","source":"$request","field":"action"},{"key":"m","title":"M","source":"exists","field":"membership.order_id"}]`
	build := func(effect string) *Compiled {
		d, err := ParseDocument([]byte(fmt.Sprintf(`{"schema":1,"tables":[%s],"meta":%s}`, tableJSON("order", "t", "", ecols,
			rowJSON("r", effect, `"action":{"eq":"list"},"m":{"exists":[{"field":"role","eq":"admin"}]}`)), metaJSON)))
		if err != nil {
			t.Fatal(err)
		}
		return Compile(d, cat, "")
	}
	c := build("allow")
	_, tr, err := c.Decide(z0.Request{Resource: "order", Op: z0.OpList, Actor: "ann", Kind: z0.KindPerson})
	if len(c.Health) != 0 || err != nil || !slices.Equal(tr.Allow, []string{"r"}) {
		t.Fatalf("exists on an allow row: %v %+v %v", c.Health, tr, err)
	}
	if c := build("deny"); len(c.Health) == 0 || !strings.Contains(c.Health[0], "closed") {
		t.Fatalf("exists on a deny row: %v", c.Health)
	}
	var rows []string
	for i := range 40 {
		rows = append(rows, rowJSON(fmt.Sprintf("r%d", i), "allow", listAll))
	}
	many := itemDoc(itemTable("a", rows[:20]...), itemTable("b", rows[20:]...))
	d, err := ParseDocument([]byte(many))
	if err != nil {
		t.Fatal(err)
	}
	if c := Compile(d, w0(t).cat, ""); len(c.Health) == 0 {
		t.Fatal("40 rows compile to more than 64 conditions")
	}
}

func w0(t *testing.T) *world { return &world{t: t, cat: itemCatalogue(t)} }

// An allow row that names fields lets a patch touch those only; the keys of the deny rows are listed in order.
func TestCompileAnAllowRowNamesTheFieldsAPatchMayTouch(t *testing.T) {
	w := seeded(t)
	doc, err := ParseDocument([]byte(itemDoc(itemTable("t",
		rowJSON("label-only", "allow", `"action":{"eq":"patch"}`, `"fields":["label"]`),
		rowJSON("z", "deny", `"action":{"eq":"delete"}`), rowJSON("a", "deny", `"action":{"eq":"delete"}`)))))
	if err != nil {
		t.Fatal(err)
	}
	c := Compile(doc, w.cat, "")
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
		_, tr, err := c.Decide(r.req)
		a, err2 := doc.Eval(w.cat, nil, r.req, r.req.New)
		if err != nil || err2 != nil || !slices.Equal(tr.Allow, r.allow) || a.Allow != (r.allow != nil) {
			t.Fatalf("%s: %+v %+v %v %v", name, tr, a, err, err2)
		}
	}
	if _, tr, _ := c.Decide(z0.Request{Resource: "item", Op: z0.OpDelete, Actor: "ann", Kind: z0.KindPerson}); !slices.Equal(tr.Deny, []string{"a", "z"}) {
		t.Fatalf("the keys come in order: %v", tr.Deny)
	}
}

// A reference to a field of the request is read as the actor id is: the record's flag is compared with whether the caller is a visitor.
func TestCompileAReferenceToTheRequestIsBound(t *testing.T) {
	w := seeded(t)
	w.install(itemDoc(itemTable("t", rowJSON("r", "allow", anyList+`,"flag":{"eq":{"ref":"$request.anonymous"}}`))))
	same(t, "a person: flag false", w.visible("ann"), "c")
	same(t, "a visitor: flag true", w.visible(""), "a", "b")
}

// A key the catalogue does not list that changes is a field no row names: the allow row that lists fields does not match (closed). A deny
// row has no fields to list (the decoder refuses them), so it never reads the change. A field the catalogue lost is such a key.
func TestCompileAChangedKeyTheCatalogueDoesNotListFailsClosed(t *testing.T) {
	w := seeded(t)
	doc, err := ParseDocument([]byte(itemDoc(itemTable("t", rowJSON("label-only", "allow", `"action":{"eq":"patch"}`, `"fields":["label"]`)))))
	if err != nil {
		t.Fatal(err)
	}
	old := map[string]any{"id": "x", "label": "a", "amount": json.Number("1")}
	patch := func(old, new map[string]any) z0.Request {
		return z0.Request{Resource: "item", Op: z0.OpPatch, Actor: "ann", Kind: z0.KindPerson, Old: old, New: new}
	}
	c := Compile(doc, w.cat, "")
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
		_, tr, err := c.Decide(req.r)
		a, err2 := doc.Eval(w.cat, nil, req.r, req.r.New)
		if err != nil || err2 != nil || (len(tr.Allow) == 1) != req.allow || a.Allow != req.allow {
			t.Fatalf("%s: %+v %+v %v %v", name, tr, a, err, err2)
		}
	}
	// a catalogue that lost `amount`: a write that changes it is a key no row names
	lost := catalogueWith(w, func(r *Resource) { delete(r.Fields, "amount") })
	req := patch(old, map[string]any{"id": "x", "label": "a", "amount": json.Number("2")})
	if _, tr, _ := Compile(doc, lost, "").Decide(req); len(tr.Allow) != 0 {
		t.Fatalf("a changed field the catalogue lost matched a row that lists fields: %+v", tr)
	}
	if a, _ := doc.Eval(lost, nil, req, req.New); a.Allow {
		t.Fatalf("Eval: %+v", a)
	}
}

// Check and compile count the conditions of a scope with ONE function: what the check accepts is not closed at run time, and a document one
// condition over is refused by both. A between is two conditions, an exists is itself and its where.
func TestCompileTheBoundsAreCountedOnceByCheckAndCompile(t *testing.T) {
	both := func(cat Catalogue, doc string) ([]string, error) {
		d, err := ParseDocument([]byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		return Compile(d, cat, "").Health, d.Validate(cat)
	}
	item := itemCatalogue(t)
	between := rowJSON("b", "allow", `"amount":{"between":[1,2]}`)
	var rows []string
	for i := range 20 {
		rows = append(rows, strings.Replace(between, `"key":"b"`, fmt.Sprintf(`"key":"b%d"`, i), 1))
	}
	// 2 + 20 rows of 1+2 + 1 row of 1+1 = 64
	if health, err := both(item, itemDoc(itemTable("t", append(rows, rowJSON("one", "allow", listAll))...))); err != nil || len(health) != 0 {
		t.Fatalf("64 conditions are within the bound: %v %v", err, health)
	}
	// one row more: 66
	health, err := both(item, itemDoc(itemTable("t", append(rows, rowJSON("one", "allow", listAll), rowJSON("two", "allow", listAll))...)))
	if err == nil || !strings.Contains(err.Error(), "compile to 66 conditions") || len(health) != 1 || !strings.Contains(health[0], "66") {
		t.Fatalf("66 are over: %v %v", err, health)
	}
	// a document of 4 rows of 11 between cells is 4*(1+22)+2 = 94 whichever way it is counted
	cat := catalogue(t)
	ecols := `[{"key":"action","title":"A","source":"$request","field":"action"},{"key":"m","title":"M","source":"exists","field":"membership.order_id"}]`
	exists := func(n int) string {
		var rs []string
		for i := range n {
			rs = append(rs, rowJSON(fmt.Sprintf("e%d", i), "allow", `"action":{"eq":"list"},"m":{"exists":[{"field":"role","eq":"admin"}]}`))
		}
		return fmt.Sprintf(`{"schema":1,"tables":[%s],"meta":%s}`, tableJSON("order", "t", "", ecols, rs...), metaJSON)
	}
	if health, err := both(cat, exists(8)); err != nil || len(health) != 0 { // 8 exists, 2 + 8*(1+1+2)
		t.Fatalf("8 exists are within the bound: %v %v", err, health)
	}
	if health, err := both(cat, exists(9)); err == nil || !strings.Contains(err.Error(), "9 exists") || len(health) != 1 {
		t.Fatalf("9 exists are over: %v %v", err, health)
	}
}

// not_in and ne are judged on the set the compile expands them to: the alias read is get and list, so a list that names every other action
// leaves nothing. The check refuses it at the cell, and a compile of it closes the resource.
func TestCompileAnEmptyComplementThroughTheReadAliasIsRefused(t *testing.T) {
	item := itemCatalogue(t)
	acts := slices.DeleteFunc(slices.Clone(item["item"].Actions), func(a string) bool { return a == "read" })
	list := func(except ...string) string {
		var q []string
		for _, a := range slices.DeleteFunc(slices.Clone(acts), func(a string) bool { return slices.Contains(except, a) }) {
			q = append(q, fmt.Sprintf("%q", a))
		}
		return "[" + strings.Join(q, ",") + "]"
	}
	for name, vals := range map[string]string{"every action but read": list(), "every action and read": strings.Replace(list(), "[", `["read",`, 1)} {
		d, err := ParseDocument([]byte(itemDoc(itemTable("t", rowJSON("d", "deny", `"action":{"not_in":`+vals+`}`)))))
		if err != nil {
			t.Fatal(err)
		}
		verr := d.Validate(item)
		var e *Error
		if !errors.As(verr, &e) || e.Faults[0].Pointer != "/tables/0/rows/0/when/action" || !strings.Contains(e.Faults[0].Detail, "complement is empty") {
			t.Fatalf("%s: %v", name, verr)
		}
		if h := Compile(d, item, "").Health; len(h) != 1 || !strings.Contains(h[0], "complement is empty") {
			t.Fatalf("%s: the compile of it is closed: %v", name, h)
		}
	}
	d, _ := ParseDocument([]byte(itemDoc(itemTable("t", rowJSON("d", "deny", `"action":{"not_in":`+list("update")+`}`)))))
	if err := d.Validate(item); err != nil { // update is left: the cell holds it
		t.Fatalf("%v", err)
	}
}

// The writers cell needs the actions of the row to be writes as the compile expands them, not only an eq or an in.
func TestCompileTheWritersCellAcceptsAnyActionCellThatExcludesTheReads(t *testing.T) {
	item := itemCatalogue(t)
	row := func(action string) string {
		return itemDoc(itemTable("t", rowJSON("w", "deny", action+`,"writers":{"includes_actor":true}`)))
	}
	for name, action := range map[string]string{
		"eq":                      `"action":{"eq":"update"}`,
		"in":                      `"action":{"in":["delete","submit"]}`,
		"not_in":                  `"action":{"not_in":["create","get","list","patch","read","update"]}`, // delete, restore, submit
		"ne":                      `"action":{"ne":"read"}`,                                              // includes create: refused
		"not_in with a read left": `"action":{"not_in":["update"]}`,
	} {
		d, err := ParseDocument([]byte(row(action)))
		if err != nil {
			t.Fatal(err)
		}
		verr, closed := d.Validate(item), len(Compile(d, item, "").Health) != 0
		if want := name == "ne" || name == "not_in with a read left"; (verr != nil) != want || closed != want {
			t.Fatalf("%s: %v %v", name, verr, closed)
		}
	}
}

// Eval reads every number a Go program holds and fails closed on what it cannot read: a value of a type it does not know is UNKNOWN, so a
// deny row fires on it and an allow row does not match.
func TestCompileEvalReadsGoNumbersAndFailsClosedOnTheRest(t *testing.T) {
	cat := itemCatalogue(t)
	deny, _ := ParseDocument([]byte(itemDoc(itemTable("t", rowJSON("all", "allow", listAll), rowJSON("big", "deny", listAll+`,"amount":{"gt":5}`)))))
	allow, _ := ParseDocument([]byte(itemDoc(itemTable("t", rowJSON("big", "allow", listAll+`,"amount":{"between":[5,10]}`)))))
	req := z0.Request{Resource: "item", Op: z0.OpList, Actor: "ann", Kind: z0.KindPerson}
	for name, c := range map[string]struct {
		amount     any
		denied, ok bool // the deny row fires; the allow row matches
	}{
		"int":              {9, true, true},
		"int64":            {int64(9), true, true},
		"uint16":           {uint16(9), true, true},
		"float64":          {float64(9), true, true},
		"float32":          {float32(9), true, true},
		"json.Number":      {json.Number("9"), true, true},
		"a decimal string": {"9.0", true, true},
		"a small int":      {3, false, false},
		"a small float":    {2.5, false, false},
		"a NaN":            {math.NaN(), true, false},
		"a list":           {[]any{}, true, false},
		"a struct":         {struct{}{}, true, false},
		"a word":           {"nine", true, false},
		"a bool":           {true, true, false},
	} {
		rec := map[string]any{"amount": c.amount}
		a, err := deny.Eval(cat, nil, req, rec)
		b, err2 := allow.Eval(cat, nil, req, rec)
		if err != nil || err2 != nil || a.Allow == c.denied || b.Allow != c.ok {
			t.Fatalf("%s: deny doc %+v, allow doc %+v %v %v", name, a, b, err, err2)
		}
	}
}

// The where of an exists is counted all the way down, nested any, all and exists included, by the same function the compile asks: what the
// check accepts at the limit is accepted by both, one over is refused by both, and a nesting deeper than a scope tree takes is refused too.
func TestCompileTheWhereOfAnExistsIsCountedAllTheWayDown(t *testing.T) {
	cat := catalogue(t)
	cols := `[{"key":"action","title":"A","source":"$request","field":"action"},
	 {"key":"m1","title":"M","source":"exists","field":"membership.order_id"},{"key":"m2","title":"M","source":"exists","field":"membership.order_id"}]`
	atom := `{"field":"role","eq":"admin"}`
	anyOf := func(n int) string { return `{"any":[` + strings.Repeat(atom+",", n-1) + atom + `]}` }
	doc := func(rows ...string) string {
		return fmt.Sprintf(`{"schema":1,"tables":[%s],"meta":%s}`, tableJSON("order", "t", "", cols, rows...), metaJSON)
	}
	both := func(text string) ([]string, error) {
		d, err := ParseDocument([]byte(text))
		if err != nil {
			t.Fatal(err)
		}
		return Compile(d, cat, "").Health, d.Validate(cat)
	}
	list := `"action":{"eq":"list"}`
	one := func(n int) string { return doc(rowJSON("r", "allow", list+`,"m1":{"exists":[`+anyOf(n)+`]}`)) }
	// 2 + the row 1 + its action cell 1 + the exists 1 + the any 1 + n atoms = n + 6
	if health, err := both(one(58)); err != nil || len(health) != 0 {
		t.Fatalf("64 conditions are within the bound: %v %v", err, health)
	}
	if health, err := both(one(59)); err == nil || !strings.Contains(err.Error(), "compile to 65 conditions") || len(health) != 1 {
		t.Fatalf("65 are over: %v %v", err, health)
	}
	two := doc(rowJSON("r", "allow", list+`,"m1":{"exists":[`+anyOf(40)+`]},"m2":{"exists":[`+anyOf(40)+`]}`))
	if health, err := both(two); err == nil || !strings.Contains(err.Error(), "compile to 88 conditions") || len(health) != 1 {
		t.Fatalf("two exists of an any of 40 atoms are 88, not 7: %v %v", err, health)
	}
	// Unless, Any, All and the Exists are four levels: what its where nests in an any goes to five when it holds an all
	deep := func(inner string) string {
		w := func(k string) string {
			return rowJSON(k, "allow", list+`,"m1":{"exists":[`+inner+`]}`)
		}
		return doc(w("r1"), w("r2"), rowJSON("d", "deny", `"action":{"eq":"delete"}`))
	}
	if health, err := both(deep(`{"any":[` + atom + `]}`)); err != nil || len(health) != 0 {
		t.Fatalf("four levels: %v %v", err, health)
	}
	if health, err := both(deep(`{"any":[{"all":[` + atom + `]}]}`)); err == nil || !strings.Contains(err.Error(), "nest 5 levels") || len(health) != 1 {
		t.Fatalf("five levels: %v %v", err, health)
	}
}
