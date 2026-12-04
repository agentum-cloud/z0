// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package storetest

import (
	"slices"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

// The two lists, values and path. The tests are named after the laws and the controls of Z0laws.Cond3 and Z0laws.Path.

func ref(name, target string) model.Field {
	return model.Field{Name: name, Type: model.Ref, Target: target, Optional: true}
}

// listResources: item is the record judged, folder has a self edge, link joins two groups.
var listResources = []model.Resource{
	{Name: "folder", Plural: "folders", Fields: []model.Field{ref("parent", "folder")}},
	{Name: "group", Plural: "groups"},
	{Name: "link", Plural: "links", Fields: []model.Field{ref("child", "group"), ref("parent", "group")}},
	{Name: "grant", Plural: "grants", Fields: []model.Field{ref("folder", "folder"), {Name: "who", Type: model.String, MaxLength: 5, Optional: true}}},
	{Name: "item", Plural: "items", Fields: []model.Field{ref("folder", "folder"), ref("other", "folder"), ref("team", "group"), ref("banned", "group")}},
}

const (
	upInput   = `{"name":"up","value":{"path":{"resource":"folder","edge":"parent","from":{"ref":"$record.folder"}}}}`
	mineInput = `{"name":"mine","value":{"values":{"resource":"grant","field":"folder","where":{"field":"who","eq":"u"}}}}`
	teamInput = `{"name":"teams","value":{"path":{"resource":"link","key":"child","edge":"parent","from":{"ref":"$record.team"}}}}`
)

// listFilter is the filter of doc under inputs, the record judged an item.
func listFilter(t *testing.T, inputs, doc string) model.Where {
	t.Helper()
	slots := map[string]condition.Slot{}
	peers := map[string]model.Resource{}
	for _, r := range listResources {
		var fields []condition.Field
		for _, f := range r.Fields {
			fields = append(fields, condition.Field{Name: f.Name, Kind: model.Types[f.Type].Name, Target: f.Target})
		}
		slots[condition.ExistsSlot(r.Name)], peers[r.Name] = condition.Slot{Fields: fields}, r
	}
	slots[condition.Subject] = slots[condition.ExistsSlot("item")]
	decl := map[string][]condition.Field{}
	for name, s := range slots {
		decl[name] = s.Fields
	}
	in, err := condition.ParseInputs([]byte(inputs))
	if err != nil {
		t.Fatalf("%s: %v", inputs, err)
	}
	n, err := condition.ParseNode([]byte(doc))
	if err != nil {
		t.Fatalf("%s: %v", doc, err)
	}
	if err := n.Check(decl, in...); err != nil {
		t.Fatalf("%s %s: check: %v", inputs, doc, err)
	}
	c, err := n.Bind(condition.Env{At: time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC), Slots: slots, Inputs: in})
	if err != nil {
		t.Fatalf("%s %s: bind: %v", inputs, doc, err)
	}
	r := peers["item"]
	r.Peers = peers
	ws, err := r.Scope([]model.Cond{c})
	if err != nil {
		t.Fatalf("%s %s: scope: %v", inputs, doc, err)
	}
	return ws[0]
}

// listWorld is one store of listResources.
type listWorld struct {
	t *testing.T
	s model.Store
	n int
}

func (w *listWorld) add(resource string, rec model.Record) model.Record {
	w.n++
	return insert(w.t, w.s, resource, w.n, rec)
}

func (w *listWorld) id(resource string, rec model.Record) string {
	return w.add(resource, rec)["id"].(string)
}

func (w *listWorld) set(resource string, rec model.Record) {
	w.t.Helper()
	if err := update(w.s, resource, rec); err != nil {
		w.t.Fatal(err)
	}
}

// in judges `field in $input.<list>` and its not_in on rec: want is the value of the in, and the not_in is its Kleene negation. The
// get (Eval), the list (TRUE) and the list of the deny side of an Unless (FALSE) say the same.
func (w *listWorld) in(what, inputs, field, list string, rec model.Record, want model.Tri) {
	w.t.Helper()
	for op, want := range map[string]model.Tri{"in": want, "not_in": model.TriTrue - want} {
		f := listFilter(w.t, "["+inputs+"]", `{"field":"`+field+`","`+op+`":{"ref":"$input.`+list+`"}}`)
		var get model.Tri
		var yes, no []model.Record
		err := w.s.View(ctx, func(tx model.Tx) (err error) {
			if get, err = model.Eval(tx, f, rec); err != nil {
				return err
			}
			q := newest()
			q.Filters = []model.Where{f}
			if yes, err = tx.List("item", q); err != nil {
				return err
			}
			q.Filters = []model.Where{{Cmp: model.Unless, Sub: []model.Where{{Cmp: model.All}, f}}}
			no, err = tx.List("item", q)
			return err
		})
		if err != nil {
			w.t.Fatalf("%s %s: %v", what, op, err)
		}
		has := func(recs []model.Record) bool {
			return slices.ContainsFunc(recs, func(r model.Record) bool { return r["id"] == rec["id"] })
		}
		listed := model.TriUnknown
		switch {
		case has(yes):
			listed = model.TriTrue
		case has(no):
			listed = model.TriFalse
		}
		if get != want || listed != want || has(yes) && has(no) {
			w.t.Errorf("%s %s: the get says %v, the list %v, want %v", what, op, get, listed, want)
		}
	}
}

// RunValuesPath holds a Store to the two lists.
//
// ponytail: apart from Run until the PostgreSQL Store compiles them (story 15.4b P4); move the call into Run then.
func RunValuesPath(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
	for name, fn := range map[string]func(*listWorld){
		"FolderStory":   folderStory,
		"UnlinkBreaks":  unlinkBreaks,
		"CycleStops":    cycleStops,
		"EmptyFrom":     emptyFrom,
		"NullRowBreaks": nullRowBreaks,
		"ValuesUnknown": valuesUnknown,
		"PathFromList":  pathFromList,
		"PathFromFails": pathFromFails,
		"WhereReadsUp":  whereReadsUp,
	} {
		t.Run(name, func(t *testing.T) { fn(&listWorld{t: t, s: mk(t, listResources)}) })
	}
}

// chain is three folders, c under b under a.
func chain(w *listWorld) (a, b model.Record, c string) {
	a = w.add("folder", model.Record{})
	b = w.add("folder", model.Record{"parent": a["id"]})
	return a, b, w.id("folder", model.Record{"parent": b["id"]})
}

// A soft-deleted folder does not cut a self edge: what is above it is still above.
func folderStory(w *listWorld) {
	a, b, c := chain(w)
	other := w.id("folder", model.Record{})
	under := w.add("item", model.Record{"folder": c, "other": a["id"]})
	beside := w.add("item", model.Record{"folder": c, "other": other})
	self := w.add("item", model.Record{"folder": c, "other": c})
	w.set("folder", deleted(b))
	w.in("above a deleted folder", upInput, "other", "up", under, model.TriTrue)
	w.in("not above", upInput, "other", "up", beside, model.TriFalse)
	w.in("the from itself", upInput, "other", "up", self, model.TriTrue)
}

// Unlinking removes the link row, and with it what came through it.
func unlinkBreaks(w *listWorld) {
	g1, g2, g3 := w.id("group", model.Record{}), w.id("group", model.Record{}), w.id("group", model.Record{})
	w.add("link", model.Record{"child": g1, "parent": g2})
	link := w.add("link", model.Record{"child": g2, "parent": g3})
	w.add("link", model.Record{"child": g3}) // a row with an empty end is no edge
	rec := w.add("item", model.Record{"team": g1, "banned": g3})
	down := w.add("item", model.Record{"team": g3, "banned": g1})
	w.in("linked", teamInput, "banned", "teams", rec, model.TriTrue)
	w.in("an edge has one direction", teamInput, "banned", "teams", down, model.TriFalse)
	w.set("link", deleted(link))
	w.in("unlinked", teamInput, "banned", "teams", rec, model.TriFalse)
}

func cycleStops(w *listWorld) {
	a := w.add("folder", model.Record{})
	b := w.id("folder", model.Record{"parent": a["id"]})
	a["parent"] = b
	w.set("folder", a)
	out := w.id("folder", model.Record{})
	w.in("in the cycle", upInput, "other", "up", w.add("item", model.Record{"folder": b, "other": a["id"]}), model.TriTrue)
	w.in("outside it", upInput, "other", "up", w.add("item", model.Record{"folder": b, "other": out}), model.TriFalse)
}

// An empty from is the empty list, which holds nothing, a NULL included; a NULL against a list with members is unknown.
func emptyFrom(w *listWorld) {
	a := w.id("folder", model.Record{})
	w.in("an empty from", upInput, "other", "up", w.add("item", model.Record{"other": a}), model.TriFalse)
	w.in("NULL in nothing", upInput, "other", "up", w.add("item", model.Record{}), model.TriFalse)
	w.in("NULL in a list", upInput, "other", "up", w.add("item", model.Record{"folder": a}), model.TriUnknown)
}

// values holds the non-empty field of the live rows its where keeps: a NULL there would make every not_in unknown.
func nullRowBreaks(w *listWorld) {
	a, b, c := w.id("folder", model.Record{}), w.add("folder", model.Record{}), w.id("folder", model.Record{})
	w.add("grant", model.Record{"folder": a, "who": "u"})
	w.add("grant", model.Record{"who": "u"})
	w.add("grant", model.Record{"folder": c, "who": "v"})
	gone := w.add("grant", model.Record{"folder": b["id"], "who": "u"})
	w.set("grant", deleted(gone))
	w.in("granted", mineInput, "other", "mine", w.add("item", model.Record{"other": a}), model.TriTrue)
	w.in("another's grant", mineInput, "other", "mine", w.add("item", model.Record{"other": c}), model.TriFalse)
	w.in("a deleted grant", mineInput, "other", "mine", w.add("item", model.Record{"other": b["id"]}), model.TriFalse)
}

// One row whose where is neither TRUE nor FALSE, and the list cannot be computed.
func valuesUnknown(w *listWorld) {
	a := w.id("folder", model.Record{})
	rec := w.add("item", model.Record{"folder": a, "other": a})
	w.add("grant", model.Record{"folder": a, "who": "u"})
	w.add("grant", model.Record{"folder": a})
	w.in("a row with no who", mineInput, "other", "mine", rec, model.TriUnknown)
}

const fromMine = `{"name":"up","value":{"path":{"resource":"folder","edge":"parent","from":{"ref":"$input.mine"}}}}`

// A path from a list holds every member and what is above each.
func pathFromList(w *listWorld) {
	a, _, c := chain(w)
	out := w.id("folder", model.Record{})
	w.add("grant", model.Record{"folder": c, "who": "u"})
	w.in("above a granted one", mineInput+","+fromMine, "other", "up", w.add("item", model.Record{"other": a["id"]}), model.TriTrue)
	w.in("above none", mineInput+","+fromMine, "other", "up", w.add("item", model.Record{"other": out}), model.TriFalse)
}

// A from that cannot be computed makes the path not computable, never empty.
func pathFromFails(w *listWorld) {
	a := w.id("folder", model.Record{})
	w.add("grant", model.Record{"folder": a})
	rec := w.add("item", model.Record{"other": a})
	w.in("from a list", mineInput+","+fromMine, "other", "up", rec, model.TriUnknown)
	err := w.s.View(ctx, func(tx model.Tx) error {
		members, ok, err := tx.Members(&model.Expr{Op: model.ExprPath, Type: model.Ref, Resource: "folder", Field: "parent", Args: []*model.Expr{{Op: model.ExprFail}}})
		if ok || len(members) != 0 {
			w.t.Errorf("from a value: %v %v", members, ok)
		}
		return err
	})
	if err != nil {
		w.t.Fatal(err)
	}
}

// A list inside the where of another reads the record judged.
func whereReadsUp(w *listWorld) {
	a, _, c := chain(w)
	out, mark := w.id("folder", model.Record{}), w.id("folder", model.Record{})
	w.add("grant", model.Record{"folder": a["id"]})
	w.add("grant", model.Record{"folder": out})
	granted := upInput + `,{"name":"hit","value":{"values":{"resource":"grant","field":"folder","where":{"field":"folder","in":{"ref":"$input.up"}}}}}`
	w.in("a grant above the folder", granted, "other", "hit", w.add("item", model.Record{"folder": c, "other": a["id"]}), model.TriTrue)
	w.in("no grant above it", granted, "other", "hit", w.add("item", model.Record{"folder": mark, "other": a["id"]}), model.TriFalse)
}
