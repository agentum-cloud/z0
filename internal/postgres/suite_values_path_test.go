// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

// The two lists, values and path. The tests are named after the laws and the controls of Z0laws.Cond3 and Z0laws.Path.

func ref(name, target string) model.Field {
	return model.Field{Name: name, Type: model.Ref, Target: target, Optional: true}
}

// second is an edge to a target that its resource points to already, or another does by the same name: its link needs a name.
func second(name, target, link string) model.Field {
	f := ref(name, target)
	f.Inverse = link
	return f
}

// scalars are a field of each kind a Store hands back in a form of its own.
func scalars() []model.Field {
	return []model.Field{
		{Name: "n", Type: model.Int, Optional: true}, {Name: "price", Type: model.Decimal, Precision: 8, Scale: 2, Optional: true},
		{Name: "day", Type: model.Date, Optional: true}, {Name: "at", Type: model.Time, Optional: true},
	}
}

// listResources: item is the record judged, folder has a self edge, link joins two groups.
var listResources = []model.Resource{
	{Name: "folder", Plural: "folders", Fields: []model.Field{ref("parent", "folder")}},
	{Name: "group", Plural: "groups"},
	{Name: "link", Plural: "links", Fields: []model.Field{ref("child", "group"), second("parent", "group", "child_links")}},
	{Name: "grant", Plural: "grants", Fields: append([]model.Field{ref("folder", "folder"), {Name: "who", Type: model.String, MaxLength: 5, Optional: true}}, scalars()...)},
	{Name: "item", Plural: "items", Fields: append([]model.Field{ref("folder", "folder"), second("other", "folder", "others"), ref("team", "group"), second("banned", "group", "bans")}, scalars()...)},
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
		slots[condition.ResourceSlot(r.Name)], peers[r.Name] = condition.Slot{Fields: fields}, r
	}
	slots[condition.Subject] = slots[condition.ResourceSlot("item")]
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
			if no, err = tx.List("item", q); err != nil {
				return err
			}
			// the same filter twice: every list is read twice, so computed once
			for _, c := range []struct {
				f    model.Where
				want []model.Record
			}{{f, yes}, {q.Filters[0], no}} {
				q.Filters = []model.Where{c.f, c.f}
				got, err := tx.List("item", q)
				if err != nil {
					return err
				}
				if !slices.EqualFunc(got, c.want, func(a, b model.Record) bool { return a["id"] == b["id"] }) {
					w.t.Errorf("%s: read twice the list is %v, read once %v", what, got, c.want)
				}
			}
			return nil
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

// runValuesPath holds a Store to the two lists.
func runValuesPath(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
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
		"ValuesKinds":   valuesKinds,
		"MatchStore":    listsMatchStore,
		"PathDepth":     pathDepth,
		"PathDown":      pathDown,
		"PathDownDepth": pathDownDepth,
		"DownReverses":  pathDownReverses,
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
	w.in("NULL in no grants", mineInput, "other", "mine", w.add("item", model.Record{}), model.TriFalse)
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

// The members of a values list come back in the form a record holds, of each kind: the get compares them in Go, the list in SQL. A
// condition document reads a list only against an id, a reference, an enum or an actor, so the filter is written by hand.
func valuesKinds(w *listWorld) {
	held := model.Record{"n": json.Number("7"), "price": "1.50", "day": "2026-01-02", "at": "2026-01-02T03:04:05Z"}
	other := model.Record{"n": json.Number("8"), "price": "1.51", "day": "2026-01-03", "at": "2026-01-02T03:04:06Z"}
	w.add("grant", maps.Clone(held))
	hit, miss := w.add("item", maps.Clone(held)), w.add("item", maps.Clone(other))
	for field, typ := range map[string]model.Type{"n": model.Decimal, "price": model.Decimal, "day": model.Date, "at": model.Time} {
		f := model.Where{Field: field, Type: typ, Cmp: model.In, Value: &model.Expr{Op: model.ExprValues, Type: typ, Resource: "grant", Field: field}}
		err := w.s.View(ctx, func(tx model.Tx) error {
			for _, c := range []struct {
				rec  model.Record
				want model.Tri
			}{{hit, model.TriTrue}, {miss, model.TriFalse}} {
				get, err := model.Eval(tx, f, c.rec)
				if err != nil {
					return err
				}
				if get != c.want {
					w.t.Errorf("%s: the get says %v, want %v", field, get, c.want)
				}
			}
			q := newest()
			for _, filters := range [][]model.Where{{f}, {f, f}} { // twice, the list is computed once
				q.Filters = filters
				got, err := tx.List("item", q)
				if err != nil {
					return err
				}
				if len(got) != 1 || got[0]["id"] != hit["id"] {
					w.t.Errorf("%s: the list of %d is %v", field, len(filters), got)
				}
			}
			return nil
		})
		if err != nil {
			w.t.Fatalf("%s: %v", field, err)
		}
	}
}

// listsMatchStore is the property of the lists over a join resource and more than one resource: random rows with empty fields, cycles
// and deletes, random lists and a condition over them, and the same three values from the get, the list and the plain Go judge.
func listsMatchStore(w *listWorld) {
	rng := rand.New(rand.NewPCG(7, 11)) // #nosec G404 -- a fixed seed: the documents must repeat
	one := func(xs ...string) string { return xs[rng.IntN(len(xs))] }
	pick := func(vals []any) any { return vals[rng.IntN(len(vals))] }
	fill := func(rec model.Record, field string, vals []any) {
		if v := pick(vals); v != nil {
			rec[field] = v
		}
	}
	nums := []any{nil, json.Number("1"), json.Number("2"), json.Number("3")}
	prices := []any{nil, "1.00", "2.00"}
	folders, groups := []any{nil}, []any{nil}
	var fs []model.Record
	for range 5 {
		f := w.add("folder", model.Record{})
		fs, folders, groups = append(fs, f), append(folders, f["id"]), append(groups, w.id("group", model.Record{}))
	}
	for i, f := range fs { // parents set afterwards, so a cycle may close
		fill(f, "parent", folders)
		if i%2 == 1 {
			f = deleted(f)
		}
		w.set("folder", f)
	}
	many := func(resource string, n int, row func(model.Record)) {
		for i := range n {
			rec := model.Record{}
			row(rec)
			rec = w.add(resource, rec)
			if i%4 == 3 {
				w.set(resource, deleted(rec))
			}
		}
	}
	many("link", 12, func(r model.Record) { fill(r, "child", groups); fill(r, "parent", groups) })
	many("grant", 10, func(r model.Record) {
		fill(r, "folder", folders)
		fill(r, "who", []any{nil, "u", "v"})
		fill(r, "n", nums)
		fill(r, "price", prices)
	})
	many("item", 20, func(r model.Record) {
		fill(r, "folder", folders)
		fill(r, "other", folders)
		fill(r, "team", groups)
		fill(r, "banned", groups)
		fill(r, "n", nums)
		fill(r, "price", prices)
	})
	rows := map[string][]model.Record{}
	for _, r := range listResources {
		rows[r.Name] = list(w.t, w.s, r.Name, model.Query{SortField: "created_at", SortType: model.Time, Limit: 100, IncludeDeleted: true})
	}
	tris := map[string]map[model.Tri]int{}
	for range 200 {
		where := func() string {
			return one(`{"field":"who","eq":"u"}`, `{"field":"who","ne":null}`, `{"field":"folder","eq":null}`, `{"field":"n","gt":{"ref":"$record.n"}}`)
		}
		key, edge := "child", "parent"
		if rng.IntN(3) == 0 {
			key, edge = edge, key
		}
		inputs := []string{
			`{"name":"n","value":{"ref":"$record.n"}}`,
			`{"name":"price","value":{"ref":"$record.price"}}`,
			fmt.Sprintf(`{"name":"mine","value":{"values":{"resource":"grant","field":"folder","where":%s}}}`, where()),
			fmt.Sprintf(`{"name":"up","value":{"path":{"resource":"folder","edge":"parent","from":{"ref":%q}}}}`, one("$record.folder", "$input.mine")),
			fmt.Sprintf(`{"name":"teams","value":{"path":{"resource":"link","key":%q,"edge":%q,"from":{"ref":%q}}}}`, key, edge, one("$record.team", "$record.banned")),
			fmt.Sprintf(`{"name":"nums","value":{"values":{"resource":"grant","field":%q,"where":%s}}}`, one("n", "price"),
				one(where(), `{"field":"folder","in":{"ref":"$input.up"}}`)),
			`{"name":"c","value":{"count":{"resource":"grant","where":{"field":"folder","not_in":{"ref":"$input.up"}}}}}`,
		}
		kind := one("mine", "up", "teams", "nums", "c")
		op := one("in", "not_in")
		var atom string
		switch kind {
		case "mine", "up":
			atom = fmt.Sprintf(`{"field":%q,%q:{"ref":"$input.%s"}}`, one("folder", "other"), op, kind)
		case "teams":
			atom = fmt.Sprintf(`{"field":%q,%q:{"ref":"$input.teams"}}`, one("team", "banned"), op)
		case "nums":
			atom = fmt.Sprintf(`{"field":"$input.%s",%q:{"ref":"$input.nums"}}`, one("n", "price"), op)
		case "c":
			atom = fmt.Sprintf(`{"field":"$input.c",%q:%d}`, one("eq", "gte"), rng.IntN(5))
		}
		doc := atom
		if rng.IntN(3) == 0 {
			doc = fmt.Sprintf(`{%q:[%s,{"field":"other","in":{"ref":"$input.up"}}]}`, one("any", "all"), atom)
		}
		in := "[" + strings.Join(inputs, ",") + "]"
		if tris[kind] == nil {
			tris[kind] = map[model.Tri]int{}
		}
		for _, v := range threeValuesOf(w.t, w.s, rows, "item", listFilter(w.t, in, doc), in+" "+doc) {
			tris[kind][v]++
		}
	}
	for kind, seen := range tris {
		if len(seen) != 3 {
			w.t.Errorf("the generator reached %v only with %s", seen, kind)
		}
	}
	if len(tris) != 5 {
		w.t.Errorf("the generator reached %v", tris)
	}
}
