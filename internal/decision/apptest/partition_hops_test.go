// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/agentum-cloud/z0/internal/decision"
	"github.com/agentum-cloud/z0/internal/model"
)

// hopRows are the records of one firm's invoice down every path the fixture declares: a line (one hop to the firm), an entry (two), a note
// (three), a mark (four), and a shipment from a region, a Global resource the path runs through.
type hopRows struct{ inv, line, entry, note, mark, region, ship string }

// hopWorld is a partition world with the records of firm A (written by lan) and of firm B (written by bea) down every path.
type hopWorld struct {
	*ptWorld
	hA, hB hopRows
}

func (w *ptWorld) hopRows(tok, firm, inv string) hopRows {
	h := hopRows{inv: inv}
	h.line = w.create(tok, "/lines", fmt.Sprintf(`{"text":"l","invoice_id":%q}`, h.inv))
	h.entry = w.create(tok, "/entries", fmt.Sprintf(`{"text":"e","line_id":%q}`, h.line))
	h.note = w.create(tok, "/notes", fmt.Sprintf(`{"text":"n","entry_id":%q}`, h.entry))
	h.mark = w.create(tok, "/marks", fmt.Sprintf(`{"text":"m","note_id":%q}`, h.note))
	h.region = w.create(tok, "/regions", fmt.Sprintf(`{"name":"r","firm_id":%q}`, firm))
	h.ship = w.create(tok, "/shipments", fmt.Sprintf(`{"text":"s","region_id":%q}`, h.region))
	return h
}

func hopEach(t *testing.T, f func(t *testing.T, w *hopWorld)) {
	t.Helper()
	ptEach(t, func(t *testing.T, w *ptWorld) {
		f(t, &hopWorld{ptWorld: w, hA: w.hopRows(w.lan, w.A, w.invA), hB: w.hopRows(w.bea, w.B, w.invB)})
	})
}

// A pathKind is a resource of the fixture whose partition is found along a path: the collection, how many hops it has, the record of a
// firm's rows, and the body of a create whose parent is in that firm.
type pathKind struct {
	name, coll string
	hops       int
	id         func(hopRows) string
	body       func(h hopRows) string
}

var pathKinds = []pathKind{
	{"one hop", "/lines", 1, func(h hopRows) string { return h.line }, func(h hopRows) string { return fmt.Sprintf(`{"text":"x","invoice_id":%q}`, h.inv) }},
	{"two hops", "/entries", 2, func(h hopRows) string { return h.entry }, func(h hopRows) string { return fmt.Sprintf(`{"text":"x","line_id":%q}`, h.line) }},
	{"three hops", "/notes", 3, func(h hopRows) string { return h.note }, func(h hopRows) string { return fmt.Sprintf(`{"text":"x","entry_id":%q}`, h.entry) }},
	{"four hops", "/marks", 4, func(h hopRows) string { return h.mark }, func(h hopRows) string { return fmt.Sprintf(`{"text":"x","note_id":%q}`, h.note) }},
	{"a hop through a Global resource", "/shipments", 1, func(h hopRows) string { return h.ship }, func(h hopRows) string { return fmt.Sprintf(`{"text":"x","region_id":%q}`, h.region) }},
}

// isolated checks the child of k in two firms as the invoice is: get, list, create, patch and delete, for a person of each firm, of both and
// of none.
func (w *hopWorld) isolated(t *testing.T, k pathKind) {
	t.Helper()
	a, b := k.id(w.hA), k.id(w.hB)
	for _, c := range []struct {
		who, tok, id string
		want         int
	}{{"lan", w.lan, a, 200}, {"lan", w.lan, b, 404}, {"bea", w.bea, a, 404}, {"bea", w.bea, b, 200}, {"mai", w.mai, a, 200}, {"mai", w.mai, b, 200}, {"zed", w.zed, a, 404}, {"zed", w.zed, b, 404}} {
		if got := w.status(c.tok, "GET", k.coll+"/"+c.id, ""); got != c.want {
			t.Errorf("%s: %s gets %s: %d, want %d", k.name, c.who, c.id, got, c.want)
		}
	}
	for tok, want := range map[string][]string{w.lan: {a}, w.bea: {b}, w.mai: sortedIDs(a, b), w.zed: {}} {
		if got := w.listed(tok, k.coll); !slices.Equal(got, want) {
			t.Errorf("%s: lists %v, want %v", k.name, got, want)
		}
	}
	if code, out := w.Call(w.lan, "GET", k.coll+"?limit=1", ""); code != 200 || !strings.Contains(string(out), a) { // a page is made of what the asker may read, not cut after
		t.Errorf("%s: lan's page of one: %d %s, want %s", k.name, code, out, a)
	}
	if got := w.status(w.lan, "POST", k.coll, k.body(w.hB)); got != 403 {
		t.Errorf("%s: lan creates under B: %d, want 403", k.name, got)
	}
	if got := w.status(w.lan, "POST", k.coll, k.body(w.hA)); got != 201 {
		t.Errorf("%s: lan creates under A: %d, want 201", k.name, got)
	}
	if got := w.status(w.mai, "POST", k.coll, k.body(w.hB)); got != 201 {
		t.Errorf("%s: mai creates under B: %d, want 201", k.name, got)
	}
	_, _, hdr := w.Do(w.bea, "GET", k.coll+"/"+b, "")
	if got := w.status(w.lan, "PATCH", k.coll+"/"+b, `{"text":"z"}`, "If-Match", hdr.Get("ETag")); got != 404 {
		t.Errorf("%s: lan patches B's: %d, want 404", k.name, got)
	}
	if got := w.status(w.lan, "DELETE", k.coll+"/"+b, "", "If-Match", hdr.Get("ETag")); got != 404 {
		t.Errorf("%s: lan deletes B's: %d, want 404", k.name, got)
	}
	if got := w.status(w.bea, "PATCH", k.coll+"/"+b, `{"text":"z"}`, "If-Match", hdr.Get("ETag")); got != 200 {
		t.Errorf("%s: bea patches B's: %d, want 200", k.name, got)
	}
}

func TestAChildThroughAOneHopPathIsIsolated(t *testing.T) {
	hopEach(t, func(t *testing.T, w *hopWorld) { w.isolated(t, pathKinds[0]) })
}

func TestTheChildThroughATwoHopPathIsIsolated(t *testing.T) {
	hopEach(t, func(t *testing.T, w *hopWorld) { w.isolated(t, pathKinds[1]) })
}

func TestAChildThroughAThreeHopPathIsIsolated(t *testing.T) {
	hopEach(t, func(t *testing.T, w *hopWorld) { w.isolated(t, pathKinds[2]) })
}

func TestAChildThroughAFourHopPathIsIsolated(t *testing.T) {
	hopEach(t, func(t *testing.T, w *hopWorld) { w.isolated(t, pathKinds[3]) })
}

// A path may run through a Global resource: the walk reads its edge as it reads any hop, and the child stays in the firm that edge names. The
// Global resource itself is shared as any Global is (a person of no firm reads it).
func TestAHopThroughAGlobalResourceStaysIsolated(t *testing.T) {
	hopEach(t, func(t *testing.T, w *hopWorld) {
		w.isolated(t, pathKinds[4])
		if got := w.status(w.zed, "GET", "/regions/"+w.hB.region, ""); got != 200 {
			t.Errorf("zed gets the Global region of B: %d, want 200 (a Global resource is shared)", got)
		}
		if got := w.status(w.zed, "GET", "/shipments/"+w.hB.ship, ""); got != 404 {
			t.Errorf("zed gets the shipment of B's region: %d, want 404", got)
		}
	})
}

// A person of two firms sees the children of both, through every path, and lists them together.
func TestAnActorOfTwoPartitionsSeesBothThroughHops(t *testing.T) {
	hopEach(t, func(t *testing.T, w *hopWorld) {
		for _, k := range pathKinds {
			if got, want := w.listed(w.mai, k.coll), sortedIDs(k.id(w.hA), k.id(w.hB)); !slices.Equal(got, want) {
				t.Errorf("%s: mai lists %v, want %v", k.name, got, want)
			}
		}
	})
}

// The meet of an agent's chain on every kind of path: the root, a direct edge, one to four hops, a hop through a Global resource. The
// agent of mai acting for lan holds the firm both hold and nothing else; alone it holds mai's.
func TestAnAgentViaLanHasTheMeetOnEveryPathKind(t *testing.T) {
	hopEach(t, func(t *testing.T, w *hopWorld) {
		kinds := append([]pathKind{
			{"the root", "/firms", 0, func(h hopRows) string { return map[string]string{w.hA.inv: w.A, w.hB.inv: w.B}[h.inv] }, nil},
			{"a direct edge", "/invoices", 0, func(h hopRows) string { return h.inv }, nil},
		}, pathKinds...)
		viaLan, alone, bea := "agent."+w.mai+"."+w.lan, "agent."+w.mai+".", "agent."+w.bea+"."+w.mai
		for _, k := range kinds {
			a, b := k.id(w.hA), k.id(w.hB)
			for _, c := range []struct {
				who, tok string
				a, b     int
			}{{"mai for lan", viaLan, 200, 404}, {"mai alone", alone, 200, 200}, {"bea for mai", bea, 404, 200}} {
				if got := w.status(c.tok, "GET", k.coll+"/"+a, ""); got != c.a {
					t.Errorf("%s: %s gets A's: %d, want %d", k.name, c.who, got, c.a)
				}
				if got := w.status(c.tok, "GET", k.coll+"/"+b, ""); got != c.b {
					t.Errorf("%s: %s gets B's: %d, want %d", k.name, c.who, got, c.b)
				}
			}
			if got := w.listed(viaLan, k.coll); !slices.Equal(got, []string{a}) {
				t.Errorf("%s: mai for lan lists %v, want only %s", k.name, got, a)
			}
		}
	})
}

// pgDo runs sql on the database of the world: a write the API would refuse, to put a store in a state no request makes.
func (w *hopWorld) pgDo(sql string, args ...any) error {
	w.T.Helper()
	if !strings.HasSuffix(w.T.Name(), "/postgres") || os.Getenv("DATABASE_URL") == "" {
		w.T.Skip("a store state only SQL makes: PostgreSQL only")
	}
	ctx := context.Background()
	c, err := pgx.Connect(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		w.T.Fatal(err)
	}
	defer func() { _ = c.Close(ctx) }()
	_, err = c.Exec(ctx, sql, args...)
	return err
}

// A row of a hop that is gone (deleted behind the API: no request does it while a child holds it) leaves its children in no partition:
// fail closed, they are read by no one, whatever the firm they were in. The row of the same hop in another record is untouched.
func TestAHopRowThatIsDeletedFailsClosed(t *testing.T) {
	for _, c := range []struct {
		name, table string
		row         func(hopRows) string
		hidden      []string // the collections whose path walks the deleted row (or is it)
	}{
		{"a line", "lines", func(h hopRows) string { return h.line }, []string{"/lines", "/entries", "/notes", "/marks"}},
		{"an invoice, the last hop", "invoices", func(h hopRows) string { return h.inv }, []string{"/lines", "/entries", "/notes", "/marks"}},
		{"an entry, a middle hop", "entries", func(h hopRows) string { return h.entry }, []string{"/entries", "/notes", "/marks"}},
		{"a region, a Global resource on the path", "regions", func(h hopRows) string { return h.region }, []string{"/shipments"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			hopEach(t, func(t *testing.T, w *hopWorld) {
				for _, k := range pathKinds {
					if got := w.status(w.lan, "GET", k.coll+"/"+k.id(w.hA), ""); got != 200 {
						t.Fatalf("before: lan gets %s: %d", k.coll, got)
					}
				}
				if err := w.pgDo("UPDATE "+c.table+" SET deleted_at = now() WHERE id = $1", c.row(w.hA)); err != nil {
					t.Fatal(err)
				}
				for _, k := range pathKinds {
					want := 200
					if slices.Contains(c.hidden, k.coll) {
						want = 404
					}
					if got := w.status(w.lan, "GET", k.coll+"/"+k.id(w.hA), ""); got != want {
						t.Errorf("deleted %s: lan gets %s: %d, want %d", c.name, k.coll, got, want)
					}
					if got := w.status(w.bea, "GET", k.coll+"/"+k.id(w.hB), ""); got != 200 {
						t.Errorf("deleted %s: bea gets her own %s: %d, want 200", c.name, k.coll, got)
					}
					if slices.Contains(c.hidden, k.coll) && slices.Contains(w.listed(w.lan, k.coll), k.id(w.hA)) {
						t.Errorf("deleted %s: lan lists %s of A", c.name, k.coll)
					}
				}
			})
		})
	}
}

// The key of every hop is NOT NULL in the database: a child with no parent cannot be stored, so the walk never meets a NULL where it reads
// a key (a path edge is required, and the column says so).
func TestAHopKeyCannotBeNull(t *testing.T) {
	hopEach(t, func(t *testing.T, w *hopWorld) {
		for _, c := range []struct{ table, key string }{{"invoices", "firm_id"}, {"lines", "invoice_id"}, {"entries", "line_id"}, {"notes", "entry_id"}, {"marks", "note_id"}, {"regions", "firm_id"}, {"shipments", "region_id"}} {
			cols, vals := "total", "1"
			switch c.table {
			case "regions":
				cols, vals = "name", "'r'"
			case "lines", "entries", "notes", "marks", "shipments":
				cols, vals = "text", "'t'"
			}
			err := w.pgDo(fmt.Sprintf("INSERT INTO %s (id, version, created_at, updated_at, %s, %s) VALUES (gen_random_uuid(), 1, now(), now(), %s, NULL)", c.table, cols, c.key, vals))
			var pe *pgconn.PgError
			if !errors.As(err, &pe) || pe.Code != "23502" || pe.ColumnName != c.key {
				t.Errorf("%s with no %s: %v, want a not-null violation of the column", c.table, c.key, err)
			}
		}
	})
}

// A table near the ceiling of the core is closed and named when the generated row and its inputs take it over: refused at save with the
// action, and a version already in force (saved before the app partitioned) is a closed plan that names the resource. The generated inputs
// of a four-hop path are counted in the bound, not left out of it.
func TestAnOverBoundTableIsClosedAndNamed(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		var inputs, reads []string
		for i := range 10 { // ten distinct correlated reads of a Global resource: under the 16 of the ceiling by themselves, over it with the seven of a four-hop path (a read of a partitioned resource makes a table refuse a chain of persons, counted for a chain of one)
			inputs = append(inputs, fmt.Sprintf(`{"name":"c%d","value":{"count":{"resource":"region","where":{"all":[{"field":"id","eq":{"ref":"$record.note_id"}},{"field":"name","eq":"v%d"}]}}}}`, i, i))
			reads = append(reads, fmt.Sprintf(`{"field":"$input.c%d","gte":0}`, i))
		}
		table := `{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"inputs":[` + strings.Join(inputs, ",") +
			`],"rows":[{"key":"r","when":{"all":[` + strings.Join(reads, ",") + `]},"then":{"effect":"allow"}}]}`
		plain := w.Cat
		plain.Entitlement = nil // the same app with no partitioning: no generated row
		if err := CheckOnly(plain, "mark", table); err != nil {
			t.Fatalf("the table saves in an app that does not partition: %v", err)
		}
		if p := decision.PlanOf(plain, "mark", []byte(table)); p.Closed != "" {
			t.Fatalf("the plan is closed with no partitioning: %s", p.Closed)
		}
		err := CheckOnly(w.Cat, "mark", table)
		if err == nil || !strings.Contains(err.Error(), "the action ") {
			t.Errorf("the save of a table the generated inputs take over the ceiling: %v, want a refusal that names the action", err)
		}
		p := decision.PlanOf(w.Cat, "mark", []byte(table))
		if p.Closed == "" || !strings.Contains(p.Closed, "mark") {
			t.Errorf("the plan of a table in force that the generated inputs take over the ceiling: closed %q, want it closed and naming the resource", p.Closed)
		}
		// the four-hop path alone, and the longest path of the fixture with an allow-all table, are within the ceiling
		if err := CheckOnly(w.Cat, "mark", allowAllTable); err != nil {
			t.Errorf("an allow-all table of a four-hop path: %v", err)
		}
	})
}

// What saves is never refused at run time for its size, for the generated row too: the count of the save of a partitioned resource bounds
// the count of the scope of every request, whatever its asker (a person, an agent for a person, a service) and whatever it asks, in nodes and
// in correlated reads. The row reads the meet of the chain for an agent, which a person's request never binds.
func TestBoundsTheSaveCountBoundsTheRunCountOnPartitionedPaths(t *testing.T) {
	w := newPartitionWorld(t, "memory")
	const a, b = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	at := time.Unix(1700000000, 0)
	for _, res := range []string{"firm", "invoice", "line", "entry", "note", "mark", "shipment"} {
		p := decision.PlanOf(w.Cat, res, []byte(allowAllTable))
		if p.Closed != "" {
			t.Fatalf("%s: %s", res, p.Closed)
		}
		for _, op := range []model.Op{model.OpGet, model.OpList, model.OpCreate, model.OpPatch, model.OpDelete} {
			wn, wa, err := p.Worst(string(op))
			if err != nil {
				t.Fatalf("%s %s: %v", res, op, err)
			}
			for name, req := range map[string]model.Request{
				"a person":                {Actor: a, Kind: model.KindPerson},
				"an agent for a person":   {Actor: a, Kind: model.KindAgent, Via: b},
				"an agent for two people": {Actor: a, Kind: model.KindAgent, Via: model.Chain(b, "33333333-3333-4333-8333-333333333333")},
				"a service":               {Actor: a, Kind: model.KindService, Via: b},
			} {
				req.Resource, req.Op, req.At = res, op, at
				if op == model.OpPatch {
					req.Old, req.New = map[string]any{"id": "x", "text": "a"}, map[string]any{"id": "x", "text": "b"}
				}
				f, all, ok, _, err := onPlan(p).Scope(req, decision.Credential{})
				if err != nil || !ok || all {
					continue
				}
				if n, ra, err := w.Cat.Resources[res].ScopeCount([]model.Cond{f}); err != nil || n > wn || ra > wa {
					t.Errorf("%s %s by %s: the run counts %d nodes %d reads (%v), the save %d nodes %d reads", res, op, name, n, ra, err, wn, wa)
				}
			}
		}
	}
}
