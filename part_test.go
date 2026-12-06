// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Folio is a whole with parts: it keeps its writers, and a rule refuses to approve it to anyone who wrote it or a line of it.
type Folio struct{ Schema }

func (Folio) Fields() []Field {
	return []Field{String("title").MaxLen(50), Enum("status").Values("draft", "submitted", "approved").Default("draft")}
}
func (Folio) Writers() bool { return true }
func (Folio) Policy() Rule  { return folioRule }

// FolioLine is a part of a folio.
type FolioLine struct{ Schema }

func (FolioLine) Fields() []Field { return []Field{Int("price")} }
func (FolioLine) Edges() []Edge   { return []Edge{To("folio", Folio{}).Part()} }
func (FolioLine) Policy() Rule {
	return func(context.Context, Reader, Request) (Decision, error) { return Allow(), nil }
}

var (
	folioSeenMu sync.Mutex
	folioSeen   []Request
)

// folioSolo makes folioRule the relaxation of docs/policy.md; by default it is the strict rule, the default of the docs.
var folioSolo atomic.Bool

// folioRule is the examples of docs/policy.md, word for word: the strict rule (an approval by one of the writers is refused, an
// agent's write counting as its person's) and, when folioSolo is set, the relaxation (unless every writer is an agent of the approver).
// It also keeps what it was asked.
func folioRule(ctx context.Context, _ Reader, req Request) (Decision, error) {
	folioSeenMu.Lock()
	folioSeen = append(folioSeen, req)
	folioSeenMu.Unlock()
	if req.Op != OpPatch || req.New["status"] != "approved" || req.Old["status"] == "approved" {
		return Allow(), nil
	}
	me := []string{req.Actor} // the approver, and the agent they act through
	if p, ok := PrincipalFrom(ctx); ok {
		if p.Via != "" {
			me = append(me, p.Via)
		}
	}
	wrote := func(w Author) bool {
		return slices.Contains(me, w.Actor) || (w.Via != "" && slices.Contains(me, w.Via))
	}
	if !folioSolo.Load() {
		if slices.ContainsFunc(req.Writers, wrote) {
			return Deny(), nil
		}
		return Allow(), nil
	}
	// solo: the approver is a person and every write was made by an agent of theirs
	solo := len(me) == 1 && !slices.ContainsFunc(req.Writers, func(w Author) bool { return w.Actor != req.Actor || w.Via == "" })
	if slices.ContainsFunc(req.Writers, wrote) && !solo {
		return Deny(), nil
	}
	return Allow(), nil
}

// Draft is a whole that keeps no writers; DraftLine is a part of it.
type Draft struct{ Schema }

func (Draft) Fields() []Field { return []Field{String("title").MaxLen(50)} }

type DraftLine struct{ Schema }

func (DraftLine) Fields() []Field { return []Field{Int("price")} }
func (DraftLine) Edges() []Edge   { return []Edge{To("draft", Draft{}).Part()} }

// asActor makes the actor of a request the header X-Actor, and the agent it acts through the header X-Via.
func asActor(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a := r.Header.Get("X-Actor"); a != "" {
			r = r.WithContext(model.WithActor(r.Context(), model.Actor{ID: a, Via: r.Header.Get("X-Via")}))
		}
		next.ServeHTTP(w, r)
	})
}

// onEachStoreAs is onEachStore with the actor of a request taken from X-Actor.
func onEachStoreAs(t *testing.T, schemas []Interface, f func(t *testing.T, u string, store model.Store, backend string)) {
	for _, backend := range []string{"memory", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			u, store := appOver(t, backend, asActor, schemas...)
			f(t, u, store, backend)
		})
	}
}

// onEachStoreRuled is onEachStoreAs with the Go rules of rules (a WithRules) and no table: for the tests of the Go Rule API, which S32
// deletes with it.
func onEachStoreRuled(t *testing.T, schemas []Interface, rules Option, f func(t *testing.T, u string, store model.Store, backend string)) {
	for _, backend := range []string{"memory", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			u, store := seededOver(t, backend, asActor, schemas, []Option{rules})
			f(t, u, store, backend)
		})
	}
}

var folioSchemas = []Interface{Folio{}, FolioLine{}}

// as sends a request of actor; it fails the test when the answer is not want, and returns the body.
func as(t *testing.T, u, actor, method, path, body string, want int, h ...string) string {
	t.Helper()
	if strings.HasPrefix(body, "{") && method == "PATCH" {
		h = append(h, "Content-Type", "application/merge-patch+json")
	}
	code, out := send(t, method, u+path, body, "", append([]string{"X-Actor", actor}, h...)...)
	if code != want {
		t.Fatalf("%s %s by %q: %d, want %d: %s", method, path, actor, code, want, out)
	}
	return out
}

func partID(t *testing.T, body string) string {
	t.Helper()
	var r struct{ ID string }
	if err := json.Unmarshal([]byte(body), &r); err != nil || r.ID == "" {
		t.Fatalf("no id in %s", body)
	}
	return r.ID
}

func versionOf(t *testing.T, body string) int {
	t.Helper()
	var r struct{ Version int }
	if err := json.Unmarshal([]byte(body), &r); err != nil {
		t.Fatal(err)
	}
	return r.Version
}

// patchNow is a PATCH of path with the If-Match of the version it has now.
func patchNow(t *testing.T, u, actor, path, body string, want int) {
	t.Helper()
	as(t, u, actor, "PATCH", path, body, want, "If-Match", etag(getVersion(t, u, path)))
}

// actors is the actors of a set of writers, in order, and nothing of the agents they acted through.
func actors(ws []model.Author) []string {
	out := make([]string, len(ws))
	for i, w := range ws {
		out[i] = w.Actor
	}
	return out
}

func etag(v int) string { return fmt.Sprintf(`"%d"`, v) }

// getVersion is the version of the record at path.
func getVersion(t *testing.T, u, path string) int {
	t.Helper()
	return versionOf(t, as(t, u, "", "GET", path, "", 200))
}

// A create, an update, a patch, a delete and a restore of a line bump the folio, and an If-Match of the folio from before is 412.
func TestAPartWriteBumpsTheWholeAndAStaleIfMatchIs412(t *testing.T) {
	onEachStoreAs(t, folioSchemas, func(t *testing.T, u string, _ model.Store, _ string) {
		f := partID(t, as(t, u, "carol", "POST", "/folios", `{"title":"t"}`, 201))
		fp := "/folios/" + f
		if v := getVersion(t, u, fp); v != 1 {
			t.Fatalf("a new folio is version %d", v)
		}
		l := partID(t, as(t, u, "alice", "POST", "/folio_lines", `{"folio_id":"`+f+`","price":900}`, 201))
		lp := "/folio_lines/" + l
		step := func(what string, want int) {
			t.Helper()
			if v := getVersion(t, u, fp); v != want {
				t.Fatalf("after %s the folio is version %d, want %d", what, v, want)
			}
		}
		step("a create", 2)
		as(t, u, "alice", "PUT", lp, `{"folio_id":"`+f+`","price":1}`, 200, "If-Match", etag(1))
		step("an update", 3)
		as(t, u, "alice", "PATCH", lp, `{"price":2}`, 200, "If-Match", etag(2))
		step("a patch", 4)
		as(t, u, "alice", "DELETE", lp, "", 204, "If-Match", etag(3))
		step("a delete", 5)
		as(t, u, "alice", "POST", lp+"/restore", "", 200, "If-Match", etag(4))
		step("a restore", 6)

		var folio struct {
			UpdatedBy string `json:"updated_by"`
		}
		_ = json.Unmarshal([]byte(as(t, u, "", "GET", fp, "", 200)), &folio)
		if folio.UpdatedBy != "alice" {
			t.Errorf("the bump leaves updated_by %q, want alice", folio.UpdatedBy)
		}

		// a write that fails changes nothing: a line the check refuses, a stale If-Match of the line, a line of no folio
		as(t, u, "alice", "POST", "/folio_lines", `{"folio_id":"`+f+`"}`, 400)
		as(t, u, "alice", "PATCH", lp, `{"price":5}`, 412, "If-Match", etag(1))
		as(t, u, "alice", "POST", "/folio_lines", `{"folio_id":"00000000-0000-4000-8000-000000000000","price":1}`, 400)
		step("three refused writes", 6)

		// the approval that carries the version of the preview: a line changed after it, so it is stale
		as(t, u, "alice", "PATCH", lp, `{"price":900}`, 200, "If-Match", etag(5))
		as(t, u, "dan", "PATCH", fp, `{"status":"approved"}`, 412, "If-Match", etag(6))
		as(t, u, "dan", "PATCH", fp, `{"status":"approved"}`, 200, "If-Match", etag(7))
	})
}

// A line that moves to another folio bumps both.
func TestAPartThatMovesBumpsBothWholes(t *testing.T) {
	onEachStoreAs(t, folioSchemas, func(t *testing.T, u string, _ model.Store, _ string) {
		a := partID(t, as(t, u, "carol", "POST", "/folios", `{"title":"a"}`, 201))
		b := partID(t, as(t, u, "carol", "POST", "/folios", `{"title":"b"}`, 201))
		l := partID(t, as(t, u, "carol", "POST", "/folio_lines", `{"folio_id":"`+a+`","price":1}`, 201))
		as(t, u, "carol", "PUT", "/folio_lines/"+l, `{"folio_id":"`+b+`","price":1}`, 200, "If-Match", etag(1))
		if va, vb := getVersion(t, u, "/folios/"+a), getVersion(t, u, "/folios/"+b); va != 3 || vb != 2 {
			t.Fatalf("the folio the line left is version %d, want 3, and the one it joined %d, want 2", va, vb)
		}
	})
}

// A /batch bumps the folio once for each write: three lines are three versions, and the folio's own write in the batch counts too.
func TestABatchOfLinesBumpsOncePerWrite(t *testing.T) {
	onEachStoreAs(t, folioSchemas, func(t *testing.T, u string, store model.Store, _ string) {
		f := partID(t, as(t, u, "carol", "POST", "/folios", `{"title":"t"}`, 201))
		line := `{"resource":"folio_lines","op":"create","body":{"folio_id":"` + f + `","price":%d}}`
		as(t, u, "alice", "POST", "/batch", `{"operations":[`+fmt.Sprintf(line, 1)+`,`+fmt.Sprintf(line, 2)+`,`+fmt.Sprintf(line, 3)+`]}`, 200)
		if v := getVersion(t, u, "/folios/"+f); v != 4 {
			t.Fatalf("the folio is version %d after a batch of three lines, want 4", v)
		}
		if w := actors(model.WritersOf(storedRows(t, store, "folio")[0])); !slices.Equal(w, []string{"carol", "alice"}) {
			t.Fatalf("writers %v", w)
		}
		as(t, u, "alice", "POST", "/batch", `{"operations":[`+fmt.Sprintf(line, 4)+`,{"resource":"folio_lines","op":"create","body":{"folio_id":"`+f+`"}}]}`, 400)
		if v := getVersion(t, u, "/folios/"+f); v != 4 {
			t.Fatalf("a refused batch left the folio at version %d", v)
		}
	})
}

// Carol creates, Alice edits a line, Carol submits: Alice may not approve, Dan may. The rule sees the stored set as Request.Writers,
// the hypermedia probe asks it with the set too, and no answer holds it.
func TestTheWritersOfAFolioAndItsLinesAreWhatTheRuleSees(t *testing.T) {
	onEachStoreAs(t, folioSchemas, func(t *testing.T, u string, store model.Store, _ string) {
		f := partID(t, as(t, u, "carol", "POST", "/folios", `{"title":"t"}`, 201))
		l := partID(t, as(t, u, "carol", "POST", "/folio_lines", `{"folio_id":"`+f+`","price":900}`, 201))
		patchNow(t, u, "alice", "/folio_lines/"+l, `{"price":1}`, 200)
		patchNow(t, u, "carol", "/folios/"+f, `{"status":"submitted"}`, 200)
		writers := func() []string { return actors(model.WritersOf(storedRows(t, store, "folio")[0])) }
		if got := writers(); !slices.Equal(got, []string{"carol", "alice"}) {
			t.Fatalf("writers %v, want carol and alice, once each and in order", got)
		}
		patchNow(t, u, "alice", "/folios/"+f, `{"status":"approved"}`, 403)
		patchNow(t, u, "carol", "/folios/"+f, `{"status":"approved"}`, 403)
		patchNow(t, u, "", "/folios/"+f, `{"title":"anonymous"}`, 200)
		if got := writers(); !slices.Equal(got, []string{"carol", "alice"}) {
			t.Fatalf("an anonymous write changed the writers: %v", got)
		}

		folioSeenMu.Lock()
		folioSeen = nil
		folioSeenMu.Unlock()
		hyper := as(t, u, "dan", "GET", "/folios/"+f, "", 200, "Accept", "application/vnd.z0+json")
		folioSeenMu.Lock()
		probed := slices.ContainsFunc(folioSeen, func(r Request) bool {
			return r.Op == OpPatch && r.Actor == "dan" && slices.Equal(actors(r.Writers), []string{"carol", "alice"}) && r.Old["z0_writers"] == nil
		})
		folioSeenMu.Unlock()
		if !probed {
			t.Errorf("the probe asked no rule with the writers: %v", folioSeen)
		}

		patchNow(t, u, "dan", "/folios/"+f, `{"status":"approved"}`, 200)
		if got := writers(); !slices.Equal(got, []string{"carol", "alice", "dan"}) {
			t.Fatalf("writers %v after the approval", got)
		}
		as(t, u, "eve", "DELETE", "/folio_lines/"+l, "", 204, "If-Match", etag(getVersion(t, u, "/folio_lines/"+l)))
		v := getVersion(t, u, "/folios/"+f)
		as(t, u, "eve", "DELETE", "/folios/"+f, "", 204, "If-Match", etag(v))
		as(t, u, "fay", "POST", "/folios/"+f+"/restore", "", 200, "If-Match", etag(v+1))
		if got := writers(); !slices.Equal(got, []string{"carol", "alice", "dan", "eve", "fay"}) {
			t.Fatalf("a delete and a restore reset or lost the writers: %v", got)
		}

		for what, body := range map[string]string{
			"get":    as(t, u, "", "GET", "/folios/"+f, "", 200),
			"hyper":  hyper,
			"list":   as(t, u, "", "GET", "/folios", "", 200),
			"lines":  as(t, u, "", "GET", "/folio_lines?expand=folio", "", 200, "Accept", "application/vnd.z0+json"),
			"create": as(t, u, "gil", "POST", "/folios", `{"title":"x"}`, 201),
		} {
			if strings.Contains(body, "z0_writers") {
				t.Errorf("the answer of a %s holds the writers: %s", what, body)
			}
		}
		// a client cannot forge the set: its member is ignored, as a system field is
		g := partID(t, as(t, u, "mallory", "POST", "/folios", `{"title":"x","z0_writers":["dan"]}`, 201))
		patchNow(t, u, "mallory", "/folios/"+f, `{"z0_writers":["dan"]}`, 200)
		for _, r := range storedRows(t, store, "folio") {
			want := []string{"mallory"}
			if r["id"] == f {
				want = []string{"carol", "alice", "dan", "eve", "fay", "mallory"}
			}
			if r["id"] == g || r["id"] == f {
				if got := actors(model.WritersOf(r)); !slices.Equal(got, want) {
					t.Errorf("writers %v, want %v", got, want)
				}
			}
		}
	})
}

// A resource that does not ask pays nothing: no column, no key in its rows, and its DDL is what it was.
func TestAResourceThatKeepsNoWritersHasNoColumnAndStillBumps(t *testing.T) {
	rs, err := resources([]Interface{Draft{}, DraftLine{}})
	if err != nil {
		t.Fatal(err)
	}
	ddl, err := migrate.DDL(rs)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ddl, "z0_writers") {
		t.Fatalf("a resource that keeps no writers has the column:\n%s", ddl)
	}
	rs, _ = resources(folioSchemas)
	if ddl, _ = migrate.DDL(rs); !strings.Contains(ddl, `"z0_writers" jsonb`) || strings.Contains(ddl, `"z0_writers" jsonb NOT NULL`) {
		t.Fatalf("the folio has a nullable jsonb column z0_writers:\n%s", ddl)
	}
	onEachStoreAs(t, []Interface{Draft{}, DraftLine{}}, func(t *testing.T, u string, store model.Store, _ string) {
		d := partID(t, as(t, u, "carol", "POST", "/drafts", `{"title":"t"}`, 201))
		as(t, u, "alice", "POST", "/draft_lines", `{"draft_id":"`+d+`","price":1}`, 201)
		if v := getVersion(t, u, "/drafts/"+d); v != 2 {
			t.Fatalf("the draft is version %d, want 2", v)
		}
		if _, has := storedRows(t, store, "draft")[0][model.WritersField]; has {
			t.Fatal("a draft holds writers")
		}
	})
}

// A tree is a resource that is a part of itself: a write of a node bumps its parent and the ancestors above it, and a node with no
// parent bumps nothing.
func TestATreeOfPartsBumpsTheAncestors(t *testing.T) {
	onEachStoreAs(t, []Interface{Tree{}}, func(t *testing.T, u string, store model.Store, _ string) {
		root := partID(t, as(t, u, "carol", "POST", "/trees", `{"name":"r"}`, 201))
		child := partID(t, as(t, u, "alice", "POST", "/trees", `{"name":"c","parent_id":"`+root+`"}`, 201))
		as(t, u, "bob", "POST", "/trees", `{"name":"g","parent_id":"`+child+`"}`, 201)
		if r, c := getVersion(t, u, "/trees/"+root), getVersion(t, u, "/trees/"+child); r != 3 || c != 2 {
			t.Fatalf("root at %d (want 3: its create and two descendants), child at %d (want 2)", r, c)
		}
		for _, r := range storedRows(t, store, "tree") {
			if r["id"] == root {
				if got := actors(model.WritersOf(r)); !slices.Equal(got, []string{"carol", "alice", "bob"}) {
					t.Errorf("the root's writers %v", got)
				}
			}
		}
	})
}

// A declaration that cannot work is refused at the start.
func TestAWrongWritersMethodIsRefused(t *testing.T) {
	if _, err := resources([]Interface{Odd{}}); err == nil || !strings.Contains(err.Error(), "Writers() bool") {
		t.Errorf("Writers with another signature: %v", err)
	}
}

type Tree struct{ Schema }

func (Tree) Fields() []Field { return []Field{String("name")} }
func (Tree) Edges() []Edge   { return []Edge{To("parent", Tree{}).Part().Optional()} }
func (Tree) Writers() bool   { return true }

type Odd struct{ Schema }

func (Odd) Fields() []Field { return []Field{String("name")} }
func (Odd) Writers() string { return "yes" }

// Writers of one folio, all writing lines at once: the folio is a hot row. Every write goes through (the retry of the store runs
// while its budget lasts) and the folio ends at one version for each line; the numbers are logged. The count of aborted transactions is
// the database's own and holds every serialization failure, the lines' inserts included, not the parent's alone: it is higher when the
// writers are spread over many folios, so it cannot say what the bump costs; the time can.
func TestConcurrentLineWritersOfOneFolio(t *testing.T) {
	rs, err := resources(folioSchemas)
	if err != nil {
		t.Fatal(err)
	}
	dsn := scratch(t)
	pool, err := pgxpool.New(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	ddl, err := migrate.DDL(rs)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), ddl); err != nil {
		t.Fatal(err)
	}
	a, err := New(folioSchemas, append(allowAllSeed(folioSchemas), WithPool(pool))...)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	hit := func(actor, method, path, body string) (int, string) { return asUser(a, actor, method, path, body) }
	const writers, each = 8, 25
	run := func(folios int) (time.Duration, int, []string) {
		var ids []string
		for range folios {
			c, b := hit("carol", "POST", "/folios", `{"title":"t"}`)
			if c != 201 {
				t.Fatalf("%d %s", c, b)
			}
			ids = append(ids, partID(t, b))
		}
		before := rollbacks(t, pool)
		var wg sync.WaitGroup
		var mu sync.Mutex
		bad := 0
		start := time.Now()
		for w := range writers {
			wg.Go(func() {
				for range each {
					c, b := hit(fmt.Sprintf("w%d", w), "POST", "/folio_lines", fmt.Sprintf(`{"folio_id":"%s","price":1}`, ids[w%folios]))
					if c != 201 {
						mu.Lock()
						bad++
						mu.Unlock()
						t.Logf("%d %s", c, b)
					}
				}
			})
		}
		wg.Wait()
		elapsed := time.Since(start)
		if bad > 0 {
			t.Errorf("%d of %d writes failed", bad, writers*each)
		}
		time.Sleep(1500 * time.Millisecond) // the statistics of the database are flushed lazily
		return elapsed, rollbacks(t, pool) - before, ids
	}
	hotT, hotAborts, ids := run(1)
	c, b := hit("", "GET", "/folios/"+ids[0], "")
	if v := versionOf(t, b); c != 200 || v != 1+writers*each {
		t.Errorf("the folio is version %d, want %d", v, 1+writers*each)
	}
	spreadT, spreadAborts, _ := run(writers)
	t.Logf("%d writers x %d lines on ONE folio: %v (%.0f writes/s), %d aborted transactions", writers, each, hotT.Round(time.Millisecond), float64(writers*each)/hotT.Seconds(), hotAborts)
	t.Logf("%d writers x %d lines on %d folios:  %v (%.0f writes/s), %d aborted transactions", writers, each, writers, spreadT.Round(time.Millisecond), float64(writers*each)/spreadT.Seconds(), spreadAborts)
}

// rollbacks is the count of transactions the database of pool has rolled back: the serialization failures are among them.
func rollbacks(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(t.Context(), `SELECT xact_rollback FROM pg_stat_database WHERE datname = current_database()`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Variant is a part of a line, which is a part of a folio: a chain of three.
type Variant struct{ Schema }

func (Variant) Fields() []Field { return []Field{String("name").MaxLen(20)} }
func (Variant) Edges() []Edge   { return []Edge{To("folio_line", FolioLine{}).Part()} }
func (Variant) Policy() Rule {
	return func(context.Context, Reader, Request) (Decision, error) { return Allow(), nil }
}

// A write of a part of a part reaches the whole at the top: the line and the folio are bumped, once, and the actor is among the
// writers of both when both keep them. A line that keeps them too is checked below.
func TestAWriteOfAPartOfAPartBumpsTheWholeChain(t *testing.T) {
	onEachStoreAs(t, []Interface{Folio{}, FolioLine{}, Variant{}}, func(t *testing.T, u string, store model.Store, _ string) {
		f := partID(t, as(t, u, "carol", "POST", "/folios", `{"title":"t"}`, 201))
		l := partID(t, as(t, u, "carol", "POST", "/folio_lines", `{"folio_id":"`+f+`","price":900}`, 201))
		if v := getVersion(t, u, "/folios/"+f); v != 2 {
			t.Fatalf("folio %d", v)
		}
		o := partID(t, as(t, u, "alice", "POST", "/variants", `{"folio_line_id":"`+l+`","name":"red"}`, 201))
		op := "/variants/" + o
		check := func(what string, folio, line int) {
			t.Helper()
			if v := getVersion(t, u, "/folios/"+f); v != folio {
				t.Fatalf("after %s the folio is version %d, want %d", what, v, folio)
			}
			if v := getVersion(t, u, "/folio_lines/"+l); v != line {
				t.Fatalf("after %s the line is version %d, want %d", what, v, line)
			}
		}
		check("a create of a variant", 3, 2)
		as(t, u, "alice", "PATCH", op, `{"name":"blue"}`, 200, "If-Match", etag(1))
		check("a patch", 4, 3)
		as(t, u, "alice", "DELETE", op, "", 204, "If-Match", etag(2))
		check("a delete", 5, 4)
		as(t, u, "bob", "POST", op+"/restore", "", 200, "If-Match", etag(3))
		check("a restore", 6, 5)
		// the order's If-Match from before an option changed is stale: an approval cannot pass over it
		as(t, u, "dan", "PATCH", "/folios/"+f, `{"status":"approved"}`, 412, "If-Match", etag(2))
		for _, r := range storedRows(t, store, "folio") {
			if got := actors(model.WritersOf(r)); !slices.Equal(got, []string{"carol", "alice", "bob"}) {
				t.Errorf("the folio's writers %v: the writes of its variants are not in it", got)
			}
		}
	})
}

// An agent acting for a person is recorded apart from the person: the actor is the person, via is the agent; the person writing
// themselves is another element with no via. The rule of the folio sees both through Request.Writers, so it may count the
// person who only instructed the agent, or not.
func TestAnAgentActingForAPersonIsRecordedApartFromThem(t *testing.T) {
	onEachStoreAs(t, folioSchemas, func(t *testing.T, u string, store model.Store, _ string) {
		f := partID(t, as(t, u, "carol", "POST", "/folios", `{"title":"t"}`, 201))
		l := partID(t, as(t, u, "alice", "POST", "/folio_lines", `{"folio_id":"`+f+`","price":1}`, 201, "X-Via", "bot"))
		writers := func() []model.Author { return model.WritersOf(storedRows(t, store, "folio")[0]) }
		want := []model.Author{{Actor: "carol"}, {Actor: "alice", Via: "bot"}}
		if got := writers(); !slices.Equal(got, want) {
			t.Fatalf("writers %v, want %v", got, want)
		}
		as(t, u, "alice", "PATCH", "/folio_lines/"+l, `{"price":2}`, 200, "If-Match", etag(1), "X-Via", "bot") // again, the same pair
		if got := writers(); !slices.Equal(got, want) {
			t.Fatalf("the same agent for the same person is one writer: %v", got)
		}
		as(t, u, "alice", "PATCH", "/folio_lines/"+l, `{"price":3}`, 200, "If-Match", etag(2))
		want = append(want, model.Author{Actor: "alice"})
		if got := writers(); !slices.Equal(got, want) {
			t.Fatalf("alice herself is a third writer with no via: %v, want %v", got, want)
		}
		// the rule gets the pair, and a rule that does not count what the person's agent wrote reads the via
		folioSeenMu.Lock()
		folioSeen = nil
		folioSeenMu.Unlock()
		patchNow(t, u, "carol", "/folios/"+f, `{"title":"u"}`, 200)
		folioSeenMu.Lock()
		defer folioSeenMu.Unlock()
		if last := folioSeen[len(folioSeen)-1]; !slices.Equal(last.Writers, want) {
			t.Errorf("the rule saw %v, want %v", last.Writers, want)
		}
	})
}

// The verifier of WithAuth says the agent in Principal.Via: the actor stays the person, and a write records both.
func TestAPrincipalThatActsThroughAnAgentIsRecordedWithIt(t *testing.T) {
	verify := func(_ context.Context, token string) (Principal, error) {
		p := Principal{Actor: "alice", Audience: []string{"http://127.0.0.1"}}
		switch token {
		case "agent":
			p.Via = "bot"
		case "forged": // a free claim named via is not an agent
			p.Claims = map[string]any{"via": "evil"}
		}
		return p, nil
	}
	_, ts := memoryApp(t, folioSchemas, WithAuth("http://127.0.0.1", verify, "https://idp.example.com"))
	call := func(token, method, path, body string, want int, h ...string) string {
		t.Helper()
		c, b := send(t, method, ts.URL+path, body, "", append([]string{"Authorization", "Bearer " + token}, h...)...)
		if c != want {
			t.Fatalf("%s %s: %d, want %d: %s", method, path, c, want, b)
		}
		return b
	}
	f := partID(t, call("person", "POST", "/folios", `{"title":"t"}`, 201))
	folioSeenMu.Lock()
	folioSeen = nil
	folioSeenMu.Unlock()
	call("agent", "POST", "/folio_lines", `{"folio_id":"`+f+`","price":1}`, 201)
	call("person", "POST", "/folio_lines", `{"folio_id":"`+f+`","price":2}`, 201)
	call("forged", "POST", "/folio_lines", `{"folio_id":"`+f+`","price":3}`, 201)
	call("person", "PATCH", "/folios/"+f, `{"title":"u"}`, 200, "If-Match", etag(4), "Content-Type", "application/merge-patch+json")
	folioSeenMu.Lock()
	defer folioSeenMu.Unlock()
	want := []model.Author{{Actor: "alice"}, {Actor: "alice", Via: "bot"}}
	if last := folioSeen[len(folioSeen)-1]; !slices.Equal(last.Writers, want) {
		t.Errorf("the rule saw %v, want %v", last.Writers, want)
	}
}

// An agent name that is not text is refused like an actor that is not: it would fail the statement that stores the writers.
func TestAnAgentThatIsNotTextIsRefused(t *testing.T) {
	a, err := New(folioSchemas, append(allowAllSeed(folioSchemas), InMemory())...)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	for _, via := range []string{"a\x00b", "\xff"} {
		req := httptest.NewRequest("GET", "/folios", nil)
		req.Host = "localhost"
		req.Header.Set("X-Actor", "alice")
		req.Header.Set("X-Via", via)
		w := httptest.NewRecorder()
		asActor(a).ServeHTTP(w, req)
		if w.Code != 400 || !strings.Contains(w.Body.String(), "invalid_header") {
			t.Errorf("via %q: %d %s", via, w.Code, w.Body.String())
		}
	}
}

// Ledger2 keeps its writers and has a rule whose scope is a tree (an Any of two statuses, and an Exists over its lines): the tree
// is tested on the stored record and on the one the write leaves, whose writers the write appends in the same UPDATE.
type Ledger2 struct{ Schema }

func (Ledger2) Fields() []Field {
	return []Field{String("title").MaxLen(20), Enum("status").Values("draft", "submitted", "approved").Default("draft")}
}
func (Ledger2) Writers() bool { return true }

func TestAScopeTreeOnAResourceThatKeepsWritersHoldsOnOldAndNew(t *testing.T) {
	onEachStoreAs(t, []Interface{Ledger2{}}, func(t *testing.T, u string, store model.Store, _ string) {
		l := partID(t, as(t, u, "carol", "POST", "/ledger2s", `{"title":"t"}`, 201))
		patchNow(t, u, "alice", "/ledger2s/"+l, `{"status":"submitted"}`, 200)
		patchNow(t, u, "bob", "/ledger2s/"+l, `{"status":"approved"}`, 403) // the new record is outside the tree
		if got := actors(model.WritersOf(storedRows(t, store, "ledger2")[0])); !slices.Equal(got, []string{"carol", "alice"}) {
			t.Fatalf("writers %v: a refused write must not leave its writer", got)
		}
	})
}

// The four cases of the oversight rule (docs/policy.md): Ana is exempt from her agent's writes only when every writer is an agent of
// hers. The agent that wrote cannot approve either, and the approver's own agent counts.
func TestTheOversightRuleOfTheExample(t *testing.T) {
	folioSolo.Store(true)
	t.Cleanup(func() { folioSolo.Store(false) })
	onEachStoreAs(t, folioSchemas, func(t *testing.T, u string, _ model.Store, _ string) {
		approve := func(who string, f string, want int) {
			t.Helper()
			patchNow(t, u, who, "/folios/"+f, `{"status":"approved"}`, want)
		}
		agent := func(h ...string) []string { return append([]string{"X-Via", "bot"}, h...) }
		// 1. Ana's agent drafts and submits; Ana confirms: accepted
		f := partID(t, as(t, u, "ana", "POST", "/folios", `{"title":"t"}`, 201, agent()...))
		as(t, u, "ana", "PATCH", "/folios/"+f, `{"status":"submitted"}`, 200, agent("If-Match", etag(1))...)
		approve("ana", f, 200)

		// 2. the edit door: Carol creates, Ana's agent raises a line, Carol submits, Ana approves: refused
		f = partID(t, as(t, u, "carol", "POST", "/folios", `{"title":"t"}`, 201))
		as(t, u, "ana", "POST", "/folio_lines", `{"folio_id":"`+f+`","price":9}`, 201, agent()...)
		patchNow(t, u, "carol", "/folios/"+f, `{"status":"submitted"}`, 200)
		approve("ana", f, 403)
		approve("dan", f, 200)

		// 3. Ana edits herself: refused
		f = partID(t, as(t, u, "ana", "POST", "/folios", `{"title":"t"}`, 201, agent()...))
		as(t, u, "ana", "POST", "/folio_lines", `{"folio_id":"`+f+`","price":9}`, 201)
		patchNow(t, u, "ana", "/folios/"+f, `{"status":"submitted"}`, 200)
		approve("ana", f, 403)

		// 4. Ana's agent drafts, Carol submits, Ana approves: refused
		f = partID(t, as(t, u, "ana", "POST", "/folios", `{"title":"t"}`, 201, agent()...))
		patchNow(t, u, "carol", "/folios/"+f, `{"status":"submitted"}`, 200)
		approve("ana", f, 403)

		// 5. two people's agents: Dan's agent creates, Ana's agent adds a line, then Carol submits (or an agent of Dan's does): refused
		f = partID(t, as(t, u, "dan", "POST", "/folios", `{"title":"t"}`, 201, agent()...))
		as(t, u, "ana", "POST", "/folio_lines", `{"folio_id":"`+f+`","price":9}`, 201, agent()...)
		patchNow(t, u, "carol", "/folios/"+f, `{"status":"submitted"}`, 200)
		approve("ana", f, 403)
		f = partID(t, as(t, u, "dan", "POST", "/folios", `{"title":"t"}`, 201, agent()...))
		as(t, u, "ana", "POST", "/folio_lines", `{"folio_id":"`+f+`","price":9}`, 201, agent()...)
		as(t, u, "dan", "PATCH", "/folios/"+f, `{"status":"submitted"}`, 200, agent("If-Match", etag(getVersion(t, u, "/folios/"+f)))...)
		approve("ana", f, 403) // every write is an agent's, none is Ana's own, and Dan's is not hers

		// the agent that wrote does not approve, for Ana or for Dan
		f = partID(t, as(t, u, "dan", "POST", "/folios", `{"title":"t"}`, 201, agent()...))
		patchNow(t, u, "carol", "/folios/"+f, `{"status":"submitted"}`, 200)
		approve("bot", f, 403)
	})
}

// The agent an approver acts through is in the check: dan's agent drafts, and ana, through the same agent, may not approve.
func TestTheApproversOwnAgentIsCountedByTheExample(t *testing.T) {
	verify := func(_ context.Context, token string) (Principal, error) {
		actor, via, _ := strings.Cut(token, "-")
		p := Principal{Actor: actor, Audience: []string{"http://127.0.0.1"}}
		if via != "" {
			p.Via = via
		}
		return p, nil
	}
	_, ts := memoryApp(t, folioSchemas, WithAuth("http://127.0.0.1", verify, "https://idp.example.com"))
	call := func(token, method, path, body string, want int, h ...string) string {
		t.Helper()
		c, b := send(t, method, ts.URL+path, body, "", append([]string{"Authorization", "Bearer " + token}, h...)...)
		if c != want {
			t.Fatalf("%s %s by %s: %d, want %d: %s", method, path, token, c, want, b)
		}
		return b
	}
	patch := func(token, path, body string, v, want int) {
		call(token, "PATCH", path, body, want, "If-Match", etag(v), "Content-Type", "application/merge-patch+json")
	}
	f := partID(t, call("dan-bot", "POST", "/folios", `{"title":"t"}`, 201))
	patch("carol", "/folios/"+f, `{"status":"submitted"}`, 1, 200)
	patch("ana-bot", "/folios/"+f, `{"status":"approved"}`, 2, 403) // the writer {dan, bot}: ana's agent is bot
	patch("ana", "/folios/"+f, `{"status":"approved"}`, 2, 200)
}

// The relaxation does not reach an approver who acts through an agent: ana-bot drafts, Carol submits, ana-bot approves.
func TestAnApproverActingThroughAnAgentIsNotExempt(t *testing.T) {
	folioSolo.Store(true)
	t.Cleanup(func() { folioSolo.Store(false) })
	verify := func(_ context.Context, token string) (Principal, error) {
		actor, via, _ := strings.Cut(token, "-")
		p := Principal{Actor: actor, Audience: []string{"http://127.0.0.1"}}
		if via != "" {
			p.Via = via
		}
		return p, nil
	}
	_, ts := memoryApp(t, folioSchemas, WithAuth("http://127.0.0.1", verify, "https://idp.example.com"))
	call := func(token, method, path, body string, want int, h ...string) string {
		t.Helper()
		c, b := send(t, method, ts.URL+path, body, "", append([]string{"Authorization", "Bearer " + token}, h...)...)
		if c != want {
			t.Fatalf("%s %s by %s: %d, want %d: %s", method, path, token, c, want, b)
		}
		return b
	}
	patch := func(token, path, body string, v, want int) {
		call(token, "PATCH", path, body, want, "If-Match", etag(v), "Content-Type", "application/merge-patch+json")
	}
	// ana-bot drafts and submits, ana-bot approves: every writer is her agent, but the approver acts through one: refused (and Ana herself is not)
	f := partID(t, call("ana-bot", "POST", "/folios", `{"title":"t"}`, 201))
	patch("ana-bot", "/folios/"+f, `{"status":"submitted"}`, 1, 200)
	patch("ana-bot", "/folios/"+f, `{"status":"approved"}`, 2, 403)
	patch("ana", "/folios/"+f, `{"status":"approved"}`, 2, 200)
	// ana-bot drafts, Carol submits, ana-bot approves: refused
	f = partID(t, call("ana-bot", "POST", "/folios", `{"title":"t"}`, 201))
	patch("carol", "/folios/"+f, `{"status":"submitted"}`, 1, 200)
	patch("ana-bot", "/folios/"+f, `{"status":"approved"}`, 2, 403)
}

// The default of the docs is the strict rule: an agent's write is its person's, so the person who had the agent write is a writer and
// another person approves; the person who instructed an agent is refused even when nobody else wrote.
func TestTheStrictRuleOfTheExample(t *testing.T) {
	onEachStoreAs(t, folioSchemas, func(t *testing.T, u string, _ model.Store, _ string) {
		agent := func(h ...string) []string { return append([]string{"X-Via", "bot"}, h...) }
		f := partID(t, as(t, u, "ana", "POST", "/folios", `{"title":"t"}`, 201, agent()...))
		as(t, u, "ana", "PATCH", "/folios/"+f, `{"status":"submitted"}`, 200, agent("If-Match", etag(1))...)
		patchNow(t, u, "ana", "/folios/"+f, `{"status":"approved"}`, 403) // her agent drafted it: she is a writer
		patchNow(t, u, "bot", "/folios/"+f, `{"status":"approved"}`, 403) // and the agent does not approve
		patchNow(t, u, "carol", "/folios/"+f, `{"status":"approved"}`, 200)
		// the edit door is shut as well: Carol creates, Ana's agent edits, Carol submits
		f = partID(t, as(t, u, "carol", "POST", "/folios", `{"title":"t"}`, 201))
		as(t, u, "ana", "POST", "/folio_lines", `{"folio_id":"`+f+`","price":9}`, 201, agent()...)
		patchNow(t, u, "carol", "/folios/"+f, `{"status":"submitted"}`, 200)
		patchNow(t, u, "ana", "/folios/"+f, `{"status":"approved"}`, 403)
		patchNow(t, u, "dan", "/folios/"+f, `{"status":"approved"}`, 200)
	})
}

// The statement of docs/policy.md seeds the set of a row written before the resource kept writers, from created_by and updated_by: the
// creator first, the editor next, once each, and no set for a row that has neither.
func TestTheBackfillOfTheDocsSeedsTheWritersOfOldRows(t *testing.T) {
	doc, err := os.ReadFile("docs/policy.md")
	if err != nil {
		t.Fatal(err)
	}
	_, rest, _ := strings.Cut(string(doc), "```sql\n")
	stmt, _, _ := strings.Cut(rest, "```")
	stmt = strings.ReplaceAll(stmt, "orders", "folios")
	rs, err := resources(folioSchemas)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(t.Context(), scratch(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	ddl, _ := migrate.DDL(rs)
	if _, err := pool.Exec(t.Context(), ddl); err != nil {
		t.Fatal(err)
	}
	a, err := New(folioSchemas, append(allowAllSeed(folioSchemas), WithPool(pool))...)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	c, b := asUser(a, "carol", "POST", "/folios", `{"title":"t"}`)
	if c != 201 {
		t.Fatal(c, b)
	}
	f := partID(t, b)
	if c, b = asUser(a, "alice", "PATCH", "/folios/"+f, `{"title":"u"}`, "If-Match", etag(1), "Content-Type", "application/merge-patch+json"); c != 200 {
		t.Fatal(c, b)
	}
	c, b = asUser(a, "", "POST", "/folios", `{"title":"anonymous"}`)
	if c != 201 {
		t.Fatal(c, b)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE folios SET z0_writers = NULL`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), stmt); err != nil {
		t.Fatalf("%v\n%s", err, stmt)
	}
	var set, none *string
	if err := pool.QueryRow(t.Context(), `SELECT z0_writers::text FROM folios WHERE id = $1`, f).Scan(&set); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(t.Context(), `SELECT z0_writers::text FROM folios WHERE created_by IS NULL`).Scan(&none); err != nil {
		t.Fatal(err)
	}
	if set == nil || *set != `[{"actor": "carol"}, {"actor": "alice"}]` || none != nil {
		t.Fatalf("seeded %v, and %v for a row with no writer", set, none)
	}
}
