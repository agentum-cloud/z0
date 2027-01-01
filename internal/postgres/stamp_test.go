// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/pgtest"
)

// Who wrote a record (created_by, a text) beside the ids of people (an edge, a uuid), either way round. The tests are named after the laws of
// Z0laws.Intersects, "A stamp and a list of references".

const (
	idAna = "6b1a0f0e-0000-4000-8000-00000000000a"
	idBob = "6b1a0f0e-0000-4000-8000-00000000000b"
	idCid = "6b1a0f0e-0000-4000-8000-00000000000c"
	idBot = "6b1a0f0e-0000-4000-8000-0000000000f1" // a flow
	nilID = "00000000-0000-0000-0000-000000000000"
)

// stampResources: a run is judged; a seat says who is in a group, a vote who said yes to a run. mark is one value everywhere: a list that asks
// `mark eq $record.mark` holds what it holds without it, and names the record judged.
func stampResources() []model.Resource {
	mark := model.Field{Name: "mark", Type: model.String}
	person := model.Resource{Name: "person", Plural: "persons", Fields: []model.Field{ref("boss", "person")}}
	run := model.Resource{Name: "run", Plural: "runs", Fields: []model.Field{ref("owner", "person"), mark}}
	user, of := ref("user", "person"), ref("run", "run")
	user.Filter, of.Filter = true, true // as an edge of a declaration is: it leads an index
	seat := model.Resource{Name: "seat", Plural: "seats", Fields: []model.Field{user, {Name: "team", Type: model.String}, mark}}
	vote := model.Resource{Name: "vote", Plural: "votes", Fields: []model.Field{of, {Name: "say", Type: model.String}, mark}}
	return []model.Resource{person, run, seat, vote}
}

// stampFilter is the filter of doc under inputs, the record judged a run; old is the slot $old, a value of the request.
func stampFilter(t *testing.T, inputs, doc string, old map[string]any) model.Where {
	t.Helper()
	slots, peers, decl := map[string]condition.Slot{}, map[string]model.Resource{}, map[string][]condition.Field{}
	for _, r := range stampResources() {
		slots[condition.ResourceSlot(r.Name)], peers[r.Name] = condition.Slot{Fields: condition.FieldsOf(r)}, r
	}
	slots[condition.Subject] = slots[condition.ResourceSlot("run")]
	slots["old"] = condition.Slot{Fields: slots[condition.Subject].Fields, Rec: old}
	for name, s := range slots {
		decl[name] = s.Fields
	}
	in, err := condition.ParseInputs([]byte("[" + inputs + "]"))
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
	c, err := n.Bind(condition.Env{At: time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC), Slots: slots, Inputs: in})
	if err != nil {
		t.Fatalf("%s %s: bind: %v", inputs, doc, err)
	}
	r := peers["run"]
	r.Peers = peers
	ws, err := r.Scope([]model.Cond{c})
	if err != nil {
		t.Fatalf("%s %s: scope: %v", inputs, doc, err)
	}
	return ws[0]
}

// stampWorld is a store of stampResources and the records it holds.
type stampWorld struct {
	t    *testing.T
	s    *postgres.Store
	n    int
	rows map[string][]model.Record
}

func newStampWorld(t *testing.T) *stampWorld {
	w := &stampWorld{t: t, s: newStore(t, stampResources()).(*postgres.Store), rows: map[string][]model.Record{}}
	for _, id := range []string{idAna, idBob, idCid} {
		w.add("person", "", model.Record{"id": id})
	}
	return w
}

// add makes a record written by who ("" for nobody).
func (w *stampWorld) add(resource, who string, rec model.Record) string {
	w.t.Helper()
	w.n++
	rec = model.StampCreate(rec, at(w.n, who))
	if resource != "person" {
		rec["mark"] = "m"
	}
	if err := w.s.Do(ctx, func(tx model.Tx) error { return tx.Insert(resource, rec) }); err != nil {
		w.t.Fatalf("insert into %s: %v", resource, err)
	}
	w.rows[resource] = append(w.rows[resource], rec)
	return rec["id"].(string)
}

// explain is the statement of a list of resource that f keeps, and what PostgreSQL did for it.
func (w *stampWorld) explain(resource string, f model.Where) (sql, plan string) {
	w.t.Helper()
	q := newest()
	q.Filters = []model.Where{f}
	err := w.s.ViewForTest(ctx, func(tx pgx.Tx) error {
		var args []any
		var err error
		if sql, args, err = w.s.ListSQLForTest(ctx, tx, resource, q); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, "EXPLAIN (ANALYZE, COSTS OFF, TIMING OFF) "+sql, args...)
		if err != nil {
			return err
		}
		lines, err := pgx.CollectRows(rows, pgx.RowTo[string])
		plan = strings.Join(lines, "\n")
		return err
	})
	if err != nil {
		w.t.Fatal(err)
	}
	return sql, plan
}

// correlated is the input list with a test of the record judged beside its where: a List leaves it a subquery.
func correlated(input string) string {
	return strings.Replace(input, `"all":[`, `"all":[{"field":"mark","eq":{"ref":"$record.mark"}},`, 1)
}

// holds judges `field in $input.<list>` and its not_in on the runs, on the record and in the where of a count, with the list as it is and
// correlated: the record alone (Go), the list (SQL) and plain Go say one value, want[i] of the i-th run; not_in is its negation.
func (w *stampWorld) holds(what, inputs, field, list string, want ...model.Tri) {
	w.t.Helper()
	for _, op := range []string{"in", "not_in"} {
		atom := func(field string) string {
			return `{"field":"` + field + `","` + op + `":{"ref":"$input.` + list + `"}}`
		}
		counted := func(atom string) string {
			return `,{"name":"n","value":{"count":{"resource":"run","where":{"all":[{"field":"id","eq":{"ref":"$record.id"}},` + atom + `]}}}}`
		}
		const one = `{"field":"$input.n","gte":1}`
		for form, c := range map[string][2]string{
			"on the record":                  {inputs, atom(field)},
			"on the record, correlated":      {correlated(inputs), atom(field)},
			"in a where":                     {inputs + counted(atom(field)), one},
			"in a where, correlated":         {correlated(inputs) + counted(atom(field)), one},
			"of the record judged, in there": {inputs + counted(atom("$record."+field)), one},
		} {
			name := fmt.Sprintf("%s, %s %s", what, op, form)
			got := threeValuesOf(w.t, w.s, w.rows, "run", stampFilter(w.t, c[0], c[1], nil), name)
			for i, rec := range w.rows["run"] {
				value := want[i]
				if op == "not_in" {
					value = model.TriTrue - value
				}
				if got[rec["id"].(string)] != value {
					w.t.Errorf("%s: the run %d, by %v of %v, is %v, want %v", name, i, rec["created_by"], rec["owner"], got[rec["id"].(string)], value)
				}
			}
		}
	}
}

func seats(where string) string {
	return `{"name":"people","value":{"values":{"resource":"seat","field":"user","where":{"all":[` + where + `]}}}}`
}

func votes(where string) string {
	return `{"name":"voters","value":{"values":{"resource":"vote","field":"created_by","where":{"all":[` + where + `]}}}}`
}

// Law: Intersects.stamp_witness
func TestWhoWroteARecordInAListOfPeople(t *testing.T) {
	t.Parallel()
	w := newStampWorld(t)
	w.add("person", "", model.Record{"id": idBot, "boss": idAna}) // (a flow has no record: here for the path alone)
	w.add("seat", "", model.Record{"user": idAna, "team": "t"})
	w.add("seat", "", model.Record{"user": idBob, "team": "t"})
	w.add("seat", "", model.Record{"user": idBot, "team": "below"})
	w.add("seat", "", model.Record{"team": "x"}) // a user that is empty: a where on it cannot be computed
	for _, by := range []string{idAna, idCid, idBot, "auth0|ana", strings.ToUpper(idAna), "", nilID} {
		w.add("run", by, model.Record{})
	}
	T, F, U := model.TriTrue, model.TriFalse, model.TriUnknown
	w.holds("a group", seats(`{"field":"team","eq":"t"}`), "created_by", "people", T, F, F, F, T, U, F)
	w.holds("a group, the last writer", seats(`{"field":"team","eq":"t"}`), "updated_by", "people", T, F, F, F, T, U, F)
	w.holds("a group of nobody", seats(`{"field":"team","eq":"none"}`), "created_by", "people", F, F, F, F, F, F, F)
	w.holds("a group that cannot be computed", seats(`{"field":"user","eq":"`+idAna+`"}`), "created_by", "people", U, U, U, U, U, U, U)
	w.holds("a path", seats(`{"field":"team","eq":"below"}`)+`,{"name":"up","value":{"path":{"resource":"person","edge":"boss","from":{"ref":"$input.people"}}}}`,
		"created_by", "up", T, F, T, F, T, U, F)
}

// Law: Intersects.refIn_spec
func TestAPersonInAListOfWhoWrote(t *testing.T) {
	t.Parallel()
	w := newStampWorld(t)
	var runs []string
	for _, owner := range []any{idAna, idBob, idCid, nil} {
		runs = append(runs, w.add("run", "", model.Record{"owner": owner}))
	}
	w.add("vote", idBot, model.Record{"run": runs[0], "say": "yes"})
	w.add("vote", "auth0|bob", model.Record{"run": runs[0], "say": "yes"})
	w.add("vote", strings.ToUpper(idAna), model.Record{"run": runs[0], "say": "yes"})
	w.add("vote", idBob, model.Record{"run": runs[0], "say": "no"})
	w.add("vote", "", model.Record{"run": runs[0], "say": "yes"}) // nobody's: it is not in the list
	w.add("vote", "auth0|x", model.Record{"say": "name"})
	T, F, U := model.TriTrue, model.TriFalse, model.TriUnknown
	w.holds("who said yes", votes(`{"field":"say","eq":"yes"}`), "owner", "voters", T, F, F, U)
	w.holds("names only", votes(`{"field":"say","eq":"name"}`), "owner", "voters", F, F, F, U) // a name keeps its place in the list (dropped_stamp_quiets)
	w.holds("nobody", votes(`{"field":"say","eq":"none"}`), "owner", "voters", F, F, F, F)
	w.holds("voters that cannot be computed", votes(`{"field":"run","eq":"`+runs[0]+`"}`), "owner", "voters", U, U, U, U)
	w.holds("an id", votes(`{"field":"say","eq":"yes"}`), "id", "voters", F, F, F, F)

	// a create is judged on the ids of the body as they were sent: the nil UUID is no name (nil_id_in_the_judge_lies)
	names := votes(`{"field":"say","eq":"name"}`)
	f := stampFilter(t, names, `{"field":"owner","in":{"ref":"$input.voters"}}`, nil)
	err := w.s.View(ctx, func(tx model.Tx) error {
		got, err := model.Eval(tx, f, model.Record{"owner": nilID})
		if got != F {
			t.Errorf("the nil UUID among names is %v, want false", got)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// oneID are the writers and the edges of the tests of one id: an id, in capitals, a name, other forms of a uuid, none; beside a full edge and an empty one.
var (
	oneWriters = []string{idAna, strings.ToUpper(idAna), idBob, "auth0|ana", "", nilID, "{" + idAna + "}", strings.ReplaceAll(idAna, "-", ""), idAna + "\n"}
	oneOwners  = []any{idAna, nil}
)

// isOne is the value of the comparison of who wrote a record with one id, as the law writes it out.
func isOne(by string, id any) model.Tri {
	switch {
	case by == "" || id == nil:
		return model.TriUnknown
	case strings.ToLower(by) == id:
		return model.TriTrue
	}
	return model.TriFalse
}

// Who wrote a record is one id, or is not, either way round and wherever either side can stand: on the record, in the where of a count as the column of the records that
// are counted, and as a value of the request. The record alone (Go), the list (SQL) and plain Go say one value, that of an in of the list of that one.
// Law: Intersects.eqId_spec
// Law: Intersects.eq_is_in_one
// Law: Intersects.ne_is_not_in_one
// Law: Intersects.eq_in_judge
// Law: Intersects.count_over_eq
// Law: Intersects.count_over_ne
// Law: Intersects.turn_is_orNil
// Law: Intersects.other_form_lies
func TestWhoWroteARecordIsOneID(t *testing.T) {
	t.Parallel()
	w := newStampWorld(t)
	want := map[string]model.Tri{}
	for _, by := range oneWriters {
		for _, owner := range oneOwners {
			want[w.add("run", by, model.Record{"owner": owner})] = isOne(by, owner)
		}
	}
	counted := func(atom string) string {
		return `{"name":"n","value":{"count":{"resource":"run","where":{"all":[{"field":"id","eq":{"ref":"$record.id"}},` + atom + `]}}}}`
	}
	is := func(field, op, ref string) string {
		return `{"field":"` + field + `","` + op + `":{"ref":"` + ref + `"}}`
	}
	for _, op := range []string{"eq", "ne"} {
		for _, side := range [][2]string{{"created_by", "$record.owner"}, {"owner", "$record.created_by"}, {"$record.created_by", "$record.owner"}, {"$record.owner", "$record.created_by"}} {
			name := side[0] + " " + op + " " + side[1]
			got := threeValuesOf(t, w.s, w.rows, "run", stampFilter(t, counted(is(side[0], op, side[1])), `{"field":"$input.n","gte":1}`, nil), name)
			for i, rec := range w.rows["run"] {
				id := rec["id"].(string)
				value := want[id]
				if op == "ne" {
					value = model.TriTrue - value
				}
				if got[id] != value {
					t.Errorf("%s: the run %d, by %q of %v, is %v, want %v", name, i, rec["created_by"], rec["owner"], got[id], value)
				}
			}
		}
		// a value of the request beside the column
		for _, by := range oneWriters {
			for _, owner := range oneOwners {
				old := map[string]any{"created_by": nil, "owner": owner}
				if by != "" {
					old["created_by"] = by
				}
				edge := threeValuesOf(t, w.s, w.rows, "run", stampFilter(t, "", is("owner", op, "$old.created_by"), old), "an edge beside $old.created_by")
				stamp := threeValuesOf(t, w.s, w.rows, "run", stampFilter(t, "", is("created_by", op, "$old.owner"), old), "who wrote it beside $old.owner")
				both := threeValuesOf(t, w.s, w.rows, "run", stampFilter(t, "", is("$old.owner", op, "$old.created_by"), old), "both of the request")
				for _, rec := range w.rows["run"] {
					id, wrote := rec["id"].(string), ""
					if s, ok := rec["created_by"].(string); ok {
						wrote = s
					}
					for what, c := range map[string][2]model.Tri{"the edge": {edge[id], isOne(by, rec["owner"])}, "who wrote it": {stamp[id], isOne(wrote, owner)}, "both": {both[id], isOne(by, owner)}} {
						if op == "ne" {
							c[1] = model.TriTrue - c[1]
						}
						if c[0] != c[1] {
							t.Errorf("%s, %s: %q and %v beside %q of %v: %v, want %v", what, op, by, owner, wrote, rec["owner"], c[0], c[1])
						}
					}
				}
			}
		}
	}
}

// How many seats the one who made a run has: the edge stays the column that is compared, so its index serves the count of each run of a list, and the record that
// has no number is looked for by it too. An edge of nobody, and a run of nobody, leave no count.
// Law: Intersects.no_stamp_no_count
func TestACountByWhoWroteGoesByTheIndexOfTheEdge(t *testing.T) {
	t.Parallel()
	w := newStampWorld(t)
	for _, by := range []string{idAna, strings.ToUpper(idAna), idBob, "auth0|ana", ""} {
		w.add("run", by, model.Record{})
	}
	for range 3 {
		w.add("seat", idBob, model.Record{"user": idAna, "team": "t"})
	}
	count := `{"name":"n","value":{"count":{"resource":"seat","where":{"field":"user","eq":{"ref":"$record.created_by"}}}}}`
	more := stampFilter(t, count, `{"field":"$input.n","gt":2}`, nil)
	T, F, U := model.TriTrue, model.TriFalse, model.TriUnknown
	holds := func(what string, want ...model.Tri) {
		t.Helper()
		got := threeValuesOf(t, w.s, w.rows, "run", more, what)
		for i, rec := range w.rows["run"] {
			if got[rec["id"].(string)] != want[i] {
				t.Errorf("%s: more than 2 seats of whoever made the run %d, %q: %v, want %v", what, i, rec["created_by"], got[rec["id"].(string)], want[i])
			}
		}
	}
	holds("each seat has somebody", T, T, F, F, U)
	if err := w.s.RunForTest(ctx, func(tx pgx.Tx) error { // (ten seats of each of many others, or the planner reads the few there are)
		_, err := tx.Exec(ctx, `WITH p AS (INSERT INTO persons (id, version, created_at, updated_at) SELECT gen_random_uuid(), 1, now(), now() FROM generate_series(1, 500) RETURNING id)
			INSERT INTO seats (id, version, created_at, updated_at, created_by, "user", team, mark) SELECT gen_random_uuid(), 1, now(), now(), $1, p.id, 't', 'm' FROM p, generate_series(1, 10)`, idBob)
		if err == nil {
			_, err = tx.Exec(ctx, "ANALYZE seats")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	sql, plan := w.explain("run", more)
	whole := slices.ContainsFunc(strings.Split(plan, "\n"), func(l string) bool { // (the guard reads the table for a run that nobody made, and the list asks that of one)
		return strings.Contains(l, "Seq Scan on seats") && !strings.Contains(l, "never executed") && !strings.Contains(l, "loops=1)")
	})
	if whole || !strings.Contains(plan, "seats_user_") {
		t.Errorf("the seats of whoever made a run are not found by the index of the edge:\n%s\n%s", sql, plan)
	}
	w.add("seat", idBob, model.Record{"team": "x"})
	holds("a seat of nobody", U, U, U, U, U)
}

// A value of the request on the left is a parameter of the statement of a list, and is read as the column is.
// Law: Intersects.stamp_in_judge
// Law: Intersects.ref_in_judge
func TestAValueOfTheRequestBesideAListOfTheOtherKind(t *testing.T) {
	t.Parallel()
	w := newStampWorld(t)
	w.add("run", "", model.Record{})
	w.add("seat", "", model.Record{"user": idAna, "team": "t"})
	w.add("vote", strings.ToUpper(idAna), model.Record{"say": "yes"})
	w.add("vote", "auth0|x", model.Record{"say": "name"})
	T, F, U := model.TriTrue, model.TriFalse, model.TriUnknown
	people, yes, names := seats(`{"field":"team","eq":"t"}`), votes(`{"field":"say","eq":"yes"}`), votes(`{"field":"say","eq":"name"}`)
	for _, c := range []struct {
		name, inputs, field, list string
		value                     any
		want                      model.Tri
	}{
		{"who wrote it, in capitals", people, "created_by", "people", strings.ToUpper(idAna), T},
		{"who wrote it, a name", people, "created_by", "people", "auth0|ana", F},
		{"nobody wrote it", people, "created_by", "people", nil, U},
		{"an owner who voted", yes, "owner", "voters", idAna, T},
		{"an owner who did not", yes, "owner", "voters", idBob, F},
		{"no owner", yes, "owner", "voters", nil, U},
		{"the nil UUID among names", names, "owner", "voters", nilID, F},
	} {
		for _, inputs := range []string{c.inputs, correlated(c.inputs)} {
			f := stampFilter(t, inputs, `{"field":"$old.`+c.field+`","in":{"ref":"$input.`+c.list+`"}}`, map[string]any{c.field: c.value})
			for _, got := range threeValuesOf(t, w.s, w.rows, "run", f, c.name) {
				if got != c.want {
					t.Errorf("%s: %v, want %v", c.name, got, c.want)
				}
			}
		}
	}
}

// One yes of a group, counted among the votes or among the people: the same but for a vote that nobody's name is on, which makes the first count
// not computable and is not in the list of the second.
// Law: Intersects.one_yes_of_the_group
// Law: Intersects.ways_round_differ
func TestTheTwoWaysRoundOfOneYesOfTheGroup(t *testing.T) {
	t.Parallel()
	w := newStampWorld(t)
	w.add("seat", "", model.Record{"user": idAna, "team": "t"})
	w.add("seat", "", model.Record{"user": idBob, "team": "t"})
	for _, by := range [][]string{{idCid, idBot, "auth0|ana", strings.ToUpper(idBob)}, {idCid, idBot, "auth0|ana"}, {}, {"", idBob}} {
		run := w.add("run", "", model.Record{})
		for _, who := range by {
			w.add("vote", who, model.Record{"run": run, "say": "yes"})
		}
	}
	T, F, U := model.TriTrue, model.TriFalse, model.TriUnknown
	const ofRun, one = `{"field":"run","ne":null},{"field":"run","eq":{"ref":"$record.id"}}`, `{"field":"$input.n","gte":1}`
	for name, c := range map[string]struct {
		inputs string
		want   [4]model.Tri
	}{
		"the votes of the group": {seats(`{"field":"team","eq":"t"}`) + `,{"name":"n","value":{"count":{"resource":"vote","where":{"all":[` + ofRun + `,{"field":"created_by","in":{"ref":"$input.people"}}]}}}}`, [4]model.Tri{T, F, F, U}},
		"the group's who voted":  {votes(ofRun) + `,{"name":"n","value":{"count":{"resource":"seat","where":{"all":[{"field":"team","eq":"t"},{"field":"user","in":{"ref":"$input.voters"}}]}}}}`, [4]model.Tri{T, F, F, T}},
	} {
		got := threeValuesOf(t, w.s, w.rows, "run", stampFilter(t, c.inputs, one, nil), name)
		for i, rec := range w.rows["run"] {
			if got[rec["id"].(string)] != c.want[i] {
				t.Errorf("%s: the run %d is %v, want %v", name, i, got[rec["id"].(string)], c.want[i])
			}
		}
	}
}

// The statement of a list: a list that names no record is bound, the texts of the ids beside lower(created_by), and the ids of the writers beside
// the edge as it is, which its index serves; and a count of the votes of one run reads them by the index of the edge, not the table.
func TestTheStatementOfWhoWroteBesideAList(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // it makes an index
	w := newStampWorld(t)
	w.add("seat", "", model.Record{"user": idAna, "team": "t"})
	w.add("vote", "auth0|x", model.Record{"say": "yes"})
	if err := w.s.Do(ctx, func(tx model.Tx) error {
		var runs []any
		for i := range 4400 { // 400 runs with ten votes each
			resource, rec := "vote", model.Record{"say": "yes", "mark": "m"}
			if i < 400 {
				resource, rec = "run", model.Record{"mark": "m"}
			} else {
				rec["run"] = runs[i%400]
			}
			rec = model.StampCreate(rec, at(i, idCid))
			if i < 400 {
				runs = append(runs, rec["id"])
			}
			if err := tx.Insert(resource, rec); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := w.s.RunForTest(ctx, func(tx pgx.Tx) error { _, err := tx.Exec(ctx, "ANALYZE votes"); return err }); err != nil {
		t.Fatal(err)
	}
	statement := func(f model.Where) (sql, plan string) { return w.explain("run", f) }
	people := seats(`{"field":"team","eq":"t"}`)
	if sql, _ := statement(stampFilter(t, people, `{"field":"created_by","in":{"ref":"$input.people"}}`, nil)); !strings.Contains(sql, `lower("created_by") IN ($1::text)`) {
		t.Errorf("who wrote it in a bound list:\n%s", sql)
	}
	if sql, _ := statement(stampFilter(t, votes(`{"field":"run","eq":null}`), `{"field":"owner","in":{"ref":"$input.voters"}}`, nil)); !strings.Contains(sql, `"owner" IN ($1::uuid)`) {
		t.Errorf("an edge in a bound list:\n%s", sql)
	}
	count := `,{"name":"n","value":{"count":{"resource":"vote","where":{"all":[{"field":"run","ne":null},{"field":"run","eq":{"ref":"$record.id"}},{"field":"created_by","in":{"ref":"$input.people"}}]}}}}`
	if err := w.s.RunForTest(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "CREATE INDEX who_wrote ON votes (lower(created_by))")
		if err == nil {
			_, err = tx.Exec(ctx, "ANALYZE votes")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, plan := w.explain("vote", stampFilter(t, people, `{"field":"created_by","in":{"ref":"$input.people"}}`, nil)); !strings.Contains(plan, "who_wrote") {
		t.Errorf("an index of lower(created_by) does not serve a list of who wrote it:\n%s", plan)
	}
	sql, plan := statement(stampFilter(t, people+count, `{"field":"$input.n","lt":1}`, nil))
	whole := slices.ContainsFunc(strings.Split(plan, "\n"), func(l string) bool { // (the guard reads the table for a run with no id alone, which there is none of)
		return strings.Contains(l, "Seq Scan on votes") && !strings.Contains(l, "never executed")
	})
	if whole || !strings.Contains(plan, "votes_run_") {
		t.Errorf("the votes of one run are not found by the index of the edge:\n%s\n%s", sql, plan)
	}
}
