// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Scribe writes a Mug for a person through the Writer of its Hook: mode names the write, target the record and text the name.
type Scribe struct{ Schema }

func (Scribe) Fields() []Field {
	return []Field{String("mode").MaxLen(10), String("target").MaxLen(40).Optional(), String("text").MaxLen(40).Optional()}
}

func (Scribe) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if req.Op != OpCreate {
			return nil
		}
		w := WriterFrom(ctx)
		target, _ := rec["target"].(string)
		text, _ := rec["text"].(string)
		var err error
		switch rec["mode"] {
		case "create":
			_, err = w.Create("mug", map[string]any{"name": text, "rank": 1})
		case "update":
			err = w.Update("mug", target, map[string]any{"name": text, "rank": 1})
		case "patch":
			err = w.Patch("mug", target, map[string]any{"name": text})
		case "delete":
			err = w.Delete("mug", target)
		case "restore":
			err = w.Restore("mug", target)
		}
		return err
	}
}

const mugWrites = `{"key":"writes","when":{"all":[{"field":"$request.kind","eq":"person"},{"field":"$request.action","in":["create","update","patch","delete","restore"]}]},"then":{"effect":"allow"}}`

// writeSeed lets a person write and read Mug as mugReaders say, and create a Scribe.
func writeSeed() []byte {
	return []byte(`[{"name":"mugs","resource":"mug","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},` +
		`{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` + mugWrites + `,` + mugReaders + `]}},` +
		`{"name":"scribes","resource":"scribe","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],` +
		`"default":{"effect":"deny"},"rows":[` + personCreates + `]}}]`)
}

var mugSchemas = []Interface{Mug{}, Scribe{}}

// mugStores runs test on the memory store (pool nil) and on PostgreSQL (its pool, to read the folded column), over Mug and Scribe.
func mugStores(t *testing.T, test func(t *testing.T, a *App, ts *httptest.Server, pool *pgxpool.Pool), opts ...Option) {
	opts = append([]Option{WithAuth(authRes, kindVerifier, "https://idp.example.com"), WithSeed(writeSeed()), WithAnonymous()}, opts...)
	t.Run("memory", func(t *testing.T) {
		a, ts := memoryApp(t, mugSchemas, opts...)
		test(t, a, ts, nil)
	})
	t.Run("postgres", func(t *testing.T) {
		u := scratch(t)
		var out, errs syncBuffer
		if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &out, &errs, mugSchemas, append(allowAllSeed(mugSchemas), opts...)...); code != 0 {
			t.Fatalf("ddl: %d %s", code, errs.String())
		}
		exec(t, u, out.String())
		pool, err := pgxpool.New(context.Background(), u)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		a, err := New(mugSchemas, append(allowAllSeed(mugSchemas), append([]Option{WithPool(pool)}, opts...)...)...)
		if err != nil {
			t.Fatal(err)
		}
		ts := httptest.NewServer(a)
		t.Cleanup(func() { ts.Close(); a.Close() })
		test(t, a, ts, pool)
	})
}

// asPerson is a request of a person: the answer is checked against want, and its body returned.
func asPerson(t *testing.T, method, url, body string, want int, h ...string) string {
	t.Helper()
	if method == "PATCH" {
		h = append(h, "Content-Type", "application/merge-patch+json")
	}
	code, _, out := hdo(t, method, url, body, append(bearerOf("person"), h...)...)
	if code != want {
		t.Fatalf("%s %s: %d, want %d: %s", method, url, code, want, out)
	}
	return out
}

// prefixIs checks that ?name_prefix=q finds exactly the records of want.
func prefixIs(t *testing.T, base, step, q string, want ...string) {
	t.Helper()
	p, _ := listMugs(t, base, "name_prefix="+q)
	if got := sorted(idsOf(p)); !slices.Equal(got, sorted(want)) {
		t.Errorf("%s: ?name_prefix=%s found %v, want %v", step, q, got, sorted(want))
	}
}

// TestPrefixFollowsEveryWrite: a prefix finds a record by the name it has now and by no name it had, after each kind of write of the
// field: create, PUT, PATCH, delete and restore, a batch of them, the Hook's Writer (the five calls), and (on PostgreSQL) a module's Do.
// The folded column is written with the value, so a write that left it stale would make a search miss or find a record wrongly.
func TestPrefixFollowsEveryWrite(t *testing.T) {
	t.Parallel()
	mugStores(t, func(t *testing.T, a *App, ts *httptest.Server, pool *pgxpool.Pool) {
		base := ts.URL + "/mugs"
		scribe := func(mode, target, text string) {
			t.Helper()
			asPerson(t, "POST", ts.URL+"/scribes", fmt.Sprintf(`{"mode":%q,"target":%q,"text":%q}`, mode, target, text), 201)
		}
		id := idOf(t, asPerson(t, "POST", base, `{"name":"Alpha","rank":1}`, 201))
		prefixIs(t, base, "create", "alp", id)

		asPerson(t, "PUT", base+"/"+id, `{"name":"Bêta","rank":1}`, 200, "If-Match", `"1"`)
		prefixIs(t, base, "PUT", "alp")
		prefixIs(t, base, "PUT", "beta", id)

		asPerson(t, "PATCH", base+"/"+id, `{"name":"Gamma"}`, 200, "If-Match", `"2"`)
		prefixIs(t, base, "PATCH", "beta")
		prefixIs(t, base, "PATCH", "gam", id)

		asPerson(t, "DELETE", base+"/"+id, "", 204, "If-Match", `"3"`)
		prefixIs(t, base, "delete", "gam")
		asPerson(t, "POST", base+"/"+id+"/restore", "", 200, "If-Match", `"4"`)
		prefixIs(t, base, "restore", "gam", id)

		item := func(op string, v int, body string) string {
			return fmt.Sprintf(`{"resource":"mugs","op":%q,"id":%q,"if_match":%d%s}`, op, id, v, body)
		}
		asPerson(t, "POST", ts.URL+"/batch", `{"operations":[{"resource":"mugs","op":"create","body":{"name":"Delta","rank":1}},`+
			item("update", 5, `,"body":{"name":"Epsilon","rank":1}`)+`,`+item("patch", 6, `,"body":{"name":"Zeta"}`)+`]}`, 200)
		prefixIs(t, base, "batch", "gam")
		prefixIs(t, base, "batch", "eps")
		prefixIs(t, base, "batch", "zet", id)
		p, _ := listMugs(t, base, "name_prefix=del")
		if len(p.Items) != 1 {
			t.Errorf("batch create: %v", idsOf(p))
		}
		delta := idsOf(p)[0]
		asPerson(t, "POST", ts.URL+"/batch", `{"operations":[`+item("delete", 7, "")+`]}`, 200)
		prefixIs(t, base, "batch delete", "zet")
		asPerson(t, "POST", ts.URL+"/batch", `{"operations":[`+item("restore", 8, "")+`]}`, 200)
		prefixIs(t, base, "batch restore", "zet", id)

		scribe("update", id, "Eta")
		prefixIs(t, base, "Writer.Update", "zet")
		prefixIs(t, base, "Writer.Update", "eta", id)
		scribe("patch", id, "Theta")
		prefixIs(t, base, "Writer.Patch", "eta")
		prefixIs(t, base, "Writer.Patch", "the", id)
		scribe("delete", id, "")
		prefixIs(t, base, "Writer.Delete", "the")
		scribe("restore", id, "")
		prefixIs(t, base, "Writer.Restore", "the", id)
		scribe("create", "", "Iota")
		p, _ = listMugs(t, base, "name_prefix=iot")
		if len(p.Items) != 1 {
			t.Errorf("Writer.Create: %v", idsOf(p))
		}

		if pool == nil {
			return // z0.Do is PostgreSQL only
		}
		ctx := a.carry(t.Context())
		var made string
		err := Do(ctx, As(ann), func(tx Tx) error {
			rec, err := tx.Create("mug", map[string]any{"name": "Kappa", "rank": 1})
			if err != nil {
				return err
			}
			made, _ = rec["id"].(string)
			if _, err = tx.Update("mug", id, map[string]any{"name": "Lambda", "rank": 1}); err != nil {
				return err
			}
			_, err = tx.Patch("mug", delta, map[string]any{"name": "Mu"})
			return err
		})
		if err != nil {
			t.Fatalf("Do: %v", err)
		}
		prefixIs(t, base, "Do", "the")
		prefixIs(t, base, "Do", "lam", id)
		prefixIs(t, base, "Do", "mu", delta)
		prefixIs(t, base, "Do", "kap", made)
		if err := Do(ctx, As(ann), func(tx Tx) error { _, err := tx.Delete("mug", made); return err }); err != nil {
			t.Fatalf("Do delete: %v", err)
		}
		prefixIs(t, base, "Do delete", "kap")
		if err := Do(ctx, As(ann), func(tx Tx) error { _, err := tx.Restore("mug", made); return err }); err != nil {
			t.Fatalf("Do restore: %v", err)
		}
		prefixIs(t, base, "Do restore", "kap", made)
	})
}

// TestPrefixFoldColumn (PostgreSQL): the folded column holds fold(name) after a create and after a PUT and a PATCH, NULL where the field is
// NULL; the index of it is a btree of text_pattern_ops over the live rows; and the column is no field of the record.
func TestPrefixFoldColumn(t *testing.T) {
	t.Parallel()
	mugStores(t, func(t *testing.T, a *App, ts *httptest.Server, pool *pgxpool.Pool) {
		if pool == nil {
			return
		}
		base := ts.URL + "/mugs"
		id := idOf(t, asPerson(t, "POST", base, `{"name":"Nguyễn Văn","rank":1}`, 201))
		column := func() (name, note *string) {
			if err := pool.QueryRow(t.Context(), `SELECT name_fold, note_fold FROM mugs WHERE id = $1`, id).Scan(&name, &note); err != nil {
				t.Fatal(err)
			}
			return name, note
		}
		check := func(step, want string) {
			t.Helper()
			if name, note := column(); name == nil || *name != want || note != nil {
				t.Errorf("%s: name_fold %v note_fold %v, want %q and NULL", step, name, note, want)
			}
		}
		check("create", "nguyen van")
		asPerson(t, "PUT", base+"/"+id, `{"name":"ÁNH","rank":1}`, 200, "If-Match", `"1"`)
		check("PUT", "anh")
		asPerson(t, "PATCH", base+"/"+id, `{"name":"Quỳnh"}`, 200, "If-Match", `"2"`)
		check("PATCH", "quynh")
		if got, want := model.DefaultFold("Quỳnh"), "quynh"; got != want {
			t.Errorf("fold: %q", got)
		}
		var def string
		if err := pool.QueryRow(t.Context(), `SELECT indexdef FROM pg_indexes WHERE tablename = 'mugs' AND indexdef LIKE '%name_fold%'`).Scan(&def); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(def, "btree") || !strings.Contains(def, "text_pattern_ops") || !strings.Contains(def, "deleted_at IS NULL") {
			t.Errorf("the index of the folded column: %s", def)
		}
		rec := asPerson(t, "GET", base+"/"+id, "", 200)
		var m map[string]any
		_ = json.Unmarshal([]byte(rec), &m)
		for k := range m {
			if strings.HasSuffix(k, "_fold") {
				t.Errorf("the record holds %s", k)
			}
		}
	})
}

// TestPrefixBackfill (PostgreSQL): rows that were there before the column held a folded text (its value NULL) are folded when the app
// starts, before it serves a list: a prefix finds them, and the version and update time of the rows are what they were.
func TestPrefixBackfill(t *testing.T) {
	t.Parallel()
	mugStores(t, func(t *testing.T, a *App, ts *httptest.Server, pool *pgxpool.Pool) {
		if pool == nil {
			return
		}
		base := ts.URL + "/mugs"
		var ids []string
		for _, n := range []string{"Nguyễn A", "Nguyen B", "Tran C"} {
			ids = append(ids, idOf(t, asPerson(t, "POST", base, `{"name":"`+n+`","rank":1}`, 201)))
		}
		var before []string
		read := func() []string {
			rows, err := pool.Query(t.Context(), `SELECT version::text || ' ' || updated_at::text FROM mugs ORDER BY id`)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			var out []string
			for rows.Next() {
				var s string
				_ = rows.Scan(&s)
				out = append(out, s)
			}
			return out
		}
		before = read()
		if _, err := pool.Exec(t.Context(), `UPDATE mugs SET name_fold = NULL, note_fold = NULL`); err != nil {
			t.Fatal(err)
		}
		a2, err := New(mugSchemas, append(allowAllSeed(mugSchemas), WithPool(pool), WithAuth(authRes, kindVerifier, "https://idp.example.com"), WithSeed(writeSeed()), WithAnonymous())...)
		if err != nil {
			t.Fatal(err)
		}
		ts2 := httptest.NewServer(a2)
		t.Cleanup(func() { ts2.Close(); a2.Close() })
		prefixIs(t, ts2.URL+"/mugs", "backfill", "ngu", ids[0], ids[1])
		prefixIs(t, ts2.URL+"/mugs", "backfill", "tr", ids[2])
		if after := read(); !slices.Equal(before, after) {
			t.Errorf("the backfill changed the version or the update time: %v then %v", before, after)
		}
		var nulls int
		if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM mugs WHERE name_fold IS NULL`).Scan(&nulls); err != nil || nulls != 0 {
			t.Errorf("rows left unfolded: %d (%v)", nulls, err)
		}
	})
}

// restartOn starts another app over the pool of mugStores, as a replica or a later start does, and returns it with its server.
func restartOn(t *testing.T, pool *pgxpool.Pool, opts ...Option) (*App, *httptest.Server, error) {
	t.Helper()
	opts = append([]Option{WithPool(pool), WithAuth(authRes, kindVerifier, "https://idp.example.com"), WithSeed(writeSeed()), WithAnonymous()}, opts...)
	a, err := New(mugSchemas, append(allowAllSeed(mugSchemas), opts...)...)
	if err != nil {
		return nil, nil, err
	}
	ts := httptest.NewServer(a)
	t.Cleanup(func() { ts.Close(); a.Close() })
	return a, ts, nil
}

// unfolded is how many rows of mugs hold a name and no folded name.
func unfolded(t *testing.T, pool *pgxpool.Pool) (n int) {
	t.Helper()
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM mugs WHERE name IS NOT NULL AND name_fold IS NULL`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestPrefixBackfillBatches (PostgreSQL): with a batch of 2, 9 rows take five transactions, each of which starts after the id the last one
// ended on: every row is folded once, a prefix finds them all, and the version and update time stay.
func TestPrefixBackfillBatches(t *testing.T) {
	t.Parallel()
	mugStores(t, func(t *testing.T, a *App, ts *httptest.Server, pool *pgxpool.Pool) {
		if pool == nil {
			return
		}
		var ids []string
		for i := range 9 {
			ids = append(ids, idOf(t, asPerson(t, "POST", ts.URL+"/mugs", fmt.Sprintf(`{"name":"Nguyễn %d","rank":1}`, i), 201)))
		}
		var stamp string
		if err := pool.QueryRow(t.Context(), `SELECT string_agg(version::text || updated_at::text, ',' ORDER BY id) FROM mugs`).Scan(&stamp); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(t.Context(), `UPDATE mugs SET name_fold = NULL`); err != nil {
			t.Fatal(err)
		}
		postgres.FoldBatch.Store(2)
		t.Cleanup(func() { postgres.FoldBatch.Store(0) })
		_, ts2, err := restartOn(t, pool)
		if err != nil {
			t.Fatal(err)
		}
		if n := unfolded(t, pool); n != 0 {
			t.Errorf("%d rows left unfolded with a batch of 2", n)
		}
		prefixIs(t, ts2.URL+"/mugs", "batches", "nguyen", ids...)
		var after string
		if err := pool.QueryRow(t.Context(), `SELECT string_agg(version::text || updated_at::text, ',' ORDER BY id) FROM mugs`).Scan(&after); err != nil || after != stamp {
			t.Errorf("the backfill changed the version or the update time: %v", err)
		}
	})
}

// TestPrefixBackfillTogether (PostgreSQL): replicas that start at once, over rows none has folded, all start (no serialization failure
// reaches New) and the rows end folded.
func TestPrefixBackfillTogether(t *testing.T) {
	t.Parallel()
	mugStores(t, func(t *testing.T, a *App, ts *httptest.Server, pool *pgxpool.Pool) {
		if pool == nil {
			return
		}
		for i := range 60 {
			asPerson(t, "POST", ts.URL+"/mugs", fmt.Sprintf(`{"name":"Nguyễn %d","rank":1}`, i), 201)
		}
		if _, err := pool.Exec(t.Context(), `UPDATE mugs SET name_fold = NULL`); err != nil {
			t.Fatal(err)
		}
		postgres.FoldBatch.Store(3)
		t.Cleanup(func() { postgres.FoldBatch.Store(0) })
		errs := make(chan error, 4)
		for range cap(errs) {
			go func() { _, _, err := restartOn(t, pool); errs <- err }()
		}
		for range cap(errs) {
			if err := <-errs; err != nil {
				t.Errorf("a replica did not start: %v", err)
			}
		}
		if n := unfolded(t, pool); n != 0 {
			t.Errorf("%d rows left unfolded", n)
		}
	})
}

// Tome has a searched text of the longest length an indexed String may have.
type Tome struct{ Schema }

func (Tome) Fields() []Field { return []Field{String("text").MaxLen(500).Filter().Search()} }

// TestPrefixWidestFold: 500 characters that the fold widens the most (U+FDFA gives 18 letters: 1,500 bytes become over 16,000) are
// written, and found by a prefix, on both stores: the entry of the folded index stays within what PostgreSQL takes.
func TestPrefixWidestFold(t *testing.T) {
	onBothStores(t, func(t *testing.T, mk appMaker) {
		seed := `[{"name":"tomes","resource":"tome","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],` +
			`"default":{"effect":"deny"},"rows":[{"key":"all","when":{"all":[{"field":"$request.kind","eq":"person"}]},"then":{"effect":"allow"}}]}}]`
		_, ts := mk(t, []Interface{Tome{}}, WithAuth(authRes, kindVerifier, "https://idp.example.com"), WithSeed([]byte(seed)), WithAnonymous())
		wide := strings.Repeat("ﷺ", 500)
		if code, _, out := hdo(t, "POST", ts.URL+"/tomes", `{"text":"`+wide+`"}`, bearerOf("person")...); code != 201 {
			t.Fatalf("the widest text: %d %s", code, out)
		}
		code, _, out := hdo(t, "GET", ts.URL+"/tomes?text_prefix="+url.QueryEscape(strings.Repeat("ﷺ", 85)), "", bearerOf("person")...)
		var p lockerPage
		if err := json.Unmarshal([]byte(out), &p); code != 200 || err != nil || len(p.Items) != 1 {
			t.Errorf("the prefix of the widest text: %d %s", code, out)
		}
	})
}

// TestRefoldSearch: after the app's fold changes, the stored texts are the old ones until RefoldSearch writes them again; it is safe to run
// twice, refuses a resource that is unknown or has no Search field, and does nothing in memory.
func TestRefoldSearch(t *testing.T) {
	t.Parallel()
	mugStores(t, func(t *testing.T, a *App, ts *httptest.Server, pool *pgxpool.Pool) {
		ctx := t.Context()
		if err := a.RefoldSearch(ctx, "nothing"); err == nil {
			t.Error("an unknown resource was accepted")
		}
		if err := a.RefoldSearch(ctx, "scribe"); err == nil {
			t.Error("a resource with no Search field was accepted")
		}
		if err := a.RefoldSearch(ctx, "mug"); err != nil {
			t.Errorf("mug: %v", err)
		}
		if pool == nil {
			return
		}
		id := idOf(t, asPerson(t, "POST", ts.URL+"/mugs", `{"name":"Đức","rank":1}`, 201))
		own := func(s string) string { return strings.NewReplacer("đ", "d").Replace(model.DefaultFold(s)) }
		a2, ts2, err := restartOn(t, pool, WithSearchFold(own))
		if err != nil {
			t.Fatal(err)
		}
		prefixIs(t, ts2.URL+"/mugs", "before the refold", "duc") // the stored text is "đuc"
		for range 2 {
			if err := a2.RefoldSearch(ctx, "mug"); err != nil {
				t.Fatal(err)
			}
		}
		prefixIs(t, ts2.URL+"/mugs", "after the refold", "duc", id)
	})
}

// TestPrefixFoldIsInNoEvent: the folded column is no part of a record, so no event a handler gets and no row of the outbox holds it (the
// REST documents, which the MCP tools carry, are held to the same by the list and OpenAPI tests).
func TestPrefixFoldIsInNoEvent(t *testing.T) {
	s := &sink{}
	mugStores(t, func(t *testing.T, a *App, ts *httptest.Server, pool *pgxpool.Pool) {
		s.mu.Lock()
		s.events = nil
		s.mu.Unlock()
		base := ts.URL + "/mugs"
		id := idOf(t, asPerson(t, "POST", base, `{"name":"Nguyễn","note":"Ghi chú","rank":1}`, 201))
		asPerson(t, "PATCH", base+"/"+id, `{"name":"Trần"}`, 200, "If-Match", `"1"`)
		s.ops(t, "create", "patch")
		s.mu.Lock()
		b, _ := json.Marshal(s.events)
		s.mu.Unlock()
		if strings.Contains(string(b), "_fold") {
			t.Errorf("the events: %s", b)
		}
		if pool != nil {
			var n int
			if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM z0_outbox o WHERE row_to_json(o)::text LIKE '%_fold%'`).Scan(&n); err != nil || n != 0 {
				t.Errorf("outbox rows with a folded text: %d (%v)", n, err)
			}
		}
	}, quick, withHandler(Handler{Name: "rec", Func: s.handle, Resources: []string{"mug"}}))
}
