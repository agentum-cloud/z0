// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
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

// folioRule is the example of docs/policy.md: an approval by one of the writers is refused. It also keeps what it was asked.
func folioRule(_ context.Context, _ Reader, req Request) (Decision, error) {
	folioSeenMu.Lock()
	folioSeen = append(folioSeen, req)
	folioSeenMu.Unlock()
	if req.Op == OpPatch && req.New["status"] == "approved" && req.Old["status"] != "approved" && slices.Contains(req.Writers, req.Actor) {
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

// asActor makes the actor of a request the header X-Actor.
func asActor(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a := r.Header.Get("X-Actor"); a != "" {
			r = r.WithContext(WithActor(r.Context(), a))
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
		if w := model.WritersOf(storedRows(t, store, "folio")[0]); !slices.Equal(w, []string{"carol", "alice"}) {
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
		writers := func() []string { return model.WritersOf(storedRows(t, store, "folio")[0]) }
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
			return r.Op == OpPatch && r.Actor == "dan" && slices.Equal(r.Writers, []string{"carol", "alice"}) && r.Old["z0_writers"] == nil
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
				if got := model.WritersOf(r); !slices.Equal(got, want) {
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
	if ddl, _ = migrate.DDL(rs); !strings.Contains(ddl, `"z0_writers" text[]`) || strings.Contains(ddl, `"z0_writers" text[] NOT NULL`) {
		t.Fatalf("the folio has a nullable text[] column z0_writers:\n%s", ddl)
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

// Declarations that cannot work are refused at the start.
func TestAPartOfItselfAndAWrongWritersMethodAreRefused(t *testing.T) {
	if _, err := resources([]Interface{Tree{}}); err == nil || !strings.Contains(err.Error(), "Part of the resource itself") {
		t.Errorf("a part of itself: %v", err)
	}
	if _, err := resources([]Interface{Odd{}}); err == nil || !strings.Contains(err.Error(), "Writers() bool") {
		t.Errorf("Writers with another signature: %v", err)
	}
}

type Tree struct{ Schema }

func (Tree) Fields() []Field { return []Field{String("name")} }
func (Tree) Edges() []Edge   { return []Edge{To("parent", Tree{}).Part().Optional()} }

type Odd struct{ Schema }

func (Odd) Fields() []Field { return []Field{String("name")} }
func (Odd) Writers() string { return "yes" }

// Writers of one folio, all writing lines at once: the folio is a hot row. Every write goes through (the retry of the store runs
// while its budget lasts) and the folio ends at one version for each line; the numbers are logged.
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
	a, err := New(folioSchemas, WithPool(pool))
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
