// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/text/unicode/norm"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
)

// ---- mask ----

// The permission tables of maskSeed judge Notice and Mailing, the target of its edge.
type Notice struct{ Schema }

func (Notice) Fields() []Field {
	return []Field{String("title").MaxLen(20), String("note").MaxLen(20).Default("")}
}
func (Notice) Edges() []Edge { return []Edge{To("mailing", Mailing{}).Optional()} }

// Scopes declares settings:reveal, the scope a token holds to see a masked field (mask_query_test).
func (Notice) Scopes() []string { return []string{"settings:reveal"} }

const (
	personCreates = `{"key":"person-creates","when":{"all":[{"field":"$request.kind","eq":"person"},{"field":"$request.action","eq":"create"}]},"then":{"effect":"allow"}}`
	memoReaders   = `{"key":"readers","when":{"all":[{"field":"$request.action","in":["get","list"]}]},"then":{"effect":"allow","fields":["title"]}}`
	openNotes     = `{"key":"open-notes","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"title","eq":"open"}]},"then":{"effect":"allow","fields":["title","note","mailing_id"]}}`
)

// maskSeed is a table of memo of rows, and a table of mailing that lets a person create and read every field.
func maskSeed(rows ...string) []byte {
	table := func(name, res string, rows ...string) string {
		return `{"name":"` + name + `","resource":"` + res + `","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},` +
			`{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` + strings.Join(rows, ",") + `]}}`
	}
	return []byte(`[` + table("notices", "notice", rows...) + `,` + table("mailings", "mailing", personCreates,
		`{"key":"read","when":{"all":[{"field":"$request.action","in":["get","list"]}]},"then":{"effect":"allow"}}`) + `]`)
}

// maskApp serves Notice and Mailing under the tables of rows; newNotice creates a memo of title as a person, with a mailing.
func maskApp(t *testing.T, rows ...string) *authFixture {
	t.Helper()
	return newAuth(t, kindVerifier, []Interface{Notice{}, Mailing{}}, WithSeed(maskSeed(rows...)), WithAnonymous())
}

func (f *authFixture) newNotice(t *testing.T, title string) string {
	t.Helper()
	w := f.send(t, "/mailings", `{"title":"m"}`, bearerOf("person")...)
	var m struct{ ID string }
	if err := json.Unmarshal(w.Body.Bytes(), &m); w.Code != 201 || err != nil {
		t.Fatalf("mailing: %d %s", w.Code, w.Body)
	}
	w = f.send(t, "/notices", `{"title":"`+title+`","note":"secret","mailing_id":"`+m.ID+`"}`, bearerOf("person")...)
	var rec struct{ ID string }
	if err := json.Unmarshal(w.Body.Bytes(), &rec); w.Code != 201 || err != nil || rec.ID == "" {
		t.Fatalf("memo: %d %s", w.Code, w.Body)
	}
	return rec.ID
}

// fieldsOf is which of names the JSON object body holds.
func fieldsOf(t *testing.T, body []byte, names ...string) map[string]bool {
	t.Helper()
	var o map[string]any
	if err := json.Unmarshal(body, &o); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	out := map[string]bool{}
	for _, n := range names {
		_, out[n] = o[n]
	}
	return out
}

var maskNames = []string{"title", "note", "mailing_id", "created_by", "updated_by"}

// A get shows the union of the fields of the allow rows true on the record (draft §6): readers gives title only; on a record titled open,
// open-notes adds note and the edge. A masked field is absent from the body, never null.
func TestMaskGet(t *testing.T) {
	t.Parallel()
	f := maskApp(t, personCreates, memoReaders, openNotes)
	closed, open := f.newNotice(t, "closed"), f.newNotice(t, "open")
	for id, want := range map[string]map[string]bool{
		closed: {"title": true},
		open:   {"title": true, "note": true, "mailing_id": true},
	} {
		w := f.do("GET", "/notices/"+id, bearerOf("person")...)
		if w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		for n, has := range fieldsOf(t, w.Body.Bytes(), maskNames...) {
			if has != want[n] {
				t.Errorf("%s: %s shown %v, want %v: %s", id, n, has, want[n], w.Body)
			}
		}
	}
}

// A list shows of each record exactly what a get of it shows.
func TestMaskListIsGet(t *testing.T) {
	t.Parallel()
	f := maskApp(t, personCreates, memoReaders, openNotes)
	f.newNotice(t, "closed")
	f.newNotice(t, "open")
	w := f.do("GET", "/notices", bearerOf("person")...)
	var l struct{ Items []json.RawMessage }
	if err := json.Unmarshal(w.Body.Bytes(), &l); w.Code != 200 || err != nil || len(l.Items) != 2 {
		t.Fatalf("%d %v %s", w.Code, err, w.Body)
	}
	notes := 0
	for _, item := range l.Items {
		var rec struct{ ID string }
		_ = json.Unmarshal(item, &rec)
		g := f.do("GET", "/notices/"+rec.ID, bearerOf("person")...)
		got, want := fieldsOf(t, item, maskNames...), fieldsOf(t, g.Body.Bytes(), maskNames...)
		for _, n := range maskNames {
			if got[n] != want[n] {
				t.Errorf("%s: %s in the list %v, in the get %v", rec.ID, n, got[n], want[n])
			}
		}
		if got["note"] {
			notes++
		}
	}
	if notes != 1 { // the open record only
		t.Errorf("the list shows the note of %d records, want 1: %s", notes, w.Body)
	}
}

// A masked edge expands nothing; the same edge where it is shown expands its target.
func TestMaskExpand(t *testing.T) {
	t.Parallel()
	f := maskApp(t, personCreates, memoReaders, openNotes)
	closed, open := f.newNotice(t, "closed"), f.newNotice(t, "open")
	for id, want := range map[string]bool{closed: false, open: true} {
		w := f.do("GET", "/notices/"+id+"?expand=mailing", append(bearerOf("person"), "Accept", "application/vnd.z0+json")...)
		if got := strings.Contains(w.Body.String(), `"_embedded":{"mailing":{`); w.Code != 200 || got != want {
			t.Errorf("%s: %d, the mailing expanded %v, want %v: %s", id, w.Code, got, want, w.Body)
		}
	}
}

// A visitor admitted by a row that lists fields sees the stamps only when the row names them.
func TestMaskVisitorStamps(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		fields string
		want   bool
	}{{`["title"]`, false}, {`["title","created_by","updated_by"]`, true}} {
		visitors := `{"key":"visitors","anonymous":true,"when":{"all":[{"field":"$request.anonymous","eq":true},{"field":"$request.action","in":["get","list"]}]},"then":{"effect":"allow","fields":` + c.fields + `}}`
		f := maskApp(t, personCreates, visitors)
		id := f.newNotice(t, "closed")
		w := f.do("GET", "/notices/"+id)
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", c.fields, w.Code, w.Body)
		}
		got := fieldsOf(t, w.Body.Bytes(), "created_by", "updated_by", "note")
		if got["created_by"] != c.want || got["updated_by"] != c.want || got["note"] {
			t.Errorf("%s: %v, want the stamps %v and no note: %s", c.fields, got, c.want, w.Body)
		}
	}
}

// The answer of a write shows what a get of the record shows: the create's answer of a memo has no note unless a get rule gives it.
func TestMaskWriteAnswer(t *testing.T) {
	t.Parallel()
	f := maskApp(t, personCreates, memoReaders)
	w := f.send(t, "/notices", `{"title":"closed","note":"secret"}`, bearerOf("person")...)
	if got := fieldsOf(t, w.Body.Bytes(), "title", "note"); w.Code != 201 || !got["title"] || got["note"] {
		t.Errorf("%d %v: %s", w.Code, got, w.Body)
	}
}

// The controls of a get are probed on the masked record, as a list's: a row that offers the update on a hidden note must not tell the
// note by its control. The note is "secret" on both records; it is shown on the open one only, so only that one offers the update.
func TestMaskGetControlsReadTheMaskedRecord(t *testing.T) {
	t.Parallel()
	edits := `{"key":"secret-edits","when":{"all":[{"field":"$request.action","in":["update","patch"]},{"field":"note","eq":"secret"}]},"then":{"effect":"allow"}}`
	f := maskApp(t, personCreates, memoReaders, openNotes, edits)
	closed, open := f.newNotice(t, "closed"), f.newNotice(t, "open")
	for id, want := range map[string]bool{closed: false, open: true} {
		w := f.do("GET", "/notices/"+id, append(bearerOf("person"), "Accept", "application/vnd.z0+json")...)
		var d struct {
			Controls map[string]any `json:"_controls"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &d) != nil {
			t.Fatalf("%s: %d %s", id, w.Code, w.Body)
		}
		_, got := d.Controls["update"]
		if got != want {
			t.Errorf("%s: the update offered %v, want %v: %v", id, got, want, d.Controls)
		}
	}
}

// Keyring is a row of a Redacted value: a get or a list of a redacted record by a token without settings:reveal
// is denied.
type Keyring struct{ Schema }

func (Keyring) Fields() []Field {
	return []Field{String("value").MaxLen(20), Bool("redacted").Default(true)}
}

// Scopes declares settings:reveal, the name the q4 row reads.
func (Keyring) Scopes() []string { return []string{"settings:reveal"} }

const q4 = `{"key":"redacted-needs-reveal","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"redacted","eq":true},{"field":"$request.scopes","lacks":"settings:reveal"}]},"then":{"effect":"deny"}}`

// The answer of an update of a Redacted record to a token without settings:reveal has no value: the record is outside its get scope
// (verdict-157-lean #1).
func TestMaskUpdateAnswerOfARedactedRecord(t *testing.T) {
	t.Parallel()
	rows := []string{q4, `{"key":"person-writes","when":{"all":[{"field":"$request.kind","eq":"person"}]},"then":{"effect":"allow"}}`}
	seed := `[{"name":"keyrings","resource":"keyring","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},` +
		`{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` + strings.Join(rows, ",") + `]}}]`
	verify := func(_ context.Context, tok string) (Principal, error) {
		p := Principal{Actor: "u-" + tok, Kind: KindPerson, Scopes: []string{"keyrings:read", "keyrings:create", "keyrings:update"}, Audience: bothAud}
		if tok == "reveal" {
			p.Scopes = append(p.Scopes, "settings:reveal")
		}
		return p, nil
	}
	f := newAuth(t, verify, []Interface{Keyring{}}, WithSeed([]byte(seed)))
	w := f.send(t, "/keyrings", `{"value":"s3cret","redacted":true}`, bearerOf("reveal")...)
	var rec struct{ ID string }
	if err := json.Unmarshal(w.Body.Bytes(), &rec); w.Code != 201 || err != nil || !strings.Contains(w.Body.String(), "s3cret") {
		t.Fatalf("create with reveal: %d %s", w.Code, w.Body)
	}
	req := httptest.NewRequest("PUT", "/keyrings/"+rec.ID, strings.NewReader(`{"value":"s3cret2","redacted":true}`))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("If-Match", `"1"`)
	req.Header.Set("Authorization", "Bearer plain")
	u := httptest.NewRecorder()
	f.app.ServeHTTP(u, req)
	if got := fieldsOf(t, u.Body.Bytes(), "value", "redacted"); u.Code != 200 || got["value"] || strings.Contains(u.Body.String(), "s3cret") {
		t.Errorf("the update answer to a token without reveal: %d %v %s", u.Code, got, u.Body)
	}
}

// ---- mask_query ----

// Pouch has a field, rank, that a filter and a sort read; the tables of lockerSeed hide it on some records.
type Pouch struct{ Schema }

func (Pouch) Fields() []Field {
	return []Field{String("title").MaxLen(20).Filter(), Int("rank").Filter().Sort()}
}

const (
	lockerReaders = `{"key":"readers","when":{"all":[{"field":"$request.action","in":["get","list"]}]},"then":{"effect":"allow","fields":["title"]}}`
	openPouches   = `{"key":"open","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"title","eq":"open"}]},"then":{"effect":"allow","fields":["title","rank"]}}`
	rankThree     = `{"key":"rank-three","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"rank","eq":3}]},"then":{"effect":"allow","fields":["title"]}}`
)

func lockerSeed(rows ...string) []byte {
	return []byte(`[{"name":"pouches","resource":"pouch","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},` +
		`{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` + strings.Join(rows, ",") + `]}}]`)
}

// lockers serves Pouch under the rows on the store of mk and creates a locker of each (title, rank), as a person: ids in that order.
func lockers(t *testing.T, mk appMaker, rows []string, recs ...[2]any) (base string, ids []string) {
	t.Helper()
	_, ts := mk(t, []Interface{Pouch{}}, WithAuth(authRes, kindVerifier, "https://idp.example.com"), WithSeed(lockerSeed(rows...)), WithAnonymous())
	for _, r := range recs {
		code, _, body := hdo(t, "POST", ts.URL+"/pouches", fmt.Sprintf(`{"title":%q,"rank":%d}`, r[0], r[1]), bearerOf("person")...)
		var rec struct{ ID string }
		if err := json.Unmarshal([]byte(body), &rec); code != 201 || err != nil {
			t.Fatalf("create: %d %s", code, body)
		}
		ids = append(ids, rec.ID)
	}
	return ts.URL + "/pouches", ids
}

type lockerPage struct {
	Items []map[string]any
	Next  string
}

func listPouches(t *testing.T, base, query string) lockerPage {
	t.Helper()
	code, _, body := hdo(t, "GET", base+"?"+query, "", bearerOf("person")...)
	var p lockerPage
	if err := json.Unmarshal([]byte(body), &p); code != 200 || err != nil {
		t.Fatalf("%s: %d %s", query, code, body)
	}
	return p
}

func idsOf(p lockerPage) []string {
	var out []string
	for _, it := range p.Items {
		out = append(out, it["id"].(string))
	}
	return out
}

// A filter, a sort and a cursor read a masked field as empty (draft §6): a filter on a hidden value finds nothing, a sort places the
// records that hide it as NULL (last ascending, first descending, by id), and a cursor carries no hidden value; pages of one record
// return every record once, in the order of one page.
func TestMaskFilterSortCursor(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		base, ids := lockers(t, mk, []string{personCreates, lockerReaders, openPouches},
			[2]any{"closed", 1}, [2]any{"open", 2}, [2]any{"closed", 3}, [2]any{"open", 4}, [2]any{"closed", 5})
		closed := []string{ids[0], ids[2], ids[4]}
		for q, want := range map[string][]string{
			"rank=3": nil, "rank=1": nil, "rank=2": {ids[1]}, "rank_gt=0": {ids[1], ids[3]}, "rank_lte=3": {ids[1]},
		} {
			got := idsOf(listPouches(t, base, q))
			slices.Sort(got)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("?%s: %v, want %v", q, got, want)
			}
		}
		up := slices.Clone(closed)
		slices.Sort(up)
		down := slices.Clone(up)
		slices.Reverse(down)
		for sort, want := range map[string][]string{
			"rank":  append([]string{ids[1], ids[3]}, up...),
			"-rank": append(down, ids[3], ids[1]),
		} {
			if got := idsOf(listPouches(t, base, "sort="+sort)); !slices.Equal(got, want) {
				t.Errorf("sort=%s: %v, want %v", sort, got, want)
			}
			var paged []string
			q := "sort=" + sort + "&limit=1"
			for range 10 {
				p := listPouches(t, base, q)
				paged = append(paged, idsOf(p)...)
				if p.Next == "" {
					break
				}
				raw, err := base64.RawURLEncoding.DecodeString(p.Next)
				var c struct{ V any }
				if err != nil || json.Unmarshal(raw, &c) != nil {
					t.Fatalf("cursor %q: %v", p.Next, err)
				}
				if c.V != nil && c.V != 2.0 && c.V != 4.0 {
					t.Errorf("sort=%s: a cursor carries %v, a hidden rank", sort, c.V)
				}
				q = "sort=" + sort + "&limit=1&cursor=" + url.QueryEscape(p.Next)
			}
			if !slices.Equal(paged, want) {
				t.Errorf("sort=%s by pages of one: %v, want %v", sort, paged, want)
			}
		}
	})
}

// Satchel has a long body, which lockerReaders hides on every record.
type Satchel struct{ Schema }

func (Satchel) Fields() []Field { return []Field{String("title").MaxLen(20), Text("body")} }

// The page bound weighs a record after its mask, so a page's length never tells of a hidden value: twelve satchels whose hidden
// bodies weigh about 1 MiB each (over the 8 MiB bound in all) come in one page, as twelve whose bodies weigh one byte do.
func TestMaskAPageWeighsTheMaskedRecords(t *testing.T) {
	t.Parallel()
	seed := []byte(`[{"name":"satchels","resource":"satchel","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},` +
		`{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` + personCreates + `,` + lockerReaders + `]}}]`)
	onPostgres(t, func(t *testing.T, mk appMaker) {
		for _, size := range []int{1, 1<<20 - 64} {
			_, ts := mk(t, []Interface{Satchel{}}, WithAuth(authRes, kindVerifier, "https://idp.example.com"), WithSeed(seed), WithAnonymous())
			body := fmt.Sprintf(`{"title":"t","body":%q}`, strings.Repeat("x", size))
			for range 12 {
				if code, _, got := hdo(t, "POST", ts.URL+"/satchels", body, bearerOf("person")...); code != 201 {
					t.Fatalf("create: %d %.200s", code, got)
				}
			}
			if p := listPouches(t, ts.URL+"/satchels", "limit=50"); len(p.Items) != 12 || p.Next != "" {
				t.Errorf("hidden bodies of %d bytes: a page of %d records, next %q; want all 12 and no next", size, len(p.Items), p.Next)
			}
		}
	})
}

// A row whose condition reads a field it hides still tells of that field through the records it shows (not proved in Lean): rank-three
// shows only the locker of rank 3, without its rank, and so says that its rank is 3.
func TestMaskARowThatReadsAHiddenFieldTellsItByItsRecords(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		base, ids := lockers(t, mk, []string{personCreates, rankThree}, [2]any{"a", 1}, [2]any{"b", 3})
		p := listPouches(t, base, "")
		if got := idsOf(p); !slices.Equal(got, []string{ids[1]}) {
			t.Fatalf("%v, want the locker of rank 3 only", got)
		}
		if _, has := p.Items[0]["rank"]; has {
			t.Errorf("the rank is shown: %v", p.Items[0])
		}
	})
}

// A replayed answer shows what a get shows now: answered with the note to a token with settings:reveal, the same key replayed to a token of
// the same actor without it shows no note.
func TestMaskIdempotentReplayIsMasked(t *testing.T) {
	t.Parallel()
	reveal := `{"key":"revealers","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"$request.scopes","has":"settings:reveal"}]},"then":{"effect":"allow"}}`
	verify := func(_ context.Context, tok string) (Principal, error) {
		p := Principal{Actor: "u-p", Kind: KindPerson, Scopes: []string{"notices:read", "notices:create"}, Audience: bothAud}
		if tok == "reveal" {
			p.Scopes = append(p.Scopes, "settings:reveal")
		}
		return p, nil
	}
	f := newAuth(t, verify, []Interface{Notice{}, Mailing{}}, WithSeed(maskSeed(personCreates, reveal, memoReaders)), WithAnonymous())
	body := `{"title":"closed","note":"secret"}`
	w := f.send(t, "/notices", body, append(bearerOf("reveal"), "Idempotency-Key", "k1")...)
	if got := fieldsOf(t, w.Body.Bytes(), "note"); w.Code != 201 || !got["note"] {
		t.Fatalf("the first answer: %d %s", w.Code, w.Body)
	}
	w = f.send(t, "/notices", body, append(bearerOf("plain"), "Idempotency-Key", "k1")...)
	if w.Code != 201 || w.Header().Get("Idempotent-Replayed") != "true" {
		t.Fatalf("not replayed: %d %v %s", w.Code, w.Header(), w.Body)
	}
	if got := fieldsOf(t, w.Body.Bytes(), "title", "note"); !got["title"] || got["note"] {
		t.Errorf("the replay to a token without reveal: %v %s", got, w.Body)
	}
}

// ---- read_guard ----

// Guarded holds an open and a hidden kind of record: its table allows everything and denies a get or a list of a record not open.
type Guarded struct{ Schema }

func (Guarded) Fields() []Field { return []Field{String("kind").MaxLen(10), String("note").MaxLen(20)} }

// Unguarded is a resource with no table: it stays closed.
type Unguarded struct{ Schema }

func (Unguarded) Fields() []Field { return []Field{String("kind").MaxLen(10)} }

// guardedSeed is Guarded's table: the deny row of what ReadGuard hid, over an allow-all row.
var guardedSeed = []byte(`[{"name":"guardeds","resource":"guarded","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],` +
	`"default":{"effect":"deny"},"rows":[` +
	`{"key":"hidden","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"kind","ne":"open"}]},"then":{"effect":"deny"}},` +
	`{"key":"all","when":{"field":"$request.action","ne":null},"then":{"effect":"allow"}}]}}]`)

// TestAReadGuardNarrowsEveryRoadOfARead: a record a deny row hides is not read by a get, a list, a filter, the batch or MCP, though a row
// allows everything else, and a resource with no table stays closed.
func TestAReadGuardNarrowsEveryRoadOfARead(t *testing.T) {
	t.Parallel()
	for name, opts := range map[string][]Option{"a table": {WithSeed(guardedSeed)}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, ts := postgresApp(t, []Interface{Guarded{}, Unguarded{}}, opts...)
			var ids [2]string
			for i, kind := range []string{"open", "hidden"} {
				code, _, body := hdo(t, "POST", ts.URL+"/guardeds", `{"kind":"`+kind+`","note":"`+kind+`-note"}`)
				var rec struct{ ID string }
				_ = json.Unmarshal([]byte(body), &rec)
				if code != 201 || rec.ID == "" {
					t.Fatalf("create %s: %d %s", kind, code, body)
				}
				ids[i] = rec.ID
			}
			if code, _, body := hdo(t, "GET", ts.URL+"/guardeds/"+ids[0], ""); code != 200 || !strings.Contains(body, "open-note") {
				t.Errorf("the guard hides an open record: %d %s", code, body)
			}
			seen := func(what string, code int, body string) {
				t.Helper()
				if strings.Contains(body, "hidden-note") {
					t.Errorf("%s: %d %s holds the hidden record", what, code, body)
				}
			}
			code, _, body := hdo(t, "GET", ts.URL+"/guardeds/"+ids[1], "")
			seen("get", code, body)
			if code != 404 && code != 403 {
				t.Errorf("get of a hidden record: %d", code)
			}
			for _, q := range []string{"", "?kind=hidden", "?sort=note", "?sort=-note&limit=5"} {
				code, _, body = hdo(t, "GET", ts.URL+"/guardeds"+q, "")
				seen("list"+q, code, body)
				if q == "" && (code != 200 || !strings.Contains(body, "open-note")) {
					t.Errorf("the list of open records: %d %s", code, body)
				}
			}
			ops := `{"operations":[{"resource":"guardeds","op":"get","id":"` + ids[1] + `"},{"resource":"guardeds","op":"list"}]}`
			code, _, body = hdo(t, "POST", ts.URL+"/batch", ops)
			seen("batch", code, body)
			cs := mcpSession(t, ts.URL+"/mcp")
			for _, href := range []string{"/guardeds", "/guardeds/" + ids[1], "/guardeds?kind=hidden"} {
				text, _ := tool(t, cs, "open", map[string]any{"href": href})
				seen("mcp open "+href, 0, text)
			}
			if code, _, _ = hdo(t, "GET", ts.URL+"/unguardeds", ""); name == "a table" && code != 403 {
				t.Errorf("a guard that allows opened a resource with no rule: %d", code)
			}
		})
	}
}

// ---- prefix_search ----

// Mug has two fields a list can search by their first letters: name, which the tables show, and note, which they hide on some records.
type Mug struct{ Schema }

func (Mug) Fields() []Field {
	return []Field{
		String("name").MaxLen(40).Filter().Search(),
		String("note").MaxLen(40).Optional().Filter().Search(),
		Int("rank").Filter().Sort(),
	}
}

const (
	// a reader gets the records of rank 1 or 9 and only their name; the note is shown on the records named open
	mugReaders = `{"key":"readers","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"rank","lte":2}]},"then":{"effect":"allow","fields":["name","rank"]}}`
	mugOpen    = `{"key":"open","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"name","eq":"open"}]},"then":{"effect":"allow","fields":["name","note","rank"]}}`
)

func mugSeed(rows ...string) []byte {
	return []byte(`[{"name":"mugs","resource":"mug","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},` +
		`{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` + strings.Join(rows, ",") + `]}}]`)
}

// mug is one record to create: name, note ("" for none) and rank.
type mug struct {
	name, note string
	rank       int
}

// mugs serves Mug under the rows on the store of mk, with the options, and creates each record as a person: ids in that order.
func mugs(t *testing.T, mk appMaker, rows []string, recs []mug, opts ...Option) (base string, ids []string) {
	t.Helper()
	opts = append([]Option{WithAuth(authRes, kindVerifier, "https://idp.example.com"), WithSeed(mugSeed(rows...)), WithAnonymous()}, opts...)
	_, ts := mk(t, []Interface{Mug{}}, opts...)
	for _, m := range recs {
		body := map[string]any{"name": m.name, "rank": m.rank}
		if m.note != "" {
			body["note"] = m.note
		}
		b, _ := json.Marshal(body)
		code, _, out := hdo(t, "POST", ts.URL+"/mugs", string(b), bearerOf("person")...)
		var rec struct{ ID string }
		if err := json.Unmarshal([]byte(out), &rec); code != 201 || err != nil {
			t.Fatalf("create %q: %d %s", m.name, code, out)
		}
		ids = append(ids, rec.ID)
	}
	return ts.URL + "/mugs", ids
}

func listMugs(t *testing.T, base, query string) (lockerPage, string) {
	t.Helper()
	code, _, body := hdo(t, "GET", base+"?"+query, "", bearerOf("person")...)
	var p lockerPage
	if err := json.Unmarshal([]byte(body), &p); code != 200 || err != nil {
		t.Fatalf("%s: %d %s", query, code, body)
	}
	return p, body
}

func sorted(s []string) []string { s = slices.Clone(s); slices.Sort(s); return s }

var openMugs = []string{personCreates, mugReaders, mugOpen}

// TestPrefixExact: the prefix reads the masked value and the rows the person may list: a record the read rows refuse never appears, a
// letter of a pattern is a letter (%, _ and \), the case and the accents of the fold are ignored, and a prefix in NFD finds a value in NFC;
// and every item of a prefix page is in the unfiltered list.
func TestPrefixExact(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		base, ids := mugs(t, mk, openMugs, []mug{
			{"Nguyễn Văn An", "", 1}, {"Nguyễn Thị Ba", "", 9}, {"Trần Nguyên", "", 1}, {"NGUYEN Cuong", "", 2},
			{"ab", "", 1}, {"a%", "", 1}, {"a_", "", 1}, {`a\x`, "", 1}, {"Ab", "", 1},
		})
		all, _ := listMugs(t, base, "limit=200")
		for q, want := range map[string][]string{
			"name_prefix=nguyen": {ids[0], ids[3]},
			"name_prefix=NG":     {ids[0], ids[3]},
			"name_prefix=" + url.QueryEscape("Nguyễn"): {ids[0], ids[3]}, // NFD, the value is NFC
			"name_prefix=tran":                     {ids[2]},
			"name_prefix=a":                        {ids[4], ids[5], ids[6], ids[7], ids[8]},
			"name_prefix=" + url.QueryEscape("a%"): {ids[5]},
			"name_prefix=" + url.QueryEscape("a_"): {ids[6]},
			"name_prefix=" + url.QueryEscape(`a\`): {ids[7]},
			"name_prefix=ab":                       {ids[4], ids[8]},
			"name_prefix=zzz":                      nil,
		} {
			p, _ := listMugs(t, base, q)
			if got := sorted(idsOf(p)); !slices.Equal(got, sorted(want)) {
				t.Errorf("?%s: %v, want %v", q, got, sorted(want))
			}
			for _, id := range idsOf(p) {
				if !slices.Contains(idsOf(all), id) {
					t.Errorf("?%s: %s is not in the unfiltered list", q, id)
				}
			}
		}
		if p, _ := listMugs(t, base, "name_prefix=nguyen&name=Trần+Nguyên"); len(p.Items) != 0 { // a conjunct of two filters
			t.Errorf("a prefix and an equality are one AND: %v", idsOf(p))
		}
		if p, _ := listMugs(t, base, "name_prefix=tran&name=Trần+Nguyên"); !slices.Equal(idsOf(p), []string{ids[2]}) {
			t.Errorf("the conjunct that holds: %v", idsOf(p))
		}
	})
}

// TestPrefixFoldIsOne: fold is a function of the text alone, the same on the value and on the prefix; an app replaces it
// with one option, and z0 holds no table of a language: the default leaves đ alone.
func TestPrefixFoldIsOne(t *testing.T) {
	t.Parallel()
	for _, s := range []string{"Nguyễn", "NGUYỄN", "nguyễn", "Straße", "ﬁle", "Đức"} {
		if a, b := foldForTest(s), foldForTest(s); a != b || norm.NFC.String(a) != a {
			t.Errorf("fold(%q) = %q then %q: not one text, or not NFC", s, a, b)
		}
	}
	if got := foldForTest("Nguyễn"); got != "nguyen" {
		t.Errorf("fold(Nguyễn) = %q", got)
	}
	onPostgres(t, func(t *testing.T, mk appMaker) {
		recs := []mug{{"Đức", "", 1}, {"Duc", "", 1}}
		base, ids := mugs(t, mk, openMugs, recs)
		if p, _ := listMugs(t, base, "name_prefix=duc"); !slices.Equal(idsOf(p), []string{ids[1]}) { // the default has no table of a language
			t.Errorf("default: %v", idsOf(p))
		}
		own := func(s string) string {
			return strings.ToLower(strings.NewReplacer("Đ", "d", "đ", "d").Replace(foldForTest(s)))
		}
		base, ids = mugs(t, mk, openMugs, recs, WithSearchFold(own))
		if p, _ := listMugs(t, base, "name_prefix=DUC"); !slices.Equal(sorted(idsOf(p)), sorted(ids)) {
			t.Errorf("own fold: %v, want %v", idsOf(p), ids)
		}
	})
}

// TestPrefixEmpty: an empty prefix, and one that folds to nothing, is no filter, not 400: the unfiltered list, a record with no note
// included.
func TestPrefixEmpty(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		base, ids := mugs(t, mk, openMugs, []mug{{"open", "ngu", 1}, {"shut", "", 1}})
		all, _ := listMugs(t, base, "")
		for _, q := range []string{"name_prefix=", "note_prefix=", "name_prefix=" + url.QueryEscape("́")} {
			if p, _ := listMugs(t, base, q); !slices.Equal(idsOf(p), idsOf(all)) || len(p.Items) != len(ids) {
				t.Errorf("?%s: %v, want the unfiltered %v", q, idsOf(p), idsOf(all))
			}
		}
	})
}

// TestPrefixPaging: pages of 1 and of 2 over records of one rank, so equal sort keys, return every match once in the order of the
// unfiltered list; the cursor holds the sort key and the id of the last record and no hidden value.
func TestPrefixPaging(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var recs []mug
		for _, n := range []string{"Nguyen A", "Nguyễn B", "NGUYEN C", "Tran D", "Nguyen E"} {
			recs = append(recs, mug{n, "", 1})
		}
		base, _ := mugs(t, mk, openMugs, recs)
		want, _ := listMugs(t, base, "name_prefix=ngu&sort=rank&limit=200")
		if len(want.Items) != 4 {
			t.Fatalf("matches: %v", idsOf(want))
		}
		for _, size := range []int{1, 2} {
			var got []string
			q := fmt.Sprintf("name_prefix=ngu&sort=rank&limit=%d", size)
			for range 10 {
				p, _ := listMugs(t, base, q)
				got = append(got, idsOf(p)...)
				if p.Next == "" {
					break
				}
				q = fmt.Sprintf("name_prefix=ngu&sort=rank&limit=%d&cursor=%s", size, url.QueryEscape(p.Next))
			}
			if !slices.Equal(got, idsOf(want)) {
				t.Errorf("pages of %d: %v, want %v", size, got, idsOf(want))
			}
		}
	})
}

// TestPrefixHiddenNone: a note the table hides answers 200 and an empty page, the same body as a field that is NULL everywhere, and
// changing the hidden value changes no byte; a field that is no Search is 400 as before.
func TestPrefixHiddenNone(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		ask := func(note string) string {
			base, _ := mugs(t, mk, openMugs, []mug{{"shut", note, 1}})
			p, body := listMugs(t, base, "note_prefix=ngu")
			if len(p.Items) != 0 {
				t.Errorf("note %q: a hidden note was found: %v", note, p.Items)
			}
			return normalizeIDs(body)
		}
		if a, b, none := ask("nguyen"), ask("zzz"), ask(""); a != b || a != none {
			t.Errorf("the page tells the hidden value:\n%s\n%s\n%s", a, b, none)
		}
		base, _ := mugs(t, mk, openMugs, nil)
		if code, _, _ := hdo(t, "GET", base+"?rank_prefix=1", "", bearerOf("person")...); code != 400 {
			t.Errorf("rank_prefix: %d, want 400", code)
		}
		if code, _, _ := hdo(t, "GET", base+"?id_prefix=1", "", bearerOf("person")...); code != 400 {
			t.Errorf("id_prefix: %d, want 400", code)
		}
	})
}

// TestPrefixBounds: the text is bounded (400 above), a prefix given twice is 400, and the folded column is in no answer, no document and no
// OpenAPI.
func TestPrefixBounds(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		base, _ := mugs(t, mk, openMugs, []mug{{"open", "nguyen", 1}})
		get := func(q string) int { c, _, _ := hdo(t, "GET", base+"?"+q, "", bearerOf("person")...); return c }
		if c := get("name_prefix=" + strings.Repeat("a", 256)); c != 200 {
			t.Errorf("256 bytes: %d", c)
		}
		if c := get("name_prefix=" + strings.Repeat("a", 257)); c != 400 {
			t.Errorf("257 bytes: %d", c)
		}
		if c := get("name_prefix=a&name_prefix=b"); c != 400 {
			t.Errorf("twice: %d", c)
		}
		if p, _ := listMugs(t, base, "note_prefix=NGU"); len(p.Items) != 1 { // shown on this record: the hidden-note tests find none because it is hidden
			t.Errorf("a shown note: %v", idsOf(p))
		}
		_, body := listMugs(t, base, "name_prefix=o")
		if strings.Contains(body, "_fold") {
			t.Errorf("a list holds the folded column: %s", body)
		}
		_, _, doc := hdo(t, "GET", strings.TrimSuffix(base, "/mugs")+"/openapi.json", "", bearerOf("person")...)
		if strings.Contains(doc, "_fold") || !strings.Contains(doc, "name_prefix") || !strings.Contains(doc, "note_prefix") {
			t.Errorf("OpenAPI: the folded column, or no prefix parameter")
		}
	})
}

// TestSearchRefused: a Secret field, an Enum or a field that is no Filter cannot declare Search, and a field named like the folded column
// of another is refused.
func TestSearchRefused(t *testing.T) {
	t.Parallel()
	for name, f := range map[string]*FieldBuilder{
		"secret": String("k").MaxLen(40).Secret().Search(), "enum": Enum("k").Values("a").Filter().Search(), "nofilter": String("k").MaxLen(40).Search(),
		"int": Int("k").Filter().Search(), "generated": String("k").MaxLen(40).Filter().Search().Generated(),
	} {
		if _, _, err := f.build(); err != nil {
			t.Fatalf("%s: the builder itself fails: %v", name, err)
		}
		fld, _, _ := f.build()
		err := (modelResourceOf(fld)).Validate()
		if err == nil {
			t.Errorf("%s: Search was accepted", name)
		} else if name == "generated" && (!strings.Contains(err.Error(), `"k"`) || !strings.Contains(err.Error(), "Generated")) {
			t.Errorf("generated: the message does not name the field and the cause: %v", err)
		}
	}
}

// TestSearchFoldRefused: a fold that panics, changes between calls, gives invalid text, is not its own fold, empties a word or gives a text
// far longer than its input is refused at start, naming the option; a good one starts.
func TestSearchFoldRefused(t *testing.T) {
	t.Parallel()
	calls := 0
	for name, fold := range map[string]func(string) string{
		"panic":      func(string) string { panic("no") },
		"changing":   func(s string) string { calls++; return fmt.Sprint(s, calls) },
		"nul":        func(s string) string { return s + "\x00" },
		"utf8":       func(s string) string { return s + "\xff" },
		"not itself": func(s string) string { return s + "x" },
		"empty":      func(string) string { return "" },
		"long":       func(string) string { return strings.Repeat("a", 8192) }, // deterministic and its own fold, but far longer than its text
	} {
		_, err := pgNew(t, []Interface{Mug{}}, WithSearchFold(fold))
		if err == nil || !strings.Contains(err.Error(), "WithSearchFold") {
			t.Errorf("%s: %v", name, err)
		}
	}
	a, err := pgNew(t, []Interface{Mug{}}, WithSearchFold(strings.ToLower))
	if err != nil {
		t.Fatalf("a good fold: %v", err)
	}
	a.Close()
}

func foldForTest(s string) string { return model.DefaultFold(s) }

func modelResourceOf(f model.Field) model.Resource {
	return model.Resource{Name: "mug", Plural: "mugs", Fields: []model.Field{f}}
}

// normalizeIDs keeps only the shape of a page body: the ids and times differ from one app to the next.
func normalizeIDs(body string) string {
	var p map[string]any
	_ = json.Unmarshal([]byte(body), &p)
	delete(p, "_links")
	b, _ := json.Marshal(p)
	return string(b)
}

// TestPrefixControlOffersWhatIsShown: the search control of a list names a prefix parameter for a field some record shows to the person,
// and none for a field their rows show on no record; the list still answers the parameter (200, an empty page) as before.
func TestPrefixControlOffersWhatIsShown(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		names := func(rows []string) []string {
			base, _ := mugs(t, mk, rows, []mug{{"shut", "ngu", 1}})
			code, _, body := hdo(t, "GET", base, "", append(bearerOf("person"), "Accept", "application/vnd.z0+json")...)
			var doc struct {
				Controls struct {
					Search struct{ Fields []struct{ Name string } }
				} `json:"_controls"`
			}
			if err := json.Unmarshal([]byte(body), &doc); err != nil || code != 200 {
				t.Fatalf("%d %s", code, body)
			}
			var out []string
			for _, f := range doc.Controls.Search.Fields {
				if strings.HasSuffix(f.Name, "_prefix") {
					out = append(out, f.Name)
				}
			}
			if p, _ := listMugs(t, base, "note_prefix=ngu"); len(p.Items) != 0 {
				t.Errorf("a note the rows never show was found: %v", p.Items)
			}
			return sorted(out)
		}
		if got := names(openMugs); !slices.Equal(got, []string{"name_prefix", "note_prefix"}) {
			t.Errorf("a note shown on some records: %v", got)
		}
		if got := names([]string{personCreates, mugReaders}); !slices.Equal(got, []string{"name_prefix"}) {
			t.Errorf("a note shown on none: %v", got)
		}
	})
}

// TestPrefixThroughMCP: the tools carry the document of the API, so an agent searches by the control's own parameter, and neither the
// answer of a create nor a page holds the folded column.
func TestPrefixThroughMCP(t *testing.T) {
	t.Parallel()
	a, err := pgNew(t, []Interface{Mug{}}, append(allowTables(Mug{}), withOpenRules())...)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	t.Cleanup(func() { ts.Close(); a.Close() })
	cs := mcpSession(t, ts.URL+"/mcp")
	href := hrefOf(t, cs, "/mugs")
	if text, bad := tool(t, cs, "run", map[string]any{"href": href, "control": "create", "input": map[string]any{"name": "Nguyễn", "rank": 1}}); bad || strings.Contains(text, model.FoldSuffix) {
		t.Fatalf("create: %v %s", bad, text)
	}
	page, bad := tool(t, cs, "open", map[string]any{"href": href + "?name_prefix=NGUY"})
	if bad || !strings.Contains(page, "Nguyễn") || !strings.Contains(page, `"name_prefix"`) || strings.Contains(page, model.FoldSuffix) {
		t.Errorf("a prefix page: %v %s", bad, page)
	}
	if page, bad = tool(t, cs, "open", map[string]any{"href": href + "?name_prefix=zz"}); bad || strings.Contains(page, "Nguyễn") {
		t.Errorf("another prefix: %v %s", bad, page)
	}
}

// ---- prefix_write ----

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

// mugStores runs test on PostgreSQL (its pool, to read the folded column), over Mug and Scribe.
func mugStores(t *testing.T, test func(t *testing.T, a *App, ts *httptest.Server, pool *pgxpool.Pool), opts ...Option) {
	opts = append([]Option{WithAuth(authRes, kindVerifier, "https://idp.example.com"), WithSeed(writeSeed()), WithAnonymous()}, opts...)
	t.Run("postgres", func(t *testing.T) {
		var out, errs syncBuffer
		if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &out, &errs, mugSchemas, append(allowAllSeed(mugSchemas), opts...)...); code != 0 {
			t.Fatalf("ddl: %d %s", code, errs.String())
		}
		u := fromDDL(t, out.String())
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
// written, and found by a prefix, on PostgreSQL: the entry of the folded index stays within what PostgreSQL takes.
func TestPrefixWidestFold(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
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
	t.Parallel()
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
